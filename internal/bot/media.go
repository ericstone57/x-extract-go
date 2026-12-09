package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure/telegrambot"
)

type sendMode string

const (
	sendModeMedia    sendMode = "media"
	sendModeOriginal sendMode = "original"

	telegramMaxPhotoBytes = 10 * 1024 * 1024 // Telegram Bot API sendPhoto limit (10 MB)
	telegramMaxAlbumItems = 10
)

type mediaKind int

const (
	mediaKindDocument mediaKind = iota
	mediaKindPhoto
	mediaKindVideo
)

func classifyMedia(f domain.DownloadFile) mediaKind {
	ct := strings.ToLower(strings.TrimSpace(f.ContentType))
	ext := strings.ToLower(filepath.Ext(f.Name))

	switch {
	case (ct == "image/jpeg" || ct == "image/png" || ct == "image/webp" || ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".webp") &&
		f.Size > 0 && f.Size <= telegramMaxPhotoBytes:
		return mediaKindPhoto
	case ct == "video/mp4" || ct == "video/quicktime" || ct == "video/x-m4v" || ext == ".mp4" || ext == ".mov" || ext == ".m4v":
		return mediaKindVideo
	default:
		return mediaKindDocument
	}
}

// sendTaskMedia delivers completed files for taskID into chatID.
// When fileIndex >= 0, only that single file is sent; when fileIndex < 0,
// all files (up to maxBulkSendFiles) are sent using playable albums (sendModeMedia)
// or uncompressed documents (sendModeOriginal).
func (b *Controller) sendTaskMedia(ctx context.Context, chatID, replyToID int64, taskID string, mode sendMode, fileIndex int) error {
	if !b.allowedChats[chatID] {
		return nil
	}
	sendKey := fmt.Sprintf("%d:%s", chatID, taskID)
	if _, loaded := b.sendingTasks.LoadOrStore(sendKey, struct{}{}); loaded {
		return b.sendSimpleText(ctx, chatID, replyToID, "Already sending files for this task…")
	}
	defer b.sendingTasks.Delete(sendKey)

	d, files, err := b.completedFiles(ctx, taskID)
	if err != nil {
		return b.sendSimpleText(ctx, chatID, replyToID, htmlEscape(botFileLookupNotice(err)))
	}

	var selected []domain.DownloadFile
	if fileIndex >= 0 {
		if fileIndex >= len(files) {
			return b.sendSimpleText(ctx, chatID, replyToID, "That file is no longer available.")
		}
		selected = []domain.DownloadFile{files[fileIndex]}
	} else {
		if len(files) > maxBulkSendFiles {
			msg := fmt.Sprintf("This task has %d files. Tap <b>📂 Pick (%d)</b> to grab specific files without flooding chat.", len(files), len(files))
			if link := b.eagleWebLink(d); link != "" {
				msg += fmt.Sprintf("\nOr browse all of them in <a href=\"%s\">Eagle Web</a>.", htmlEscape(link))
			}
			return b.sendSimpleText(ctx, chatID, replyToID, msg)
		}
		selected = files
	}

	maxBytes := b.config.SendMaxFileSize
	var sendable []domain.DownloadFile
	var skippedLarge []domain.DownloadFile
	for _, f := range selected {
		if maxBytes > 0 && f.Size > maxBytes {
			skippedLarge = append(skippedLarge, f)
			continue
		}
		sendable = append(sendable, f)
	}

	sent := 0
	var deliveryErr error
	if mode == sendModeMedia {
		sent, deliveryErr = b.deliverAsMedia(ctx, chatID, replyToID, sendable)
	} else {
		sent, deliveryErr = b.deliverAsDocuments(ctx, chatID, replyToID, sendable)
	}

	if deliveryErr != nil {
		b.logger.Warn("Telegram file delivery failed", slog.String("task_id", taskID), slog.Any("error", deliveryErr))
		return b.sendSimpleText(ctx, chatID, replyToID, htmlEscape(botDeliveryNotice(sent, deliveryErr)))
	}

	if len(skippedLarge) > 0 {
		var names []string
		for _, f := range skippedLarge {
			names = append(names, fmt.Sprintf("%s (%s)", filepath.Base(f.Name), formatBytes(f.Size)))
		}
		limitLabel := formatBytes(maxBytes)
		note := fmt.Sprintf("Skipped %s over Telegram's %s limit: %s", botCount(len(skippedLarge), "file"), limitLabel, strings.Join(names, ", "))
		if link := b.eagleWebLink(d); link != "" {
			note += fmt.Sprintf("\nOpen in <a href=\"%s\">Eagle Web</a>", htmlEscape(link))
		}
		return b.sendSimpleText(ctx, chatID, replyToID, note)
	}

	if sent == 0 {
		return b.sendSimpleText(ctx, chatID, replyToID, "No accessible files found for this task.")
	}
	return nil
}

