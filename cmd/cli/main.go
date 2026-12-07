// Command x-extract is the command-line client for the x-extract server.
// Queue commands go through the server's HTTP API (starting the server if
// needed); only `tools` (binaries and tdl login on this machine) and
// `eagle-rename` (Eagle library maintenance) work locally.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/yourusername/x-extract-go/internal/app"
	"github.com/yourusername/x-extract-go/internal/domain"
)

var (
	serverURL   string
	authToken   string
	noAutoStart bool
	api         *apiClient
	rootCmd     = &cobra.Command{
		Use:   "x-extract",
		Short: "X-Extract CLI - Download manager for X/Twitter and Telegram",
		Long:  `A command-line interface for managing downloads from X/Twitter and Telegram.`,
	}
)

func init() {
	rootCmd.PersistentFlags().StringVar(&serverURL, "server", "", "Server URL (default: from config)")
	rootCmd.PersistentFlags().StringVar(&authToken, "token", "", "API token for a server with remote.auth_token set (default: from config)")
	rootCmd.PersistentFlags().BoolVar(&noAutoStart, "no-auto-start", false, "Don't auto-start server if not running")

	// Fill the server URL and token from the config unless given as flags.
	rootCmd.PersistentPreRun = func(cmd *cobra.Command, args []string) {
		if serverURL == "" || authToken == "" {
			if config, err := app.LoadConfig(); err == nil {
				if serverURL == "" {
					host := config.Server.Host
					if host == "" || host == "0.0.0.0" || host == "::" {
						host = "localhost"
					}
					serverURL = fmt.Sprintf("http://%s:%d", host, config.Server.Port)
				}
				if authToken == "" {
					authToken = config.Remote.AuthToken
				}
			}
		}
		if serverURL == "" {
			serverURL = "http://localhost:9091"
		}
		api = &apiClient{base: serverURL, token: authToken, http: &http.Client{}}
	}

	rootCmd.AddCommand(addCmd, listCmd, statsCmd, getCmd, cancelCmd, retryCmd, logsCmd,
		regenerateMetadataCmd, eagleImportCmd, eagleRenameCmd, serverCmd, toolsCmd)

	addCmd.Flags().StringP("mode", "m", "", "Download mode (single, group, default)")
	addCmd.Flags().StringP("platform", "p", "", "Platform (x, telegram, instagram, threads, gallery)")
	addCmd.Flags().Bool("timeline", false, "Force gallery-dl (X account and media timelines use it automatically)")
	addCmd.Flags().StringArray("filter", nil, "gallery-dl option in key=value form, e.g. --filter retweets=false (can repeat)")
	listCmd.Flags().StringP("status", "s", "", "Filter by status")
	logsCmd.Flags().BoolP("json", "j", false, "Output in JSON format")
	regenerateMetadataCmd.Flags().BoolP("dry-run", "n", false, "Show what would be updated without making changes")
	eagleImportCmd.Flags().BoolP("dry-run", "n", false, "List what would be imported without importing")
	eagleImportCmd.Flags().Int("batch-size", 5, "Files per Eagle item/add call. Eagle imports a batch in parallel — keep small (3–8) when the Eagle library is on SMB/NAS or a spinning disk; 15–25 is fine on local SSD")
}

// ensureServer starts the local server if it is not running (unless --no-auto-start).
func ensureServer() {
	if noAutoStart {
		return
	}
	if err := ensureServerRunning(); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: %v\n", err)
	}
}

// run wraps a command body: it makes sure the server is up and turns an
// error into a message on stderr and exit status 1.
func run(body func(cmd *cobra.Command, args []string) error) func(*cobra.Command, []string) {
	return func(cmd *cobra.Command, args []string) {
		ensureServer()
		if err := body(cmd, args); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	}
}

