package organize

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/media"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func hasPair(pairs []fileops.Pair, src, dest string) bool {
	for _, pair := range pairs {
		if pair.Source == src && pair.Destination == dest {
			return true
		}
	}
	return false
}

var _ = media.IsVideo
