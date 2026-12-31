package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/job"
	"github.com/markmybytes/media-curator/internal/output"
)

func mkJob(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "job.json")
	state := output.Obj(
		"job_id", "frieren-s01",
		"stage", "download",
		"runtime_root", "/m",
		"staging_root", "/bound/staging",
		"library_root", "/l",
		"notion_page_id", "page-1",
		"qbit_hash", "abc123",
	)
	if err := job.Save(path, state); err != nil {
		t.Fatal(err)
	}
	return path
}

func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink creation not supported: %v", err)
	}
}

func TestStageFileSource(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "download")
	_ = os.MkdirAll(srcDir, 0o777)
	src := filepath.Join(srcDir, "Episode.01.mkv")
	_ = os.WriteFile(src, []byte("episode-bytes"), 0o666)
	stagingRoot := filepath.Join(dir, "staging")
	result := StageCopy(src, stagingRoot, StageOptions{})
	if len(result.Errors) != 0 {
		t.Fatalf("errors = %v", result.Errors)
	}
	wantDest := filepath.Join(stagingRoot, "Episode.01.mkv")
	if len(result.Placed) != 1 || result.Placed[0].Source != src || result.Placed[0].Destination != wantDest {
		t.Fatalf("placed = %+v", result.Placed)
	}
	data, _ := os.ReadFile(wantDest)
	if string(data) != "episode-bytes" {
		t.Fatal("content wrong")
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatal("source removed")
	}
}

func TestStageMissingSource(t *testing.T) {
	dir := t.TempDir()
	result := StageCopy(filepath.Join(dir, "absent.mkv"), filepath.Join(dir, "staging"), StageOptions{})
	if len(result.Placed) != 0 || len(result.Errors) != 1 {
		t.Fatalf("result = %+v", result)
	}
	if fileops.Exists(filepath.Join(dir, "staging")) {
		t.Fatal("staging created")
	}
}

func TestStageDirectorySource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "[Group] Show S01", "Season 1")
	_ = os.MkdirAll(filepath.Join(src, "Subs"), 0o777)
	_ = os.WriteFile(filepath.Join(src, "Show.S01E01.mkv"), []byte("one"), 0o666)
	_ = os.WriteFile(filepath.Join(src, "Show.S01E02.mkv"), []byte("two"), 0o666)
	_ = os.WriteFile(filepath.Join(src, "Subs", "Show.S01E01.ass"), []byte("sub"), 0o666)
	stagingRoot := filepath.Join(dir, "staging")
	result := StageCopy(filepath.Join(dir, "[Group] Show S01"), stagingRoot, StageOptions{})
	if len(result.Errors) != 0 {
		t.Fatalf("errors = %v", result.Errors)
	}
	want := []string{
		filepath.Join(stagingRoot, "Season 1", "Show.S01E01.mkv"),
		filepath.Join(stagingRoot, "Season 1", "Show.S01E02.mkv"),
		filepath.Join(stagingRoot, "Season 1", "Subs", "Show.S01E01.ass"),
	}
	if len(result.Placed) != len(want) {
		t.Fatalf("placed = %+v", result.Placed)
	}
	for i, pair := range result.Placed {
		if pair.Destination != want[i] {
			t.Fatalf("placed[%d] = %s want %s", i, pair.Destination, want[i])
		}
	}
	if _, err := os.Stat(filepath.Join(src, "Show.S01E01.mkv")); err != nil {
		t.Fatal("source removed")
	}
}

func TestStageExistingDestination(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "Episode.01.mkv")
	_ = os.WriteFile(src, []byte("new"), 0o666)
	stagingRoot := filepath.Join(dir, "staging")
	_ = os.MkdirAll(stagingRoot, 0o777)
	existing := filepath.Join(stagingRoot, "Episode.01.mkv")
	_ = os.WriteFile(existing, []byte("old"), 0o666)
	result := StageCopy(src, stagingRoot, StageOptions{})
	if len(result.Placed) != 0 || len(result.Skipped) != 1 {
		t.Fatalf("result = %+v", result)
	}
	data, _ := os.ReadFile(existing)
	if string(data) != "old" {
		t.Fatal("existing overwritten")
	}
}

