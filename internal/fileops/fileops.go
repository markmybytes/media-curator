package fileops

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// FileOps ports media_curator/core/fileops.py: dry-run aware file operations.
type FileOps struct {
	DryRun       bool
	TransferMode string
	Logger       func(string)
	ensured      map[string]bool
}

// NewFileOps validates transferMode like FileOps.__init__.
func NewFileOps(dryRun bool, transferMode string, logger func(string)) (*FileOps, error) {
	if transferMode != "move" && transferMode != "hardlink" && transferMode != "copy" {
		return nil, fmt.Errorf("Unsupported transfer mode: %s", transferMode)
	}
	if logger == nil {
		logger = func(line string) { fmt.Println(line) }
	}
	return &FileOps{
		DryRun:       dryRun,
		TransferMode: transferMode,
		Logger:       logger,
		ensured:      map[string]bool{},
	}, nil
}

func (f *FileOps) log(line string) {
	if f.Logger != nil {
		f.Logger(line)
	}
}

func norm(p string) string {
	return Resolve(p)
}

// EnsureDir creates p (and parents) unless dry-run.
func (f *FileOps) EnsureDir(p string) error {
	n := norm(p)
	if f.ensured[n] {
		return nil
	}
	if Exists(n) {
		f.ensured[n] = true
		return nil
	}
	f.log(fmt.Sprintf("[MKDIR] %s", n))
	if !f.DryRun {
		if err := os.MkdirAll(n, 0o777); err != nil {
			return err
		}
	}
	f.ensured[n] = true
	return nil
}

// EnsureParent ensures the parent directory of p exists.
func (f *FileOps) EnsureParent(p string) error {
	return f.EnsureDir(filepath.Dir(norm(p)))
}

// MoveFile places src at dst using the configured transfer mode.
func (f *FileOps) MoveFile(src, dst string) error {
	source, destination := norm(src), norm(dst)
	if source == destination {
		f.log(fmt.Sprintf("[SKIP] Already at dest: %s", src))
		return nil
	}
	if err := f.EnsureParent(destination); err != nil {
		return err
	}
	if Exists(destination) {
		f.log(fmt.Sprintf("[SKIP] Exists: %s", dst))
		return nil
	}

	switch f.TransferMode {
	case "hardlink":
		f.log(fmt.Sprintf("[HARDLINK] %s -> %s", src, dst))
		if !f.DryRun {
			return os.Link(source, destination)
		}
		return nil
	case "copy":
		info, err := os.Stat(source)
		if err != nil {
			return err
		}
		needed := info.Size()
		anchor := filepath.Dir(destination)
		for !Exists(anchor) {
			parent := filepath.Dir(anchor)
			if parent == anchor {
				break
			}
			anchor = parent
		}
		free, err := DiskFree(anchor)
		if err != nil {
			return err
		}
		if free < needed {
			return fmt.Errorf("Insufficient disk space for copy %s -> %s: need %d bytes, %d free", src, dst, needed, free)
		}
		f.log(fmt.Sprintf("[COPY] %s -> %s", src, dst))
		if !f.DryRun {
			if err := Copy2(source, destination); err != nil {
				return err
			}
			srcInfo, _ := os.Stat(source)
			dstInfo, _ := os.Stat(destination)
			if srcInfo != nil && dstInfo != nil && dstInfo.Size() != srcInfo.Size() {
				_ = os.Remove(destination)
				return fmt.Errorf("Copy size mismatch: %s -> %s", src, dst)
			}
		}
		return nil
	}

	f.log(fmt.Sprintf("[MOVE] %s -> %s", src, dst))
	if !f.DryRun {
		return MovePath(source, destination)
	}
	return nil
}

// RenameFile renames src to dst in the same directory or cross-directory.
func (f *FileOps) RenameFile(src, dst string) error {
	s, d := norm(src), norm(dst)
	if s == d {
		return nil
	}
	if err := f.EnsureParent(d); err != nil {
		return err
	}
	if Exists(d) {
		f.log(fmt.Sprintf("[SKIP] Exists: %s", dst))
		return nil
	}
	f.log(fmt.Sprintf("[RENAME] %s -> %s", filepath.Base(src), filepath.Base(dst)))
	if !f.DryRun {
		return os.Rename(src, dst)
	}
	return nil
}

