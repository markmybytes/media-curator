// Package media ports media_curator/core/media.py: media file type detection.
package media

import (
	"os"
	"path/filepath"
	"strings"
)

var VideoExts = map[string]bool{
	".mkv": true, ".mp4": true, ".avi": true, ".mov": true,
	".ts": true, ".m2ts": true, ".wmv": true,
}

var AudioExts = map[string]bool{
	".mka": true, ".aac": true, ".flac": true, ".dts": true,
	".ac3": true, ".eac3": true, ".mp3": true, ".ogg": true, ".opus": true,
}

var SubExts = map[string]bool{
	".ass": true, ".ssa": true, ".sup": true, ".srt": true,
}

// VobSubExtensions are the two vobsub sidecar halves.
var VobSubExtensions = map[string]bool{".idx": true, ".sub": true}

func suffixLower(p string) string {
	name := filepath.Base(p)
	i := strings.LastIndexByte(name, '.')
	if i > 0 && i < len(name)-1 {
		return strings.ToLower(name[i:])
	}
	return ""
}

func IsVideo(p string) bool {
	return VideoExts[suffixLower(p)]
}

func IsAudio(p string) bool {
	return AudioExts[suffixLower(p)]
}

func IsSubtitle(p string) bool {
	return SubExts[suffixLower(p)]
}

// IsSubtitleCandidate reports a subtitle or vobsub half.
func IsSubtitleCandidate(p string) bool {
	s := suffixLower(p)
	return SubExts[s] || VobSubExtensions[s]
}

// ListFilesAndDirs separates files and directories in path.
func ListFilesAndDirs(path string) (files []string, dirs []string) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, nil
	}
	for _, e := range entries {
		full := filepath.Join(path, e.Name())
		info, err := os.Stat(full)
		if err != nil {
			continue
		}
		if info.Mode().IsRegular() {
			files = append(files, full)
		} else if info.IsDir() {
			dirs = append(dirs, full)
		}
	}
	return files, dirs
}
