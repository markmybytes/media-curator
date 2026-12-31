package subtitles

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/mapping"
	"github.com/markmybytes/media-curator/internal/media"
)

// Collision describes two subtitle sources normalizing to one destination name.
type Collision struct {
	Video      string   `json:"video"`
	Sources    []string `json:"sources"`
	Normalized string   `json:"normalized"`
}

// LocaleNote records a locale resolution note for a video.
type LocaleNote struct {
	Video string `json:"video"`
	Note  string `json:"note"`
}

// MappedSubtitleResult is the outcome of subtitle placement.
type MappedSubtitleResult struct {
	Placed              []fileops.Pair `json:"placed"`
	Errors              []string       `json:"errors"`
	Skipped             []string       `json:"skipped"`
	Unpaired            []string       `json:"unpaired"`
	SubtitleCollisions  []Collision    `json:"subtitle_collisions"`
	SubtitleLocaleNotes []LocaleNote   `json:"subtitle_locale_notes"`
}

// PlaceSubtitleOptions mirrors keyword options for episode subtitle placement.
type PlaceSubtitleOptions struct {
	DryRun           bool
	TransferMode     string
	OriginalLanguage *string
}

func groupUnits(paths []string) (units [][]string, lone []string) {
	order := map[string]int{}
	for i, p := range paths {
		order[p] = i
	}
	type groupKey struct {
		parent string
		stem   string
	}
	vobsubGroups := map[groupKey]map[string]string{}
	groupOrder := make([]groupKey, 0)
	for _, path := range paths {
		suffix := strings.ToLower(fileops.PySuffix(filepath.Base(path)))
		if VobSubExtensions[suffix] {
			key := groupKey{parent: filepath.Dir(path), stem: fileops.Casefold(fileops.Stem(path))}
			extMap, ok := vobsubGroups[key]
			if !ok {
				extMap = map[string]string{}
				vobsubGroups[key] = extMap
				groupOrder = append(groupOrder, key)
			}
			extMap[suffix] = path
		} else {
			units = append(units, []string{path})
		}
	}
	for _, key := range groupOrder {
		extMap := vobsubGroups[key]
		hasIdx := extMap[".idx"] != ""
		hasSub := extMap[".sub"] != ""
		if hasIdx && hasSub {
			pair := []string{extMap[".idx"], extMap[".sub"]}
			// sorted by suffix.lower(): .idx < .sub
			units = append(units, pair)
		} else {
			for _, suffix := range []string{".idx", ".sub"} {
				if p, ok := extMap[suffix]; ok {
					lone = append(lone, p)
				}
			}
		}
	}
	sort.SliceStable(units, func(i, j int) bool {
		return minOrder(units[i], order) < minOrder(units[j], order)
	})
	sort.SliceStable(lone, func(i, j int) bool {
		return order[lone[i]] < order[lone[j]]
	})
	return units, lone
}

func minOrder(unit []string, order map[string]int) int {
	min := -1
	for _, p := range unit {
		idx := order[p]
		if min < 0 || idx < min {
			min = idx
		}
	}
	return min
}

func normalizedUnitNames(unit []string, videoStem string, originalLanguage *string) ([]string, []string) {
	names := make([]string, 0, len(unit))
	var notes []string
	for i, path := range unit {
		name, n := NormalizedSubtitleNameWithNotes(path, videoStem, originalLanguage)
		names = append(names, name)
		if i == 0 {
			notes = n
		}
	}
	return names, notes
}

func recordLocaleNotes(result *MappedSubtitleResult, video string, notes []string) {
	for _, note := range notes {
		entry := LocaleNote{Video: video, Note: note}
		found := false
		for _, existing := range result.SubtitleLocaleNotes {
			if existing == entry {
				found = true
				break
			}
		}
		if !found {
			result.SubtitleLocaleNotes = append(result.SubtitleLocaleNotes, entry)
		}
	}
}

func recordCollision(result *MappedSubtitleResult, video string, previous []string, current []string, normalized string) {
	for i := range result.SubtitleCollisions {
		entry := &result.SubtitleCollisions[i]
		if entry.Video == video && entry.Normalized == normalized {
			entry.Sources = append(entry.Sources, current...)
			return
		}
	}
	sources := append([]string{}, previous...)
	sources = append(sources, current...)
	result.SubtitleCollisions = append(result.SubtitleCollisions, Collision{
		Video: video, Sources: sources, Normalized: normalized,
	})
}

func placeUnit(fileOps *fileops.FileOps, unit []string, destinationDir string, names []string, result *MappedSubtitleResult) {
	destinations := make([]string, len(unit))
	for i, name := range names {
		destinations[i] = filepath.Join(destinationDir, name)
	}
	for i, src := range unit {
		dest := destinations[i]
		if fileops.Exists(dest) && !fileops.SameFile(src, dest) {
			result.Errors = append(result.Errors, fmt.Sprintf("Subtitle destination conflict: %s", dest))
			return
		}
	}
	existing := make([]string, 0)
	for i, src := range unit {
		dest := destinations[i]
		if fileops.Exists(dest) && fileops.SameFile(src, dest) {
			existing = append(existing, dest)
		}
	}
	if len(existing) > 0 {
		result.Skipped = append(result.Skipped, existing...)
		return
	}
	for i, src := range unit {
		dest := destinations[i]
		if err := fileOps.MoveFile(src, dest); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %s", filepath.Base(src), err.Error()))
			return
		}
		result.Placed = append(result.Placed, fileops.Pair{Source: src, Destination: dest})
	}
}