// RemoveFile deletes path when it exists.
func (f *FileOps) RemoveFile(path, label string) error {
	if label == "" {
		label = "[REMOVE]"
	}
	p := norm(path)
	if !Exists(p) {
		f.log(fmt.Sprintf("[SKIP] Not found: %s", path))
		return nil
	}
	f.log(fmt.Sprintf("%s %s", label, path))
	if !f.DryRun {
		return os.Remove(p)
	}
	return nil
}

// WriteTextIfAbsent writes UTF-8 content when path does not exist.
func (f *FileOps) WriteTextIfAbsent(path, content, label string) error {
	if label == "" {
		label = "[WRITE]"
	}
	if err := f.EnsureParent(path); err != nil {
		return err
	}
	if Exists(path) {
		f.log(fmt.Sprintf("[SKIP] Exists: %s", path))
		return nil
	}
	f.log(fmt.Sprintf("%s %s", label, path))
	if !f.DryRun {
		if err := os.MkdirAll(filepath.Dir(norm(path)), 0o777); err != nil {
			return err
		}
		return os.WriteFile(path, []byte(content), 0o666)
	}
	return nil
}

// RemoveDirIfEmpty removes dir_path only when it has no entries.
func (f *FileOps) RemoveDirIfEmpty(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	if len(entries) > 0 {
		return nil
	}
	n := norm(dir)
	f.log(fmt.Sprintf("[RMDIR] %s", n))
	if !f.DryRun {
		if err := os.Remove(n); err != nil {
			return err
		}
	}
	delete(f.ensured, n)
	return nil
}

// MoveTreeMerge moves src_dir tree into dst_dir, merging directories.
func (f *FileOps) MoveTreeMerge(srcDir, dstDir string) error {
	if err := f.EnsureDir(dstDir); err != nil {
		return err
	}
	err := filepath.WalkDir(srcDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == srcDir {
			return nil
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return f.EnsureDir(target)
		}
		return f.MoveFile(path, target)
	})
	if err != nil {
		return err
	}
	return f.RemoveDirIfEmpty(srcDir)
}

// MoveDirContentsTo moves all contents of src_dir into dst_dir.
func (f *FileOps) MoveDirContentsTo(srcDir, dstDir string) error {
	if err := f.EnsureDir(dstDir); err != nil {
		return err
	}
	for _, e := range ListDir(srcDir) {
		t := filepath.Join(dstDir, filepath.Base(e))
		if IsDir(e) {
			if err := f.MoveTreeMerge(e, t); err != nil {
				return err
			}
		} else if err := f.MoveFile(e, t); err != nil {
			return err
		}
	}
	return f.RemoveDirIfEmpty(srcDir)
}

// MoveDirAtomic moves src_dir to dst_dir atomically, merging when dst exists.
func (f *FileOps) MoveDirAtomic(srcDir, dstDir string) error {
	s, d := norm(srcDir), norm(dstDir)
	if s == d {
		f.log(fmt.Sprintf("[SKIP] Already at dest: %s", srcDir))
		return nil
	}
	if !Exists(d) {
		if err := f.EnsureParent(d); err != nil {
			return err
		}
		f.log(fmt.Sprintf("[MOVE-DIR] %s -> %s", srcDir, dstDir))
		if !f.DryRun {
			if err := MovePath(srcDir, d); err != nil {
				return err
			}
		}
		f.ensured[d] = true
		return nil
	}
	f.log(fmt.Sprintf("[MERGE-DIR] %s -> %s", srcDir, dstDir))
	return f.MoveTreeMerge(srcDir, dstDir)
}

// Copy2 copies src to dst preserving mode and timestamps like shutil.copy2.
func Copy2(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = os.Chmod(dst, info.Mode().Perm())
	_ = os.Chtimes(dst, time.Now(), info.ModTime())
	return nil
}

// MovePath moves a file or directory, falling back to copy+remove across devices.
func MovePath(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if info, err := os.Stat(src); err == nil && info.IsDir() {
		return errRenameDirFailed
	}
	if err := Copy2(src, dst); err != nil {
		return err
	}
	return os.Remove(src)
}

var errRenameDirFailed = fmt.Errorf("rename failed")
