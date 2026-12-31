package media

import (
	"path/filepath"
	"testing"
)

func TestIsVideo(t *testing.T) {
	videos := []string{"movie.mkv", "movie.mp4", "movie.avi", "movie.mov", "movie.ts", "movie.m2ts", "movie.wmv", "movie.MKV", "movie.Mp4"}
	for _, name := range videos {
		if !IsVideo(name) {
			t.Errorf("IsVideo(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"audio.mp3", "subtitle.srt", "document.txt"} {
		if IsVideo(name) {
			t.Errorf("IsVideo(%q) = true, want false", name)
		}
	}
}

func TestIsAudio(t *testing.T) {
	for _, name := range []string{"track.mka", "track.aac", "track.flac", "track.mp3", "track.ogg", "track.MP3", "track.Flac"} {
		if !IsAudio(name) {
			t.Errorf("IsAudio(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"video.mkv", "subtitle.srt"} {
		if IsAudio(name) {
			t.Errorf("IsAudio(%q) = true, want false", name)
		}
	}
}

func TestIsSubtitle(t *testing.T) {
	for _, name := range []string{"sub.ass", "sub.ssa", "sub.sup", "sub.srt", "sub.ASS", "sub.Srt"} {
		if !IsSubtitle(name) {
			t.Errorf("IsSubtitle(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"video.mkv", "audio.mp3"} {
		if IsSubtitle(name) {
			t.Errorf("IsSubtitle(%q) = true, want false", name)
		}
	}
}

func TestIsSubtitleCandidate(t *testing.T) {
	for _, name := range []string{"a.srt", "a.idx", "a.sub", "a.SUB"} {
		if !IsSubtitleCandidate(name) {
			t.Errorf("IsSubtitleCandidate(%q) = false, want true", name)
		}
	}
	if IsSubtitleCandidate("a.mkv") {
		t.Error("mkv should not be candidate")
	}
}

func TestListFilesAndDirs(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"file1.txt", "file2.txt"} {
		if err := writeFile(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"dir1", "dir2"} {
		if err := mkdir(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	files, dirs := ListFilesAndDirs(dir)
	if len(files) != 2 || len(dirs) != 2 {
		t.Fatalf("got %d files, %d dirs; want 2, 2", len(files), len(dirs))
	}
	empty := t.TempDir()
	files, dirs = ListFilesAndDirs(empty)
	if len(files) != 0 || len(dirs) != 0 {
		t.Fatalf("empty dir: got %d files %d dirs", len(files), len(dirs))
	}
}
