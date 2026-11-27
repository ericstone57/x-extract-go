package logger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAppLoggerKeepsInfoAndCopiesErrors(t *testing.T) {
	dir := t.TempDir()
	ml, err := NewMultiLogger(MultiLoggerConfig{Level: "info", LogsDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	log := NewLoggerAdapter(ml).GetSingleLogger()
	log.Debug("hidden debug")
	log.Info("visible info")
	log.Error("visible error")
	if err := ml.Close(); err != nil {
		t.Fatal(err)
	}
	day := time.Now().Format("20060102")
	app := read(t, filepath.Join(dir, "app-"+day+".log"))
	errs := read(t, filepath.Join(dir, "error-"+day+".log"))
	if !strings.Contains(app, "visible info") || !strings.Contains(app, "visible error") || strings.Contains(app, "hidden debug") {
		t.Fatalf("app log = %q", app)
	}
	if strings.Contains(errs, "visible info") || !strings.Contains(errs, "visible error") {
		t.Fatalf("error log = %q", errs)
	}
}

func TestDailyFileSwitchesAtMidnight(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 1, 1, 23, 59, 0, 0, time.Local)
	f := &dailyFile{dir: dir, category: CategoryQueue, now: func() time.Time { return now }}
	defer f.Close()
	if _, err := f.Write([]byte("first\n")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	if _, err := f.Write([]byte("second\n")); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(dir, "queue-20260101.log")); got != "first\n" {
		t.Fatalf("day 1 = %q", got)
	}
	if got := read(t, filepath.Join(dir, "queue-20260102.log")); got != "second\n" {
		t.Fatalf("day 2 = %q", got)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
