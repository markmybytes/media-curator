// Package fileops ports media_curator/core/fileops.py and the shared path
// helpers used across the filesystem pipeline.
package fileops

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/markmybytes/media-curator/internal/output"
)

const (
	SUBS_DIR  = "subs"
	EXTRA_DIR = "EXTRA"
)

// Pair is a (source, destination) path pair.
type Pair struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
}

var ArtworkStems = map[string]bool{
	"poster": true, "fanart": true, "backdrop": true, "logo": true,
	"clearlogo": true, "folder": true, "thumb": true,
}

var ImageSuffixes = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".webp": true,
}

// IsArtwork mirrors replace._is_artwork / organize.movie.is_artwork.
func IsArtwork(path string) bool {
	base := filepath.Base(path)
	return ArtworkStems[strings.ToLower(Stem(base))] && ImageSuffixes[strings.ToLower(PySuffix(base))]
}

// PySuffix mirrors pathlib.PurePath.suffix.
func PySuffix(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i > 0 && i < len(name)-1 {
		return name[i:]
	}
	return ""
}

// Stem mirrors pathlib.PurePath.stem for a path or bare name.
func Stem(p string) string {
	base := filepath.Base(p)
	suf := PySuffix(base)
	if suf == "" {
		return base
	}
	return base[:len(base)-len(suf)]
}

// WithSuffix mirrors pathlib.PurePath.with_suffix.
func WithSuffix(p, suffix string) string {
	base := filepath.Base(p)
	stem := Stem(base)
	return filepath.Join(filepath.Dir(p), stem+suffix)
}

// Casefold approximates Python str.casefold for the ASCII filename space plus
// the German sharp s. Full Unicode case folding is not implemented (no new
// dependency allowed).
func Casefold(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		switch r {
		case 'ß', 'ẞ':
			sb.WriteString("ss")
		default:
			sb.WriteRune(unicode.ToLower(r))
		}
	}
	return sb.String()
}

// Resolve mirrors Path.resolve(): absolute path with symlinks evaluated when
// the path exists, otherwise the plain absolute path. On Windows EvalSymlinks
// rewrites case and 8.3 short names even when no link exists, so only evaluate
// when a path component is actually a symlink.
func Resolve(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if _, err := os.Lstat(abs); err != nil {
		return abs
	}
	if !hasSymlinkComponent(abs) {
		return abs
	}
	if evaluated, err := filepath.EvalSymlinks(abs); err == nil {
		return evaluated
	}
	return abs
}

func hasSymlinkComponent(path string) bool {
	current := path
	for {
		info, err := os.Lstat(current)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false
		}
		current = parent
	}
}

// Abs mirrors Path.absolute() (no symlink evaluation).
func Abs(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}

func Exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func IsFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

func IsDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func IsSymlink(p string) bool {
	info, err := os.Lstat(p)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func SameFile(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ai, bi)
}

// RelativeTo mirrors Path.relative_to; returns false when path is not under root.
func RelativeTo(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

func IsRelativeTo(root, path string) bool {
	_, ok := RelativeTo(root, path)
	return ok
}

// WalkEntries returns every entry under root (files, dirs, symlinks), without
// following symlinked directories, sorted like Python's sorted(rglob("*")).
func WalkEntries(root string) []string {
	var entries []string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == root {
			return nil
		}
		entries = append(entries, path)
		return nil
	})
	sortPaths(entries)
	return entries
}

// WalkFiles returns only files under root in sorted order.
func WalkFiles(root string) []string {
	var files []string
	for _, p := range WalkEntries(root) {
		if IsFile(p) {
			files = append(files, p)
		}
	}
	return files
}

func sortPaths(paths []string) {
	sort.SliceStable(paths, func(i, j int) bool {
		return filepath.ToSlash(paths[i]) < filepath.ToSlash(paths[j])
	})
}

// SortPaths sorts in place the way Python sorted(Path, ...) orders paths.
func SortPaths(paths []string) {
	sortPaths(paths)
}

// ListDir returns directory entries (full paths) sorted.
func ListDir(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, filepath.Join(dir, e.Name()))
	}
	sortPaths(out)
	return out
}

// UnderSubs reports whether a source-relative path sits inside a subs directory.
func UnderSubs(relative string) bool {
	parts := strings.FieldsFunc(filepath.ToSlash(relative), func(r rune) bool { return r == '/' })
	if len(parts) <= 1 {
		return false
	}
	for _, part := range parts[:len(parts)-1] {
		if strings.ToLower(part) == SUBS_DIR {
			return true
		}
	}
	return false
}

var deviceNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// FolderNameError returns the Python error text when name is not one safe path
// component, or "" when valid.
func FolderNameError(name string) string {
	invalid := func() string { return fmt.Sprintf("Invalid movie folder name: %s", output.Repr(name)) }
	if strings.TrimSpace(name) == "" || name == "." || name == ".." {
		return invalid()
	}
	if name != strings.TrimRight(name, " .") {
		return invalid()
	}
	first := strings.SplitN(name, ".", 2)[0]
	if deviceNames[strings.ToUpper(first)] {
		return invalid()
	}
	if strings.ContainsRune(name, '\x00') || strings.ContainsAny(name, `<>:"|?*/\`) {
		return invalid()
	}
	return ""
}

// ExistingDestination returns an existing path matching destination case-folded.
func ExistingDestination(destination string) string {
	if Exists(destination) {
		return destination
	}
	parent := filepath.Dir(destination)
	if !IsDir(parent) {
		return ""
	}
	folded := Casefold(filepath.Base(destination))
	for _, entry := range ListDir(parent) {
		if Casefold(filepath.Base(entry)) == folded {
			return entry
		}
	}
	return ""
}
