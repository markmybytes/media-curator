package media

import (
	"os"
	"path/filepath"
)

func writeFile(path string) error {
	return os.WriteFile(path, nil, 0o666)
}

func mkdir(path string) error {
	return os.MkdirAll(filepath.Clean(path), 0o777)
}
