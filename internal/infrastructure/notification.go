package infrastructure

import (
	"context"
	"fmt"
	"log/slog"
	"os/exec"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/events"
)

// NotificationService handles sending notifications
type NotificationService struct {
	config *domain.NotificationConfig
	logger *slog.Logger
	send   func(title, message string) error // Send; replaced in tests
}

// NewNotificationService creates a new notification service
func NewNotificationService(config *domain.NotificationConfig, logger *slog.Logger) *NotificationService {
	n := &NotificationService{
		config: config,
		logger: logger,
	}
	n.send = n.Send
	return n
}

// Send sends a notification
func (n *NotificationService) Send(title, message string) error {
	if !n.config.Enabled {
		n.logger.Debug("Notifications disabled, skipping",
			slog.String("title", title),
			slog.String("message", message))
		return nil
	}

	switch n.config.Method {
	case "osascript":
		return n.sendOSAScript(title, message)
	case "notify-send":
		return n.sendNotifySend(title, message)
	default:
		n.logger.Warn("Unknown notification method", slog.String("method", n.config.Method))
		return nil
	}
}

// osascriptArgs passes title and message as script arguments, never as
// script source, so text from a URL cannot change what the script does.
func osascriptArgs(title, message string) []string {
	return []string{
		"-e", "on run argv",
		"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
		"-e", "end run",
		title, message,
	}
}

// sendOSAScript sends notification using macOS osascript
func (n *NotificationService) sendOSAScript(title, message string) error {
	cmd := exec.Command("osascript", osascriptArgs(title, message)...)

	if err := cmd.Run(); err != nil {
		n.logger.Error("Failed to send notification",
			slog.String("method", "osascript"),
			slog.Any("error", err))
		return err
	}

	n.logger.Debug("Notification sent",
		slog.String("title", title),
		slog.String("message", message))

	return nil
}

// sendNotifySend sends notification using Linux notify-send
func (n *NotificationService) sendNotifySend(title, message string) error {
	cmd := exec.Command("notify-send", title, message)

	if err := cmd.Run(); err != nil {
		n.logger.Error("Failed to send notification",
			slog.String("method", "notify-send"),
			slog.Any("error", err))
		return err
	}

	n.logger.Debug("Notification sent",
		slog.String("title", title),
		slog.String("message", message))

	return nil
}

// Watch sends a desktop notification when a task starts, completes or
// fails, until ctx ends. It follows the event bus, so it sees transitions
// made by any part of the server.
func (n *NotificationService) Watch(ctx context.Context, bus *events.Bus) {
	ch, stop := bus.Subscribe(256)
	defer stop()
	last := make(map[string]domain.DownloadStatus)
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-ch:
			if e.Kind == events.TaskDeleted {
				delete(last, e.TaskID)
				continue
			}
			// Events without a status (Eagle state, metadata) are not transitions.
			previous := last[e.TaskID]
			if e.Status == "" || previous == e.Status {
				continue
			}
			last[e.TaskID] = e.Status
			// Only a download seen starting can complete or fail; this skips
			// records created already completed (a link found on disk).
			final := e.Status == domain.StatusCompleted || e.Status == domain.StatusFailed
			if final && previous != domain.StatusProcessing {
				delete(last, e.TaskID)
				continue
			}
			if title, verb := statusNotification(e.Status); title != "" {
				_ = n.send(title, fmt.Sprintf("%s: %s (%s)", verb, truncateString(e.URL, 30), e.Platform))
			}
			if e.Status == domain.StatusCompleted || e.Status == domain.StatusFailed || e.Status == domain.StatusCancelled {
				delete(last, e.TaskID)
			}
		}
	}
}

func statusNotification(status domain.DownloadStatus) (title, verb string) {
	switch status {
	case domain.StatusProcessing:
		return "Download Started", "Processing"
	case domain.StatusCompleted:
		return "Download Completed", "Success"
	case domain.StatusFailed:
		return "Download Failed", "Failed"
	}
	return "", ""
}

// truncateString truncates a string to at most maxLen runes without splitting UTF-8 characters.
func truncateString(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen]) + "..."
}
