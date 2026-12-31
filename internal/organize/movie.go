// Package organize ports media_curator/features/organize/*.
package organize

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/media"
	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/staging"
	"github.com/markmybytes/media-curator/internal/subtitles"
)

const (
	SUBS_DIR  = fileops.SUBS_DIR
	EXTRA_DIR = fileops.EXTRA_DIR
)

// IsArtwork reports whether a file is Jellyfin artwork.
func IsArtwork(path string) bool {
	return fileops.IsArtwork(path)
}

// SubtitleStateEntry is a (video, label) report-only tuple.
type SubtitleStateEntry struct {
	Path  string `json:"path"`
	Label string `json:"label"`
}

// MovieOrganizeResult is the result of movie placement.
type MovieOrganizeResult struct {
	FilesPlaced         []fileops.Pair         `json:"files_placed"`
	Extras              []fileops.Pair         `json:"extras"`
	Errors              []string               `json:"errors"`
	Skipped             []string               `json:"skipped"`
	SubtitlesPlaced     []fileops.Pair         `json:"subtitles_placed"`
	SubtitlesUnpaired   []string               `json:"subtitles_unpaired"`
	SubtitleErrors      []string               `json:"subtitle_errors"`
	MovieRoot           *string                `json:"movie_root"`
	SubtitleStates      []SubtitleStateEntry   `json:"subtitle_states"`
	SubtitleCollisions  []subtitles.Collision  `json:"subtitle_collisions"`
	SubtitleLocaleNotes []subtitles.LocaleNote `json:"subtitle_locale_notes"`
	ExtraVideos         []string               `json:"extra_videos"`
}

// MovieOptions configures organize_movie.
type MovieOptions struct {
	DryRun         bool
	PlaceSubtitles bool
	MainVideo      string
}

// NewMovieOptions returns Python's defaults (place_subtitles=True).
func NewMovieOptions() MovieOptions {
	return MovieOptions{PlaceSubtitles: true}
}

// PartialStagingErrors reports partial staging files left in the tree.
func PartialStagingErrors(sourceRoot string) []string {
	var errors []string
	for _, path := range fileops.WalkFiles(sourceRoot) {
		if staging.IsPartFile(path) {
			rel, ok := fileops.RelativeTo(sourceRoot, path)
			if !ok {
				continue
			}
			errors = append(errors, staging.PartFileBlockError(rel))
		}
	}
	return errors
}

// HasSubtitleSidecar reports whether a subtitle pairs with video beside it or
// in planned destinations.
func HasSubtitleSidecar(video string, subtitleDestinations []string) bool {
	videoParent := filepath.Dir(video)
	videoStem := fileops.Stem(filepath.Base(video))
	for _, destination := range subtitleDestinations {
		if filepath.Dir(destination) == videoParent && subtitles.PairsWithStem(destination, videoStem) {
			return true
		}
	}
	if !fileops.IsDir(videoParent) {
		return false
	}
	for _, entry := range fileops.ListDir(videoParent) {
		if fileops.IsFile(entry) && media.IsSubtitleCandidate(entry) && subtitles.PairsWithStem(entry, videoStem) {
			return true
		}
	}
	return false
}

// SubtitleTrackStateFunc is a test hook mirroring the Python module attribute.
var SubtitleTrackStateFunc = media.SubtitleTrackStateFor

const embeddedCountPrefix = "embedded streams: "

func embeddedCount(track media.SubtitleState) *int {
	if strings.HasPrefix(track.Reason, embeddedCountPrefix) {
		if n, err := strconv.Atoi(strings.TrimSpace(track.Reason[len(embeddedCountPrefix):])); err == nil {
			return &n
		}
	}
	return nil
}