var addCmd = &cobra.Command{
	Use:   "add [url]",
	Short: "Add a download to the queue",
	Args:  cobra.ExactArgs(1),
	Run: run(func(cmd *cobra.Command, args []string) error {
		mode, _ := cmd.Flags().GetString("mode")
		platform, _ := cmd.Flags().GetString("platform")
		timeline, _ := cmd.Flags().GetBool("timeline")
		filters, _ := cmd.Flags().GetStringArray("filter")
		// The server picks the platform from the URL (X timelines already go
		// to gallery-dl); --timeline only forces gallery-dl for other links.
		if platform == "" && timeline {
			platform = string(domain.PlatformGallery)
		}
		request := map[string]string{"url": args[0], "platform": platform, "mode": mode, "filters": strings.Join(filters, "|")}
		var task domain.Download
		if err := api.call(http.MethodPost, "/api/v1/downloads", request, &task); err != nil {
			return err
		}
		fmt.Printf("Download added successfully!\nID: %s\nStatus: %s\n", task.ID, task.Status)
		return nil
	}),
}

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List all downloads",
	Run: run(func(cmd *cobra.Command, args []string) error {
		path := "/api/v1/downloads"
		if status, _ := cmd.Flags().GetString("status"); status != "" {
			path += "?status=" + url.QueryEscape(status)
		}
		var tasks []domain.Download
		if err := api.call(http.MethodGet, path, nil, &tasks); err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tURL\tPLATFORM\tSTATUS\tCREATED")
		for _, t := range tasks {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", truncate(t.ID, 8), truncate(t.URL, 40), t.Platform, t.Status, t.CreatedAt.Format("2006-01-02 15:04"))
		}
		return w.Flush()
	}),
}

var statsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Show download statistics",
	Run: run(func(cmd *cobra.Command, args []string) error {
		var s domain.DownloadStats
		if err := api.call(http.MethodGet, "/api/v1/downloads/stats", nil, &s); err != nil {
			return err
		}
		fmt.Printf("Download Statistics:\n  Total:      %d\n  Queued:     %d\n  Processing: %d\n  Completed:  %d\n  Failed:     %d\n  Cancelled:  %d\n",
			s.Total, s.Queued, s.Processing, s.Completed, s.Failed, s.Cancelled)
		return nil
	}),
}

var getCmd = &cobra.Command{
	Use:   "get [id]",
	Short: "Get download details",
	Args:  cobra.ExactArgs(1),
	Run: run(func(cmd *cobra.Command, args []string) error {
		var t domain.Download
		if err := api.call(http.MethodGet, "/api/v1/downloads/"+url.PathEscape(args[0]), nil, &t); err != nil {
			return err
		}
		fmt.Printf("Download Details:\n  ID:       %s\n  URL:      %s\n  Platform: %s\n  Status:   %s\n  Mode:     %s\n  Created:  %s\n",
			t.ID, t.URL, t.Platform, t.Status, t.Mode, t.CreatedAt.Format("2006-01-02 15:04:05"))
		if t.FilePath != "" {
			fmt.Printf("  File:     %s\n", t.FilePath)
		}
		if t.ErrorMessage != "" {
			fmt.Printf("  Error:    %s\n", t.ErrorMessage)
		}
		return nil
	}),
}

// action posts to a task action endpoint and prints the server's message.
func action(name, short string) *cobra.Command {
	return &cobra.Command{
		Use:   name + " [id]",
		Short: short,
		Args:  cobra.ExactArgs(1),
		Run: run(func(cmd *cobra.Command, args []string) error {
			var reply struct {
				Message string `json:"message"`
			}
			if err := api.call(http.MethodPost, "/api/v1/downloads/"+url.PathEscape(args[0])+"/"+name, nil, &reply); err != nil {
				return err
			}
			fmt.Println(reply.Message)
			return nil
		}),
	}
}

var cancelCmd = action("cancel", "Cancel a download")
var retryCmd = action("retry", "Retry a failed download")

var logsCmd = &cobra.Command{
	Use:   "logs [id]",
	Short: "View download process logs",
	Args:  cobra.ExactArgs(1),
	Run: run(func(cmd *cobra.Command, args []string) error {
		path := "/api/v1/downloads/" + url.PathEscape(args[0]) + "/logs"
		data, err := api.raw(http.MethodGet, path, nil, "")
		if err != nil {
			return err
		}
		// The server sends the log as plain text.
		if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
			return printJSON(map[string]string{"id": args[0], "log": string(data)})
		}
		_, err = os.Stdout.Write(data)
		return err
	}),
}

