// Package diff ports media_curator/features/diff.py.
package diff

import (
	"os"
	"path/filepath"
	"sort"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/media"
)

var artworkExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".webp": true,
	".bmp": true, ".gif": true, ".tbn": true,
}

func role(path string) string {
	if media.IsVideo(path) {
		return "video"
	}
	if media.IsSubtitle(path) {
		return "subtitle"
	}
	base := filepath.Base(path)
	i := len(base) - 1
	for i >= 0 && base[i] != '.' {
		i--
	}
	suffix := ""
	if i > 0 && i < len(base)-1 {
		suffix = base[i:]
	}
	switch {
	case suffix == ".nfo":
		return "nfo"
	case artworkExts[suffix]:
		return "artwork"
	}
	return "other"
}

func treeFiles(root string) map[string]string {
	files := map[string]string{}
	for _, path := range fileops.WalkFiles(root) {
		rel, ok := fileops.RelativeTo(root, path)
		if !ok {
			continue
		}
		files[filepath.ToSlash(rel)] = path
	}
	return files
}

// DiffEntry is one file row in a tree diff.
type DiffEntry struct {
	Path   string `json:"path"`
	ASize  *int64 `json:"a_size"`
	BSize  *int64 `json:"b_size"`
	Role   string `json:"role"`
	Status string `json:"status"`
}

// Summary holds per-status counts and main-video counts.
type Summary struct {
	OnlyA      int `json:"only_a"`
	OnlyB      int `json:"only_b"`
	Same       int `json:"same"`
	Diff       int `json:"diff"`
	Total      int `json:"total"`
	MainVideoA int `json:"main_video_a"`
	MainVideoB int `json:"main_video_b"`
}

// Result is the diff payload.
type Result struct {
	ARoot   string      `json:"a_root"`
	BRoot   string      `json:"b_root"`
	Files   []DiffEntry `json:"files"`
	Summary Summary     `json:"summary"`
	Verdict string      `json:"verdict"`
}

func verdict(aMains, bMains map[string]int64) string {
	if len(aMains) == len(bMains) {
		same := true
		for k, v := range aMains {
			if bv, ok := bMains[k]; !ok || bv != v {
				same = false
				break
			}
		}
		// Check keys exactly equal too.
		if same {
			for k := range bMains {
				if _, ok := aMains[k]; !ok {
					same = false
					break
				}
			}
		}
		if same && sameKeys(aMains, bMains) {
			return "duplicate"
		}
	}
	if sameKeys(aMains, bMains) {
		return "different_release"
	}
	if isSuperset(aMains, bMains) {
		return "superset"
	}
	if isSuperset(bMains, aMains) {
		return "subset"
	}
	return "incomparable"
}

func sameKeys(a, b map[string]int64) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func isSuperset(a, b map[string]int64) bool {
	if len(a) <= len(b) {
		return false
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			return false
		}
	}
	return true
}

func sizeOf(path string) *int64 {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	size := info.Size()
	return &size
}

// DiffTrees compares two trees by relative path, byte size and media role.
func DiffTrees(aRoot, bRoot string) Result {
	aFiles := treeFiles(aRoot)
	bFiles := treeFiles(bRoot)

	all := map[string]bool{}
	for k := range aFiles {
		all[k] = true
	}
	for k := range bFiles {
		all[k] = true
	}
	relPaths := make([]string, 0, len(all))
	for k := range all {
		relPaths = append(relPaths, k)
	}
	sort.Strings(relPaths)

	entries := make([]DiffEntry, 0, len(relPaths))
	onlyA, onlyB, same, diffCount := 0, 0, 0, 0
	aMains := map[string]int64{}
	bMains := map[string]int64{}

	for _, rel := range relPaths {
		aPath, hasA := aFiles[rel]
		bPath, hasB := bFiles[rel]
		var aSize, bSize *int64
		if hasA {
			aSize = sizeOf(aPath)
		}
		if hasB {
			bSize = sizeOf(bPath)
		}
		var entryRole string
		if hasA {
			entryRole = role(aPath)
		} else if hasB {
			entryRole = role(bPath)
		} else {
			entryRole = "other"
		}
		var status string
		switch {
		case !hasA:
			status = "only_b"
		case !hasB:
			status = "only_a"
		case aSize != nil && bSize != nil && *aSize == *bSize:
			status = "same"
		default:
			status = "diff"
		}
		switch status {
		case "only_a":
			onlyA++
		case "only_b":
			onlyB++
		case "same":
			same++
		case "diff":
			diffCount++
		}
		if entryRole == "video" {
			if aSize != nil {
				aMains[rel] = *aSize
			}
			if bSize != nil {
				bMains[rel] = *bSize
			}
		}
		entries = append(entries, DiffEntry{
			Path: rel, ASize: aSize, BSize: bSize, Role: entryRole, Status: status,
		})
	}

	return Result{
		ARoot: aRoot,
		BRoot: bRoot,
		Files: entries,
		Summary: Summary{
			OnlyA: onlyA, OnlyB: onlyB, Same: same, Diff: diffCount,
			Total: len(entries), MainVideoA: len(aMains), MainVideoB: len(bMains),
		},
		Verdict: verdict(aMains, bMains),
	}
}
