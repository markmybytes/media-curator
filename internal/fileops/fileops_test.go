package fileops

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newOps(t *testing.T, dry bool, mode string) *FileOps {
	t.Helper()
	ops, err := NewFileOps(dry, mode, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	return ops
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
		t.Fatal(err)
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

func TestEnsureDir(t *testing.T) {
	dir := t.TempDir()
	ops := newOps(t, false, "move")
	newDir := filepath.Join(dir, "test_dir")
	if err := ops.EnsureDir(newDir); err != nil {
		t.Fatal(err)
	}
	if !IsDir(newDir) {
		t.Fatal("not created")
	}
	nested := filepath.Join(dir, "a", "b", "c")
	if err := ops.EnsureDir(nested); err != nil {
		t.Fatal(err)
	}
	if !IsDir(nested) {
		t.Fatal("nested not created")
	}
	dry := newOps(t, true, "move")
	dryDir := filepath.Join(dir, "dry")
	if err := dry.EnsureDir(dryDir); err != nil {
		t.Fatal(err)
	}
	if Exists(dryDir) {
		t.Fatal("dry run created dir")
	}
	if err := ops.EnsureDir(newDir); err != nil {
		t.Fatal(err)
	}
}

func TestMoveFile(t *testing.T) {
	dir := t.TempDir()
	ops := newOps(t, false, "move")
	src := filepath.Join(dir, "source.txt")
	dst := filepath.Join(dir, "dest.txt")
	write(t, src, "content")
	if err := ops.MoveFile(src, dst); err != nil {
		t.Fatal(err)
	}
	if Exists(src) || !Exists(dst) || read(t, dst) != "content" {
		t.Fatal("move failed")
	}

	// creates parent
	src2 := filepath.Join(dir, "source2.txt")
	dst2 := filepath.Join(dir, "subdir", "dest.txt")
	write(t, src2, "content")
	if err := ops.MoveFile(src2, dst2); err != nil {
		t.Fatal(err)
	}
	if !Exists(dst2) {
		t.Fatal("parent not created")
	}

	// dry run
	src3 := filepath.Join(dir, "src3.txt")
	dst3 := filepath.Join(dir, "dst3.txt")
	write(t, src3, "content")
	dry := newOps(t, true, "move")
	if err := dry.MoveFile(src3, dst3); err != nil {
		t.Fatal(err)
	}
	if !Exists(src3) || Exists(dst3) {
		t.Fatal("dry run moved")
	}

	// skip existing
	src4 := filepath.Join(dir, "src4.txt")
	dst4 := filepath.Join(dir, "dst4.txt")
	write(t, src4, "source content")
	write(t, dst4, "dest content")
	if err := ops.MoveFile(src4, dst4); err != nil {
		t.Fatal(err)
	}
	if !Exists(src4) || read(t, dst4) != "dest content" {
		t.Fatal("overwrote destination")
	}

	// same path
	same := filepath.Join(dir, "file.txt")
	write(t, same, "content")
	if err := ops.MoveFile(same, same); err != nil {
		t.Fatal(err)
	}
	if !Exists(same) {
		t.Fatal("same path move failed")
	}
}

func TestRenameFile(t *testing.T) {
	dir := t.TempDir()
	ops := newOps(t, false, "move")
	src := filepath.Join(dir, "old_name.txt")
	dst := filepath.Join(dir, "new_name.txt")
	write(t, src, "content")
	if err := ops.RenameFile(src, dst); err != nil {
		t.Fatal(err)
	}
	if Exists(src) || read(t, dst) != "content" {
		t.Fatal("rename failed")
	}
	dry := newOps(t, true, "move")
	src2 := filepath.Join(dir, "a.txt")
	dst2 := filepath.Join(dir, "b.txt")
	write(t, src2, "content")
	if err := dry.RenameFile(src2, dst2); err != nil {
		t.Fatal(err)
	}
	if !Exists(src2) || Exists(dst2) {
		t.Fatal("dry run renamed")
	}
}

func TestWriteTextIfAbsent(t *testing.T) {
	dir := t.TempDir()
	ops := newOps(t, false, "move")
	file := filepath.Join(dir, "new_file.txt")
	if err := ops.WriteTextIfAbsent(file, "content", ""); err != nil {
		t.Fatal(err)
	}
	if read(t, file) != "content" {
		t.Fatal("write failed")
	}
	existing := filepath.Join(dir, "existing.txt")
	write(t, existing, "original")
	if err := ops.WriteTextIfAbsent(existing, "new content", ""); err != nil {
		t.Fatal(err)
	}
	if read(t, existing) != "original" {
		t.Fatal("overwrote existing")
	}
	dry := newOps(t, true, "move")
	dryFile := filepath.Join(dir, "dry.txt")
	if err := dry.WriteTextIfAbsent(dryFile, "content", ""); err != nil {
		t.Fatal(err)
	}
	if Exists(dryFile) {
		t.Fatal("dry run wrote")
	}
}

func TestRemoveDirIfEmpty(t *testing.T) {
	dir := t.TempDir()
	ops := newOps(t, false, "move")
	empty := filepath.Join(dir, "empty")
	_ = os.Mkdir(empty, 0o777)
	if err := ops.RemoveDirIfEmpty(empty); err != nil {
		t.Fatal(err)
	}
	if Exists(empty) {
		t.Fatal("empty dir kept")
	}
	nonEmpty := filepath.Join(dir, "not_empty")
	_ = os.Mkdir(nonEmpty, 0o777)
	write(t, filepath.Join(nonEmpty, "file.txt"), "")
	if err := ops.RemoveDirIfEmpty(nonEmpty); err != nil {
		t.Fatal(err)
	}
	if !Exists(nonEmpty) {
		t.Fatal("non-empty dir removed")
	}
	dry := newOps(t, true, "move")
	empty2 := filepath.Join(dir, "empty2")
	_ = os.Mkdir(empty2, 0o777)
	if err := dry.RemoveDirIfEmpty(empty2); err != nil {
		t.Fatal(err)
	}
	if !Exists(empty2) {
		t.Fatal("dry run removed dir")
	}
}

func TestTransferModes(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.mkv")
	destination := filepath.Join(dir, "library", "source.mkv")
	write(t, source, "media")
	hardlink := newOps(t, false, "hardlink")
	if err := hardlink.MoveFile(source, destination); err != nil {
		t.Fatal(err)
	}
	if !SameFile(source, destination) {
		t.Fatal("hardlink not samefile")
	}

	source2 := filepath.Join(dir, "source2.mkv")
	destination2 := filepath.Join(dir, "library2", "source2.mkv")
	write(t, source2, "media")
	copyOps := newOps(t, false, "copy")
	if err := copyOps.MoveFile(source2, destination2); err != nil {
		t.Fatal(err)
	}
	if !Exists(source2) || read(t, destination2) != "media" || SameFile(source2, destination2) {
		t.Fatal("copy wrong")
	}

	source3 := filepath.Join(dir, "source3.mkv")
	destination3 := filepath.Join(dir, "library3", "source3.mkv")
	write(t, source3, "media")
	dry := newOps(t, true, "hardlink")
	if err := dry.MoveFile(source3, destination3); err != nil {
		t.Fatal(err)
	}
	if !Exists(source3) || Exists(destination3) {
		t.Fatal("hardlink dry run created")
	}
}

func TestCopySpaceCheck(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.mkv")
	destination := filepath.Join(dir, "library", "source.mkv")
	write(t, source, strings.Repeat("x", 50))
	original := DiskFree
	defer func() { DiskFree = original }()
	DiskFree = func(string) (int64, error) { return 5, nil }
	ops := newOps(t, false, "copy")
	err := ops.MoveFile(source, destination)
	if err == nil || !strings.Contains(err.Error(), "disk space") {
		t.Fatalf("err = %v", err)
	}
	if !Exists(source) || Exists(destination) {
		t.Fatal("files changed on refusal")
	}

	DiskFree = func(string) (int64, error) { return 1000, nil }
	if err := ops.MoveFile(source, destination); err != nil {
		t.Fatal(err)
	}
	if read(t, destination) != strings.Repeat("x", 50) {
		t.Fatal("copy content wrong")
	}

	// move mode does not check free space
	source2 := filepath.Join(dir, "s2.mkv")
	dest2 := filepath.Join(dir, "d2.mkv")
	write(t, source2, strings.Repeat("y", 50))
	DiskFree = func(string) (int64, error) { return 0, nil }
	moveOps := newOps(t, false, "move")
	if err := moveOps.MoveFile(source2, dest2); err != nil {
		t.Fatal(err)
	}
	if !Exists(dest2) || Exists(source2) {
		t.Fatal("move mode failed")
	}
}

func TestUnsupportedTransferMode(t *testing.T) {
	if _, err := NewFileOps(false, "bogus", nil); err == nil {
		t.Fatal("expected error")
	} else if !strings.Contains(err.Error(), "Unsupported transfer mode: bogus") {
		t.Fatalf("err = %v", err)
	}
}

var _ = errors.New