var regenerateMetadataCmd = &cobra.Command{
	Use:   "regenerate-metadata",
	Short: "Fill missing Telegram captions from the message cache",
	Long: `Asks the server to fill empty captions of completed Telegram downloads,
in their .info.json files and task records, from the Telegram message cache.
Album (grouped) messages and nearby messages are used when a file's own
message has no text. Nothing is downloaded again.`,
	Run: run(func(cmd *cobra.Command, args []string) error {
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		var result app.CaptionRepairResult
		if err := api.call(http.MethodPost, "/api/v1/maintenance/telegram-captions", map[string]bool{"dry_run": dryRun}, &result); err != nil {
			return err
		}
		for _, name := range result.Sidecars {
			fmt.Printf("Updated: %s\n", name)
		}
		for _, id := range result.Tasks {
			fmt.Printf("Updated DB: %s\n", truncate(id, 8))
		}
		for _, e := range result.Errors {
			fmt.Fprintf(os.Stderr, "Skipped: %s\n", e)
		}
		verb := "Updated"
		if dryRun {
			verb = "Dry run: would update"
		}
		fmt.Printf("\n%s %d JSON files and %d DB entries\n", verb, len(result.Sidecars), len(result.Tasks))
		return nil
	}),
}

var eagleImportCmd = &cobra.Command{
	Use:   "eagle-import",
	Short: "Import completed downloads that are not in Eagle yet",
	Long: `Asks the server to import into Eagle what was never imported, the same
way automatic import does: each file's .info.json fills the Eagle name, tags,
website and annotation.

  - Completed tasks with no Eagle record whose files are all still in the
    completed folder. The Eagle item IDs are saved on the task.
  - Media files in the completed folder that no task refers to and that have
    an .info.json (what the old folder-based importer picked up).

Files already moved to the imported subfolder are never sent again. Before
anything is sent, Eagle is searched for its source link: a task found there
has those items recorded instead, and a task-less file whose type and size
match one of those items is moved to the imported subfolder without being sent
again. A task whose files another task already holds in Eagle is linked to
that task's items.

Tune --batch-size to your storage:
  - Eagle library on SMB/NAS or HDD: 3–8 (default 5)
  - Eagle library on local SSD:      15–25

Use --dry-run to list everything first.`,
	Run: run(func(cmd *cobra.Command, args []string) error {
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		batchSize, _ := cmd.Flags().GetInt("batch-size")
		if batchSize < 1 {
			return fmt.Errorf("--batch-size must be at least 1")
		}
		var result app.EagleBackfillResult
		request := map[string]interface{}{"dry_run": dryRun, "batch_size": batchSize}
		if err := api.call(http.MethodPost, "/api/v1/eagle/import-pending", request, &result); err != nil {
			return err
		}
		if len(result.Pending) == 0 {
			fmt.Println("Nothing to import.")
			return nil
		}
		for _, p := range result.Pending {
			id := truncate(p.ID, 8)
			if id == "" {
				id = "(no task)"
			}
			note := ""
			switch p.Kind {
			case app.PendingShared:
				note = ", same files as task " + truncate(p.SharedWith, 8)
			case app.PendingConflict:
				note = ", shares some files with task " + truncate(p.SharedWith, 8) + ": left alone"
			}
			fmt.Printf("  %-9s %-8s  %s  (%d files%s)\n", p.Kind, id, truncate(p.URL, 50), len(p.Files), note)
		}
		if dryRun {
			fmt.Printf("\nDry run: %d entries listed. Eagle is only searched for existing items during a real run.\n", len(result.Pending))
			return nil
		}
		for _, e := range result.Errors {
			fmt.Fprintf(os.Stderr, "  ✗ %s\n", e)
		}
		fmt.Printf("\nImport complete: %d imported, %d linked to existing Eagle items, %d already in Eagle, %d skipped, %d failed\n",
			result.Imported, result.Linked, result.InEagle, result.Skipped, result.Failed)
		return nil
	}),
}

func printJSON(v interface{}) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err == nil {
		fmt.Println(string(data))
	}
	return err
}

func truncate(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return string(runes[:maxLen])
	}
	return string(runes[:maxLen-3]) + "..."
}

func main() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
