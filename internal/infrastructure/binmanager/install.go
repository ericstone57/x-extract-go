package binmanager

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// httpClient fetches releases. It honours the usual proxy variables.
var httpClient = &http.Client{Timeout: 15 * time.Minute}

// noRedirect reads the Location of "latest" redirects instead of following them.
var noRedirect = &http.Client{
	Timeout: time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// ---- yt-dlp and tdl: GitHub release files ---------------------------------

func installYTDLP(version, dir string) (Record, error) {
	asset := ytdlpAsset(runtime.GOOS, runtime.GOARCH)
	err := installReleaseFile("yt-dlp/yt-dlp", version, asset, "SHA2-256SUMS", "", exe("yt-dlp"), dir)
	return Record{Version: version}, err
}

func ytdlpAsset(goos, goarch string) string {
	switch {
	case goos == "darwin":
		return "yt-dlp_macos"
	case goos == "linux" && goarch == "arm64":
		return "yt-dlp_linux_aarch64"
	case goos == "windows":
		return "yt-dlp.exe"
	default:
		return "yt-dlp_linux"
	}
}

func installTDL(version, dir string) (Record, error) {
	asset := tdlAsset(runtime.GOOS, runtime.GOARCH)
	err := installReleaseFile("iyear/tdl", version, asset, "tdl_checksums.txt", exe("tdl"), exe("tdl"), dir)
	return Record{Version: version}, err
}

func tdlAsset(goos, goarch string) string {
	osName := map[string]string{"darwin": "MacOS", "linux": "Linux", "windows": "Windows"}[goos]
	if osName == "" {
		osName = "Linux"
	}
	archName := map[string]string{"amd64": "64bit", "arm64": "arm64"}[goarch]
	if archName == "" {
		archName = "64bit"
	}
	ext := "tar.gz"
	if goos == "windows" {
		ext = "zip"
	}
	return fmt.Sprintf("tdl_%s_%s.%s", osName, archName, ext)
}

// installReleaseFile downloads asset from a GitHub release, checks it
// against the release's sums file (when given), takes member out of it
// when it is an archive (member != ""), and puts it at dir/dest.
func installReleaseFile(repo, tag, asset, sums, member, dest, dir string) error {
	base := fmt.Sprintf("https://github.com/%s/releases/download/%s/", repo, tag)
	tmp, err := os.MkdirTemp("", "x-extract-tools-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	file := filepath.Join(tmp, asset)
	if err := downloadFile(base+asset, file); err != nil {
		return err
	}
	if sums != "" {
		if err := verifyAgainst(file, base+sums, asset); err != nil {
			return err
		}
	}
	if member != "" {
		if file, err = extractMember(file, member, tmp); err != nil {
			return err
		}
	}
	return placeExecutable(file, filepath.Join(dir, dest))
}

// latestGitHubTag returns the tag of a repository's latest release.
func latestGitHubTag(repo string) (string, error) {
	loc, err := redirectLocation(fmt.Sprintf("https://github.com/%s/releases/latest", repo))
	if err != nil {
		return "", err
	}
	// .../releases/tag/2026.02.21
	tag := path.Base(loc)
	if tag == "" || tag == "." || tag == "/" || tag == "latest" {
		return "", fmt.Errorf("no release tag in %s", loc)
	}
	return tag, nil
}

// ---- gallery-dl: standalone Python with gallery-dl installed into it ------

// pythonSeries is the Python minor version gallery-dl runs on. Each install
// takes its newest patch release from python-build-standalone.
const pythonSeries = "3.13"

// galleryDLPackage installs gallery-dl with its optional extras: the yt-dlp
// module (for videos), SOCKS proxy support, and the rest.
const galleryDLPackage = "gallery-dl[extra]"

const galleryDLEnv = "gallery-dl-env"

func galleryDLFiles() []string {
	if runtime.GOOS == "windows" {
		return []string{"gallery-dl.exe"}
	}
	return []string{"gallery-dl", filepath.Join(galleryDLEnv, "bin", "python3")}
}

func latestGalleryDL() (string, error) {
	var info struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
	}
	if err := getJSON("https://pypi.org/pypi/gallery-dl/json", &info); err != nil {
		return "", err
	}
	if info.Info.Version == "" {
		return "", fmt.Errorf("PyPI returned no gallery-dl version")
	}
	return info.Info.Version, nil
}

func installGalleryDL(version, dir string) (Record, error) {
	if runtime.GOOS == "windows" {
		// The Windows release is a standalone .exe (signed with PGP only).
		err := installReleaseFile("mikf/gallery-dl", "v"+version, "gallery-dl.exe", "", "", "gallery-dl.exe", dir)
		return Record{Version: version}, err
	}

	triple, err := pythonTriple(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return Record{}, err
	}
	tmp, err := os.MkdirTemp("", "x-extract-tools-*")
	if err != nil {
		return Record{}, err
	}
	defer os.RemoveAll(tmp)

	// 1. A standalone Python, checked against the release's SHA256SUMS.
	const repo = "astral-sh/python-build-standalone"
	tag, err := latestGitHubTag(repo)
	if err != nil {
		return Record{}, fmt.Errorf("find Python release: %w", err)
	}
	base := fmt.Sprintf("https://github.com/%s/releases/download/%s/", repo, tag)
	sumsFile := filepath.Join(tmp, "SHA256SUMS")
	if err := downloadFile(base+"SHA256SUMS", sumsFile); err != nil {
		return Record{}, err
	}
	asset, err := pythonAsset(sumsFile, pythonSeries, tag, triple)
	if err != nil {
		return Record{}, err
	}
	archive := filepath.Join(tmp, asset)
	if err := downloadFile(base+asset, archive); err != nil {
		return Record{}, err
	}
	if err := verifyChecksum(archive, sumsFile, asset); err != nil {
		return Record{}, err
	}

	// 2. Unpack it next to the live environment and install gallery-dl.
	staging := filepath.Join(dir, "."+galleryDLEnv+".new")
	_ = os.RemoveAll(staging)
	defer os.RemoveAll(staging)
	if err := extractTarGzTree(archive, staging, "python/"); err != nil {
		return Record{}, fmt.Errorf("unpack Python: %w", err)
	}
	python := filepath.Join(staging, "bin", "python3")
	// -I: ignore PYTHON* variables and the user's site-packages.
	pip := exec.Command(python, "-I", "-m", "pip", "install",
		"--disable-pip-version-check", "--no-cache-dir", "--no-warn-script-location", "--quiet",
		galleryDLPackage+"=="+version)
	if out, err := pip.CombinedOutput(); err != nil {
		return Record{}, fmt.Errorf("pip install %s==%s: %w\n%s", galleryDLPackage, version, err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command(python, "-I", "-m", "gallery_dl", "--version").CombinedOutput(); err != nil {
		return Record{}, fmt.Errorf("gallery-dl does not start: %w\n%s", err, strings.TrimSpace(string(out)))
	}

	// 3. Swap it in. A gallery-dl that is running keeps its open files.
	live := filepath.Join(dir, galleryDLEnv)
	old := filepath.Join(dir, "."+galleryDLEnv+".old")
	_ = os.RemoveAll(old)
	if err := os.Rename(live, old); err != nil && !os.IsNotExist(err) {
		return Record{}, err
	}
	if err := os.Rename(staging, live); err != nil {
		_ = os.Rename(old, live)
		return Record{}, err
	}
	_ = os.RemoveAll(old)
	liveAbs, err := filepath.Abs(live)
	if err != nil {
		return Record{}, err
	}
	if err := writeFileAtomic(filepath.Join(dir, "gallery-dl"), []byte(galleryDLLauncher(liveAbs)), 0o755); err != nil {
		return Record{}, err
	}
	// Left by older versions, which installed into the system python3.
	_ = os.RemoveAll(filepath.Join(dir, "gallery-dl-pkg"))

	return Record{Version: version, Detail: "Python " + pythonVersionOf(asset)}, nil
}

// galleryDLLauncher is the gallery-dl program: it runs gallery-dl with the
// Python in env, isolated from PYTHON* variables and user site-packages.
func galleryDLLauncher(env string) string {
	return fmt.Sprintf("#!/bin/sh\n# Written by x-extract: runs gallery-dl with its own Python.\nexec %s -I -m gallery_dl \"$@\"\n",
		shellQuote(filepath.Join(env, "bin", "python3")))
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func pythonTriple(goos, goarch string) (string, error) {
	triple := map[string]string{
		"darwin/arm64": "aarch64-apple-darwin",
		"darwin/amd64": "x86_64-apple-darwin",
		"linux/arm64":  "aarch64-unknown-linux-gnu",
		"linux/amd64":  "x86_64-unknown-linux-gnu",
	}[goos+"/"+goarch]
	if triple == "" {
		return "", fmt.Errorf("no standalone Python for %s/%s", goos, goarch)
	}
	return triple, nil
}

// pythonAsset finds cpython-<series>.<patch>+<tag>-<triple>-install_only.tar.gz
// in a release's SHA256SUMS.
func pythonAsset(sumsFile, series, tag, triple string) (string, error) {
	data, err := os.ReadFile(sumsFile)
	if err != nil {
		return "", err
	}
	prefix := "cpython-" + series + "."
	suffix := "+" + tag + "-" + triple + "-install_only.tar.gz"
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		name := fields[1]
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, suffix) {
			patch := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
			if patch != "" && strings.Trim(patch, "0123456789") == "" {
				return name, nil
			}
		}
	}
	return "", fmt.Errorf("release %s has no Python %s for %s", tag, series, triple)
}

// pythonVersionOf returns "3.13.18" for cpython-3.13.18+20261201-....
func pythonVersionOf(asset string) string {
	v := strings.TrimPrefix(asset, "cpython-")
	if i := strings.Index(v, "+"); i >= 0 {
		v = v[:i]
	}
	return v
}

// ---- ffmpeg and ffprobe: static builds from ffmpeg.martin-riedl.de ---------

const ffmpegSite = "https://ffmpeg.martin-riedl.de"

func ffmpegPlatform(goos, goarch string) (string, error) {
	osName := map[string]string{"darwin": "macos", "linux": "linux"}[goos]
	if osName == "" || (goarch != "arm64" && goarch != "amd64") {
		return "", fmt.Errorf("no managed ffmpeg build for %s/%s", goos, goarch)
	}
	return osName + "/" + goarch, nil
}

// ffmpegRelease returns the download URL of the newest release build of
// program (ffmpeg or ffprobe) and its version.
func ffmpegRelease(program string) (string, string, error) {
	platform, err := ffmpegPlatform(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", "", err
	}
	loc, err := redirectLocation(fmt.Sprintf("%s/redirect/latest/%s/release/%s.zip", ffmpegSite, platform, program))
	if err != nil {
		return "", "", err
	}
	u, err := url.Parse(loc)
	if err != nil {
		return "", "", err
	}
	if !u.IsAbs() {
		u, _ = url.Parse(ffmpegSite + loc)
	}
	// /download/macos/arm64/1795207104_9.1/ffmpeg.zip
	build := path.Base(path.Dir(u.Path))
	_, version, ok := strings.Cut(build, "_")
	if !ok || version == "" {
		return "", "", fmt.Errorf("no version in %s", loc)
	}
	return u.String(), version, nil
}

func latestFFmpeg() (string, error) {
	_, version, err := ffmpegRelease("ffmpeg")
	return version, err
}

func installFFmpeg(version, dir string) (Record, error) {
	tmp, err := os.MkdirTemp("", "x-extract-tools-*")
	if err != nil {
		return Record{}, err
	}
	defer os.RemoveAll(tmp)

	for _, program := range []string{"ffmpeg", "ffprobe"} {
		link, got, err := ffmpegRelease(program)
		if err != nil {
			return Record{}, err
		}
		if got != version {
			return Record{}, fmt.Errorf("only the latest ffmpeg release (%s) can be installed", got)
		}
		archive := filepath.Join(tmp, program+".zip")
		if err := downloadFile(link, archive); err != nil {
			return Record{}, err
		}
		if err := verifyAgainst(archive, link+".sha256", program+".zip"); err != nil {
			return Record{}, err
		}
		file, err := extractMember(archive, exe(program), tmp)
		if err != nil {
			return Record{}, err
		}
		if err := placeExecutable(file, filepath.Join(dir, exe(program))); err != nil {
			return Record{}, err
		}
	}
	return Record{Version: version, Detail: "ffmpeg and ffprobe"}, nil
}

// ---- downloads, checksums, archives ----------------------------------------

func redirectLocation(link string) (string, error) {
	resp, err := noRedirect.Get(link)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	if resp.StatusCode < 300 || resp.StatusCode > 399 {
		return "", fmt.Errorf("%s: expected a redirect, got HTTP %d", link, resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", fmt.Errorf("%s: redirect without a location", link)
	}
	return loc, nil
}

func getJSON(link string, v interface{}) error {
	resp, err := httpClient.Get(link)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", link, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

func downloadFile(link, dest string) error {
	resp, err := httpClient.Get(link)
	if err != nil {
		return fmt.Errorf("download %s: %w", link, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d", link, resp.StatusCode)
	}
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		out.Close()
		return fmt.Errorf("download %s: %w", link, err)
	}
	return out.Close()
}

// verifyAgainst downloads a sums file and checks file against its entry
// for name.
func verifyAgainst(file, sumsLink, name string) error {
	sums := file + ".sums"
	if err := downloadFile(sumsLink, sums); err != nil {
		return err
	}
	return verifyChecksum(file, sums, name)
}

// verifyChecksum checks the SHA-256 of filePath against the line for
// assetName in a sums file ("<hash>  <name>" or "<hash> *<name>").
func verifyChecksum(filePath, sumsPath, assetName string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	actual := hex.EncodeToString(h.Sum(nil))

	data, err := os.ReadFile(sumsPath)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == assetName {
			if expected := strings.ToLower(fields[0]); expected != actual {
				return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", assetName, expected, actual)
			}
			return nil
		}
	}
	return fmt.Errorf("no checksum for %s", assetName)
}

// extractMember takes the file named member (in any folder) out of a
// .tar.gz or .zip archive into destDir and returns its path.
func extractMember(archive, member, destDir string) (string, error) {
	dest := filepath.Join(destDir, member)
	write := func(r io.Reader) (string, error) {
		out, err := os.Create(dest)
		if err != nil {
			return "", err
		}
		if _, err := io.Copy(out, r); err != nil {
			out.Close()
			return "", err
		}
		return dest, out.Close()
	}

	switch {
	case strings.HasSuffix(archive, ".tar.gz") || strings.HasSuffix(archive, ".tgz"):
		f, err := os.Open(archive)
		if err != nil {
			return "", err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return "", err
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", err
			}
			if hdr.Typeflag == tar.TypeReg && path.Base(hdr.Name) == member {
				return write(tr)
			}
		}
	case strings.HasSuffix(archive, ".zip"):
		zr, err := zip.OpenReader(archive)
		if err != nil {
			return "", err
		}
		defer zr.Close()
		for _, f := range zr.File {
			if !f.FileInfo().IsDir() && path.Base(f.Name) == member {
				rc, err := f.Open()
				if err != nil {
					return "", err
				}
				defer rc.Close()
				return write(rc)
			}
		}
	default:
		return "", fmt.Errorf("unsupported archive: %s", filepath.Base(archive))
	}
	return "", fmt.Errorf("%s not found in %s", member, filepath.Base(archive))
}

// extractTarGzTree unpacks the entries under prefix of a .tar.gz archive
// into dest, keeping modes and symbolic links. Entries that would land
// outside dest are refused.
func extractTarGzTree(archive, dest, prefix string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	root, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	inside := func(p string) bool {
		rel, err := filepath.Rel(root, p)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		target := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(name, prefix)))
		if !inside(target) {
			return fmt.Errorf("archive entry %s points outside the destination", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode).Perm()|0o600)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		case tar.TypeLink:
			linked := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(strings.TrimPrefix(hdr.Linkname, "./"), prefix)))
			if !inside(linked) {
				return fmt.Errorf("archive link %s points outside the destination", hdr.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Link(linked, target); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(hdr.Linkname) || !inside(filepath.Join(filepath.Dir(target), hdr.Linkname)) {
				return fmt.Errorf("archive link %s points outside the destination", hdr.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		}
	}
}

// placeExecutable copies src to dest under a temporary name and renames it
// into place, so a running copy of the old program is replaced rather than
// overwritten (macOS can kill a process whose signed file changes).
func placeExecutable(src, dest string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return writeFileAtomic(dest, data, 0o755)
}

func writeFileAtomic(dest string, data []byte, mode os.FileMode) error {
	tmp := filepath.Join(filepath.Dir(dest), "."+filepath.Base(dest)+".new")
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}
