package cli

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/classification"
	"github.com/markmybytes/media-curator/internal/output"
)

func TestInventorySmokeFixtures(t *testing.T) {
	root := filepath.Join("..", "testdata", "fixtures")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	fixtureDirs := make([]string, 0)
	for _, entry := range entries {
		if entry.IsDir() {
			fixtureDirs = append(fixtureDirs, filepath.Join(root, entry.Name()))
		}
	}
	if len(fixtureDirs) == 0 {
		t.Skip("fixture trees unavailable")
	}
	for _, fixture := range fixtureDirs {
		absolute, err := filepath.Abs(fixture)
		if err != nil {
			t.Fatal(err)
		}
		code, decoded, stdout, stderr := runCLI(t, []string{"inventory", absolute})
		if code != 0 {
			t.Fatalf("%s: code=%d stdout=%q stderr=%q", fixture, code, stdout, stderr)
		}
		payload := decoded.(output.Object)
		files := payloadList(payload, "files")
		roles := map[string]string{}
		for _, item := range files {
			entry := itemMap(item)
			path, _ := entry["path"].(string)
			role, _ := entry["role"].(string)
			roles[path] = role
		}
		expectedVideo := map[string]bool{}
		expectedSubtitle := map[string]bool{}
		_ = filepath.WalkDir(absolute, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			relative, relErr := filepath.Rel(absolute, path)
			if relErr != nil {
				return nil
			}
			rel := filepath.ToSlash(relative)
			classified := classification.ClassifyExtension(path)
			switch string(classified.Role) {
			case "video":
				expectedVideo[rel] = true
			case "subtitle":
				expectedSubtitle[rel] = true
			}
			return nil
		})
		for rel, role := range roles {
			if role == "video" && !expectedVideo[rel] {
				t.Errorf("%s: unexpected video %s", fixture, rel)
			}
			if role == "subtitle" && !expectedSubtitle[rel] {
				t.Errorf("%s: unexpected subtitle %s", fixture, rel)
			}
		}
		for rel := range expectedVideo {
			if roles[rel] != "video" {
				t.Errorf("%s: missing video role for %s (got %q)", fixture, rel, roles[rel])
			}
		}
		for rel := range expectedSubtitle {
			if roles[rel] != "subtitle" {
				t.Errorf("%s: missing subtitle role for %s (got %q)", fixture, rel, roles[rel])
			}
		}
	}
	// FX-13 absolute scene episodes are listed with video role.
	fx13 := filepath.Join(root, "FX-13")
	if info, err := os.Stat(fx13); err == nil && info.IsDir() {
		code, decoded, _, _ := runCLI(t, []string{"inventory", fx13})
		if code != 0 {
			t.Fatalf("FX-13 inventory code=%d", code)
		}
		payload := decoded.(output.Object)
		names := make([]string, 0)
		for _, item := range payloadList(payload, "files") {
			entry := itemMap(item)
			if entry["role"] == "video" {
				names = append(names, entry["path"].(string))
			}
		}
		sort.Strings(names)
		want := []string{}
		for number := 1284; number < 1288; number++ {
			want = append(want, "Meitantei Kagami S01E"+itoa(number)+" [1080p][CR WEB-DL][AAC].mkv")
		}
		sort.Strings(want)
		if strings.Join(names, "|") != strings.Join(want, "|") {
			t.Fatalf("FX-13 videos=%v want %v", names, want)
		}
		for _, name := range names {
			if !strings.Contains(name, "S01E") {
				t.Fatalf("FX-13 episode name missing S01E: %s", name)
			}
		}
	}
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}
