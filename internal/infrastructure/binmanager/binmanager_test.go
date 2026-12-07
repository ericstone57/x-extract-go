package binmanager

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestAssets(t *testing.T) {
	cases := map[string]string{
		ytdlpAsset("darwin", "arm64"): "yt-dlp_macos",
		ytdlpAsset("linux", "arm64"):  "yt-dlp_linux_aarch64",
		ytdlpAsset("linux", "amd64"):  "yt-dlp_linux",
		tdlAsset("darwin", "arm64"):   "tdl_MacOS_arm64.tar.gz",
		tdlAsset("linux", "amd64"):    "tdl_Linux_64bit.tar.gz",
		tdlAsset("windows", "amd64"):  "tdl_Windows_64bit.zip",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("asset = %q, want %q", got, want)
		}
	}
	if p, err := ffmpegPlatform("darwin", "arm64"); err != nil || p != "macos/arm64" {
		t.Errorf("ffmpegPlatform = %q, %v", p, err)
	}
	if _, err := ffmpegPlatform("windows", "amd64"); err == nil {
		t.Error("ffmpegPlatform(windows) should fail")
	}
	if tr, err := pythonTriple("darwin", "arm64"); err != nil || tr != "aarch64-apple-darwin" {
		t.Errorf("pythonTriple = %q, %v", tr, err)
	}
}

func TestCheckAndResolve(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("layout differs on Windows")
	}
	dir := t.TempDir()
	if st := Check(dir, YTDLP); st.Installed {
		t.Fatal("empty folder reports yt-dlp installed")
	}
	if _, err := Resolve(YTDLP, "yt-dlp", dir); err == nil {
		t.Fatal("Resolve should fail when the tool is missing")
	}
	writeFile(t, filepath.Join(dir, "yt-dlp"), "#!/bin/sh\n")
	if err := writeVersion(dir, YTDLP, Record{Version: "2026.01.01"}); err != nil {
		t.Fatal(err)
	}
	st := Check(dir, YTDLP)
	if !st.Installed || st.Version != "2026.01.01" {
		t.Fatalf("Check = %+v", st)
	}
	for _, configured := range []string{"", "yt-dlp"} {
		if got, err := Resolve(YTDLP, configured, dir); err != nil || got != filepath.Join(dir, "yt-dlp") {
			t.Errorf("Resolve(%q) = %q, %v", configured, got, err)
		}
	}
}

func TestResolveIgnoresPATH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	system := t.TempDir()
	writeFile(t, filepath.Join(system, "yt-dlp"), "#!/bin/sh\n")
	t.Setenv("PATH", system)
	if got, err := Resolve(YTDLP, "yt-dlp", t.TempDir()); err == nil {
		t.Fatalf("Resolve used %s from PATH", got)
	}
}

func TestResolveOverride(t *testing.T) {
	own := filepath.Join(t.TempDir(), "my-yt-dlp")
	if _, err := Resolve(YTDLP, own, t.TempDir()); err == nil {
		t.Fatal("a missing override should fail")
	}
	writeFile(t, own, "x")
	if got, err := Resolve(YTDLP, own, t.TempDir()); err != nil || got != own {
		t.Fatalf("Resolve = %q, %v", got, err)
	}
	if IsOverride(TDL, "tdl") || IsOverride(TDL, "") || !IsOverride(TDL, own) {
		t.Error("IsOverride")
	}
}

func TestGalleryDLNeedsItsPython(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("gallery-dl.exe on Windows")
	}
	dir := t.TempDir()
	// What older versions left: a launcher for the system python3.
	writeFile(t, filepath.Join(dir, "gallery-dl"), "#!/bin/sh\n")
	writeFile(t, filepath.Join(dir, "gallery-dl-pkg", "gallery_dl", "__init__.py"), "")
	if Check(dir, GalleryDL).Installed {
		t.Fatal("a launcher without gallery-dl-env counts as installed")
	}
	writeFile(t, filepath.Join(dir, galleryDLEnv, "bin", "python3"), "")
	if !Check(dir, GalleryDL).Installed {
		t.Fatal("gallery-dl with its Python should count as installed")
	}
}

func TestEnsureLeavesInstalledToolAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("layout differs on Windows")
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "tdl"), "x")
	if err := writeVersion(dir, TDL, Record{Version: "v0.20.1"}); err != nil {
		t.Fatal(err)
	}
	// Installed and matching: no network needed.
	for _, version := range []string{"latest", "", "v0.20.1", "0.20.1"} {
		if _, installed, err := Ensure(TDL, version, dir); err != nil || installed {
			t.Errorf("Ensure(%q) installed=%v err=%v", version, installed, err)
		}
	}
}

func TestVersionHelpers(t *testing.T) {
	if !sameVersion("v1.31.6", "1.31.6") || sameVersion("", "") || sameVersion("1.2", "1.3") {
		t.Error("sameVersion")
	}
	if got := managedTools[TDL].normalize("0.20.1"); got != "v0.20.1" {
		t.Errorf("tdl normalize = %q", got)
	}
	if got := managedTools[GalleryDL].normalize("v1.31.6"); got != "1.31.6" {
		t.Errorf("gallery-dl normalize = %q", got)
	}
	if _, err := lookup("nope"); err == nil {
		t.Error("lookup of an unknown tool should fail")
	}
}

