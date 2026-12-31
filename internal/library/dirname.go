package library

import (
	"fmt"
	"regexp"
	"strings"
)

var unsafeComponent = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)

// SafeComponent mirrors organize.mapped._safe_component.
func SafeComponent(value string) (string, error) {
	cleaned := strings.Trim(unsafeComponent.ReplaceAllString(value, "_"), " .")
	if cleaned == "" {
		return "", fmt.Errorf("series title produces an empty path component")
	}
	return cleaned, nil
}

// SeriesDirectoryName mirrors organize.mapped.series_directory_name.
func SeriesDirectoryName(series SeriesIdentity) (string, error) {
	title, err := SafeComponent(series.Title)
	if err != nil {
		return "", err
	}
	if series.Year != nil {
		title = fmt.Sprintf("%s (%d)", title, *series.Year)
	}
	if series.TmdbID != nil {
		title = fmt.Sprintf("%s [tmdbid-%d]", title, *series.TmdbID)
	}
	return title, nil
}