func TestStageExistingNestedSkipped(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "release")
	_ = os.MkdirAll(src, 0o777)
	_ = os.WriteFile(filepath.Join(src, "a.mkv"), []byte("new"), 0o666)
	_ = os.WriteFile(filepath.Join(src, "keep.mkv"), []byte("new"), 0o666)
	stagingRoot := filepath.Join(dir, "staging")
	_ = os.MkdirAll(stagingRoot, 0o777)
	_ = os.WriteFile(filepath.Join(stagingRoot, "a.mkv"), []byte("old"), 0o666)
	result := StageCopy(src, stagingRoot, StageOptions{})
	if len(result.Skipped) != 1 || len(result.Placed) != 1 {
		t.Fatalf("result = %+v", result)
	}
	data, _ := os.ReadFile(filepath.Join(stagingRoot, "a.mkv"))
	if string(data) != "old" {
		t.Fatal("existing overwritten")
	}
}

func TestStageDryRunAndJob(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "release")
	_ = os.MkdirAll(src, 0o777)
	_ = os.WriteFile(filepath.Join(src, "a.mkv"), []byte("data"), 0o666)
	stagingRoot := filepath.Join(dir, "staging")
	result := StageCopy(src, stagingRoot, StageOptions{DryRun: true})
	if len(result.Placed) != 1 || len(result.Errors) != 0 {
		t.Fatalf("result = %+v", result)
	}
	if fileops.Exists(stagingRoot) {
		t.Fatal("dry run created staging")
	}

	// dry run leaves job alone
	jobPath := mkJob(t, dir)
	_ = StageCopy(src, stagingRoot, StageOptions{DryRun: true, JobPath: jobPath})
	loaded, err := job.Load(jobPath)
	if err != nil {
		t.Fatal(err)
	}
	stage, _ := loaded.Get("stage")
	if stage != "download" {
		t.Fatalf("stage = %v", stage)
	}
	if _, ok := loaded.Get("source_path"); ok {
		t.Fatal("source_path set on dry run")
	}
}

func TestStageJobUpdate(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "release")
	_ = os.MkdirAll(src, 0o777)
	_ = os.WriteFile(filepath.Join(src, "a.mkv"), []byte("data"), 0o666)
	stagingRoot := filepath.Join(dir, "staging")
	jobPath := mkJob(t, dir)
	beforeState, _ := job.Load(jobPath)
	before, _ := beforeState.Get("updated_at")
	time.Sleep(5 * time.Millisecond)
	result := StageCopy(src, stagingRoot, StageOptions{JobPath: jobPath})
	if len(result.Errors) != 0 {
		t.Fatalf("errors %v", result.Errors)
	}
	loaded, _ := job.Load(jobPath)
	stage, _ := loaded.Get("stage")
	sourcePath, _ := loaded.Get("source_path")
	stagingRootVal, _ := loaded.Get("staging_root")
	updated, _ := loaded.Get("updated_at")
	if stage != "stage" || sourcePath != src || stagingRootVal != "/bound/staging" || updated == before {
		t.Fatalf("job state stage=%v source=%v staging=%v updated=%v before=%v", stage, sourcePath, stagingRootVal, updated, before)
	}
}

func TestStageFailedLeavesJobAlone(t *testing.T) {
	dir := t.TempDir()
	jobPath := mkJob(t, dir)
	_ = StageCopy(filepath.Join(dir, "absent"), filepath.Join(dir, "staging"), StageOptions{JobPath: jobPath})
	loaded, _ := job.Load(jobPath)
	stage, _ := loaded.Get("stage")
	if stage != "download" {
		t.Fatalf("stage = %v", stage)
	}
}

