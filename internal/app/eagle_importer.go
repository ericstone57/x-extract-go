package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"go.uber.org/zap"
)

// EagleImporter imports newly completed downloads into Eagle when Eagle's local
// API is reachable. Imports are serialized because Eagle writes into one library.
type EagleImporter struct {
	config       *domain.EagleConfig
	completedDir string
	incomingDir  string
	logsDir      string
	fileManifest *FileManifestService
	client       *http.Client
	logger       *zap.Logger
	mu           sync.Mutex
}

// NewEagleImporter creates an Eagle importer for completed downloads.
func NewEagleImporter(config *domain.EagleConfig, completedDir, incomingDir, logsDir string, logger *zap.Logger) *EagleImporter {
	manifest := NewFileManifestService(completedDir, incomingDir)
	manifest.SetEagleAPIEndpoint(config.APIEndpoint)
	return &EagleImporter{
		config:       config,
		completedDir: completedDir,
		incomingDir:  incomingDir,
		logsDir:      logsDir,
		fileManifest: manifest,
		client:       &http.Client{Timeout: 30 * time.Second},
		logger:       logger,
	}
}

// IsAvailable checks Eagle's local API before any import attempt.
func (i *EagleImporter) IsAvailable(ctx context.Context) error {
	endpoint := strings.TrimRight(strings.TrimSpace(i.config.APIEndpoint), "/")
	if endpoint == "" {
		return fmt.Errorf("eagle api_endpoint is empty")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/api/application/info", nil)
	if err != nil {
		return err
	}
	resp, err := i.client.Do(req)
	if err != nil {
		return fmt.Errorf("eagle is not reachable at %s: %w", endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("eagle returned status %d from %s", resp.StatusCode, endpoint)
	}
	return nil
}

// ImportDownload imports the files belonging to one completed download.
func (i *EagleImporter) ImportDownload(ctx context.Context, download *domain.Download) error {
	if download == nil {
		return fmt.Errorf("download is nil")
	}
	if download.Status != domain.StatusCompleted {
		return fmt.Errorf("download %s is %s, not completed", download.ID, download.Status)
	}

	i.mu.Lock()
	defer i.mu.Unlock()

	runID := fmt.Sprintf("auto-%s-%s", download.ID, time.Now().Format("20060102-150405"))
	importLog, err := infrastructure.NewImportLogger(i.logsDir, runID, i.completedDir, false)
	if err != nil && i.logger != nil {
		i.logger.Warn("Failed to open Eagle import log", zap.String("download_id", download.ID), zap.Error(err))
	}
	if importLog != nil {
		defer importLog.Close(0, 0)
	}

	if err := i.IsAvailable(ctx); err != nil {
		if importLog != nil {
			importLog.Logf("Eagle unavailable, skipping %s: %v", download.ID, err)
		}
		return err
	}

	files, err := i.fileManifest.Build(download)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no files found for download %s", download.ID)
	}

	items := make([]*domain.EagleItem, 0, len(files))
	for _, file := range files {
		if !infrastructure.IsMediaFile(file.Path) {
			continue
		}
		item := i.eagleItemForFile(download, file.Path)
		if item.Name == "" {
			item.Name = strings.TrimSuffix(filepath.Base(file.Path), filepath.Ext(file.Path))
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return fmt.Errorf("no media files found for download %s", download.ID)
	}

	ids, err := i.addFromPaths(ctx, items)
	if err != nil {
		if importLog != nil {
			importLog.Logf("Import failed for %s: %v", download.ID, err)
		}
		return err
	}
	if len(ids) != len(items) {
		return fmt.Errorf("eagle returned %d IDs for %d items", len(ids), len(items))
	}

	imported := 0
	failed := 0
	importedDir := ""
	if i.config.MoveOnSuccess {
		importedDir = filepath.Join(i.completedDir, i.config.ImportedSubdir)
		if err := os.MkdirAll(importedDir, 0755); err != nil {
			if importLog != nil {
				importLog.Logf("Failed to create imported dir, leaving files in place: %v", err)
			}
			importedDir = ""
		}
	}

	for index, item := range items {
		if i.verifyImport(ctx, ids[index], item.Path, importLog) {
			imported++
			if importLog != nil {
				importLog.Logf("Imported %s as %s", filepath.Base(item.Path), ids[index])
			}
			if importedDir != "" {
				moveImportedFileSet(item.Path, importedDir, importLog)
			}
			continue
		}
		failed++
		if importLog != nil {
			importLog.Logf("Verify failed for %s as %s", filepath.Base(item.Path), ids[index])
		}
	}

	if importLog != nil {
		_ = importLog.Close(imported, failed)
	}
	if failed > 0 {
		return fmt.Errorf("eagle import completed with %d imported, %d failed", imported, failed)
	}
	if i.logger != nil {
		i.logger.Info("Eagle auto-import completed", zap.String("download_id", download.ID), zap.Int("imported", imported))
	}
	return nil
}

func (i *EagleImporter) eagleItemForFile(download *domain.Download, filePath string) *domain.EagleItem {
	metadata := i.metadataForFile(download, filePath)
	return metadata.ToEagleItem(filePath)
}

func (i *EagleImporter) metadataForFile(download *domain.Download, filePath string) domain.MediaMetadata {
	sidecar := strings.TrimSuffix(filePath, filepath.Ext(filePath)) + ".info.json"
	if data, err := os.ReadFile(sidecar); err == nil {
		var metadata domain.MediaMetadata
		if err := json.Unmarshal(data, &metadata); err == nil {
			return metadata
		}
	}
	if strings.TrimSpace(download.Metadata) != "" {
		var metadata domain.MediaMetadata
		if err := json.Unmarshal([]byte(download.Metadata), &metadata); err == nil {
			return metadata
		}
	}
	return domain.MediaMetadata{
		Title:      strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath)),
		WebpageURL: download.URL,
		URL:        download.URL,
	}
}