func (b *Controller) deliverAsDocuments(ctx context.Context, chatID, replyToID int64, files []domain.DownloadFile) (int, error) {
	sent := 0
	for _, f := range files {
		if err := b.uploadFile(ctx, chatID, replyToID, f, mediaKindDocument); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}

func (b *Controller) deliverAsMedia(ctx context.Context, chatID, replyToID int64, files []domain.DownloadFile) (int, error) {
	sent := 0
	i := 0
	for i < len(files) {
		kind := classifyMedia(files[i])
		if kind == mediaKindDocument {
			if err := b.uploadFile(ctx, chatID, replyToID, files[i], mediaKindDocument); err != nil {
				return sent, err
			}
			sent++
			i++
			continue
		}

		// Collect up to 10 consecutive photos/videos for a native Telegram album.
		end := i
		for end < len(files) && end-i < telegramMaxAlbumItems {
			k := classifyMedia(files[end])
			if k != mediaKindPhoto && k != mediaKindVideo {
				break
			}
			end++
		}
		chunk := files[i:end]
		if len(chunk) == 1 {
			if err := b.uploadFile(ctx, chatID, replyToID, chunk[0], kind); err != nil {
				return sent, err
			}
		} else {
			if err := b.uploadMediaGroup(ctx, chatID, replyToID, chunk); err != nil {
				return sent, err
			}
		}
		sent += len(chunk)
		i = end
	}
	return sent, nil
}

// runBoundedUpload serializes mounted-volume uploads with a 2-minute cap so a
// stalled drive cannot accumulate stuck workers.
func (b *Controller) runBoundedUpload(ctx context.Context, fn func(context.Context) error) error {
	uploadCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	select {
	case b.uploadSlot <- struct{}{}:
	default:
		return &botDeliveryError{Reason: "A previous file transfer is still running. Please wait a moment and try again.", Certain: true}
	}
	done := make(chan error, 1)
	go func() {
		err := fn(uploadCtx)
		<-b.uploadSlot
		done <- err
	}()
	select {
	case err := <-done:
		return mapUploadError(err)
	case <-uploadCtx.Done():
		return &botDeliveryError{Reason: "File delivery timed out. Check the Eagle drive and network connection."}
	}
}

func (b *Controller) uploadFile(ctx context.Context, chatID, replyToID int64, file domain.DownloadFile, kind mediaKind) error {
	return b.runBoundedUpload(ctx, func(uploadCtx context.Context) error {
		req := telegrambot.DocumentRequest{
			ChatID:           strconv.FormatInt(chatID, 10),
			FilePath:         file.Path,
			FileName:         file.Name,
			Caption:          truncateText(file.Name, 250),
			ReplyToMessageID: replyToID,
			ExpectSize:       file.Size,
			ExpectModTime:    file.ModifiedAt,
		}
		switch kind {
		case mediaKindPhoto:
			return b.botAPI().SendPhoto(uploadCtx, req)
		case mediaKindVideo:
			return b.botAPI().SendVideo(uploadCtx, req)
		default:
			return b.botAPI().SendDocument(uploadCtx, req)
		}
	})
}

func (b *Controller) uploadMediaGroup(ctx context.Context, chatID, replyToID int64, files []domain.DownloadFile) error {
	return b.runBoundedUpload(ctx, func(uploadCtx context.Context) error {
		items := make([]telegrambot.MediaGroupItem, 0, len(files))
		for _, f := range files {
			mediaType := "photo"
			if classifyMedia(f) == mediaKindVideo {
				mediaType = "video"
			}
			items = append(items, telegrambot.MediaGroupItem{
				Type:          mediaType,
				FilePath:      f.Path,
				FileName:      f.Name,
				ExpectSize:    f.Size,
				ExpectModTime: f.ModifiedAt,
			})
		}
		return b.botAPI().SendMediaGroup(uploadCtx, telegrambot.MediaGroupRequest{
			ChatID:           strconv.FormatInt(chatID, 10),
			Items:            items,
			ReplyToMessageID: replyToID,
		})
	})
}

func mapUploadError(err error) error {
	if err == nil {
		return nil
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return &botDeliveryError{Reason: "The original file could not be opened. Check that the Eagle drive is connected and readable.", Certain: true}
	}
	if errors.Is(err, telegrambot.ErrFileChanged) {
		return &botDeliveryError{Reason: "The file changed or is unreadable. Try again.", Certain: true}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return &botDeliveryError{Reason: "File access timed out. Check the Eagle drive.", Certain: true}
	}
	var apiErr *telegrambot.APIError
	if errors.As(err, &apiErr) {
		return deliveryErrorFromAPI(apiErr)
	}
	return &botDeliveryError{Reason: "The connection to Telegram failed or file reading stopped. Check the network and Eagle drive."}
}
