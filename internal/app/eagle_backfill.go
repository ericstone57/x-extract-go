package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yourusername/x-extract-go/internal/domain"
	"github.com/yourusername/x-extract-go/internal/infrastructure"
	"github.com/yourusername/x-extract-go/internal/source"
)

// Kinds of PendingEagleImport.
const (
	// PendingTask is a completed task with no Eagle record: its files are imported.
	PendingTask = "task"
	// PendingShared is a task whose files are already in Eagle through
	// another task (two links that saved the same file): that task's items
	// are recorded on it, nothing is imported.
	PendingShared = "shared"
	// PendingFiles are media files in the completed folder that no task
	// refers to (the old CLI importer worked from the folder alone). Files
	// with the same source link are one entry.
	PendingFiles = "files"
	// PendingConflict is a task that shares only some of its files with
	// imported tasks. It is left for a person to sort out.
	PendingConflict = "conflict"
)

// PendingEagleImport is one thing ImportPending would act on.
type PendingEagleImport struct {
	Kind       string   `json:"kind"`
	ID         string   `json:"id,omitempty"` // task ID; empty for PendingFiles
	URL        string   `json:"url"`
	Files      []string `json:"files"`
	SharedWith string   `json:"shared_with,omitempty"` // task already holding the files
}

// EagleBackfillOptions tune ImportPending.
type EagleBackfillOptions struct {
	DryRun bool
	// BatchSize is the number of files per Eagle item/add call; 0 uses
	// eagle.batch_size. Keep it small (3–8) for a library on a NAS or
	// spinning disk.
	BatchSize int
}

// EagleBackfillResult reports an ImportPending run. Counts are entries of
// Pending (tasks, or groups of task-less files).
type EagleBackfillResult struct {
	DryRun   bool                 `json:"dry_run"`
	Pending  []PendingEagleImport `json:"pending"`
	Imported int                  `json:"imported"`
	Linked   int                  `json:"linked"`           // already in Eagle: recorded on the task, not imported again
	InEagle  int                  `json:"already_in_eagle"` // task-less files whose link Eagle already has: moved when an item matches, not imported again
	Skipped  int                  `json:"skipped"`
	Failed   int                  `json:"failed"`
	Errors   []string             `json:"errors,omitempty"`
}

// recordedFile is a file some task's Eagle record already names.
type recordedFile struct {
	taskID  string
	library domain.EagleLibrary
	item    domain.EagleTaskItem
}

// backfillScan is what PendingImports learns about the completed folder.
type backfillScan struct {
	tasks      []*domain.Download
	recorded   map[string]recordedFile // file name -> Eagle record holding it
	referenced map[string]bool         // file names any task refers to
}

func (i *EagleImporter) scan() (*backfillScan, error) {
	tasks, err := i.repo.FindAll(nil)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	s := &backfillScan{tasks: tasks, recorded: map[string]recordedFile{}, referenced: map[string]bool{}}
	for _, task := range tasks {
		for _, path := range i.fileManifest.fileCandidates(task) {
			s.referenced[filepath.Base(path)] = true
		}
		s.record(task)
	}
	return s, nil
}

// record notes the files task's Eagle record names.
func (s *backfillScan) record(task *domain.Download) {
	if task.Eagle == nil {
		return
	}
	for _, item := range task.Eagle.Items {
		if item.FilePath == "" || item.ItemID == "" {
			continue
		}
		name := filepath.Base(item.FilePath)
		if _, ok := s.recorded[name]; !ok {
			s.recorded[name] = recordedFile{taskID: task.ID, library: task.Eagle.Library, item: item}
		}
	}
}

