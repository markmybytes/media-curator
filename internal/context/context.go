// Package context ports CONTEXT.md fill/append logic (init.fill_context_file).
package context

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/markmybytes/media-curator/internal/output"
	"github.com/markmybytes/media-curator/internal/templates"
)

// Today returns the local ISO date; tests may override.
var Today = func() string { return time.Now().Format("2006-01-02") }

func isTemplateContext(text string) bool {
	for _, line := range splitLines(text) {
		if strings.HasPrefix(strings.TrimSpace(line), "STATUS: template") {
			return true
		}
	}
	return false
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	// Python str.splitlines drops the trailing empty line for a trailing newline.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func appendNotes(text string, notes []string, today string) string {
	lines := splitLines(text)
	noteLines := make([]string, 0, len(notes))
	for _, note := range notes {
		noteLines = append(noteLines, fmt.Sprintf("- %s: %s", today, note))
	}
	notesIndex := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "## Notes" {
			notesIndex = i
			break
		}
	}
	if notesIndex == -1 {
		insertAt := len(lines)
		for insertAt > 0 && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
		out := make([]string, 0, len(lines)+len(noteLines))
		out = append(out, lines[:insertAt]...)
		out = append(out, noteLines...)
		out = append(out, lines[insertAt:]...)
		lines = out
	} else {
		end := len(lines)
		for i := notesIndex + 1; i < len(lines); i++ {
			if strings.HasPrefix(lines[i], "## ") {
				end = i
				break
			}
		}
		insertAt := end
		for insertAt > notesIndex+1 && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
		out := make([]string, 0, len(lines)+len(noteLines))
		out = append(out, lines[:insertAt]...)
		out = append(out, noteLines...)
		out = append(out, lines[insertAt:]...)
		lines = out
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
}

// FillContextFile writes the CONTEXT.md skeleton; a filled file accepts notes only.
func FillContextFile(path string, notes []string, dryRun bool) (output.Object, error) {
	today := Today()
	text := templates.ContextTemplate()
	if _, err := os.Stat(path); err == nil {
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, fmt.Errorf("Cannot read CONTEXT.md at %s: %s", path, readErr.Error())
		}
		text = string(data)
		if !isTemplateContext(text) {
			if len(notes) == 0 {
				return nil, fmt.Errorf(
					"CONTEXT.md is filled at %s — append via dated entries instead, never overwrite", path)
			}
			content := appendNotes(text, notes, today)
			if !dryRun {
				if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
					return nil, err
				}
			}
			appended := make([]any, 0, len(notes))
			for _, note := range notes {
				appended = append(appended, fmt.Sprintf("- %s: %s", today, note))
			}
			return output.Obj(
				"file", path,
				"dry_run", dryRun,
				"written", !dryRun,
				"content", content,
				"appended", appended,
			), nil
		}
	}
	content := text
	if len(notes) > 0 {
		content = appendNotes(text, notes, today)
	}
	if !dryRun {
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
			return nil, err
		}
	}
	return output.Obj(
		"file", path,
		"dry_run", dryRun,
		"written", !dryRun,
		"content", content,
	), nil
}
