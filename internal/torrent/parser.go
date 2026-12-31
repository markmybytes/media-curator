package torrent

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"
)

// TorrentFile is one torrent entry: path components and size in bytes.
type TorrentFile struct {
	Path []string
	Size int64
}

// TorrentInfo is a parsed .torrent file. It exposes the same fields as the
// Python TorrentInfo (name, single/multi, files, total size) plus read-only
// accessors for the top-level metadata fields.
type TorrentInfo struct {
	Data map[string]any
	Info map[string]any
}

// ParseTorrent parses a .torrent file from disk.
func ParseTorrent(path string) (*TorrentInfo, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseTorrentBytes(raw)
}

// ParseTorrentBytes parses .torrent bytes.
func ParseTorrentBytes(raw []byte) (*TorrentInfo, error) {
	decoded, err := Decode(raw)
	if err != nil {
		return nil, err
	}
	data, ok := decoded.(map[string]any)
	if !ok {
		return nil, errors.New("torrent data must be a dictionary")
	}
	infoValue, ok := data["info"]
	if !ok {
		return nil, errors.New("torrent data missing info dictionary")
	}
	info, ok := infoValue.(map[string]any)
	if !ok {
		return nil, errors.New("torrent info must be a dictionary")
	}
	return &TorrentInfo{Data: data, Info: info}, nil
}

func decodeUTF8Replace(raw []byte) string {
	var sb strings.Builder
	for len(raw) > 0 {
		r, size := utf8.DecodeRune(raw)
		if r == utf8.RuneError && size == 1 {
			sb.WriteRune(utf8.RuneError)
			raw = raw[1:]
			continue
		}
		sb.Write(raw[:size])
		raw = raw[size:]
	}
	return sb.String()
}

func decodeString(value any) string {
	switch t := value.(type) {
	case []byte:
		return decodeUTF8Replace(t)
	case string:
		return t
	case int64:
		return fmt.Sprintf("%d", t)
	case nil:
		return "None"
	default:
		return fmt.Sprintf("%v", t)
	}
}

func asInt(value any) int64 {
	switch t := value.(type) {
	case int64:
		return t
	case int:
		return int64(t)
	case int32:
		return int64(t)
	case float64:
		return int64(t)
	case uint64:
		return int64(t)
	default:
		return 0
	}
}

// Name is the torrent name decoded from info.name.
func (t *TorrentInfo) Name() string {
	return decodeString(t.Info["name"])
}

// IsSingleFile reports whether the torrent has no files list.
func (t *TorrentInfo) IsSingleFile() bool {
	_, hasFiles := t.Info["files"]
	return !hasFiles
}

// Files lists (path parts, size) entries.
func (t *TorrentInfo) Files() []TorrentFile {
	if t.IsSingleFile() {
		return []TorrentFile{{Path: []string{t.Name()}, Size: asInt(t.Info["length"])}}
	}
	rawFiles, ok := t.Info["files"].([]any)
	if !ok {
		return []TorrentFile{}
	}
	result := make([]TorrentFile, 0, len(rawFiles))
	for _, raw := range rawFiles {
		fileDict, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		var parts []string
		if rawPath, ok := fileDict["path"].([]any); ok {
			for _, part := range rawPath {
				parts = append(parts, decodeString(part))
			}
		}
		result = append(result, TorrentFile{Path: parts, Size: asInt(fileDict["length"])})
	}
	return result
}

// TotalSize sums file lengths.
func (t *TorrentInfo) TotalSize() int64 {
	if t.IsSingleFile() {
		return asInt(t.Info["length"])
	}
	var total int64
	for _, f := range t.Files() {
		total += f.Size
	}
	return total
}

// Announce returns the top-level announce URL.
func (t *TorrentInfo) Announce() string {
	return decodeString(t.Data["announce"])
}

// Comment returns the top-level comment.
func (t *TorrentInfo) Comment() string {
	return decodeString(t.Data["comment"])
}

// CreatedBy returns the top-level created by field.
func (t *TorrentInfo) CreatedBy() string {
	return decodeString(t.Data["created by"])
}

// CreationDate returns the top-level creation date (Unix seconds).
func (t *TorrentInfo) CreationDate() int64 {
	return asInt(t.Data["creation date"])
}

// PieceLength returns info["piece length"].
func (t *TorrentInfo) PieceLength() int64 {
	return asInt(t.Info["piece length"])
}

// Pieces returns the raw concatenated SHA1 piece hashes.
func (t *TorrentInfo) Pieces() []byte {
	if b, ok := t.Info["pieces"].([]byte); ok {
		return b
	}
	return nil
}