// classify returns the pending entry for a completed task, or nil when it
// needs nothing: it is in Eagle already, its import is in progress or only
// partly failed, or a file is gone from the top of the completed folder.
// Files in the imported subfolder were imported before, possibly by the old
// CLI importer that kept no record, so they are never sent again.
func (i *EagleImporter) classify(s *backfillScan, task *domain.Download) *PendingEagleImport {
	if task.Status != domain.StatusCompleted {
		return nil
	}
	if state := task.Eagle; state != nil && (len(state.Items) > 0 || state.ImportStatus != "failed") {
		return nil
	}
	files := i.filesInCompletedDir(task)
	if len(files) == 0 {
		return nil
	}
	entry := &PendingEagleImport{Kind: PendingTask, ID: task.ID, URL: task.URL, Files: files}
	shared := 0
	for _, f := range files {
		if r, ok := s.recorded[filepath.Base(f)]; ok && r.taskID != task.ID && i.sameFile(r, f) {
			shared++
			entry.SharedWith = r.taskID
		}
	}
	switch {
	case shared == len(files):
		entry.Kind = PendingShared
	case shared > 0:
		entry.Kind = PendingConflict
	}
	return entry
}

// PendingImports lists what ImportPending would act on, without contacting
// Eagle: completed tasks never imported (see classify), then media files in
// the completed folder that no task refers to and that have an .info.json.
func (i *EagleImporter) PendingImports() ([]PendingEagleImport, error) {
	s, err := i.scan()
	if err != nil {
		return nil, err
	}
	return i.pending(s)
}

func (i *EagleImporter) pending(s *backfillScan) ([]PendingEagleImport, error) {
	pending := []PendingEagleImport{}
	for _, task := range s.tasks {
		if entry := i.classify(s, task); entry != nil {
			pending = append(pending, *entry)
		}
	}
	orphans, err := i.untrackedFiles(s)
	if err != nil {
		return nil, err
	}
	return append(pending, orphans...), nil
}

// untrackedFiles groups media files at the top of the completed folder that
// no task refers to, by the source link in their .info.json. Files without
// an .info.json are left out, as the old importer did.
func (i *EagleImporter) untrackedFiles(s *backfillScan) ([]PendingEagleImport, error) {
	entries, err := os.ReadDir(i.completedDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read completed folder: %w", err)
	}
	groups := map[string]*PendingEagleImport{}
	var order []string
	for _, e := range entries {
		path := filepath.Join(i.completedDir, e.Name())
		if e.IsDir() || !source.IsMediaFile(path) || s.referenced[e.Name()] {
			continue
		}
		if r, ok := s.recorded[e.Name()]; ok && i.sameFile(r, path) {
			continue
		}
		meta, ok := readSidecar(path)
		if !ok {
			continue
		}
		link := sidecarLink(meta)
		group := groups[link]
		if group == nil {
			group = &PendingEagleImport{Kind: PendingFiles, URL: link}
			groups[link] = group
			order = append(order, link)
		}
		group.Files = append(group.Files, path)
	}
	sort.Strings(order)
	out := make([]PendingEagleImport, 0, len(order))
	for _, link := range order {
		out = append(out, *groups[link])
	}
	return out, nil
}

// sameFile reports whether path is the file r's Eagle item was made from:
// identical content to its copy in the imported folder, or, while that file
// was never moved, the very path it was imported from. A name alone proves
// nothing; two downloads can save different files as image.jpg.
func (i *EagleImporter) sameFile(r recordedFile, path string) bool {
	moved := filepath.Join(i.completedDir, i.config.ImportedSubdir, filepath.Base(path))
	if source.FileExists(moved) {
		return sameContent(moved, path)
	}
	return filepath.Clean(r.item.FilePath) == filepath.Clean(path)
}

func sameContent(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	if errA != nil || errB != nil || infoA.Size() != infoB.Size() {
		return false
	}
	hashA, okA := fileHash(a)
	hashB, okB := fileHash(b)
	return okA && okB && bytes.Equal(hashA, hashB)
}

func fileHash(path string) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, false
	}
	return h.Sum(nil), true
}

func readSidecar(mediaPath string) (domain.MediaMetadata, bool) {
	var meta domain.MediaMetadata
	data, err := os.ReadFile(strings.TrimSuffix(mediaPath, filepath.Ext(mediaPath)) + ".info.json")
	if err != nil || json.Unmarshal(data, &meta) != nil {
		return meta, false
	}
	return meta, true
}

