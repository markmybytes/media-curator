// Package mapping ports media_curator/mapping.py: validated episode maps.
package mapping

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/markmybytes/media-curator/internal/output"
)

// MappingError mirrors mapping.MappingError.
type MappingError struct{ Message string }

func (e *MappingError) Error() string { return e.Message }

func mapErr(format string, args ...any) error {
	return &MappingError{Message: fmt.Sprintf(format, args...)}
}

// SeriesIdentity is the identity of the series being organized.
type SeriesIdentity struct {
	Title            string  `json:"title"`
	Year             *int64  `json:"year,omitempty"`
	TmdbID           *int64  `json:"tmdb_id,omitempty"`
	TvdbID           *int64  `json:"tvdb_id,omitempty"`
	AnilistID        *int64  `json:"anilist_id,omitempty"`
	OriginalLanguage *string `json:"original_language,omitempty"`
}

// EpisodeMapping is the explicit identity for one video file.
type EpisodeMapping struct {
	File          string `json:"file"`
	Season        int64  `json:"season"`
	Episode       int64  `json:"episode"`
	EpisodeEnd    *int64 `json:"episode_end,omitempty"`
	Title         string `json:"title"`
	TmdbEpisodeID *int64 `json:"tmdb_episode_id,omitempty"`
}

// EpisodeMap is a complete series-to-file episode mapping.
type EpisodeMap struct {
	Series   SeriesIdentity   `json:"series"`
	Episodes []EpisodeMapping `json:"episodes"`
}

func get(value any, key string) (any, bool) {
	switch v := value.(type) {
	case output.Object:
		return v.Get(key)
	case map[string]any:
		val, ok := v[key]
		return val, ok
	}
	return nil, false
}

func isObject(value any) bool {
	switch value.(type) {
	case output.Object, map[string]any:
		return true
	}
	return false
}

func asInt(value any) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int64:
		return v, true
	case int32:
		return int64(v), true
	case float64:
		return 0, false
	}
	return 0, false
}

func nonEmptyString(value any, field string) (string, error) {
	s, ok := value.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", mapErr("%s must be a non-empty string", field)
	}
	return strings.TrimSpace(s), nil
}

func nonnegativeInt(value any, field string) (int64, error) {
	n, ok := asInt(value)
	if !ok || n < 0 {
		return 0, mapErr("%s must be a non-negative integer", field)
	}
	return n, nil
}

func optionalPositiveInt(value any, field string) (*int64, error) {
	if value == nil {
		return nil, nil
	}
	n, ok := asInt(value)
	if !ok || n <= 0 {
		return nil, mapErr("%s must be a positive integer or null", field)
	}
	return &n, nil
}

func optionalNonnegativeInt(value any, field string) (*int64, error) {
	if value == nil {
		return nil, nil
	}
	n, ok := asInt(value)
	if !ok || n < 0 {
		return nil, mapErr("%s must be a non-negative integer or null", field)
	}
	return &n, nil
}

var languageRe = regexp.MustCompile(`^[a-z]{2}$`)

func optionalLanguage(value any, field string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	s, ok := value.(string)
	if !ok || !languageRe.MatchString(s) {
		return nil, mapErr("%s must be a two-letter lowercase ISO 639-1 code or null", field)
	}
	return &s, nil
}

func relativeFile(value any) (string, error) {
	fileName, err := nonEmptyString(value, "episode.file")
	if err != nil {
		return "", err
	}
	abs := strings.HasPrefix(fileName, "/") || strings.HasPrefix(fileName, "\\") || filepath.IsAbs(fileName)
	hasDotDot := false
	for _, part := range strings.FieldsFunc(fileName, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			hasDotDot = true
		}
	}
	if abs || hasDotDot || strings.Contains(fileName, "\\") || strings.ContainsRune(fileName, '\x00') {
		return "", mapErr("episode.file must be a safe relative path")
	}
	return fileName, nil
}

func seriesFromDict(value any) (SeriesIdentity, error) {
	if !isObject(value) {
		return SeriesIdentity{}, mapErr("series must be an object")
	}
	titleRaw, _ := get(value, "title")
	title, err := nonEmptyString(titleRaw, "series.title")
	if err != nil {
		return SeriesIdentity{}, err
	}
	yearRaw, _ := get(value, "year")
	year, err := optionalPositiveInt(yearRaw, "series.year")
	if err != nil {
		return SeriesIdentity{}, err
	}
	tmdbRaw, _ := get(value, "tmdb_id")
	tmdb, err := optionalPositiveInt(tmdbRaw, "series.tmdb_id")
	if err != nil {
		return SeriesIdentity{}, err
	}
	tvdbRaw, _ := get(value, "tvdb_id")
	tvdb, err := optionalPositiveInt(tvdbRaw, "series.tvdb_id")
	if err != nil {
		return SeriesIdentity{}, err
	}
	anilistRaw, _ := get(value, "anilist_id")
	anilist, err := optionalPositiveInt(anilistRaw, "series.anilist_id")
	if err != nil {
		return SeriesIdentity{}, err
	}
	langRaw, _ := get(value, "original_language")
	lang, err := optionalLanguage(langRaw, "series.original_language")
	if err != nil {
		return SeriesIdentity{}, err
	}
	return SeriesIdentity{
		Title: title, Year: year, TmdbID: tmdb, TvdbID: tvdb,
		AnilistID: anilist, OriginalLanguage: lang,
	}, nil
}

