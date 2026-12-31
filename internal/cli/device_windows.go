//go:build windows

package cli

import (
	"path/filepath"
	"strings"

	"github.com/markmybytes/media-curator/internal/fileops"
)

func statDevice(path string) (string, error) {
	resolved := fileops.Resolve(path)
	volume := strings.ToUpper(filepath.VolumeName(resolved))
	if volume == "" {
		return "/", nil
	}
	return volume, nil
}

func pathAnchor(path string) string {
	resolved := fileops.Resolve(path)
	volume := filepath.VolumeName(resolved)
	if volume == "" {
		return `\`
	}
	return volume + `\`
}