func sidecarLink(meta domain.MediaMetadata) string {
	if link := strings.TrimSpace(meta.WebpageURL); link != "" {
		return link
	}
	return strings.TrimSpace(meta.URL)
}

// filesInCompletedDir returns the task's media files, or nil unless all of
// them exist directly in the completed folder.
func (i *EagleImporter) filesInCompletedDir(task *domain.Download) []string {
	seen := map[string]bool{}
	var files []string
	for _, path := range i.fileManifest.fileCandidates(task) {
		if !filepath.IsAbs(path) {
			path = filepath.Join(i.completedDir, path)
		}
		if seen[path] || !source.IsMediaFile(path) {
			continue
		}
		seen[path] = true
		if filepath.Dir(path) != filepath.Clean(i.completedDir) || !source.FileExists(path) {
			return nil
		}
		files = append(files, path)
	}
	return files
}

// ImportPending acts on every entry PendingImports lists, one at a time. A
// dry run only lists them.
//
// A file in the completed folder is not proof it was never imported: the
// old CLI importer left files in place when move_on_success was off, a
// move failed, or its check timed out after Eagle had accepted the file.
// So before anything is sent, Eagle is searched for the source link; a task
// with matches has them recorded (linked), and a task-less file that one of
// the matches accounts for (same type and size) is moved like an imported
// file, never sent again. A file is never sent twice in one run, and a task
// whose files another task already holds in Eagle gets that task's items
// recorded.
func (i *EagleImporter) ImportPending(ctx context.Context, opts EagleBackfillOptions) (*EagleBackfillResult, error) {
	s, err := i.scan()
	if err != nil {
		return nil, err
	}
	pending, err := i.pending(s)
	if err != nil {
		return nil, err
	}
	result := &EagleBackfillResult{DryRun: opts.DryRun, Pending: pending}
	if opts.DryRun || len(pending) == 0 {
		return result, nil
	}
	if err := i.IsAvailable(ctx); err != nil {
		return nil, fmt.Errorf("open Eagle and try again: %w", err)
	}
	batch := opts.BatchSize
	if batch <= 0 {
		batch = i.config.BatchSize
	}
	sent := map[string]bool{}
	fail := func(p PendingEagleImport, err error) {
		result.Failed++
		result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", p.label(), err))
	}
	for _, p := range pending {
		if ctx.Err() != nil {
			fail(p, ctx.Err())
			break
		}
		if p.Kind == PendingFiles && p.URL == "" {
			// Nothing to look the files up by, so no way to rule out a duplicate.
			result.Skipped++
			result.Errors = append(result.Errors, fmt.Sprintf("%s: its .info.json has no source link to check against Eagle; import it by hand", p.label()))
			continue
		}
		if p.Kind == PendingFiles {
			outcome, left, err := i.importFiles(ctx, p, sent, batch)
			switch {
			case err != nil:
				fail(p, err)
			case outcome == PendingFiles:
				result.Imported++
			case outcome == "in_eagle":
				result.InEagle++
				if len(left) > 0 {
					result.Errors = append(result.Errors, fmt.Sprintf("%s: Eagle has items with this link, but none the same size as %s; left in completed/, check them in Eagle", p.label(), baseNames(left)))
				}
			default:
				result.Skipped++
			}
			continue
		}
		task, err := i.repo.FindByID(p.ID)
		if err != nil {
			fail(p, err)
			continue
		}
		// Classify again: an earlier entry in this run may have moved or
		// recorded a shared file.
		entry := i.classify(s, task)
		if entry == nil || (entry.Kind != PendingShared && anySent(entry.Files, sent)) {
			result.Skipped++
			continue
		}
		switch entry.Kind {
		case PendingConflict:
			result.Skipped++
			result.Errors = append(result.Errors, fmt.Sprintf("%s: some of its files are in Eagle through task %s and some are not; open it in the dashboard", p.label(), entry.SharedWith))
			continue
		case PendingShared:
			if err := i.linkShared(ctx, s, task, entry.Files); err != nil {
				fail(p, err)
				continue
			}
			result.Linked++
			continue
		}
		linked, err := i.linkExisting(ctx, task)
		if err != nil {
			fail(p, err)
			continue
		}
		if linked {
			result.Linked++
			s.recordID(i, task.ID)
			continue
		}
		for _, f := range entry.Files {
			sent[f] = true
		}
		err = i.importDownload(ctx, task, batch, 0)
		s.recordID(i, task.ID) // record even a partial import so its files are not sent again
		if err != nil {
			fail(p, err)
			continue
		}
		result.Imported++
	}
	return result, nil
}