func episodeFromDict(value any, index int) (EpisodeMapping, error) {
	if !isObject(value) {
		return EpisodeMapping{}, mapErr("episodes[%d] must be an object", index)
	}
	episodeRaw, _ := get(value, "episode")
	episode, err := nonnegativeInt(episodeRaw, fmt.Sprintf("episodes[%d].episode", index))
	if err != nil {
		return EpisodeMapping{}, err
	}
	episodeEndRaw, _ := get(value, "episode_end")
	episodeEnd, err := optionalNonnegativeInt(episodeEndRaw, fmt.Sprintf("episodes[%d].episode_end", index))
	if err != nil {
		return EpisodeMapping{}, err
	}
	if episodeEnd != nil && *episodeEnd < episode {
		return EpisodeMapping{}, mapErr("episodes[%d].episode_end must be >= episode", index)
	}
	fileRaw, _ := get(value, "file")
	file, err := relativeFile(fileRaw)
	if err != nil {
		return EpisodeMapping{}, err
	}
	seasonRaw, _ := get(value, "season")
	season, err := nonnegativeInt(seasonRaw, fmt.Sprintf("episodes[%d].season", index))
	if err != nil {
		return EpisodeMapping{}, err
	}
	titleRaw, _ := get(value, "title")
	title, err := nonEmptyString(titleRaw, fmt.Sprintf("episodes[%d].title", index))
	if err != nil {
		return EpisodeMapping{}, err
	}
	tmdbRaw, _ := get(value, "tmdb_episode_id")
	tmdb, err := optionalPositiveInt(tmdbRaw, fmt.Sprintf("episodes[%d].tmdb_episode_id", index))
	if err != nil {
		return EpisodeMapping{}, err
	}
	return EpisodeMapping{
		File: file, Season: season, Episode: episode, Title: title,
		TmdbEpisodeID: tmdb, EpisodeEnd: episodeEnd,
	}, nil
}

// FromDict validates and converts a decoded JSON object into an episode map.
func FromDict(value any) (*EpisodeMap, error) {
	if !isObject(value) {
		return nil, mapErr("episode map must be an object")
	}
	rawEpisodes, _ := get(value, "episodes")
	var items []any
	switch list := rawEpisodes.(type) {
	case []any:
		items = list
	case []output.Object:
		for _, o := range list {
			items = append(items, o)
		}
	default:
		return nil, mapErr("episodes must be a non-empty array")
	}
	if len(items) == 0 {
		return nil, mapErr("episodes must be a non-empty array")
	}

	episodes := make([]EpisodeMapping, 0, len(items))
	for index, item := range items {
		episode, err := episodeFromDict(item, index)
		if err != nil {
			return nil, err
		}
		episodes = append(episodes, episode)
	}

	seenFiles := map[string]bool{}
	for _, episode := range episodes {
		if seenFiles[episode.File] {
			return nil, mapErr("episode.file values must be unique")
		}
		seenFiles[episode.File] = true
	}
	seenBasenames := map[string]bool{}
	for _, episode := range episodes {
		name := filepath.Base(filepath.FromSlash(episode.File))
		if seenBasenames[name] {
			return nil, mapErr("episode file basenames must be unique")
		}
		seenBasenames[name] = true
	}
	seenNumbers := map[[2]int64]bool{}
	for _, episode := range episodes {
		key := [2]int64{episode.Season, episode.Episode}
		if seenNumbers[key] {
			return nil, mapErr("season/episode pairs must be unique")
		}
		seenNumbers[key] = true
	}
	type span struct{ season, start, end int64 }
	ranges := make([]span, len(episodes))
	for i, episode := range episodes {
		end := episode.Episode
		if episode.EpisodeEnd != nil {
			end = *episode.EpisodeEnd
		}
		ranges[i] = span{episode.Season, episode.Episode, end}
	}
	for i := 0; i < len(ranges); i++ {
		for j := i + 1; j < len(ranges); j++ {
			a, b := ranges[i], ranges[j]
			if a.season == b.season && a.start <= b.end && b.start <= a.end {
				return nil, mapErr("episode ranges must not overlap")
			}
		}
	}

	seriesRaw, _ := get(value, "series")
	series, err := seriesFromDict(seriesRaw)
	if err != nil {
		return nil, err
	}
	return &EpisodeMap{Series: series, Episodes: episodes}, nil
}

// Load reads and validates an episode map from JSON.
func Load(path string) (*EpisodeMap, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, mapErr("cannot read episode map %s: %s", path, err.Error())
	}
	decoded, err := output.Decode(data)
	if err != nil {
		return nil, mapErr("cannot read episode map %s: %s", path, err.Error())
	}
	return FromDict(decoded)
}

// ToDict converts an episode map to its canonical JSON structure.
func ToDict(episodeMap *EpisodeMap) EpisodeMap {
	out := EpisodeMap{Series: episodeMap.Series, Episodes: make([]EpisodeMapping, 0, len(episodeMap.Episodes))}
	out.Episodes = append(out.Episodes, episodeMap.Episodes...)
	return out
}
