package subtitles

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/output"
)

// RenamedEntry is one successful rename in the resolve payload.
type RenamedEntry struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
}

// RenameResult is the apply_subtitle_renames payload.
type RenameResult struct {
	Renamed []RenamedEntry `json:"renamed"`
	Errors  []string       `json:"errors"`
	Planned int            `json:"planned"`
}

func fieldOf(entry any, key string) (any, bool) {
	switch v := entry.(type) {
	case output.Object:
		return v.Get(key)
	case map[string]any:
		val, ok := v[key]
		return val, ok
	}
	return nil, false
}

func isMapping(entry any) bool {
	switch entry.(type) {
	case output.Object, map[string]any:
		return true
	}
	return false
}

func relativePathError(value any) string {
	s, ok := value.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "file must be a non-empty string"
	}
	if strings.ContainsRune(s, '\x00') {
		return fmt.Sprintf("file must be a safe relative path: %s", output.Repr(s))
	}
	abs := strings.HasPrefix(s, "/") || strings.HasPrefix(s, "\\") || filepath.IsAbs(s)
	hasDotDot := false
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			hasDotDot = true
		}
	}
	if abs || hasDotDot || strings.Contains(s, "\\") || (len(s) >= 2 && s[1] == ':') {
		return fmt.Sprintf("file must be a safe relative path: %s", output.Repr(s))
	}
	return ""
}

func bareNameError(value any) string {
	s, ok := value.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "to must be a non-empty string"
	}
	if s == "." || s == ".." || strings.ContainsRune(s, '\x00') ||
		strings.Contains(s, "/") || strings.Contains(s, "\\") || filepath.Base(s) != s {
		return fmt.Sprintf("to must be a bare filename: %s", output.Repr(s))
	}
	return ""
}

func languagePositionError(name string) string {
	stem := fileops.Stem(name)
	tokens := make([]string, 0)
	for _, token := range strings.Split(stem, ".") {
		if token != "" {
			tokens = append(tokens, token)
		}
	}
	for len(tokens) > 0 && FlagTokens[strings.ToLower(tokens[len(tokens)-1])] {
		tokens = tokens[:len(tokens)-1]
	}
	lastRecognized := -1
	for i, token := range tokens {
		if IsRecognizedLanguageToken(token) {
			lastRecognized = i
		}
	}
	if lastRecognized >= 0 && lastRecognized != len(tokens)-1 {
		return fmt.Sprintf("language token must sit rightmost before flags: %s", name)
	}
	return ""
}

func siblingCollision(source, targetName string) string {
	parent := filepath.Dir(source)
	folded := fileops.Casefold(targetName)
	for _, entry := range fileops.ListDir(parent) {
		if fileops.Casefold(filepath.Base(entry)) == folded && entry != source {
			return entry
		}
	}
	return ""
}

// ApplySubtitleRenames validates every rename before applying any of them.
func ApplySubtitleRenames(stagingRoot string, renames []any, dryRun bool) RenameResult {
	planned := len(renames)
	root := stagingRoot
	if !fileops.IsDir(root) {
		return RenameResult{
			Renamed: []RenamedEntry{},
			Errors:  []string{fmt.Sprintf("Staging root not found: %s", root)},
			Planned: planned,
		}
	}
	root = fileops.Resolve(root)
	result := RenameResult{Renamed: []RenamedEntry{}, Errors: []string{}, Planned: planned}
	type operation struct{ source, destination string }
	var operations []operation
	seenSources := map[string]bool{}
	claimedTargets := map[string]bool{}

	for index, entry := range renames {
		label := fmt.Sprintf("renames[%d]", index)
		if !isMapping(entry) {
			result.Errors = append(result.Errors, label+" must be an object")
			continue
		}
		fileValue, _ := fieldOf(entry, "file")
		if fileError := relativePathError(fileValue); fileError != "" {
			result.Errors = append(result.Errors, label+"."+fileError)
			continue
		}
		fileStr := fileValue.(string)
		source := fileops.Resolve(filepath.Join(root, fileStr))
		if !fileops.IsRelativeTo(root, source) {
			result.Errors = append(result.Errors, fmt.Sprintf("%s.file escapes staging root: %s", label, fileStr))
			continue
		}
		if !fileops.IsFile(source) {
			result.Errors = append(result.Errors, fmt.Sprintf("%s.file not found: %s", label, fileStr))
			continue
		}
		sourceKey := fileops.Casefold(source)
		if seenSources[sourceKey] {
			result.Errors = append(result.Errors, fmt.Sprintf("%s.file duplicated in batch: %s", label, fileStr))
			continue
		}
		toValue, _ := fieldOf(entry, "to")
		if toError := bareNameError(toValue); toError != "" {
			result.Errors = append(result.Errors, label+"."+toError)
			continue
		}
		toStr := toValue.(string)
		if toStr == filepath.Base(source) {
			result.Errors = append(result.Errors, fmt.Sprintf("%s.to is unchanged: %s", label, output.Repr(toStr)))
			continue
		}
		if langErr := languagePositionError(toStr); langErr != "" {
			result.Errors = append(result.Errors, label+"."+langErr)
			continue
		}
		targetKey := filepath.Dir(source) + "\x00" + fileops.Casefold(toStr)
		if claimedTargets[targetKey] {
			result.Errors = append(result.Errors, fmt.Sprintf("%s.to duplicates a batch target: %s", label, output.Repr(toStr)))
			continue
		}
		if collision := siblingCollision(source, toStr); collision != "" {
			result.Errors = append(result.Errors, fmt.Sprintf("%s.to collides with existing sibling: %s", label, filepath.Base(collision)))
			continue
		}
		seenSources[sourceKey] = true
		claimedTargets[targetKey] = true
		operations = append(operations, operation{source, filepath.Join(filepath.Dir(source), toStr)})
	}

	if len(result.Errors) > 0 {
		return result
	}
	for _, op := range operations {
		if !dryRun {
			if err := os.Rename(op.source, op.destination); err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("Failed to rename %s -> %s: %s", filepath.Base(op.source), filepath.Base(op.destination), err.Error()))
				continue
			}
		}
		result.Renamed = append(result.Renamed, RenamedEntry{Source: op.source, Destination: op.destination})
	}
	return result
}

var _ = sort.Strings