func (p PendingEagleImport) label() string {
	if p.ID != "" {
		return p.ID
	}
	if p.URL != "" {
		return p.URL
	}
	return filepath.Base(p.Files[0])
}

func anySent(files []string, sent map[string]bool) bool {
	for _, f := range files {
		if sent[f] {
			return true
		}
	}
	return false
}

// recordID re-reads a task after its import and notes the files it now holds.
func (s *backfillScan) recordID(i *EagleImporter, id string) {
	if task, err := i.repo.FindByID(id); err == nil && task != nil {
		s.record(task)
	}
}

// linkExisting records Eagle items that already carry the task's source
// link and reports whether there were any.
func (i *EagleImporter) linkExisting(ctx context.Context, task *domain.Download) (bool, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	_, err := i.trackedCaptionItems(ctx, task)
	if errors.Is(err, errNoEagleMatch) {
		return false, nil
	}
	return err == nil, err
}

// linkShared records on task the Eagle items another task holds for the
// same files, after checking they still exist in that task's library.
func (i *EagleImporter) linkShared(ctx context.Context, s *backfillScan, task *domain.Download, files []string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	state := &domain.EagleTaskState{ImportStatus: "linked", Items: []domain.EagleTaskItem{}}
	for index, f := range files {
		r := s.recorded[filepath.Base(f)]
		if index == 0 {
			state.Library = r.library
			if err := i.requireLibrary(ctx, r.library); err != nil {
				return err
			}
		} else if r.library.Path != state.Library.Path {
			return fmt.Errorf("its files are in different Eagle libraries; link it by hand")
		}
		item, err := i.captionItem(ctx, r.item.ItemID)
		if err != nil {
			return err
		}
		if item.IsDeleted {
			return fmt.Errorf("Eagle item %s (from task %s) is missing; restore it or import this task by hand", r.item.ItemID, r.taskID)
		}
		link := domain.EagleTaskItem{ItemID: r.item.ItemID, FilePath: f, ImportStatus: "linked", CaptionStatus: "unknown"}
		if item.Annotation == "" {
			link.CaptionStatus = "missing"
		}
		state.Items = append(state.Items, link)
	}
	summarizeEagleCaptions(state)
	task.Eagle = state
	if err := i.saveEagleState(task); err != nil {
		return err
	}
	s.record(task)
	return nil
}

