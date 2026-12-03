package source

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
)

// fakeSource returns whatever download builds inside the job folder.
type fakeSource struct {
	platform domain.Platform
	hosts    []string
	download func(job *Job) (*Result, error)
	invalid  bool
}

func (f *fakeSource) Platform() domain.Platform { return f.platform }
func (f *fakeSource) Match(u *url.URL) bool     { return f.hosts == nil || HostIs(u, f.hosts...) }
func (f *fakeSource) Download(_ context.Context, job *Job) (*Result, error) {
	return f.download(job)
}
func (f *fakeSource) Validate(string) error {
	if f.invalid {
		return errors.New("not this one")
	}
	return nil
}

func write(t *testing.T, path, data string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
	require.NoError(t, os.WriteFile(path, []byte(data), 0644))
	return path
}

func dirs(t *testing.T) Dirs {
	root := t.TempDir()
	return Dirs{Incoming: filepath.Join(root, "incoming"), Completed: filepath.Join(root, "completed"), Logs: filepath.Join(root, "logs")}
}

func TestRunMovesFilesWritesSidecarsAndRecordsMetadata(t *testing.T) {
	d := dirs(t)
	kept := write(t, filepath.Join(t.TempDir(), "library.jpg"), "old")
	var staging string
	src := &fakeSource{platform: "test", download: func(job *Job) (*Result, error) {
		staging = job.Dir
		job.Logf("working")
		a := write(t, filepath.Join(job.Dir, "a.mp4"), "a")
		write(t, filepath.Join(job.Dir, "a.info.json"), `{"title":"from tool"}`)
		b := write(t, filepath.Join(job.Dir, "nested", "b.jpg"), "b")
		return &Result{Files: []string{a, b, kept}, Meta: &domain.MediaMetadata{Title: "Post"}}, nil
	}}
	task := domain.NewDownload("https://example.com/p/1", "test", domain.ModeDefault)
	task.Metadata = `{"gallerydl_filters":"videos=true"}`
	// A sidecar left from an earlier download of b.jpg is replaced.
	write(t, filepath.Join(d.Completed, "b.info.json"), `{"title":"stale"}`)

	out, err := Run(context.Background(), src, task, d)
	require.NoError(t, err)
	a, b := filepath.Join(d.Completed, "a.mp4"), filepath.Join(d.Completed, "b.jpg")
	require.Equal(t, []string{a, b, kept}, out.Files)
	assert.NoDirExists(t, staging)

	// The tool's sidecar moved with its file; others were written from Meta.
	tool, _ := ReadJSONMap(SidecarPath(a))
	assert.Equal(t, "from tool", tool["title"])
	written, _ := ReadJSONMap(SidecarPath(b))
	assert.Equal(t, "Post", written["title"])
	assert.Equal(t, b, written["local_file"])
	written, _ = ReadJSONMap(SidecarPath(kept))
	assert.Equal(t, "Post", written["title"])

	var record map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(out.Metadata), &record))
	assert.Equal(t, "test", record["platform"])
	assert.Equal(t, task.URL, record["url"])
	assert.Len(t, record["files"], 3)
	assert.Equal(t, "videos=true", record[domain.MetadataKeyGalleryFilters])

	log, err := os.ReadFile(filepath.Join(d.Logs, "dl-"+task.ID+".log"))
	require.NoError(t, err)
	assert.Contains(t, string(log), "working")
	assert.Contains(t, string(log), "SUCCESS: Downloaded: "+a)
}

func TestRunKeepsPartialFilesButReturnsError(t *testing.T) {
	d := dirs(t)
	src := &fakeSource{platform: "test", download: func(job *Job) (*Result, error) {
		return &Result{Files: []string{write(t, filepath.Join(job.Dir, "a.jpg"), "a")}}, domain.NewNoRetryError(errors.New("stopped early"))
	}}
	out, err := Run(context.Background(), src, domain.NewDownload("https://example.com/x", "test", domain.ModeDefault), d)
	require.Error(t, err)
	assert.True(t, domain.IsNoRetryError(err))
	require.NotNil(t, out)
	assert.FileExists(t, out.Files[0])
}