// SubtitleStateLabel is the report-only subtitle label for one video.
func SubtitleStateLabel(probe string, hasSidecar bool) (label string) {
	if hasSidecar {
		return "verified"
	}
	defer func() {
		if recover() != nil {
			label = "uninferable"
		}
	}()
	track, err := SubtitleTrackStateFunc(probe)
	if err != nil {
		return "uninferable"
	}
	if track.State == "inferred" {
		return "inferred"
	}
	if track.State == "verified" {
		if count := embeddedCount(track); count != nil {
			if *count > 0 {
				return "verified"
			}
			return "absent"
		}
	}
	return "uninferable"
}

func providedSubtitles(video string) []string {
	parent := filepath.Dir(video)
	if !fileops.IsDir(parent) {
		return nil
	}
	var out []string
	for _, entry := range fileops.ListDir(parent) {
		if fileops.IsFile(entry) && media.IsSubtitleCandidate(entry) {
			out = append(out, entry)
		}
	}
	sort.Strings(out)
	return out
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

type pairedSubtitle struct {
	subtitle string
	name     string
}

// OrganizeMovie places one movie video into library_root/folder_name.
func OrganizeMovie(sourceRoot, libraryRoot, folderName string, opts MovieOptions) MovieOrganizeResult {
	if msg := fileops.FolderNameError(folderName); msg != "" {
		return MovieOrganizeResult{Errors: []string{msg}}
	}
	sourceRoot = fileops.Resolve(sourceRoot)
	libraryRoot = fileops.Resolve(libraryRoot)
	if partErrors := PartialStagingErrors(sourceRoot); len(partErrors) > 0 {
		return MovieOrganizeResult{Errors: partErrors}
	}
	files := fileops.WalkFiles(sourceRoot)
	videos := make([]string, 0)
	for _, path := range files {
		if media.IsVideo(path) {
			videos = append(videos, path)
		}
	}
	if len(videos) == 0 {
		return MovieOrganizeResult{Errors: []string{"Expected exactly one video, no main video found"}}
	}
	var video string
	var extraVideos []string
	if len(videos) == 1 {
		video = videos[0]
	} else if opts.MainVideo == "" {
		details := make([]string, 0, len(videos))
		for _, path := range videos {
			size, _ := fileOpsStatSize(path)
			details = append(details, fmt.Sprintf("%s (%d bytes)", filepath.Base(path), size))
		}
		detail := strings.Join(details, ", ")
		return MovieOrganizeResult{Errors: []string{
			"Multiple videos found and no main video was designated: " + detail +
				" — decide which is the main video (tokens, runtime, " +
				"user preference) and pass it via --main-video; the other " +
				"videos go to EXTRA",
		}}
	} else {
		matches := make([]string, 0)
		for _, path := range videos {
			if filepath.Base(path) == opts.MainVideo {
				matches = append(matches, path)
			}
		}
		if len(matches) != 1 {
			names := make([]string, 0, len(videos))
			for _, path := range videos {
				names = append(names, filepath.Base(path))
			}
			known := strings.Join(names, ", ")
			return MovieOrganizeResult{Errors: []string{fmt.Sprintf(
				"--main-video %s does not match exactly one video in the source tree; videos present: %s",
				pythonRepr(opts.MainVideo), known)}}
		}
		video = matches[0]
		for _, path := range videos {
			if path != video {
				extraVideos = append(extraVideos, filepath.Base(path))
			}
		}
	}

	movieDir := filepath.Join(libraryRoot, folderName)
	destinationVideo := filepath.Join(movieDir, filepath.Base(video))
	result := MovieOrganizeResult{
		MovieRoot:   &movieDir,
		ExtraVideos: extraVideos,
	}
	existingVideo := fileops.ExistingDestination(destinationVideo)
	if existingVideo != "" && !fileops.SameFile(video, existingVideo) {
		result.Errors = append(result.Errors, fmt.Sprintf("Destination conflict: %s", existingVideo))
		return result
	}

	fileOps, _ := fileops.NewFileOps(opts.DryRun, "move", func(string) {})
	if existingVideo == "" {
		if err := fileOps.MoveFile(video, destinationVideo); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %s", filepath.Base(video), err.Error()))
			return result
		}
	}
	result.FilesPlaced = append(result.FilesPlaced, fileops.Pair{Source: video, Destination: destinationVideo})

	var subs []string
	if opts.PlaceSubtitles {
		subs = providedSubtitles(video)
	}
	videoStem := fileops.Stem(filepath.Base(video))
	var paired []pairedSubtitle
	for _, subtitle := range subs {
		if !subtitles.PairsWithStem(subtitle, videoStem) {
			result.SubtitlesUnpaired = append(result.SubtitlesUnpaired, subtitle)
			continue
		}
		name, notes := subtitles.NormalizedSubtitleNameWithNotes(subtitle, videoStem, nil)
		paired = append(paired, pairedSubtitle{subtitle: subtitle, name: name})
		for _, note := range notes {
			entry := subtitles.LocaleNote{Video: destinationVideo, Note: note}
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
	sourcesByName := map[string][]string{}
	for _, pair := range paired {
		sourcesByName[pair.name] = append(sourcesByName[pair.name], pair.subtitle)
	}
	names := make([]string, 0, len(sourcesByName))
	for name := range sourcesByName {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		sources := sourcesByName[name]
		if len(sources) > 1 {
			result.SubtitleCollisions = append(result.SubtitleCollisions, subtitles.Collision{
				Video: destinationVideo, Sources: append([]string{}, sources...), Normalized: name,
			})
		}
	}
	claimed := map[string]bool{}
	for _, pair := range paired {
		subtitle := pair.subtitle
		name := pair.name
		if claimed[name] {
			result.Skipped = append(result.Skipped, subtitle)
			continue
		}
		claimed[name] = true
		destination := filepath.Join(movieDir, name)
		if fileops.Exists(destination) && !fileops.SameFile(subtitle, destination) {
			result.SubtitleErrors = append(result.SubtitleErrors, fmt.Sprintf("Subtitle destination conflict: %s", destination))
			continue
		}
		if !fileops.Exists(destination) {
			if err := fileOps.MoveFile(subtitle, destination); err != nil {
				result.SubtitleErrors = append(result.SubtitleErrors, fmt.Sprintf("%s: %s", filepath.Base(subtitle), err.Error()))
				continue
			}
		}
		result.SubtitlesPlaced = append(result.SubtitlesPlaced, fileops.Pair{Source: subtitle, Destination: destination})
	}

	for _, path := range files {
		if path == video || containsString(subs, path) {
			continue
		}
		if !opts.PlaceSubtitles && media.IsSubtitleCandidate(path) {
			continue
		}
		relative, _ := fileops.RelativeTo(sourceRoot, path)
		if fileops.UnderSubs(relative) {
			result.Skipped = append(result.Skipped, path)
			continue
		}
		var destination string
		if IsArtwork(path) {
			destination = filepath.Join(movieDir, filepath.Base(path))
		} else {
			destination = filepath.Join(movieDir, EXTRA_DIR, relative)
		}
		if fileops.Exists(destination) {
			result.Skipped = append(result.Skipped, path)
			continue
		}
		if err := fileOps.MoveFile(path, destination); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %s", relative, err.Error()))
			continue
		}
		result.Extras = append(result.Extras, fileops.Pair{Source: path, Destination: destination})
	}

	probe := video
	if fileops.IsFile(destinationVideo) {
		probe = destinationVideo
	}
	destinations := make([]string, 0, len(result.SubtitlesPlaced))
	for _, pair := range result.SubtitlesPlaced {
		destinations = append(destinations, pair.Destination)
	}
	sidecar := HasSubtitleSidecar(destinationVideo, destinations)
	result.SubtitleStates = append(result.SubtitleStates, SubtitleStateEntry{
		Path:  destinationVideo,
		Label: SubtitleStateLabel(probe, sidecar),
	})
	return result
}

func fileOpsStatSize(path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func pythonRepr(s string) string {
	return output.Repr(s)
}