// importFiles imports one group of task-less files. It returns PendingFiles
// when they were imported, "in_eagle" when Eagle already has their source
// link (with the files it left in completed/), or "" when they were skipped
// (already sent this run, or gone).
func (i *EagleImporter) importFiles(ctx context.Context, p PendingEagleImport, sent map[string]bool, batchSize int) (string, []string, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	var files []string
	for _, f := range p.Files {
		if !sent[f] && source.FileExists(f) {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return "", nil, nil
	}
	probe := &domain.Download{URL: p.URL}
	found, err := i.findCaptionItems(ctx, probe)
	if err == nil {
		for _, f := range files {
			sent[f] = true
		}
		return "in_eagle", i.settleFilesInEagle(files, found), nil
	}
	if !errors.Is(err, errNoEagleMatch) {
		return "", nil, err
	}
	library, err := i.currentLibrary(ctx)
	if err != nil {
		return "", nil, err
	}

	runID := fmt.Sprintf("backfill-%s", time.Now().Format("20060102-150405.000"))
	importLog, logErr := infrastructure.NewImportLogger(i.logsDir, runID, i.completedDir, false)
	if logErr != nil {
		importLog = nil
	}
	items := make([]*domain.EagleItem, 0, len(files))
	for _, f := range files {
		sent[f] = true
		meta, _ := readSidecar(f)
		item := meta.ToEagleItem(f)
		if item.Website == "" {
			// The link the next run looks the files up by.
			item.Website = p.URL
		}
		if item.Name == "" {
			item.Name = strings.TrimSuffix(filepath.Base(f), filepath.Ext(f))
		}
		items = append(items, item)
	}
	ids, aligned, addErr := i.addInBatches(ctx, items, batchSize)
	imported, failed := 0, 0
	importedDir := i.importedDirForMove()
	if aligned > 0 {
		if err := i.requireLibrary(ctx, library); err != nil {
			addErr = errors.Join(addErr, err)
			aligned = 0
		}
	}
	for index, item := range items[:aligned] {
		if _, ok := i.verifyImport(ctx, ids[index], item.Path, importLog); !ok {
			failed++
			if importLog != nil {
				importLog.Logf("Verify failed for %s as %s", filepath.Base(item.Path), ids[index])
			}
			continue
		}
		imported++
		if importLog != nil {
			importLog.Logf("Imported %s as %s", filepath.Base(item.Path), ids[index])
		}
		if importedDir != "" {
			moveImportedFileSet(item.Path, importedDir, importLog)
		}
	}
	if importLog != nil {
		_ = importLog.Close(imported, failed)
	}
	if addErr != nil {
		return "", nil, fmt.Errorf("Eagle took %d of %d files before an error: %w", aligned, len(items), addErr)
	}
	if failed > 0 {
		return "", nil, fmt.Errorf("%d imported, %d could not be confirmed in Eagle", imported, failed)
	}
	return PendingFiles, nil, nil
}

// settleFilesInEagle handles task-less files whose source link Eagle already
// has (an older importer added them and left them in place). A file counts as
// in Eagle when one of those items has its type and exact size, since Eagle
// keeps the original bytes; it is moved like an imported file. The files no
// item accounts for are returned and stay where they are.
func (i *EagleImporter) settleFilesInEagle(files []string, found []eagleCaptionItem) []string {
	importedDir := i.importedDirForMove()
	used := map[string]bool{}
	var left []string
	for _, f := range files {
		info, err := os.Stat(f)
		match := ""
		if err == nil {
			ext := strings.TrimPrefix(filepath.Ext(f), ".")
			for _, item := range found {
				if !used[item.ID] && item.Size > 0 && item.Size == info.Size() && strings.EqualFold(item.Ext, ext) {
					match = item.ID
					break
				}
			}
		}
		if match == "" {
			left = append(left, f)
			continue
		}
		used[match] = true
		if importedDir != "" {
			moveImportedFileSet(f, importedDir, nil)
		}
	}
	return left
}

// importedDirForMove is the folder imported files move to, created if needed,
// or "" when files stay in place (move_on_success off, or it can't be made).
func (i *EagleImporter) importedDirForMove() string {
	if !i.config.MoveOnSuccess {
		return ""
	}
	dir := filepath.Join(i.completedDir, i.config.ImportedSubdir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return ""
	}
	return dir
}

func baseNames(paths []string) string {
	names := make([]string, len(paths))
	for index, p := range paths {
		names[index] = filepath.Base(p)
	}
	return strings.Join(names, ", ")
}

// ImportPendingToEagle runs the Eagle backfill (see EagleImporter.ImportPending).
func (dm *DownloadManager) ImportPendingToEagle(ctx context.Context, opts EagleBackfillOptions) (*EagleBackfillResult, error) {
	if dm.eagleImporter == nil {
		return nil, fmt.Errorf("Eagle is not configured")
	}
	return dm.eagleImporter.ImportPending(ctx, opts)
}