// PlaceEpisodeSubtitles places subtitles beside one source video stem.
func PlaceEpisodeSubtitles(sourceVideo, destinationVideo string, opts PlaceSubtitleOptions) MappedSubtitleResult {
	mode := opts.TransferMode
	if mode == "" {
		mode = "move"
	}
	fileOps, _ := fileops.NewFileOps(opts.DryRun, mode, func(string) {})
	result := MappedSubtitleResult{}
	if !fileops.IsDir(filepath.Dir(sourceVideo)) {
		return result
	}
	parent := filepath.Dir(sourceVideo)
	candidates := make([]string, 0)
	for _, entry := range fileops.ListDir(parent) {
		if fileops.IsFile(entry) && media.IsSubtitleCandidate(entry) {
			candidates = append(candidates, entry)
		}
	}
	sort.Strings(candidates)
	// Python sorted(Path) compares full paths; same directory prefix => filename order.
	units, lone := groupUnits(candidates)
	result.Unpaired = append(result.Unpaired, lone...)
	claimed := map[string][]string{}
	videoStem := fileops.Stem(filepath.Base(sourceVideo))
	for _, unit := range units {
		if !PairsWithStem(unit[0], videoStem) {
			continue
		}
		names, notes := normalizedUnitNames(unit, videoStem, opts.OriginalLanguage)
		recordLocaleNotes(&result, destinationVideo, notes)
		key := strings.Join(names, "\x00")
		if previous, ok := claimed[key]; ok {
			recordCollision(&result, destinationVideo, previous, unit, names[0])
			result.Skipped = append(result.Skipped, unit...)
			continue
		}
		claimed[key] = unit
		placeUnit(fileOps, unit, filepath.Dir(destinationVideo), names, &result)
	}
	return result
}

// PlaceStagedSubtitles moves staged subtitles beside their mapped videos.
func PlaceStagedSubtitles(stagingRoot, candidateRoot string, episodeMap *mapping.EpisodeMap, dryRun bool) MappedSubtitleResult {
	fileOps, _ := fileops.NewFileOps(dryRun, "move", func(string) {})
	result := MappedSubtitleResult{}
	subtitles := make([]string, 0)
	for _, path := range fileops.WalkFiles(stagingRoot) {
		if media.IsSubtitleCandidate(path) {
			subtitles = append(subtitles, path)
		}
	}
	sort.Strings(subtitles)
	// stable sort: under-subs copies first (key=not under_subs; False < True)
	sort.SliceStable(subtitles, func(i, j int) bool {
		relI, _ := fileops.RelativeTo(stagingRoot, subtitles[i])
		relJ, _ := fileops.RelativeTo(stagingRoot, subtitles[j])
		return fileops.UnderSubs(relI) && !fileops.UnderSubs(relJ)
	})
	units, _ := groupUnits(subtitles)
	handled := map[string]bool{}
	claimed := map[string][]string{}
	seriesDirName, err := mapping.SeriesDirectoryName(episodeMap.Series)
	if err != nil {
		result.Errors = append(result.Errors, err.Error())
		return result
	}
	seriesDir := filepath.Join(candidateRoot, seriesDirName)
	originalLanguage := episodeMap.Series.OriginalLanguage
	if originalLanguage != nil && *originalLanguage == "" {
		originalLanguage = nil
	}
	for _, episode := range episodeMap.Episodes {
		sourceVideo := filepath.Join(stagingRoot, filepath.FromSlash(episode.File))
		destinationVideo := filepath.Join(seriesDir, fmt.Sprintf("Season %02d", episode.Season), filepath.Base(sourceVideo))
		for _, unit := range units {
			anyHandled := false
			for _, p := range unit {
				if handled[p] {
					anyHandled = true
					break
				}
			}
			if anyHandled {
				continue
			}
			if !PairsWithStem(unit[0], fileops.Stem(filepath.Base(sourceVideo))) {
				continue
			}
			names, notes := normalizedUnitNames(unit, fileops.Stem(filepath.Base(sourceVideo)), originalLanguage)
			recordLocaleNotes(&result, destinationVideo, notes)
			key := destinationVideo + "\x00" + strings.Join(names, "\x00")
			for _, p := range unit {
				handled[p] = true
			}
			if previous, ok := claimed[key]; ok {
				recordCollision(&result, destinationVideo, previous, unit, names[0])
				result.Skipped = append(result.Skipped, unit...)
				continue
			}
			claimed[key] = unit
			placeUnit(fileOps, unit, filepath.Dir(destinationVideo), names, &result)
		}
	}
	for _, sub := range subtitles {
		if !handled[sub] {
			result.Unpaired = append(result.Unpaired, sub)
		}
	}
	return result
}
