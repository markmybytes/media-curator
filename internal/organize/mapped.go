package organize

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/markmybytes/media-curator/internal/classification"
	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/mapping"
	"github.com/markmybytes/media-curator/internal/media"
	"github.com/markmybytes/media-curator/internal/nfo"
	"github.com/markmybytes/media-curator/internal/subtitles"
)

// PlaceEpisodeSubtitlesFunc is a test hook for place_episode_subtitles.
var PlaceEpisodeSubtitlesFunc = subtitles.PlaceEpisodeSubtitles

// MappedOrganizeResult is the result of mapping-aware media placement.
type MappedOrganizeResult struct {
	FilesPlaced         []fileops.Pair                 `json:"files_placed"`
	Subtitles           subtitles.MappedSubtitleResult `json:"subtitles"`
	NFOs                nfo.MappedNFOResult            `json:"nfos"`
	Errors              []string                       `json:"errors"`
	Extras              []fileops.Pair                 `json:"extras"`
	SeriesRoot          *string                        `json:"series_root"`
	AlreadyPlaced       []fileops.Pair                 `json:"already_placed"`
	SubtitleStates      []SubtitleStateEntry           `json:"subtitle_states"`
	SubtitleCollisions  []subtitles.Collision          `json:"subtitle_collisions"`
	SubtitleLocaleNotes []subtitles.LocaleNote         `json:"subtitle_locale_notes"`
}

// MappedSeriesOptions configures organize_mapped_series.
type MappedSeriesOptions struct {
	DryRun         bool
	TransferMode   string
	ForceNFO       bool
	GenerateNFO    bool
	PlaceSubtitles bool
}

// NewMappedSeriesOptions returns Python's defaults.
func NewMappedSeriesOptions() MappedSeriesOptions {
	return MappedSeriesOptions{
		TransferMode:   "move",
		GenerateNFO:    true,
		PlaceSubtitles: true,
	}
}

type placedEpisode struct {
	source      string
	destination string
	episode     mapping.EpisodeMapping
}

func unmappedVideoErrors(sourceRoot string, episodeMap *mapping.EpisodeMap) []string {
	mapped := map[string]bool{}
	for _, episode := range episodeMap.Episodes {
		mapped[fileops.Resolve(filepath.Join(sourceRoot, filepath.FromSlash(episode.File)))] = true
	}
	var unmapped []string
	for _, path := range fileops.WalkEntries(sourceRoot) {
		if fileops.IsFile(path) && media.IsVideo(path) && !mapped[fileops.Resolve(path)] {
			rel, ok := fileops.RelativeTo(sourceRoot, path)
			if !ok {
				continue
			}
			unmapped = append(unmapped, filepath.ToSlash(rel))
		}
	}
	if len(unmapped) == 0 {
		return nil
	}
	return []string{fmt.Sprintf(
		"Unmapped video blocks organize: %s. "+
			"Add every video to the episode map or remove it from staging; "+
			"only mapped videos are touched.",
		strings.Join(unmapped, ", "))}
}

func validateVideo(source string) (string, error) {
	classificationResult := classification.ClassifyExtension(source)
	if classificationResult.Role == classification.RoleUnknown {
		probed, err := classification.ProbeRole(source)
		if err != nil {
			return "", err
		}
		if probed != classification.RoleVideo {
			return "", fmt.Errorf("mapped file is not a video: %s", filepath.Base(source))
		}
	} else if classificationResult.Role != classification.RoleVideo {
		return "", fmt.Errorf("mapped file is not a video: %s", filepath.Base(source))
	}
	return "", nil
}

func planEpisodes(sourceRoot, libraryRoot string, episodeMap *mapping.EpisodeMap) (planned, alreadyPlaced []placedEpisode, errors []string) {
	seriesName, err := mapping.SeriesDirectoryName(episodeMap.Series)
	if err != nil {
		return nil, nil, []string{err.Error()}
	}
	seriesDir := filepath.Join(libraryRoot, seriesName)
	claimed := map[string]string{}
	for _, episode := range episodeMap.Episodes {
		source := fileops.Resolve(filepath.Join(sourceRoot, filepath.FromSlash(episode.File)))
		if !fileops.IsRelativeTo(sourceRoot, source) {
			errors = append(errors, fmt.Sprintf("Mapped file escapes source root: %s", episode.File))
			continue
		}
		destination := filepath.Join(seriesDir, fmt.Sprintf("Season %02d", episode.Season), filepath.Base(source))
		key := fileops.Casefold(filepath.Dir(destination)) + "\x00" + fileops.Casefold(filepath.Base(destination))
		if previous, ok := claimed[key]; ok {
			errors = append(errors, fmt.Sprintf("Destination conflict: %s", previous))
			continue
		}
		existing := fileops.ExistingDestination(destination)
		if !fileops.IsFile(source) {
			if existing == "" {
				errors = append(errors, fmt.Sprintf("Mapped video does not exist: %s", episode.File))
			} else if fileops.IsFile(existing) {
				claimed[key] = existing
				alreadyPlaced = append(alreadyPlaced, placedEpisode{source: source, destination: existing, episode: episode})
			} else {
				errors = append(errors, fmt.Sprintf("Destination conflict: %s", existing))
			}
			continue
		}
		if _, err := validateVideo(source); err != nil {
			errors = append(errors, fmt.Sprintf("%s: %s", episode.File, err.Error()))
			continue
		}
		if existing != "" {
			if !fileops.SameFile(source, existing) {
				errors = append(errors, fmt.Sprintf("Destination conflict: %s", existing))
				continue
			}
			destination = existing
		}
		claimed[key] = destination
		planned = append(planned, placedEpisode{source: source, destination: destination, episode: episode})
	}
	return planned, alreadyPlaced, errors
}

