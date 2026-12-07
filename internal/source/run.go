package source

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
)

// Dirs are the folders a download attempt works in.
type Dirs struct {
	Incoming  string // staging folders are created here
	Completed string // finished media is moved here
	Logs      string // per-task logs, dl-<task id>.log
	// Tools is x-extract's tools folder (download.bin_dir). Tools run with
	// it first on PATH; empty leaves the environment as it is.
	Tools string
}

// Outcome is the recorded result of a download attempt.
type Outcome struct {
	Files    []string // final media paths
	Metadata string   // JSON stored on the task
}

// Run performs one download attempt: it gives src an empty staging folder
// and the task log, then moves what src produced into the completed folder,
// writes a .info.json sidecar for any file without one, and returns the
// final paths and task metadata. An Outcome returned with an error holds
// files kept from a partial download.
func Run(ctx context.Context, src Source, task *domain.Download, dirs Dirs) (*Outcome, error) {
	log, err := openTaskLog(dirs.Logs, task.ID)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	fmt.Fprintf(log, "\n=== [%s] Download: %s ===\n", time.Now().Format("2006-01-02 15:04:05"), task.ID)

	outcome, err := run(ctx, src, task, dirs, log)
	switch {
	case err != nil:
		footer(log, false, err.Error())
	default:
		footer(log, true, "Downloaded: "+outcome.Files[0])
	}
	return outcome, err
}

func run(ctx context.Context, src Source, task *domain.Download, dirs Dirs, log io.Writer) (*Outcome, error) {
	dir := filepath.Join(dirs.Incoming, "task-"+task.ID)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("create staging folder: %w", err)
	}
	defer os.RemoveAll(dir)

	res, err := src.Download(ctx, &Job{Task: task, Dir: dir, Log: log, env: toolEnv(dirs.Tools)})
	if res == nil || len(res.Files) == 0 {
		if err == nil {
			err = errors.New("no files downloaded")
		}
		return nil, err
	}
	outcome, finishErr := finish(src, task, dir, dirs.Completed, res)
	if finishErr != nil {
		return nil, finishErr
	}
	return outcome, err
}

// finish moves staged files into completed and records the metadata.
func finish(src Source, task *domain.Download, dir, completed string, res *Result) (*Outcome, error) {
	if err := os.MkdirAll(completed, 0755); err != nil {
		return nil, fmt.Errorf("create completed folder: %w", err)
	}
	files := make([]string, 0, len(res.Files))
	needSidecar := map[string]bool{}
	for _, file := range res.Files {
		if !within(dir, file) {
			// Already in the library: keep its sidecar, add one only if missing.
			files = append(files, file)
			needSidecar[file] = !FileExists(SidecarPath(file))
			continue
		}
		dest := filepath.Join(completed, filepath.Base(file))
		if err := MoveFile(file, dest); err != nil {
			return nil, err
		}
		// The tool's own sidecar (yt-dlp) travels with the file; otherwise one
		// is written from Meta, replacing any left over from an earlier download.
		needSidecar[dest] = !FileExists(SidecarPath(file)) || MoveFile(SidecarPath(file), SidecarPath(dest)) != nil
		files = append(files, dest)
	}

	meta := res.Meta
	if meta == nil {
		meta = &domain.MediaMetadata{WebpageURL: task.URL}
	}
	meta.Files = files
	if meta.URL == "" {
		meta.URL = task.URL
	}
	if meta.Platform == "" {
		meta.Platform = string(src.Platform())
	}
	for _, file := range files {
		if needSidecar[file] {
			_ = WriteInfoJSON(file, meta) // a missing sidecar only loses Eagle details
		}
	}

	record := meta.ToMap()
	if filters := TaskOption(task, domain.MetadataKeyGalleryFilters); filters != "" {
		record[domain.MetadataKeyGalleryFilters] = filters // keep the request options for retries
	}
	data, err := json.Marshal(record)
	if err != nil {
		return nil, fmt.Errorf("encode metadata: %w", err)
	}
	return &Outcome{Files: files, Metadata: string(data)}, nil
}

// TaskOption reads a string option stored in the task's metadata JSON.
func TaskOption(task *domain.Download, key string) string {
	var data map[string]interface{}
	if task.Metadata == "" || json.Unmarshal([]byte(task.Metadata), &data) != nil {
		return ""
	}
	value, _ := data[key].(string)
	return value
}

