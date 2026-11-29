package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure/eagle"
)

// newEagleClient creates an Eagle Web API v2 client from config.
func newEagleClient(cfg domain.EagleConfig, timeout time.Duration) *eagle.Client {
	return eagle.NewClient(cfg.APIEndpoint, cfg.APIToken, &http.Client{Timeout: timeout})
}

// checkEagleRunning verifies that Eagle App's API server is accessible.
func checkEagleRunning(cfg domain.EagleConfig) error {
	if _, err := newEagleClient(cfg, 5*time.Second).AppInfo(context.Background()); err != nil {
		return fmt.Errorf("Eagle App is not running or not reachable at %s: %w", cfg.APIEndpoint, err)
	}
	return nil
}

// eagleRenameCmd scans Eagle library for items with problematic names and renames them
var eagleRenameCmd = &cobra.Command{
	Use:   "eagle-rename",
	Short: "Find and fix problematic Eagle item names for filesystem compatibility",
	Long: `Scans Eagle library for items with names that may cause sync issues
due to illegal characters or excessive length.

Common issues:
- Names containing: < > : " / \ | ? *
- Names exceeding 255 bytes (filesystem limit)
- Names with trailing dots or spaces

Note: The limit is in BYTES, not characters. Chinese/UTF-8 characters
take 3 bytes each. Default limit is 180 bytes (conservative).

By default, this command only identifies problematic items. Use --apply
to actually rename items via Eagle's API.`,
	Run: func(cmd *cobra.Command, args []string) {
		maxLen, _ := cmd.Flags().GetInt("max-length")
		folderID, _ := cmd.Flags().GetString("folder-id")
		skipImages, _ := cmd.Flags().GetBool("skip-images")
		applyRenames, _ := cmd.Flags().GetBool("apply")
		idsFlag, _ := cmd.Flags().GetStringSlice("ids")

		config, err := app.LoadConfig()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
			os.Exit(1)
		}

		eagleCfg := config.Eagle

		// Check Eagle is running
		if err := checkEagleRunning(eagleCfg); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Eagle App is running.")

		// Fetch all items from Eagle
		fmt.Println("\nFetching items from Eagle library...")
		items, err := listEagleItems(eagleCfg, folderID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error fetching items: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Found %d items in library.\n\n", len(items))

		// Skip images if requested
		if skipImages {
			var filtered []eagleItemInfo
			imageExts := map[string]bool{
				".jpg": true, ".jpeg": true, ".png": true, ".gif": true,
				".webp": true, ".bmp": true, ".svg": true, ".ico": true,
			}
			for _, item := range items {
				ext := "." + strings.ToLower(strings.TrimPrefix(item.Ext, "."))
				if !imageExts[ext] {
					filtered = append(filtered, item)
				}
			}
			fmt.Printf("Filtered to %d non-image items.\n\n", len(filtered))
			items = filtered
		}

		// Analyze items for problems
		var problematic []renameItem
		seenNames := make(map[string]int) // Track proposed names to avoid collisions

		for _, item := range items {
			issues, proposed := analyzeItemName(item.Name, maxLen)
			if len(issues) > 0 {
				// Ensure unique proposed name
				proposed = ensureUniqueName(proposed, seenNames)
				seenNames[proposed]++
				problematic = append(problematic, renameItem{
					ID:       item.ID,
					Current:  item.Name,
					Proposed: proposed,
					Issues:   issues,
					ItemType: item.ItemType,
					FilePath: item.FilePath,
				})
			}
		}

		if len(problematic) == 0 {
			fmt.Println("No problematic items found. All names are valid!")
			return
		}

		// Display problematic items
		fmt.Printf("Problematic items found: %d\n\n", len(problematic))
		for i, item := range problematic {
			fmt.Printf("[%d] ID: %s\n", i+1, item.ID)
			fmt.Printf("    Current:  %s (%d bytes)\n", truncate(item.Current, 60), len(item.Current))
			fmt.Printf("    Proposed: %s (%d bytes)\n", truncate(item.Proposed, 60), len(item.Proposed))
			fmt.Printf("    Issues:   %s\n", strings.Join(item.Issues, ", "))
			if item.FilePath != "" {
				fmt.Printf("    Path:     %s\n", truncate(item.FilePath, 60))
			}
			fmt.Println()
		}

		// Check for output file flag
		outputFile, _ := cmd.Flags().GetString("output")
		if outputFile != "" {
			// Export as JSON for use with Eagle plugin API
			type exportItem struct {
				ID       string   `json:"id"`
				Current  string   `json:"currentName"`
				Proposed string   `json:"proposedName"`
				Issues   []string `json:"issues"`
			}
			var exportData []exportItem
			for _, item := range problematic {
				exportData = append(exportData, exportItem{
					ID:       item.ID,
					Current:  item.Current,
					Proposed: item.Proposed,
					Issues:   item.Issues,
				})
			}
			data, err := json.MarshalIndent(exportData, "", "  ")
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error encoding JSON: %v\n", err)
				os.Exit(1)
			}
			if err := os.WriteFile(outputFile, data, 0644); err != nil {
				fmt.Fprintf(os.Stderr, "Error writing file: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("\nExported %d items to: %s\n", len(problematic), outputFile)
		}

		fmt.Printf("\nFound %d items needing rename.\n", len(problematic))

		if applyRenames {
			// Get Eagle library path for direct metadata.json modification
			fmt.Println("\nFetching Eagle library path...")
			libraryPath, err := getEagleLibraryPath(eagleCfg)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error getting library path: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("Library path: %s\n", libraryPath)

			// Filter to specific IDs if --ids is provided
			toRename := problematic
			if len(idsFlag) > 0 {
				idSet := make(map[string]bool, len(idsFlag))
				for _, id := range idsFlag {
					idSet[id] = true
				}
				var filtered []renameItem
				for _, item := range problematic {
					if idSet[item.ID] {
						filtered = append(filtered, item)
					}
				}
				toRename = filtered
				fmt.Printf("\nFiltered to %d items matching --ids.\n", len(toRename))
				if len(toRename) == 0 {
					fmt.Println("No matching items found. Check the IDs and try again.")
					return
				}
			}

			// Apply renames by modifying metadata.json directly
			fmt.Println("\nApplying renames...")
			renamed := 0
			renameFailed := 0
			for i, item := range toRename {
				fmt.Printf("[%d/%d] %s -> %s ... ", i+1, len(toRename), truncate(item.Current, 40), truncate(item.Proposed, 40))
				if err := updateEagleItemName(libraryPath, item.ID, item.Proposed); err != nil {
					fmt.Printf("✗ %v\n", err)
					renameFailed++
				} else {
					fmt.Printf("✓\n")
					renamed++
				}
			}
			fmt.Printf("\nRename complete: %d renamed, %d failed\n", renamed, renameFailed)
		} else {
			fmt.Println("Use --apply to rename items via metadata.json (direct file modification).")
			fmt.Println("Use --output to export list as JSON.")
		}
	},
}

// renameItem holds information about an item that needs renaming
type renameItem struct {
	ID       string
	Current  string
	Proposed string
	Issues   []string
	ItemType string
	FilePath string
}

// eagleItemInfo represents an item from Eagle API
type eagleItemInfo struct {
	ID       string
	Name     string
	Ext      string
	ItemType string
	FilePath string
}

// listEagleItems fetches all items (optionally in one folder) from the Eagle library.
func listEagleItems(cfg domain.EagleConfig, folderID string) ([]eagleItemInfo, error) {
	// item/get pages by item offset. Pages are large and briefly spaced so a
	// full-library scan doesn't burst hundreds of calls at Eagle.
	const limit = 500
	client := newEagleClient(cfg, 60*time.Second)
	query := eagle.ItemQuery{Limit: limit}
	if folderID != "" {
		query.Folders = []string{folderID}
	}

	var allItems []eagleItemInfo
	for {
		page, err := client.GetItems(context.Background(), query)
		if err != nil {
			return nil, fmt.Errorf("list items: %w", err)
		}

		// Stop when the API returns an empty data array — end of results.
		if len(page.Items) == 0 {
			break
		}
		for _, item := range page.Items {
			allItems = append(allItems, eagleItemInfo{ID: item.ID, Name: item.Name, Ext: item.Ext})
		}
		fmt.Printf("  Fetched %d items (total: %d)...\n", len(page.Items), len(allItems))

		// Stop when the API returns fewer items than the page size — last page.
		if len(page.Items) < limit {
			break
		}
		query.Offset += len(page.Items)
		time.Sleep(200 * time.Millisecond)
	}

	return allItems, nil
}

// getEagleLibraryPath fetches the current Eagle library path via library/info.
func getEagleLibraryPath(cfg domain.EagleConfig) (string, error) {
	library, err := newEagleClient(cfg, 10*time.Second).LibraryInfo(context.Background())
	if err != nil {
		return "", err
	}
	if library.Path == "" {
		return "", fmt.Errorf("library path not found in API response")
	}
	return library.Path, nil
}

// updateEagleItemName updates an item's name by directly modifying the metadata.json
// file in Eagle's library folder. The legacy v1 item/update did not support the
// "name" field, so this edits the file directly. (Web API v2 item/update does
// accept "name"; switching to it would let Eagle rename the files itself.)
// libraryPath should be the .library folder path (e.g. /path/to/MyLibrary.library)
func updateEagleItemName(libraryPath, itemID, newName string) error {
	infoDir := filepath.Join(libraryPath, "images", itemID+".info")
	metadataPath := filepath.Join(infoDir, "metadata.json")

	// Read existing metadata as raw bytes to preserve original formatting
	data, err := os.ReadFile(metadataPath)
	if err != nil {
		return fmt.Errorf("read metadata: %w", err)
	}

	// Parse JSON only to extract old name and ext for file renaming
	var metadata map[string]interface{}
	if err := json.Unmarshal(data, &metadata); err != nil {
		return fmt.Errorf("parse metadata: %w", err)
	}

	oldName, _ := metadata["name"].(string)
	ext, _ := metadata["ext"].(string)

	// Rename the actual file in the .info folder if it exists
	if oldName != "" && ext != "" {
		oldFilePath := filepath.Join(infoDir, oldName+"."+ext)
		newFilePath := filepath.Join(infoDir, newName+"."+ext)
		if oldFilePath != newFilePath {
			if _, err := os.Stat(oldFilePath); err == nil {
				if err := os.Rename(oldFilePath, newFilePath); err != nil {
					return fmt.Errorf("rename file %q -> %q: %w", filepath.Base(oldFilePath), filepath.Base(newFilePath), err)
				}
			}
		}
	}

	// Rename the thumbnail file if it exists
	if oldName != "" {
		oldThumb := filepath.Join(infoDir, oldName+"_thumbnail.png")
		newThumb := filepath.Join(infoDir, newName+"_thumbnail.png")
		if oldThumb != newThumb {
			if _, err := os.Stat(oldThumb); err == nil {
				if err := os.Rename(oldThumb, newThumb); err != nil {
					return fmt.Errorf("rename thumbnail %q -> %q: %w", filepath.Base(oldThumb), filepath.Base(newThumb), err)
				}
			}
		}
	}

	// Replace the "name" field value in the raw JSON without re-serializing.
	// This preserves the original file formatting, key order, etc.
	oldNameJSON, _ := json.Marshal(oldName)
	newNameJSON, _ := json.Marshal(newName)
	// Match `"name": "old value"` or `"name":"old value"` (with optional whitespace)
	oldPattern := []byte(`"name"`)
	idx := bytes.Index(data, oldPattern)
	if idx == -1 {
		return fmt.Errorf("could not find \"name\" field in metadata.json")
	}
	// Find the colon after "name"
	colonIdx := idx + len(oldPattern)
	for colonIdx < len(data) && data[colonIdx] != ':' {
		colonIdx++
	}
	if colonIdx >= len(data) {
		return fmt.Errorf("malformed metadata.json: no colon after \"name\"")
	}
	// Skip colon and whitespace to find the value
	valueStart := colonIdx + 1
	for valueStart < len(data) && (data[valueStart] == ' ' || data[valueStart] == '\t') {
		valueStart++
	}
	// The value should be the old name JSON string; find its end
	oldValueEnd := valueStart + len(oldNameJSON)
	if oldValueEnd > len(data) || !bytes.Equal(data[valueStart:oldValueEnd], oldNameJSON) {
		// Fallback: find the closing quote of the JSON string value
		if data[valueStart] != '"' {
			return fmt.Errorf("unexpected value type for \"name\" field")
		}
		oldValueEnd = valueStart + 1
		for oldValueEnd < len(data) {
			if data[oldValueEnd] == '\\' {
				oldValueEnd += 2 // skip escaped char
				continue
			}
			if data[oldValueEnd] == '"' {
				oldValueEnd++ // include closing quote
				break
			}
			oldValueEnd++
		}
	}

	// Build new file content: everything before value + new value + everything after
	var buf bytes.Buffer
	buf.Write(data[:valueStart])
	buf.Write(newNameJSON)
	buf.Write(data[oldValueEnd:])

	if err := os.WriteFile(metadataPath, buf.Bytes(), 0644); err != nil {
		return fmt.Errorf("write metadata: %w", err)
	}

	return nil
}

// illegalChars contains characters that are problematic for filesystems
var illegalChars = []rune{'<', '>', ':', '"', '/', '\\', '|', '?', '*'}

// analyzeItemName checks if a name has issues and returns the proposed sanitized name
func analyzeItemName(name string, maxLen int) ([]string, string) {
	var issues []string
	proposed := name

	// Check for empty name
	if strings.TrimSpace(name) == "" {
		issues = append(issues, "empty name")
		return issues, "unnamed_item"
	}

	// Remove and track illegal characters
	for _, c := range illegalChars {
		if strings.ContainsRune(proposed, c) {
			issues = append(issues, fmt.Sprintf("illegal char '%c'", c))
			proposed = strings.ReplaceAll(proposed, string(c), "-")
		}
	}

	// Check for trailing dots and spaces
	if strings.HasSuffix(proposed, ".") || strings.HasSuffix(proposed, " ") {
		issues = append(issues, "trailing dot/space")
		proposed = strings.TrimRight(proposed, ". ")
	}

	// Check leading spaces
	if strings.HasPrefix(proposed, " ") {
		issues = append(issues, "leading space")
		proposed = strings.TrimLeft(proposed, " ")
	}

	// Check length (using byte length, not rune count)
	if len(proposed) > maxLen {
		issues = append(issues, fmt.Sprintf("too long (%d bytes)", len(proposed)))
		// Try to preserve extension but need to truncate at byte level
		ext := filepath.Ext(proposed)
		// Use "…" (ellipsis char, 3 bytes) instead of "..." to avoid triggering trailing dot detection
		ellipsis := "…"
		ellipsisLen := len(ellipsis) // 3 bytes in UTF-8
		if ext != "" {
			extLen := len(ext)
			// Calculate safe byte length that won't cut UTF-8 characters
			maxBaseLen := maxLen - extLen - ellipsisLen
			if maxBaseLen < 1 {
				maxBaseLen = 1
			}
			// Truncate the base name at byte level
			baseName := strings.TrimSuffix(proposed, ext)
			if len(baseName) > maxBaseLen {
				// Find a safe truncation point - back up until we hit a valid UTF-8 rune
				truncated := baseName[:maxBaseLen]
				for len(truncated) > 0 {
					if utf8.ValidString(truncated) {
						break
					}
					truncated = truncated[:len(truncated)-1]
				}
				proposed = truncated + ellipsis + ext
			} else {
				proposed = baseName + ellipsis + ext
			}
		} else {
			// No extension - truncate at safe byte boundary
			truncated := proposed[:maxLen-ellipsisLen]
			for len(truncated) > 0 {
				if utf8.ValidString(truncated) {
					break
				}
				truncated = truncated[:len(truncated)-1]
			}
			proposed = truncated + ellipsis
		}
	}

	// Check for reserved Windows names
	reserved := []string{"CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5",
		"COM6", "COM7", "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9"}
	base := strings.Split(proposed, ".")[0]
	for _, r := range reserved {
		if strings.EqualFold(base, r) {
			issues = append(issues, fmt.Sprintf("reserved Windows name '%s'", r))
			proposed = "_" + proposed
			break
		}
	}

	// Final cleanup - ensure not empty
	if strings.TrimSpace(proposed) == "" {
		proposed = "unnamed_item"
		issues = []string{"name became empty after sanitization"}
	}

	// If sanitization produced the same name, no rename needed
	if proposed == name {
		return nil, name
	}

	return issues, proposed
}

// ensureUniqueName ensures the proposed name is unique by adding a counter suffix if needed
func ensureUniqueName(name string, seen map[string]int) string {
	if seen[name] == 0 {
		return name
	}

	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	counter := 2
	for {
		candidate := fmt.Sprintf("%s_%d%s", base, counter, ext)
		if seen[candidate] == 0 {
			return candidate
		}
		counter++
	}
}

// toolsCmd is the parent command for managing external tools

func init() {
	eagleRenameCmd.Flags().IntP("max-length", "m", 180, "Maximum name length in bytes (default: 180)")
	eagleRenameCmd.Flags().StringP("folder-id", "f", "", "Only process items in specific folder (optional)")
	eagleRenameCmd.Flags().BoolP("skip-images", "i", false, "Skip image files, only process videos")
	eagleRenameCmd.Flags().StringP("output", "o", "", "Export problematic items as JSON for Eagle plugin API")
	eagleRenameCmd.Flags().BoolP("apply", "a", false, "Actually rename items via Eagle's API")
	eagleRenameCmd.Flags().StringSlice("ids", nil, "Only apply to specific item IDs (comma-separated)")
}