func TestStageSymlinks(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.mkv")
	_ = os.WriteFile(real, []byte("data"), 0o666)
	link := filepath.Join(dir, "link.mkv")
	symlinkOrSkip(t, real, link)
	stagingRoot := filepath.Join(dir, "staging")
	result := StageCopy(link, stagingRoot, StageOptions{})
	if len(result.Placed) != 0 || len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "Symlink source not staged") {
		t.Fatalf("result = %+v", result)
	}
	if fileops.Exists(stagingRoot) {
		t.Fatal("staging created")
	}

	// symlink dir source
	realDir := filepath.Join(dir, "release")
	_ = os.MkdirAll(realDir, 0o777)
	_ = os.WriteFile(filepath.Join(realDir, "a.mkv"), []byte("data"), 0o666)
	dirLink := filepath.Join(dir, "linkdir")
	symlinkOrSkip(t, realDir, dirLink)
	result = StageCopy(dirLink, stagingRoot, StageOptions{})
	if len(result.Placed) != 0 || !strings.Contains(result.Errors[0], "Symlink source not staged") {
		t.Fatalf("result = %+v", result)
	}

	// symlink file inside directory
	src := filepath.Join(dir, "source")
	_ = os.MkdirAll(src, 0o777)
	_ = os.WriteFile(filepath.Join(src, "real.mkv"), []byte("real"), 0o666)
	outside := filepath.Join(dir, "outside.mkv")
	_ = os.WriteFile(outside, []byte("secret"), 0o666)
	symlinkOrSkip(t, outside, filepath.Join(src, "link.mkv"))
	result = StageCopy(src, stagingRoot, StageOptions{})
	if len(result.Placed) != 1 || len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "link.mkv") {
		t.Fatalf("result = %+v", result)
	}

	// symlink dir inside directory not followed
	src2 := filepath.Join(dir, "source2")
	_ = os.MkdirAll(src2, 0o777)
	_ = os.WriteFile(filepath.Join(src2, "real.mkv"), []byte("real"), 0o666)
	external := filepath.Join(dir, "external")
	_ = os.MkdirAll(external, 0o777)
	_ = os.WriteFile(filepath.Join(external, "secret.mkv"), []byte("secret"), 0o666)
	symlinkOrSkip(t, external, filepath.Join(src2, "linked"))
	result = StageCopy(src2, stagingRoot, StageOptions{})
	if len(result.Placed) != 1 || len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "linked") {
		t.Fatalf("result = %+v", result)
	}
	if fileops.Exists(filepath.Join(stagingRoot, "secret.mkv")) {
		t.Fatal("symlink dir followed")
	}
}

func TestStageSymlinkBlocksJobUpdate(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "release")
	_ = os.MkdirAll(src, 0o777)
	_ = os.WriteFile(filepath.Join(src, "real.mkv"), []byte("real"), 0o666)
	outside := filepath.Join(dir, "outside.mkv")
	_ = os.WriteFile(outside, []byte("secret"), 0o666)
	symlinkOrSkip(t, outside, filepath.Join(src, "link.mkv"))
	jobPath := mkJob(t, dir)
	_ = StageCopy(src, filepath.Join(dir, "staging"), StageOptions{JobPath: jobPath})
	loaded, _ := job.Load(jobPath)
	stage, _ := loaded.Get("stage")
	if stage != "download" {
		t.Fatalf("stage = %v", stage)
	}
}

func TestPartFiles(t *testing.T) {
	if PART_SUFFIX != ".part" {
		t.Fatal("PART_SUFFIX")
	}
	if !IsPartFile("/x/Episode.mkv.part") || IsPartFile("/x/Episode.mkv") {
		t.Fatal("IsPartFile")
	}
	msg := PartFileBlockError(filepath.Join("nested", "Show - 02.mkv.part"))
	for _, want := range []string{"nested/Show - 02.mkv.part", "interrupted staging transfer", "delete", "rename"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message missing %q: %s", want, msg)
		}
	}
}

