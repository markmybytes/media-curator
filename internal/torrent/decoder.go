// Package torrent ports media_curator/features/torrent: the bencode codec and
// .torrent metadata parser.
package torrent

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strconv"
)

// Encode encodes a value to bencode. Supported Go types: integers, string,
// []byte, slices/arrays, maps with string/[]byte-like keys.
func Encode(data any) ([]byte, error) {
	var buf bytes.Buffer
	if err := encodeValue(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func encodeValue(buf *bytes.Buffer, data any) error {
	if data == nil {
		return errors.New("Unsupported type for bencode: <nil>")
	}
	switch v := data.(type) {
	case string:
		b := []byte(v)
		fmt.Fprintf(buf, "%d:", len(b))
		buf.Write(b)
		return nil
	case []byte:
		fmt.Fprintf(buf, "%d:", len(v))
		buf.Write(v)
		return nil
	case int:
		fmt.Fprintf(buf, "i%de", v)
		return nil
	case int8:
		fmt.Fprintf(buf, "i%de", v)
		return nil
	case int16:
		fmt.Fprintf(buf, "i%de", v)
		return nil
	case int32:
		fmt.Fprintf(buf, "i%de", v)
		return nil
	case int64:
		fmt.Fprintf(buf, "i%de", v)
		return nil
	case uint:
		fmt.Fprintf(buf, "i%de", v)
		return nil
	case uint8:
		fmt.Fprintf(buf, "i%de", v)
		return nil
	case uint16:
		fmt.Fprintf(buf, "i%de", v)
		return nil
	case uint32:
		fmt.Fprintf(buf, "i%de", v)
		return nil
	case uint64:
		fmt.Fprintf(buf, "i%de", v)
		return nil
	case []any:
		buf.WriteByte('l')
		for _, item := range v {
			if err := encodeValue(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte('e')
		return nil
	case []string:
		buf.WriteByte('l')
		for _, item := range v {
			if err := encodeValue(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte('e')
		return nil
	case []int:
		buf.WriteByte('l')
		for _, item := range v {
			if err := encodeValue(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte('e')
		return nil
	case map[string]any:
		return encodeDict(buf, v)
	case map[string]int:
		m := make(map[string]any, len(v))
		for k, item := range v {
			m[k] = item
		}
		return encodeDict(buf, m)
	case map[string]string:
		m := make(map[string]any, len(v))
		for k, item := range v {
			m[k] = item
		}
		return encodeDict(buf, m)
	}

	rv := reflect.ValueOf(data)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		buf.WriteByte('l')
		for i := 0; i < rv.Len(); i++ {
			if err := encodeValue(buf, rv.Index(i).Interface()); err != nil {
				return err
			}
		}
		buf.WriteByte('e')
		return nil
	case reflect.Map:
		return encodeReflectMap(buf, rv)
	default:
		return fmt.Errorf("Unsupported type for bencode: %T", data)
	}
}

func encodeDict(buf *bytes.Buffer, data map[string]any) error {
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	buf.WriteByte('d')
	for _, k := range keys {
		if err := encodeValue(buf, []byte(k)); err != nil {
			return err
		}
		if err := encodeValue(buf, data[k]); err != nil {
			return err
		}
	}
	buf.WriteByte('e')
	return nil
}

func encodeReflectMap(buf *bytes.Buffer, rv reflect.Value) error {
	type entry struct {
		keyBytes []byte
		value    any
	}
	entries := make([]entry, 0, rv.Len())
	iter := rv.MapRange()
	for iter.Next() {
		k := iter.Key()
		var kb []byte
		switch k.Kind() {
		case reflect.String:
			kb = []byte(k.String())
		case reflect.Slice:
			if k.Type().Elem().Kind() == reflect.Uint8 {
				kb = append([]byte(nil), k.Bytes()...)
			} else {
				return fmt.Errorf("Dictionary keys must be bytes or str, got %s", k.Type())
			}
		case reflect.Array:
			if k.Type().Elem().Kind() == reflect.Uint8 {
				b := make([]byte, k.Len())
				for i := 0; i < k.Len(); i++ {
					b[i] = byte(k.Index(i).Uint())
				}
				kb = b
			} else {
				return fmt.Errorf("Dictionary keys must be bytes or str, got %s", k.Type())
			}
		default:
			return fmt.Errorf("Dictionary keys must be bytes or str, got %s", k.Type())
		}
		entries = append(entries, entry{keyBytes: kb, value: iter.Value().Interface()})
	}
	sort.Slice(entries, func(i, j int) bool { return bytes.Compare(entries[i].keyBytes, entries[j].keyBytes) < 0 })
	buf.WriteByte('d')
	for _, e := range entries {
		if err := encodeValue(buf, e.keyBytes); err != nil {
			return err
		}
		if err := encodeValue(buf, e.value); err != nil {
			return err
		}
	}
	buf.WriteByte('e')
	return nil
}

// Decode decodes bencode-encoded bytes. Dictionaries become map[string]any
// (keys are raw bytes held in Go strings), byte strings become []byte,
// integers int64 and lists []any.
func Decode(data []byte) (any, error) {
	d := &decoder{data: data}
	value, _, err := d.decodeAny(0)
	if err != nil {
		return nil, err
	}
	return value, nil
}

type decoder struct {
	data []byte
}

func (d *decoder) decodeAny(i int) (any, int, error) {
	if i >= len(d.data) {
		return nil, i, fmt.Errorf("Unexpected end of data at position %d", i)
	}
	c := d.data[i]
	switch {
	case c == 'i':
		end := bytes.IndexByte(d.data[i:], 'e')
		if end < 0 {
			return nil, i, errors.New("subsection not found")
		}
		end += i
		text := string(d.data[i+1 : end])
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, i, fmt.Errorf("invalid literal for int() with base 10: %s", text)
		}
		return n, end + 1, nil
	case c == 'l':
		list := []any{}
		i++
		for {
			if i >= len(d.data) {
				return nil, i, fmt.Errorf("Unexpected end of data at position %d", i)
			}
			if d.data[i] == 'e' {
				return list, i + 1, nil
			}
			item, next, err := d.decodeAny(i)
			if err != nil {
				return nil, i, err
			}
			list = append(list, item)
			i = next
		}
	case c == 'd':
		dict := map[string]any{}
		i++
		for {
			if i >= len(d.data) {
				return nil, i, fmt.Errorf("Unexpected end of data at position %d", i)
			}
			if d.data[i] == 'e' {
				return dict, i + 1, nil
			}
			key, next, err := d.decodeAny(i)
			if err != nil {
				return nil, i, err
			}
			keyBytes, ok := key.([]byte)
			if !ok {
				return nil, i, errors.New("Dictionary keys must be bytes")
			}
			value, nextValue, err := d.decodeAny(next)
			if err != nil {
				return nil, next, err
			}
			dict[string(keyBytes)] = value
			i = nextValue
		}
	case c >= '0' && c <= '9':
		colon := bytes.IndexByte(d.data[i:], ':')
		if colon < 0 {
			return nil, i, errors.New("subsection not found")
		}
		colon += i
		length, err := strconv.Atoi(string(d.data[i:colon]))
		if err != nil {
			return nil, i, err
		}
		end := colon + 1 + length
		if end > len(d.data) {
			return nil, i, fmt.Errorf("String length %d exceeds available data at position %d", length, i)
		}
		out := make([]byte, length)
		copy(out, d.data[colon+1:end])
		return out, end, nil
	default:
		return nil, i, fmt.Errorf("Invalid bencode character at position %d: %s", i, string(rune(c)))
	}
}
