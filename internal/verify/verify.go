// Package verify ports media_curator/verification.py.
package verify

import (
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/mapping"
	"github.com/markmybytes/media-curator/internal/output"
)

// VerificationResult is the result of verifying one mapped library.
type VerificationResult struct {
	Checked []string `json:"checked"`
	Errors  []string `json:"errors"`
}

type xmlNode struct {
	name     string
	attrs    map[string]string
	text     string
	children []*xmlNode
}

func parseXML(path string) (*xmlNode, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	decoder := xml.NewDecoder(file)
	decoder.Strict = true
	var stack []*xmlNode
	var root *xmlNode
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			node := &xmlNode{name: t.Name.Local, attrs: map[string]string{}}
			for _, attr := range t.Attr {
				node.attrs[attr.Name.Local] = attr.Value
			}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, node)
			} else if root == nil {
				root = node
			}
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text += string(t)
			}
		}
	}
	if root == nil {
		return nil, fmt.Errorf("no element found")
	}
	return root, nil
}

func (n *xmlNode) findChild(tag string) *xmlNode {
	for _, child := range n.children {
		if child.name == tag {
			return child
		}
	}
	return nil
}

func (n *xmlNode) findText(tag string) (string, bool) {
	child := n.findChild(tag)
	if child == nil {
		return "", false
	}
	return child.text, true
}

func reprPtr(value *string) string {
	if value == nil {
		return "None"
	}
	return output.Repr(*value)
}

// VerifyMappedLibrary checks expected videos and NFO contents in one series root.
func VerifyMappedLibrary(candidateRoot string, episodeMap *mapping.EpisodeMap) VerificationResult {
	candidateRoot = fileops.Resolve(candidateRoot)
	result := VerificationResult{}
	for _, episode := range episodeMap.Episodes {
		name := filepath.Base(filepath.FromSlash(episode.File))
		video := filepath.Join(candidateRoot, fmt.Sprintf("Season %02d", episode.Season), name)
		result.Checked = append(result.Checked, video)
		if !fileops.IsFile(video) {
			result.Errors = append(result.Errors, fmt.Sprintf("Missing video: %s", video))
			continue
		}
		nfoPath := fileops.WithSuffix(video, ".nfo")
		if !fileops.IsFile(nfoPath) {
			result.Errors = append(result.Errors, fmt.Sprintf("Missing NFO: %s", nfoPath))
			continue
		}
		root, err := parseXML(nfoPath)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("Invalid NFO %s: %s", nfoPath, err.Error()))
			continue
		}
		expected := []struct {
			tag   string
			value string
		}{
			{"title", episode.Title},
			{"season", strconv.FormatInt(episode.Season, 10)},
			{"episode", strconv.FormatInt(episode.Episode, 10)},
		}
		for _, exp := range expected {
			actual, found := root.findText(exp.tag)
			var actualPtr *string
			if found {
				actualPtr = &actual
			}
			if !found || actual != exp.value {
				result.Errors = append(result.Errors, fmt.Sprintf(
					"NFO mismatch %s: %s=%s, expected %s",
					nfoPath, exp.tag, reprPtr(actualPtr), output.Repr(exp.value)))
			}
		}

		episodeEndText, hasEnd := root.findText("episodenumberend")
		if episode.EpisodeEnd == nil {
			if hasEnd {
				result.Errors = append(result.Errors, fmt.Sprintf(
					"NFO mismatch %s: episodenumberend=%s, expected no tag", nfoPath, output.Repr(episodeEndText)))
			}
		} else if !hasEnd {
			result.Errors = append(result.Errors, fmt.Sprintf(
				"NFO mismatch %s: episodenumberend missing, expected %s", nfoPath, output.Repr(*episode.EpisodeEnd)))
		} else {
			parsed, parseErr := strconv.ParseInt(strings.TrimSpace(episodeEndText), 10, 64)
			if parseErr != nil {
				result.Errors = append(result.Errors, fmt.Sprintf(
					"NFO mismatch %s: episodenumberend=%s, expected integer", nfoPath, output.Repr(episodeEndText)))
			} else if parsed != *episode.EpisodeEnd {
				result.Errors = append(result.Errors, fmt.Sprintf(
					"NFO mismatch %s: episodenumberend=%s, expected %s",
					nfoPath, output.Repr(parsed), output.Repr(*episode.EpisodeEnd)))
			}
		}

		if episode.TmdbEpisodeID != nil {
			uniqueID := root.findChild("uniqueid")
			if uniqueID == nil || uniqueID.attrs["type"] != "tmdb" || uniqueID.text != strconv.FormatInt(*episode.TmdbEpisodeID, 10) {
				result.Errors = append(result.Errors, fmt.Sprintf("NFO mismatch %s: tmdb episode id", nfoPath))
			}
		}
	}
	return result
}