func TestPythonAsset(t *testing.T) {
	sums := filepath.Join(t.TempDir(), "SHA256SUMS")
	writeFile(t, sums, strings.Join([]string{
		"aa  cpython-3.13.18+20261201-aarch64-apple-darwin-debug-full.tar.zst",
		"bb  cpython-3.13.18+20261201-aarch64-apple-darwin-freethreaded-install_only.tar.gz",
		"cc  cpython-3.13.18+20261201-aarch64-apple-darwin-install_only_stripped.tar.gz",
		"dd  cpython-3.14.10+20261201-aarch64-apple-darwin-install_only.tar.gz",
		"ee  cpython-3.13.18+20261201-aarch64-apple-darwin-install_only.tar.gz",
		"",
	}, "\n"))
	got, err := pythonAsset(sums, "3.13", "20261201", "aarch64-apple-darwin")
	if err != nil || got != "cpython-3.13.18+20261201-aarch64-apple-darwin-install_only.tar.gz" {
		t.Fatalf("pythonAsset = %q, %v", got, err)
	}
	if v := pythonVersionOf(got); v != "3.13.18" {
		t.Errorf("pythonVersionOf = %q", v)
	}
	if _, err := pythonAsset(sums, "3.12", "20261201", "aarch64-apple-darwin"); err == nil {
		t.Error("missing series should fail")
	}
}

func TestGalleryDLLauncher(t *testing.T) {
	got := galleryDLLauncher("/tools/it's/gallery-dl-env")
	if !strings.Contains(got, `exec '/tools/it'\''s/gallery-dl-env/bin/python3' -I -m gallery_dl "$@"`) {
		t.Errorf("launcher:\n%s", got)
	}
}

func TestVerifyChecksum(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "ffmpeg.zip")
	writeFile(t, file, "content")
	sum := sha256.Sum256([]byte("content"))
	good := hex.EncodeToString(sum[:])
	sums := filepath.Join(dir, "sums")

	writeFile(t, sums, "deadbeef  other\n"+good+" *ffmpeg.zip\n")
	if err := verifyChecksum(file, sums, "ffmpeg.zip"); err != nil {
		t.Errorf("valid sum: %v", err)
	}
	writeFile(t, sums, strings.Repeat("0", 64)+"  ffmpeg.zip\n")
	if err := verifyChecksum(file, sums, "ffmpeg.zip"); err == nil {
		t.Error("mismatch accepted")
	}
	writeFile(t, sums, good+"  other.zip\n")
	if err := verifyChecksum(file, sums, "ffmpeg.zip"); err == nil {
		t.Error("missing entry accepted")
	}
}

type entry struct {
	name, body, link string
	typ              byte
}

func makeTarGz(t *testing.T, path string, entries []entry) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Typeflag: e.typ, Linkname: e.link, Mode: 0o755, Size: int64(len(e.body))}
		if e.typ != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	tw.Close()
	gz.Close()
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestExtractMember(t *testing.T) {
	dir := t.TempDir()
	tgz := filepath.Join(dir, "tdl.tar.gz")
	makeTarGz(t, tgz, []entry{
		{name: "README.md", body: "readme", typ: tar.TypeReg},
		{name: "sub/tdl", body: "tdl-binary", typ: tar.TypeReg},
	})
	out := t.TempDir()
	got, err := extractMember(tgz, "tdl", out)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(got); string(data) != "tdl-binary" {
		t.Errorf("tar member = %q", data)
	}
	if _, err := extractMember(tgz, "missing", out); err == nil {
		t.Error("missing tar member accepted")
	}

	zpath := filepath.Join(dir, "ffmpeg.zip")
	f, _ := os.Create(zpath)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("ffmpeg")
	w.Write([]byte("ffmpeg-binary"))
	zw.Close()
	f.Close()
	got, err = extractMember(zpath, "ffmpeg", out)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(got); string(data) != "ffmpeg-binary" {
		t.Errorf("zip member = %q", data)
	}
	if _, err := extractMember(filepath.Join(dir, "x.rar"), "x", out); err == nil {
		t.Error("unsupported archive accepted")
	}
}

func TestExtractTarGzTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	dir := t.TempDir()
	archive := filepath.Join(dir, "python.tar.gz")
	makeTarGz(t, archive, []entry{
		{name: "python/", typ: tar.TypeDir},
		{name: "python/bin/python3.13", body: "interpreter", typ: tar.TypeReg},
		{name: "python/bin/python3", link: "python3.13", typ: tar.TypeSymlink},
		{name: "python/lib/hard", link: "python/bin/python3.13", typ: tar.TypeLink},
		{name: "other/ignored", body: "x", typ: tar.TypeReg},
	})
	dest := filepath.Join(dir, "env")
	if err := extractTarGzTree(archive, dest, "python/"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"bin/python3", "lib/hard"} {
		if data, err := os.ReadFile(filepath.Join(dest, p)); err != nil || string(data) != "interpreter" {
			t.Errorf("%s = %q, %v", p, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "other")); err == nil {
		t.Error("entry outside the prefix was extracted")
	}

	for _, bad := range []entry{
		{name: "python/../../escape", body: "x", typ: tar.TypeReg},
		{name: "python/bin/evil", link: "../../../etc/passwd", typ: tar.TypeSymlink},
		{name: "python/bin/abs", link: "/etc/passwd", typ: tar.TypeSymlink},
	} {
		evil := filepath.Join(dir, "evil.tar.gz")
		makeTarGz(t, evil, []entry{bad})
		if err := extractTarGzTree(evil, filepath.Join(t.TempDir(), "env"), "python/"); err == nil {
			t.Errorf("%s was accepted", bad.name)
		}
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "yt-dlp")
	writeFile(t, dest, "old")
	if err := writeFileAtomic(dest, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(dest)
	info, _ := os.Stat(dest)
	if string(data) != "new" || info.Mode().Perm() != 0o755 {
		t.Errorf("content %q mode %v", data, info.Mode())
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dest), ".yt-dlp.new")); err == nil {
		t.Error("temporary file left behind")
	}
}
