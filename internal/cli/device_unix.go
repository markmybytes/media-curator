//go:build !windows

package cli

import (
	"fmt"
	"os"
	"syscall"
)

func statDevice(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d", st.Dev), nil
	}
	return "0", nil
}

func pathAnchor(path string) string {
	return "/"
}