// Exec runs a tool, appending the command line and its output to the job
// log. onLine, if set, sees each output line as it arrives, for example to
// stop the tool early by cancelling ctx.
func (j *Job) Exec(ctx context.Context, onLine func(line string), name string, args ...string) error {
	fmt.Fprintf(j.Log, "$ %s\n", ShellEscapeCommand(name, args...))
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = j.env
	killTree(cmd)
	// If something still holds the output open after a kill, stop waiting.
	cmd.WaitDelay = 5 * time.Second
	if onLine == nil {
		cmd.Stdout, cmd.Stderr = j.Log, j.Log
		return cmd.Run()
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	// WaitDelay only covers Wait, and the output is read to the end first;
	// stop reading if the output stays open after a kill.
	stopClosing := context.AfterFunc(ctx, func() {
		time.AfterFunc(cmd.WaitDelay, func() {
			stdout.Close()
			stderr.Close()
		})
	})
	defer stopClosing()
	lines := make(chan string)
	var wg sync.WaitGroup
	for _, r := range []io.Reader{stdout, stderr} {
		wg.Add(1)
		go func(r io.Reader) {
			defer wg.Done()
			scanner := bufio.NewScanner(r)
			scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
			for scanner.Scan() {
				lines <- scanner.Text()
			}
			if err := scanner.Err(); err != nil {
				lines <- fmt.Sprintf("[x-extract] failed to read %s output: %v", filepath.Base(name), err)
			}
		}(r)
	}
	go func() { wg.Wait(); close(lines) }()
	for line := range lines {
		fmt.Fprintln(j.Log, line)
		onLine(line)
	}
	return cmd.Wait()
}

// RunCommand executes an auxiliary tool command (such as tdl chat export/ls)
// with the same process-group cleanup, WaitDelay, and isolated tool PATH used
// by Job.Exec, returning its combined output.
func RunCommand(ctx context.Context, toolsDir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = toolEnv(toolsDir)
	killTree(cmd)
	cmd.WaitDelay = 5 * time.Second
	return cmd.CombinedOutput()
}

// systemPath holds the operating system's own program folders. Tools see
// these after the tools folder and nothing else from the server's PATH, so
// yt-dlp and gallery-dl use x-extract's ffmpeg, never a Homebrew one.
const systemPath = "/usr/bin:/bin:/usr/sbin:/sbin"

// toolEnv is the environment tools run with: the server's, with PATH set
// to the tools folder followed by the system folders. On Windows the tools
// folder is put in front of the existing PATH.
func toolEnv(toolsDir string) []string {
	if toolsDir == "" {
		return nil
	}
	path := toolsDir + string(os.PathListSeparator) + systemPath
	if runtime.GOOS == "windows" {
		path = toolsDir + string(os.PathListSeparator) + os.Getenv("PATH")
	}
	env := []string{"PATH=" + path}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "PATH=") {
			env = append(env, kv)
		}
	}
	return env
}

// Logf appends a note to the job log.
func (j *Job) Logf(format string, args ...interface{}) {
	fmt.Fprintf(j.Log, format+"\n", args...)
}

// CookieFile returns <cookiesDir>/<site>/default.cookie for rawURL's site
// when that file exists. twitter.com uses x.com's cookies and threads.net
// uses threads.com's.
func CookieFile(cookiesDir, rawURL string) string {
	u, err := url.Parse(rawURL)
	if cookiesDir == "" || err != nil || u.Host == "" {
		return ""
	}
	site := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	switch site {
	case "twitter.com":
		site = "x.com"
	case "threads.net":
		site = "threads.com"
	}
	if path := filepath.Join(cookiesDir, site, "default.cookie"); FileExists(path) {
		return path
	}
	return ""
}

func openTaskLog(logsDir, taskID string) (*os.File, error) {
	if err := os.MkdirAll(logsDir, 0755); err != nil {
		return nil, fmt.Errorf("create logs folder: %w", err)
	}
	return os.OpenFile(filepath.Join(logsDir, "dl-"+taskID+".log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
}

func footer(log io.Writer, success bool, message string) {
	status := "SUCCESS"
	if !success {
		status = "FAILED"
	}
	fmt.Fprintf(log, "[%s] %s: %s\n=== END ===\n\n", time.Now().Format("2006-01-02 15:04:05"), status, message)
}

// SidecarPath is the .info.json metadata file that sits next to a media file.
func SidecarPath(file string) string {
	return strings.TrimSuffix(file, filepath.Ext(file)) + ".info.json"
}

func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
