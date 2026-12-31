// Package staging ports media_curator/features/staging.py.
package staging

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/job"
)

const PART_SUFFIX = ".part"

// IsPartFile reports whether path is a staging temporary part file.
func IsPartFile(path string) bool {
	return strings.HasSuffix(filepath.Base(path), PART_SUFFIX)
}

// PartFileBlockError explains why a leftover *.part blocks organize.
func PartFileBlockError(relative string) string {
	name := filepath.ToSlash(relative)
	return fmt.Sprintf(
		"Partial staging file blocks organize: %s. Treated as an interrupted "+
			"staging transfer; inspect it, then delete it or rename it explicitly if it is "+
			"a legitimately named file.",
		name,
	)
}

// StageResult is the outcome of a staging copy.
type StageResult struct {
	Placed  []fileops.Pair `json:"placed"`
	Skipped []fileops.Pair `json:"skipped"`
	Errors  []string       `json:"errors"`
}

// StageOptions mirrors stage_copy keyword arguments.
type StageOptions struct {
	DryRun  bool
	JobPath string
}

func existingAncestor(path string) string {
	current := path
	for !fileops.Exists(current) {
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	return current
}

func collisionErrors(pairs []fileops.Pair, dstRoot string) []string {
	var errors []string
	seen := map[string]string{}
	for _, pair := range pairs {
		dst := pair.Destination
		key := fileops.Casefold(dst)
		if previous, ok := seen[key]; ok {
			errors = append(errors, fmt.Sprintf("Destination case-fold collision: %s and %s", previous, dst))
		} else {
			seen[key] = dst
		}
	}
	if fileops.Exists(dstRoot) {
		existing := map[string]string{}
		for _, path := range fileops.WalkFiles(dstRoot) {
			existing[fileops.Casefold(path)] = path
		}
		for _, pair := range pairs {
			dst := pair.Destination
			if existingPath, ok := existing[fileops.Casefold(dst)]; ok && existingPath != dst {
				errors = append(errors, fmt.Sprintf("Destination case-fold collision with existing file: %s vs %s", dst, existingPath))
			}
		}
	}
	return errors
}

// StageCopy copies source into stagingRoot with atomic .part renames.
func StageCopy(source, stagingRoot string, opts StageOptions) StageResult {
	result := StageResult{}
	srcRoot := source
	dstRoot := stagingRoot

	if fileops.IsSymlink(srcRoot) {
		result.Errors = append(result.Errors, fmt.Sprintf("Symlink source not staged: %s", srcRoot))
		return result
	}
	if !fileops.Exists(srcRoot) {
		result.Errors = append(result.Errors, fmt.Sprintf("Source not found: %s", srcRoot))
		return result
	}

	var pairs []fileops.Pair
	if fileops.IsDir(srcRoot) {
		for _, path := range fileops.WalkEntries(srcRoot) {
			if fileops.IsSymlink(path) {
				result.Errors = append(result.Errors, fmt.Sprintf("Symlink not staged: %s", path))
				continue
			}
			if fileops.IsFile(path) {
				rel, ok := fileops.RelativeTo(srcRoot, path)
				if !ok {
					continue
				}
				pairs = append(pairs, fileops.Pair{Source: path, Destination: filepath.Join(dstRoot, rel)})
			}
		}
	} else {
		pairs = []fileops.Pair{{Source: srcRoot, Destination: filepath.Join(dstRoot, filepath.Base(srcRoot))}}
	}

	collisions := collisionErrors(pairs, dstRoot)
	if len(collisions) > 0 {
		result.Errors = append(result.Errors, collisions...)
		return result
	}

	var toCopy []fileops.Pair
	for _, pair := range pairs {
		if fileops.Exists(pair.Destination) {
			srcInfo, srcErr := os.Stat(pair.Source)
			dstInfo, dstErr := os.Stat(pair.Destination)
			if srcErr != nil || dstErr != nil {
				continue
			}
			if srcInfo.Size() == dstInfo.Size() {
				result.Skipped = append(result.Skipped, pair)
			} else {
				result.Errors = append(result.Errors, fmt.Sprintf(
					"Destination exists with different size: %s (source %d, destination %d)",
					pair.Destination, srcInfo.Size(), dstInfo.Size()))
			}
			continue
		}
		toCopy = append(toCopy, pair)
	}

	if len(toCopy) > 0 {
		var total int64
		for _, pair := range toCopy {
			info, err := os.Stat(pair.Source)
			if err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("Failed to copy %s -> %s: %s", pair.Source, pair.Destination, err.Error()))
				continue
			}
			total += info.Size()
		}
		free, err := fileops.DiskFree(existingAncestor(dstRoot))
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("Failed to copy %s -> %s: %s", srcRoot, dstRoot, err.Error()))
			return result
		}
		if free < total {
			result.Errors = append(result.Errors, fmt.Sprintf("Insufficient disk space at %s: need %d bytes, %d free", dstRoot, total, free))
			return result
		}
	}

	for _, pair := range toCopy {
		src, dst := pair.Source, pair.Destination
		part := filepath.Join(filepath.Dir(dst), filepath.Base(dst)+PART_SUFFIX)
		failed := false
		if !opts.DryRun {
			if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("Failed to copy %s -> %s: %s", src, dst, err.Error()))
				failed = true
			} else {
				_ = os.Remove(part)
				if err := fileops.Copy2(src, part); err != nil {
					_ = os.Remove(part)
					result.Errors = append(result.Errors, fmt.Sprintf("Failed to copy %s -> %s: %s", src, dst, err.Error()))
					failed = true
				} else if err := os.Rename(part, dst); err != nil {
					_ = os.Remove(part)
					result.Errors = append(result.Errors, fmt.Sprintf("Failed to copy %s -> %s: %s", src, dst, err.Error()))
					failed = true
				}
			}
		}
		if !failed {
			result.Placed = append(result.Placed, pair)
		}
	}

	if opts.JobPath != "" && !opts.DryRun && len(result.Errors) == 0 {
		if _, err := job.SetStage(opts.JobPath, "stage"); err != nil {
			result.Errors = append(result.Errors, err.Error())
		} else if _, err := job.Update(opts.JobPath, job.Field{Key: "source_path", Value: srcRoot}); err != nil {
			result.Errors = append(result.Errors, err.Error())
		}
	}
	return result
}

// sortStrings is local helper to avoid unused import if needed.
var _ = sort.Strings