func TestStageAtomicPartFiles(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "Episode.01.mkv")
	_ = os.WriteFile(src, []byte("episode-bytes"), 0o666)
	stagingRoot := filepath.Join(dir, "staging")
	result := StageCopy(src, stagingRoot, StageOptions{})
	if len(result.Errors) != 0 {
		t.Fatalf("errors %v", result.Errors)
	}
	if fileops.Exists(filepath.Join(stagingRoot, "Episode.01.mkv.part")) {
		t.Fatal("part file left")
	}

	// different size error
	src2 := filepath.Join(dir, "Episode.02.mkv")
	_ = os.WriteFile(src2, []byte("new-content"), 0o666)
	staging2 := filepath.Join(dir, "staging2")
	_ = os.MkdirAll(staging2, 0o777)
	existing := filepath.Join(staging2, "Episode.02.mkv")
	_ = os.WriteFile(existing, []byte("old"), 0o666)
	result = StageCopy(src2, staging2, StageOptions{})
	if len(result.Placed) != 0 || len(result.Skipped) != 0 || len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "different size") {
		t.Fatalf("result = %+v", result)
	}
	data, _ := os.ReadFile(existing)
	if string(data) != "old" {
		t.Fatal("overwrote on size mismatch")
	}

	// leftover part deleted and recopied
	src3 := filepath.Join(dir, "Episode.03.mkv")
	_ = os.WriteFile(src3, []byte("fresh-bytes"), 0o666)
	staging3 := filepath.Join(dir, "staging3")
	_ = os.MkdirAll(staging3, 0o777)
	leftover := filepath.Join(staging3, "Episode.03.mkv.part")
	_ = os.WriteFile(leftover, []byte("stale"), 0o666)
	result = StageCopy(src3, staging3, StageOptions{})
	if len(result.Errors) != 0 || fileops.Exists(leftover) {
		t.Fatalf("result = %+v", result)
	}
	data, _ = os.ReadFile(filepath.Join(staging3, "Episode.03.mkv"))
	if string(data) != "fresh-bytes" {
		t.Fatal("wrong content")
	}
}

func TestStagePreflight(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "release")
	_ = os.MkdirAll(src, 0o777)
	_ = os.WriteFile(filepath.Join(src, "a.mkv"), []byte(strings.Repeat("x", 100)), 0o666)
	stagingRoot := filepath.Join(dir, "staging")
	orig := fileops.DiskFree
	defer func() { fileops.DiskFree = orig }()
	fileops.DiskFree = func(string) (int64, error) { return 5, nil }
	result := StageCopy(src, stagingRoot, StageOptions{})
	if len(result.Placed) != 0 || len(result.Errors) != 1 || !strings.Contains(strings.ToLower(result.Errors[0]), "disk space") {
		t.Fatalf("result = %+v", result)
	}
	if fileops.Exists(stagingRoot) {
		t.Fatal("staging created")
	}
	fileops.DiskFree = func(string) (int64, error) { return 1000, nil }
	result = StageCopy(src, stagingRoot, StageOptions{})
	if len(result.Errors) != 0 {
		t.Fatalf("errors %v", result.Errors)
	}
}

func TestStageCasefoldCollisions(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "release")
	_ = os.MkdirAll(src, 0o777)
	_ = os.WriteFile(filepath.Join(src, "straße.mkv"), []byte("one"), 0o666)
	_ = os.WriteFile(filepath.Join(src, "strasse.mkv"), []byte("two"), 0o666)
	stagingRoot := filepath.Join(dir, "staging")
	result := StageCopy(src, stagingRoot, StageOptions{})
	if len(result.Placed) != 0 || !strings.Contains(strings.Join(result.Errors, "\n"), "case-fold") {
		t.Fatalf("result = %+v", result)
	}
	if fileops.Exists(stagingRoot) {
		t.Fatal("staging created")
	}

	// collision with existing file on disk
	dir2 := t.TempDir()
	src2 := filepath.Join(dir2, "show.mkv")
	_ = os.WriteFile(src2, []byte("new"), 0o666)
	staging2 := filepath.Join(dir2, "staging")
	_ = os.MkdirAll(staging2, 0o777)
	existing := filepath.Join(staging2, "SHOW.mkv")
	_ = os.WriteFile(existing, []byte("existing"), 0o666)
	result = StageCopy(src2, staging2, StageOptions{})
	if len(result.Placed) != 0 || !strings.Contains(strings.Join(result.Errors, "\n"), "case-fold") {
		t.Fatalf("result = %+v", result)
	}
}