func (i *EagleImporter) addFromPaths(ctx context.Context, items []*domain.EagleItem) ([]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	endpoint := strings.TrimRight(i.config.APIEndpoint, "/")
	maxRetries := i.config.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 3
	}

	type addFromPathsRequest struct {
		Items    []*domain.EagleItem `json:"items"`
		FolderID string              `json:"folderId,omitempty"`
	}
	payload := addFromPathsRequest{Items: items, FolderID: i.config.FolderID}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	var lastErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/api/item/addFromPaths", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := i.client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("attempt %d: %w", attempt, err)
		} else {
			respBody, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var result struct {
					Status string   `json:"status"`
					Data   []string `json:"data"`
				}
				if err := json.Unmarshal(respBody, &result); err != nil {
					return nil, fmt.Errorf("parse response: %w (body: %s)", err, string(respBody))
				}
				if result.Status == "success" {
					return result.Data, nil
				}
				return nil, fmt.Errorf("eagle api error: %s", string(respBody))
			}
			lastErr = fmt.Errorf("attempt %d: status %d: %s", attempt, resp.StatusCode, string(respBody))
		}

		select {
		case <-time.After(time.Duration(attempt*attempt) * time.Second):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, fmt.Errorf("failed after %d attempts: %w", maxRetries, lastErr)
}

func (i *EagleImporter) verifyImport(ctx context.Context, itemID string, filePath string, importLog *infrastructure.ImportLogger) bool {
	timeout := 30 * time.Second
	if info, err := os.Stat(filePath); err == nil {
		sizeMB := info.Size() / (1024 * 1024)
		if sizeTimeout := time.Duration(sizeMB/100*60) * time.Second; sizeTimeout > timeout {
			timeout = sizeTimeout
		}
	}

	deadline := time.Now().Add(timeout)
	endpoint := strings.TrimRight(i.config.APIEndpoint, "/")
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/api/item/info?id="+itemID, nil)
		if err == nil {
			resp, err := i.client.Do(req)
			if err == nil {
				var result struct {
					Status string      `json:"status"`
					Data   interface{} `json:"data"`
				}
				decodeErr := json.NewDecoder(resp.Body).Decode(&result)
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK && decodeErr == nil && result.Status == "success" && result.Data != nil {
					return true
				}
			}
		}

		if time.Now().Add(time.Second).After(deadline) {
			return false
		}
		if importLog != nil {
			importLog.Logf("Waiting for Eagle item %s", itemID)
		}
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return false
		}
	}
}

func moveImportedFileSet(mediaPath, importedDir string, importLog *infrastructure.ImportLogger) {
	baseName := strings.TrimSuffix(filepath.Base(mediaPath), filepath.Ext(mediaPath))
	dir := filepath.Dir(mediaPath)
	associatedFiles := []string{
		mediaPath,
		filepath.Join(dir, baseName+".info.json"),
		filepath.Join(dir, baseName+".eagle.json"),
	}
	for _, src := range associatedFiles {
		if _, err := os.Stat(src); err != nil {
			continue
		}
		dst := filepath.Join(importedDir, filepath.Base(src))
		if err := infrastructure.MoveFile(src, dst); err != nil && importLog != nil {
			importLog.Logf("Warning: failed to move %s: %v", filepath.Base(src), err)
		}
	}
}
