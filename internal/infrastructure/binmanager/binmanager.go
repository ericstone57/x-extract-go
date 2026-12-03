// Package binmanager installs and finds the external programs x-extract
// runs: yt-dlp, tdl, gallery-dl (with a Python of its own) and
// ffmpeg/ffprobe.
//
// Every tool lives in one folder that x-extract owns (download.bin_dir,
// by default ~/.config/x-extract-go/bin). Tools are never looked up on the
// system PATH, so installing, upgrading or removing a Homebrew, pip or
// system copy cannot change what x-extract runs. Downloads are checked
// against the SHA-256 sums their publishers release with them.
//
// Layout of the tools folder:
//
//	yt-dlp            official standalone build (github.com/yt-dlp/yt-dlp)
//	tdl               official build (github.com/iyear/tdl)
//	gallery-dl        launcher for gallery-dl-env/
//	gallery-dl-env/   standalone Python (python-build-standalone) with
//	                  gallery-dl and its dependencies installed into it
//	ffmpeg, ffprobe   static builds (ffmpeg.martin-riedl.de)
//	versions.json     what is installed, written by Install
package binmanager

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Tool names.
const (
	YTDLP     = "yt-dlp"
	TDL       = "tdl"
	GalleryDL = "gallery-dl"
	FFmpeg    = "ffmpeg" // installs ffmpeg and ffprobe
)

// Names lists the managed tools in install order.
var Names = []string{YTDLP, TDL, GalleryDL, FFmpeg}

// tool describes how one tool is installed.
type tool struct {
	// files are the paths, relative to the tools folder, that must all
	// exist for the tool to count as installed. The first is the program.
	files []string
	// latest returns the newest upstream version.
	latest func() (string, error)
	// normalize turns a configured version into the form install takes.
	normalize func(version string) string
	// install installs version into dir and returns what it installed.
	install func(version, dir string) (Record, error)
}

func tools() map[string]tool {
	return map[string]tool{
		YTDLP: {
			files:     []string{exe("yt-dlp")},
			latest:    func() (string, error) { return latestGitHubTag("yt-dlp/yt-dlp") },
			normalize: func(v string) string { return v },
			install:   installYTDLP,
		},
		TDL: {
			files:  []string{exe("tdl")},
			latest: func() (string, error) { return latestGitHubTag("iyear/tdl") },
			// Release tags carry a "v": v0.20.1.
			normalize: func(v string) string { return "v" + strings.TrimPrefix(v, "v") },
			install:   installTDL,
		},
		GalleryDL: {
			files:     galleryDLFiles(),
			latest:    latestGalleryDL,
			normalize: func(v string) string { return strings.TrimPrefix(v, "v") },
			install:   installGalleryDL,
		},
		FFmpeg: {
			files:     []string{exe("ffmpeg"), exe("ffprobe")},
			latest:    latestFFmpeg,
			normalize: func(v string) string { return v },
			install:   installFFmpeg,
		},
	}
}

func lookup(name string) (tool, error) {
	t, ok := tools()[name]
	if !ok {
		return tool{}, fmt.Errorf("unknown tool %q (known: %s)", name, strings.Join(Names, ", "))
	}
	return t, nil
}

// Record is what versions.json keeps about an installed tool.
type Record struct {
	Version     string    `json:"version"`
	Detail      string    `json:"detail,omitempty"` // e.g. the Python gallery-dl runs on
	InstalledAt time.Time `json:"installed_at"`
}

// Status describes one tool in the tools folder.
type Status struct {
	Name      string
	Path      string // the program, whether or not it exists
	Installed bool   // every file the tool needs is present
	Record           // zero when versions.json has no entry
}

// Path returns where the managed copy of a tool's program lives.
func Path(dir, name string) string {
	if t, err := lookup(name); err == nil {
		return filepath.Join(dir, t.files[0])
	}
	return filepath.Join(dir, exe(name))
}