func recordNFOAction(result *nfo.MappedNFOResult, video, action string) {
	nfoPath := fileops.WithSuffix(video, ".nfo")
	switch action {
	case "created":
		result.Created = append(result.Created, nfoPath)
	case "updated":
		result.Updated = append(result.Updated, nfoPath)
	default:
		result.Skipped = append(result.Skipped, nfoPath)
	}
}

func placeNFO(video string, episode mapping.EpisodeMapping, dryRun, force bool) (string, error) {
	if dryRun {
		nfoPath := fileops.WithSuffix(video, ".nfo")
		if fileops.Exists(nfoPath) && !force {
			return "skipped", nil
		}
		if fileops.Exists(nfoPath) {
			return "updated", nil
		}
		return "created", nil
	}
	return nfo.WriteEpisodeNFO(video, episode, dryRun, force)
}

func episodeSubtitleState(item placedEpisode, subtitleDestinations []string) SubtitleStateEntry {
	sidecar := HasSubtitleSidecar(item.destination, subtitleDestinations)
	probe := item.source
	if fileops.IsFile(item.destination) {
		probe = item.destination
	}
	return SubtitleStateEntry{
		Path:  item.destination,
		Label: SubtitleStateLabel(probe, sidecar),
	}
}

func archiveExtras(sourceRoot, seriesDir string, placed []placedEpisode, subtitlesPlaced []fileops.Pair, dryRun, excludeSubtitles bool) ([]fileops.Pair, []string) {
	fileOps, _ := fileops.NewFileOps(dryRun, "move", func(string) {})
	excluded := map[string]bool{}
	for _, item := range placed {
		excluded[item.source] = true
	}
	for _, pair := range subtitlesPlaced {
		excluded[pair.Source] = true
	}
	episodeNfos := map[string]string{}
	for _, item := range placed {
		episodeNfos[fileops.WithSuffix(item.source, ".nfo")] = fileops.WithSuffix(item.destination, ".nfo")
	}
	stemsByParent := map[string]map[string]bool{}
	for _, item := range placed {
		parent := filepath.Dir(item.source)
		if stemsByParent[parent] == nil {
			stemsByParent[parent] = map[string]bool{}
		}
		stemsByParent[parent][fileops.Stem(filepath.Base(item.source))] = true
	}
	var extras []fileops.Pair
	var errors []string
	for _, path := range fileops.WalkEntries(sourceRoot) {
		if !fileops.IsFile(path) || excluded[path] {
			continue
		}
		relative, ok := fileops.RelativeTo(sourceRoot, path)
		if !ok {
			continue
		}
		if fileops.UnderSubs(relative) {
			continue
		}
		if excludeSubtitles && media.IsSubtitleCandidate(path) {
			continue
		}
		if media.IsSubtitleCandidate(path) {
			paired := false
			for stem := range stemsByParent[filepath.Dir(path)] {
				if subtitles.PairsWithStem(path, stem) {
					paired = true
					break
				}
			}
			if paired {
				continue
			}
		}
		var destination string
		if IsArtwork(path) {
			destination = filepath.Join(seriesDir, filepath.Base(path))
		} else if nfoDest, ok := episodeNfos[path]; ok {
			destination = nfoDest
		} else {
			destination = filepath.Join(seriesDir, EXTRA_DIR, relative)
		}
		if fileops.Exists(destination) {
			continue
		}
		if err := fileOps.MoveFile(path, destination); err != nil {
			errors = append(errors, fmt.Sprintf("%s: %s", relative, err.Error()))
			continue
		}
		extras = append(extras, fileops.Pair{Source: path, Destination: destination})
	}
	return extras, errors
}

func extendSubtitles(target *subtitles.MappedSubtitleResult, source subtitles.MappedSubtitleResult) {
	target.Placed = append(target.Placed, source.Placed...)
	target.Errors = append(target.Errors, source.Errors...)
	target.Unpaired = append(target.Unpaired, source.Unpaired...)
}