func TestRunFailsWithoutFiles(t *testing.T) {
	d := dirs(t)
	src := &fakeSource{platform: "test", download: func(*Job) (*Result, error) { return &Result{}, nil }}
	task := domain.NewDownload("https://example.com/x", "test", domain.ModeDefault)
	_, err := Run(context.Background(), src, task, d)
	require.EqualError(t, err, "no files downloaded")
	log, _ := os.ReadFile(filepath.Join(d.Logs, "dl-"+task.ID+".log"))
	assert.True(t, strings.Contains(string(log), "FAILED: no files downloaded"))
}

func TestJobExecStreamsLinesAndLogsCommand(t *testing.T) {
	var log strings.Builder
	job := &Job{Log: &log}
	var lines []string
	require.NoError(t, job.Exec(context.Background(), func(l string) { lines = append(lines, l) }, "sh", "-c", "echo out; echo err >&2"))
	assert.ElementsMatch(t, []string{"out", "err"}, lines)
	assert.Contains(t, log.String(), "$ sh -c ")
	assert.Contains(t, log.String(), "out\n")
}

func TestRegistryRoute(t *testing.T) {
	special := &fakeSource{platform: "special", hosts: []string{"special.com"}}
	picky := &fakeSource{platform: "picky", hosts: []string{"picky.com"}, invalid: true}
	all := &fakeSource{platform: "all"}
	r := NewRegistry(special, picky, all)

	for raw, want := range map[string]domain.Platform{
		"https://www.special.com/a": "special",
		"https://other.com/a":       "all",
	} {
		src, err := r.Route(raw, "")
		require.NoError(t, err, raw)
		assert.Equal(t, want, src.Platform(), raw)
	}
	src, err := r.Route("https://special.com/a", "all")
	require.NoError(t, err)
	assert.Equal(t, domain.Platform("all"), src.Platform())

	_, err = r.Route("https://picky.com/a", "")
	assert.EqualError(t, err, "not this one")
	_, err = r.Route("ftp://special.com/a", "")
	assert.ErrorIs(t, err, ErrUnsupportedURL)
	_, err = r.Route("https://special.com/a", "missing")
	assert.EqualError(t, err, "invalid platform: missing")
	assert.Equal(t, []domain.Platform{"special", "picky", "all"}, r.Platforms())
}

func TestCookieFileAliases(t *testing.T) {
	cookies := t.TempDir()
	x := write(t, filepath.Join(cookies, "x.com", "default.cookie"), "")
	threads := write(t, filepath.Join(cookies, "threads.com", "default.cookie"), "")
	assert.Equal(t, x, CookieFile(cookies, "https://twitter.com/a"))
	assert.Equal(t, threads, CookieFile(cookies, "https://www.threads.net/@a"))
	assert.Empty(t, CookieFile(cookies, "https://example.com/a"))
	assert.Empty(t, CookieFile("", "https://x.com/a"))
}

func TestToolEnvPutsToolsFolderFirstAndDropsUserPATH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps the existing PATH")
	}
	t.Setenv("PATH", "/opt/homebrew/bin:/usr/bin")
	t.Setenv("HTTPS_PROXY", "http://proxy:8080")
	env := toolEnv("/tools")
	var paths []string
	proxy := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			paths = append(paths, kv)
		}
		proxy = proxy || kv == "HTTPS_PROXY=http://proxy:8080"
	}
	if len(paths) != 1 || paths[0] != "PATH=/tools:"+systemPath {
		t.Errorf("PATH entries = %q", paths)
	}
	if !proxy {
		t.Error("other variables should be kept")
	}
	if toolEnv("") != nil {
		t.Error("no tools folder should inherit the environment")
	}
}
