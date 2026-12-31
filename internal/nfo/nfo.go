// Package nfo ports media_curator/features/nfo/api.py.
package nfo

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/mapping"
)

// NFOConfig configures sequential NFO generation.
type NFOConfig struct {
	Season           int
	EpisodeStart     int
	EpisodeOverrides map[int]int
	DryRun           bool
}

// NewNFOConfig returns a config with Python's default episode_start=1.
func NewNFOConfig(season int) NFOConfig {
	return NFOConfig{Season: season, EpisodeStart: 1}
}

// NFOResult is the result of sequential NFO generation.
type NFOResult struct {
	Created []string `json:"created"`
	Skipped []string `json:"skipped"`
	Errors  []string `json:"errors"`
}

// MappedNFOResult is the result of NFO generation from an explicit map.
type MappedNFOResult struct {
	Created []string `json:"created"`
	Updated []string `json:"updated"`
	Skipped []string `json:"skipped"`
	Errors  []string `json:"errors"`
}

func escapeXML(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

// GenerateNFOContent generates escaped Kodi episode NFO content.
func GenerateNFOContent(title string, season, episode int64, tmdbEpisodeID *int64, episodeEnd *int64) string {
	uniqueID := ""
	if tmdbEpisodeID != nil {
		uniqueID = fmt.Sprintf(`<uniqueid type="tmdb">%d</uniqueid>`, *tmdbEpisodeID)
	}
	endTag := ""
	if episodeEnd != nil {
		endTag = fmt.Sprintf("<episodenumberend>%d</episodenumberend>", *episodeEnd)
	}
	return `<?xml version="1.0" encoding="utf-8" standalone="yes"?>` +
		"<episodedetails>" +
		"<title>" + escapeXML(title) + "</title>" +
		fmt.Sprintf("<episode>%d</episode>", episode) +
		endTag +
		fmt.Sprintf("<season>%d</season>", season) +
		uniqueID +
		"</episodedetails>"
}

// GenerateEpisodeNFOS generates NFO files using sequential episode numbering.
func GenerateEpisodeNFOS(videos []string, config NFOConfig) NFOResult {
	fops, _ := fileops.NewFileOps(config.DryRun, "move", nil)
	result := NFOResult{}
	overrides := config.EpisodeOverrides
	if overrides == nil {
		overrides = map[int]int{}
	}
	defaults := map[string]int{}
	for i, video := range videos {
		defaults[video] = i + config.EpisodeStart
	}
	for i := 0; i < len(videos); i++ {
		video := videos[i]
		index := i + 1
		err := func() error {
			episode := defaults[video]
			if override, ok := overrides[index]; ok {
				episode = override
			}
			nfoPath := fileops.WithSuffix(video, ".nfo")
			if fileops.Exists(nfoPath) {
				result.Skipped = append(result.Skipped, nfoPath)
				return nil
			}
			content := GenerateNFOContent(fileops.Stem(filepath.Base(video)), int64(config.Season), int64(episode), nil, nil)
			if err := fops.WriteTextIfAbsent(nfoPath, content, "[NFO]"); err != nil {
				return err
			}
			result.Created = append(result.Created, nfoPath)
			return nil
		}()
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("Error creating NFO for %s: %s", video, err.Error()))
		}
	}
	return result
}

func writeAtomic(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// WriteEpisodeNFO writes one episode NFO and reports the action taken.
func WriteEpisodeNFO(video string, episode mapping.EpisodeMapping, dryRun, force bool) (string, error) {
	if !fileops.IsFile(video) {
		return "", fmt.Errorf("%s", video)
	}
	nfoPath := fileops.WithSuffix(video, ".nfo")
	exists := fileops.Exists(nfoPath)
	if exists && !force {
		return "skipped", nil
	}
	content := GenerateNFOContent(episode.Title, episode.Season, episode.Episode, episode.TmdbEpisodeID, episode.EpisodeEnd)
	if !dryRun {
		if err := writeAtomic(nfoPath, content); err != nil {
			return "", err
		}
	}
	if exists {
		return "updated", nil
	}
	return "created", nil
}

// GenerateMappedEpisodeNFOS generates one authoritative NFO per mapped video.
func GenerateMappedEpisodeNFOS(root string, episodeMap *mapping.EpisodeMap, dryRun, force bool) MappedNFOResult {
	root = fileops.Resolve(root)
	result := MappedNFOResult{}
	for _, episode := range episodeMap.Episodes {
		video := fileops.Resolve(filepath.Join(root, filepath.FromSlash(episode.File)))
		nfoPath := fileops.WithSuffix(video, ".nfo")
		if !fileops.IsRelativeTo(root, video) {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %s is not in the subpath of %s", episode.File, video, root))
			continue
		}
		action, err := WriteEpisodeNFO(video, episode, dryRun, force)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %s", episode.File, err.Error()))
			continue
		}
		switch action {
		case "created":
			result.Created = append(result.Created, nfoPath)
		case "updated":
			result.Updated = append(result.Updated, nfoPath)
		default:
			result.Skipped = append(result.Skipped, nfoPath)
		}
	}
	return result
}