// OrganizeMappedSeries places mapped episodes and authoritative NFO files.
func OrganizeMappedSeries(sourceRoot, libraryRoot string, episodeMap *mapping.EpisodeMap, opts MappedSeriesOptions) MappedOrganizeResult {
	sourceRoot = fileops.Resolve(sourceRoot)
	libraryRoot = fileops.Resolve(libraryRoot)
	seriesName, seriesErr := mapping.SeriesDirectoryName(episodeMap.Series)
	if seriesErr != nil {
		return MappedOrganizeResult{Errors: []string{seriesErr.Error()}}
	}
	seriesDir := filepath.Join(libraryRoot, seriesName)
	seriesRootPtr := &seriesDir
	originalLanguage := episodeMap.Series.OriginalLanguage
	if originalLanguage != nil && *originalLanguage == "" {
		originalLanguage = nil
	}
	subResult := subtitles.MappedSubtitleResult{}
	nfos := nfo.MappedNFOResult{}

	if partErrors := PartialStagingErrors(sourceRoot); len(partErrors) > 0 {
		return MappedOrganizeResult{Errors: partErrors, SeriesRoot: seriesRootPtr, Subtitles: subResult, NFOs: nfos}
	}
	if unmappedErrors := unmappedVideoErrors(sourceRoot, episodeMap); len(unmappedErrors) > 0 {
		return MappedOrganizeResult{Errors: unmappedErrors, SeriesRoot: seriesRootPtr, Subtitles: subResult, NFOs: nfos}
	}
	planned, alreadyPlaced, errors := planEpisodes(sourceRoot, libraryRoot, episodeMap)
	if len(errors) > 0 {
		return MappedOrganizeResult{Errors: errors, SeriesRoot: seriesRootPtr, Subtitles: subResult, NFOs: nfos}
	}

	mode := opts.TransferMode
	if mode == "" {
		mode = "move"
	}
	fileOps, _ := fileops.NewFileOps(opts.DryRun, mode, func(string) {})
	var filesPlaced []fileops.Pair
	var placed []placedEpisode
	var repairedPairs []fileops.Pair
	var subtitleStates []SubtitleStateEntry
	var collisions []subtitles.Collision
	var localeNotes []subtitles.LocaleNote

	placeSubtitleOpts := subtitles.PlaceSubtitleOptions{
		DryRun:           opts.DryRun,
		TransferMode:     mode,
		OriginalLanguage: originalLanguage,
	}

	for _, item := range planned {
		if !fileops.Exists(item.destination) {
			if err := fileOps.MoveFile(item.source, item.destination); err != nil {
				errors = append(errors, fmt.Sprintf("%s: %s", item.episode.File, err.Error()))
				continue
			}
		}
		filesPlaced = append(filesPlaced, fileops.Pair{Source: item.source, Destination: item.destination})
		var subtitleDestinations []string
		if opts.PlaceSubtitles {
			sr := PlaceEpisodeSubtitlesFunc(item.source, item.destination, placeSubtitleOpts)
			extendSubtitles(&subResult, sr)
			collisions = append(collisions, sr.SubtitleCollisions...)
			localeNotes = append(localeNotes, sr.SubtitleLocaleNotes...)
			for _, pair := range sr.Placed {
				subtitleDestinations = append(subtitleDestinations, pair.Destination)
			}
		}
		placed = append(placed, item)
		subtitleStates = append(subtitleStates, episodeSubtitleState(item, subtitleDestinations))
	}

	for _, item := range alreadyPlaced {
		repairedPairs = append(repairedPairs, fileops.Pair{Source: item.source, Destination: item.destination})
		var subtitleDestinations []string
		if opts.PlaceSubtitles && fileops.IsDir(filepath.Dir(item.source)) {
			sr := PlaceEpisodeSubtitlesFunc(item.source, item.destination, placeSubtitleOpts)
			extendSubtitles(&subResult, sr)
			collisions = append(collisions, sr.SubtitleCollisions...)
			localeNotes = append(localeNotes, sr.SubtitleLocaleNotes...)
			for _, pair := range sr.Placed {
				subtitleDestinations = append(subtitleDestinations, pair.Destination)
			}
		}
		subtitleStates = append(subtitleStates, episodeSubtitleState(item, subtitleDestinations))
	}

	allPlaced := append(append([]placedEpisode{}, placed...), alreadyPlaced...)
	extras, extraErrors := archiveExtras(sourceRoot, seriesDir, allPlaced, subResult.Placed, opts.DryRun, !opts.PlaceSubtitles)
	errors = append(errors, extraErrors...)

	if opts.GenerateNFO {
		for _, item := range allPlaced {
			action, err := placeNFO(item.destination, item.episode, opts.DryRun, opts.ForceNFO)
			if err != nil {
				errors = append(errors, fmt.Sprintf("%s: %s", item.episode.File, err.Error()))
				continue
			}
			recordNFOAction(&nfos, item.destination, action)
		}
	}

	errors = append(errors, subResult.Errors...)
	return MappedOrganizeResult{
		FilesPlaced:         filesPlaced,
		Subtitles:           subResult,
		NFOs:                nfos,
		Errors:              errors,
		Extras:              extras,
		SeriesRoot:          seriesRootPtr,
		AlreadyPlaced:       repairedPairs,
		SubtitleStates:      subtitleStates,
		SubtitleCollisions:  collisions,
		SubtitleLocaleNotes: localeNotes,
	}
}