// Check reports the state of a tool in dir.
func Check(dir, name string) Status {
	st := Status{Name: name, Path: Path(dir, name)}
	t, err := lookup(name)
	if err != nil {
		return st
	}
	st.Installed = true
	for _, f := range t.files {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			st.Installed = false
		}
	}
	st.Record = readVersions(dir)[name]
	return st
}

// IsOverride reports whether a configured binary setting names a program
// of the user's own rather than the managed copy. Empty and the tool's
// own name mean the managed copy.
func IsOverride(name, configPath string) bool {
	return configPath != "" && configPath != name
}

// Resolve returns the program to run for a tool: configPath when it is an
// override (it must exist), otherwise the managed copy in dir.
func Resolve(name, configPath, dir string) (string, error) {
	if IsOverride(name, configPath) {
		if _, err := os.Stat(configPath); err != nil {
			return "", fmt.Errorf("%s: configured program %s: %w", name, configPath, err)
		}
		return configPath, nil
	}
	st := Check(dir, name)
	if !st.Installed {
		return "", fmt.Errorf("%s is not installed in %s (run `make tools` or `x-extract tools install`)", name, dir)
	}
	return st.Path, nil
}

// Ensure installs a tool when it is missing, or when version pins one
// other than the installed version. "latest" or "" accept any installed
// version. It reports whether it installed anything.
func Ensure(name, version, dir string) (Status, bool, error) {
	t, err := lookup(name)
	if err != nil {
		return Status{}, false, err
	}
	st := Check(dir, name)
	if st.Installed && (isLatest(version) || sameVersion(st.Version, t.normalize(version))) {
		return st, false, nil
	}
	st, err = Install(name, version, dir)
	return st, err == nil, err
}

// Update installs version ("latest" or "" for the newest release) unless
// it is installed already. It returns the state before and after.
func Update(name, version, dir string) (before, after Status, err error) {
	t, err := lookup(name)
	if err != nil {
		return Status{}, Status{}, err
	}
	before = Check(dir, name)
	target, err := resolveVersion(t, version)
	if err != nil {
		return before, before, err
	}
	if before.Installed && sameVersion(before.Version, target) {
		return before, before, nil
	}
	after, err = install(name, t, target, dir)
	return before, after, err
}

// Install installs version ("latest" or "" for the newest release) of a
// tool into dir, replacing what is there, and records it in versions.json.
func Install(name, version, dir string) (Status, error) {
	t, err := lookup(name)
	if err != nil {
		return Status{}, err
	}
	target, err := resolveVersion(t, version)
	if err != nil {
		return Check(dir, name), err
	}
	return install(name, t, target, dir)
}

func install(name string, t tool, version, dir string) (Status, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Status{}, fmt.Errorf("create tools folder: %w", err)
	}
	rec, err := t.install(version, dir)
	if err != nil {
		return Check(dir, name), fmt.Errorf("install %s %s: %w", name, version, err)
	}
	rec.InstalledAt = time.Now().UTC().Truncate(time.Second)
	if err := writeVersion(dir, name, rec); err != nil {
		return Check(dir, name), err
	}
	return Check(dir, name), nil
}

func resolveVersion(t tool, version string) (string, error) {
	if !isLatest(version) {
		return t.normalize(version), nil
	}
	v, err := t.latest()
	if err != nil {
		return "", fmt.Errorf("find latest version: %w", err)
	}
	return v, nil
}

func isLatest(version string) bool {
	return version == "" || version == "latest"
}

func sameVersion(a, b string) bool {
	return a != "" && strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v")
}

// exe adds the Windows executable suffix.
func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

const versionsFile = "versions.json"

func readVersions(dir string) map[string]Record {
	out := map[string]Record{}
	data, err := os.ReadFile(filepath.Join(dir, versionsFile))
	if err == nil {
		_ = json.Unmarshal(data, &out)
	}
	return out
}

func writeVersion(dir, name string, rec Record) error {
	all := readVersions(dir)
	all[name] = rec
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, versionsFile), append(data, '\n'), 0o644)
}
