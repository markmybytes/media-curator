package torrent

import (
	"bytes"
	"errors"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestEncodeDecodeBasics(t *testing.T) {
	cases := []struct {
		value   any
		encoded string
	}{
		{int64(0), "i0e"},
		{int64(42), "i42e"},
		{int64(-7), "i-7e"},
		{"", "0:"},
		{[]byte("spam"), "4:spam"},
		{"電影", "6:電影"},
		{[]any{}, "le"},
		{map[string]any{}, "de"},
		{map[string]any{"b": int64(1), "a": int64(2)}, "d1:ai2e1:bi1ee"},
		{[]any{[]byte("a"), map[string]any{"x": int64(1)}}, "l1:ad1:xi1eee"},
	}
	for _, tc := range cases {
		encoded, err := Encode(tc.value)
		if err != nil {
			t.Fatalf("Encode(%v): %v", tc.value, err)
		}
		if string(encoded) != tc.encoded {
			t.Errorf("Encode(%#v) = %q want %q", tc.value, encoded, tc.encoded)
		}
		decoded, err := Decode(encoded)
		if err != nil {
			t.Fatalf("Decode(%q): %v", encoded, err)
		}
		switch want := tc.value.(type) {
		case map[string]any:
			if !reflect.DeepEqual(decoded, want) {
				t.Errorf("roundtrip %#v -> %#v", want, decoded)
			}
		case []any:
			if !reflect.DeepEqual(decoded, want) {
				t.Errorf("roundtrip %#v -> %#v", want, decoded)
			}
		case string:
			if !reflect.DeepEqual(decoded, []byte(want)) {
				t.Errorf("string roundtrip %q -> %#v", want, decoded)
			}
		default:
			if !reflect.DeepEqual(decoded, want) {
				t.Errorf("roundtrip %#v -> %#v", want, decoded)
			}
		}
	}
}

func TestRandomRoundTrips(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for i := 0; i < 200; i++ {
		size := rng.Intn(64)
		data := make([]byte, size)
		rng.Read(data)
		encoded, err := Encode(data)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := Decode(encoded)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(decoded.([]byte), data) {
			t.Fatalf("bytes roundtrip failed")
		}
		intValue := rng.Int63() - (1 << 62)
		if rng.Intn(2) == 0 {
			intValue = -intValue
		}
		encoded, _ = Encode(intValue)
		decoded, err = Decode(encoded)
		if err != nil || decoded.(int64) != intValue {
			t.Fatalf("int roundtrip %d -> %#v (%v)", intValue, decoded, err)
		}
		list := []any{intValue, data, []any{int64(rng.Intn(10))}}
		encoded, _ = Encode(list)
		decoded, err = Decode(encoded)
		if err != nil || !reflect.DeepEqual(decoded, list) {
			t.Fatalf("list roundtrip failed: %v %#v", err, decoded)
		}
	}
}

func TestDecoderErrorHandling(t *testing.T) {
	cases := []struct {
		input string
		match string
	}{
		{"x42e", "Invalid bencode character"},
		{"i42", ""},
		{"5:ab", "exceeds available data"},
		{"li1e", ""},
		{"d3:foo", ""},
		{"di1ei2ee", "Dictionary keys must be bytes"},
		{"", ""},
	}
	for _, tc := range cases {
		_, err := Decode([]byte(tc.input))
		if err == nil {
			t.Errorf("Decode(%q) succeeded", tc.input)
			continue
		}
		if tc.match != "" && !strings.Contains(err.Error(), tc.match) {
			t.Errorf("Decode(%q) err = %v want %q", tc.input, err, tc.match)
		}
	}
}

func TestEncoderErrorHandling(t *testing.T) {
	for _, value := range []any{3.14, nil, struct{}{}} {
		if _, err := Encode(value); err == nil || !strings.Contains(err.Error(), "Unsupported type") {
			t.Errorf("Encode(%#v) err = %v", value, err)
		}
	}
	if _, err := Encode(map[any]any{1: []byte("value")}); err == nil || !strings.Contains(err.Error(), "Dictionary keys must be bytes or str") {
		t.Errorf("bad map key err = %v", err)
	}
}

func TorrentBytes(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := Encode(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestSingleFileTorrent(t *testing.T) {
	raw := TorrentBytes(t, map[string]any{
		"announce":      "http://tracker.example.com:8080/announce",
		"comment":       "hello",
		"created by":    "tool",
		"creation date": int64(1700000000),
		"info": map[string]any{
			"name":         "MyFile.mkv",
			"length":       int64(1073741824),
			"piece length": int64(262144),
			"pieces":       []byte("01234567890123456789"),
		},
	})
	info, err := ParseTorrentBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsSingleFile() || info.Name() != "MyFile.mkv" || info.TotalSize() != 1073741824 {
		t.Errorf("info = name %q single %v size %d", info.Name(), info.IsSingleFile(), info.TotalSize())
	}
	files := info.Files()
	if len(files) != 1 || len(files[0].Path) != 1 || files[0].Path[0] != "MyFile.mkv" || files[0].Size != 1073741824 {
		t.Errorf("files = %+v", files)
	}
	if info.Announce() != "http://tracker.example.com:8080/announce" || info.Comment() != "hello" || info.CreatedBy() != "tool" || info.CreationDate() != 1700000000 {
		t.Errorf("metadata accessors wrong")
	}
	if info.PieceLength() != 262144 || string(info.Pieces()) != "01234567890123456789" {
		t.Errorf("pieces metadata wrong: %d %q", info.PieceLength(), info.Pieces())
	}
}

func TestMultiFileTorrent(t *testing.T) {
	raw := TorrentBytes(t, map[string]any{
		"info": map[string]any{
			"name": "Test",
			"files": []any{
				map[string]any{"path": []any{"Season 1", "file1.txt"}, "length": int64(100)},
				map[string]any{"path": []any{"file2.txt"}, "length": int64(200)},
			},
		},
	})
	info, err := ParseTorrentBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	if info.IsSingleFile() || info.TotalSize() != 300 || len(info.Files()) != 2 {
		t.Fatalf("multi info wrong: single=%v size=%d files=%d", info.IsSingleFile(), info.TotalSize(), len(info.Files()))
	}
	if info.Files()[0].Path[0] != "Season 1" || info.Files()[0].Path[1] != "file1.txt" || info.Files()[0].Size != 100 {
		t.Errorf("file 0 = %+v", info.Files()[0])
	}
	if info.Files()[1].Path[0] != "file2.txt" || info.Files()[1].Size != 200 {
		t.Errorf("file 1 = %+v", info.Files()[1])
	}
}

func TestEmptyFilesListAndEncodings(t *testing.T) {
	empty := TorrentBytes(t, map[string]any{"info": map[string]any{"name": "Empty", "files": []any{}}})
	info, err := ParseTorrentBytes(empty)
	if err != nil {
		t.Fatal(err)
	}
	if info.IsSingleFile() || len(info.Files()) != 0 || info.TotalSize() != 0 {
		t.Errorf("empty files info wrong")
	}

	invalidName := TorrentBytes(t, map[string]any{"info": map[string]any{"name": []byte{0xff, 0xfe}, "length": int64(10)}})
	info, err = ParseTorrentBytes(invalidName)
	if err != nil {
		t.Fatal(err)
	}
	if info.Name() != "\uFFFD\uFFFD" {
		t.Errorf("invalid utf8 name = %q", info.Name())
	}

	utf8Name := TorrentBytes(t, map[string]any{"info": map[string]any{"name": "電影", "length": int64(10)}})
	info, _ = ParseTorrentBytes(utf8Name)
	if info.Name() != "電影" {
		t.Errorf("utf8 name = %q", info.Name())
	}
}

func TestParseTorrentFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.torrent")
	raw := TorrentBytes(t, map[string]any{"info": map[string]any{"name": "test.file", "length": int64(1024)}})
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := ParseTorrent(path)
	if err != nil || !info.IsSingleFile() || info.TotalSize() != 1024 {
		t.Fatalf("info = %+v err=%v", info, err)
	}

	if _, err := ParseTorrent(filepath.Join(dir, "absent.torrent")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file err = %v", err)
	}
	invalid := filepath.Join(dir, "invalid.torrent")
	if err := os.WriteFile(invalid, []byte("invalid bencode data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseTorrent(invalid); err == nil {
		t.Error("invalid torrent parsed")
	}
	empty := filepath.Join(dir, "empty.torrent")
	if err := os.WriteFile(empty, []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseTorrent(empty); err == nil {
		t.Error("empty torrent parsed")
	}
}
