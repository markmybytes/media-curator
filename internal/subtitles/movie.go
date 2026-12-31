package subtitles

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/media"
)

// PlaceMovieSubtitles moves staged subtitles beside an organized movie video.
func PlaceMovieSubtitles(stagingRoot, libraryRoot, folderName string, dryRun bool) MappedSubtitleResult {
	if msg := fileops.FolderNameError(folderName); msg != "" {
		return MappedSubtitleResult{Errors: []string{msg}}
	}
	stagingRoot = fileops.Resolve(stagingRoot)
	movieDir := filepath.Join(fileops.Resolve(libraryRoot), folderName)
	if !fileops.IsDir(movieDir) {
		return MappedSubtitleResult{Errors: []string{fmt.Sprintf("Missing movie folder: %s", movieDir)}}
	}
	videos := make([]string, 0)
	for _, entry := range fileops.ListDir(movieDir) {
		if fileops.IsFile(entry) && media.IsVideo(entry) {
			videos = append(videos, entry)
		}
	}
	if len(videos) != 1 {
		detail := "no main video found"
		if len(videos) > 0 {
			detail = fmt.Sprintf("%d videos found", len(videos))
		}
		return MappedSubtitleResult{Errors: []string{fmt.Sprintf("Expected exactly one video, %s", detail)}}
	}
	video := videos[0]
	fileOps, _ := fileops.NewFileOps(dryRun, "move", func(string) {})
	result := MappedSubtitleResult{}
	subtitles := make([]string, 0)
	for _, path := range fileops.WalkFiles(stagingRoot) {
		if media.IsSubtitleCandidate(path) {
			subtitles = append(subtitles, path)
		}
	}
	sort.Strings(subtitles)
	sort.SliceStable(subtitles, func(i, j int) bool {
		relI, _ := fileops.RelativeTo(stagingRoot, subtitles[i])
		relJ, _ := fileops.RelativeTo(stagingRoot, subtitles[j])
		return fileops.UnderSubs(relI) && !fileops.UnderSubs(relJ)
	})
	units, _ := groupUnits(subtitles)
	handled := map[string]bool{}
	claimed := map[string][]string{}
	videoStem := fileops.Stem(filepath.Base(video))
	for _, unit := range units {
		if !PairsWithStem(unit[0], videoStem) {
			continue
		}
		names, notes := normalizedUnitNames(unit, videoStem, nil)
		recordLocaleNotes(&result, video, notes)
		for _, p := range unit {
			handled[p] = true
		}
		key := strings.Join(names, "\x00")
		if previous, ok := claimed[key]; ok {
			recordCollision(&result, video, previous, unit, names[0])
			result.Skipped = append(result.Skipped, unit...)
			continue
		}
		claimed[key] = unit
		placeUnit(fileOps, unit, movieDir, names, &result)
	}
	for _, sub := range subtitles {
		if !handled[sub] {
			result.Unpaired = append(result.Unpaired, sub)
		}
	}
	return result
}
