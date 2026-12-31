// Package output renders CLI payloads byte-identically to Python's _emit:
// ordered JSON objects, indent=2, ensure_ascii=False and a trailing newline.
package output

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Field is one key/value pair of an ordered JSON object.
type Field struct {
	Key   string
	Value any
}

// Object is an ordered JSON object. Python dicts keep insertion order, which
// json.dumps preserves; Object keeps that order through Go.
type Object []Field

// Obj builds an Object from alternating key (string) and value arguments.
func Obj(kv ...any) Object {
	if len(kv)%2 != 0 {
		panic("output.Obj: odd argument count")
	}
	o := make(Object, 0, len(kv)/2)
	for i := 0; i < len(kv); i += 2 {
		key, ok := kv[i].(string)
		if !ok {
			panic("output.Obj: key is not a string")
		}
		o.Set(key, kv[i+1])
	}
	return o
}

// Get returns the value for key and whether it is present.
func (o Object) Get(key string) (any, bool) {
	for _, f := range o {
		if f.Key == key {
			return f.Value, true
		}
	}
	return nil, false
}

// Index returns the position of key or -1.
func (o Object) Index(key string) int {
	for i, f := range o {
		if f.Key == key {
			return i
		}
	}
	return -1
}

// Set replaces the value in place when key exists (Python dict order rule),
// otherwise appends a new field.
func (o *Object) Set(key string, value any) {
	for i := range *o {
		if (*o)[i].Key == key {
			(*o)[i].Value = value
			return
		}
	}
	*o = append(*o, Field{Key: key, Value: value})
}

// SetDefault sets key only when absent.
func (o *Object) SetDefault(key string, value any) {
	if o.Index(key) < 0 {
		*o = append(*o, Field{Key: key, Value: value})
	}
}

// Pop removes key and returns its value and whether it existed.
func (o *Object) Pop(key string) (any, bool) {
	i := o.Index(key)
	if i < 0 {
		return nil, false
	}
	v := (*o)[i].Value
	*o = append((*o)[:i], (*o)[i+1:]...)
	return v, true
}

// Clone returns a shallow copy.
func (o Object) Clone() Object {
	out := make(Object, len(o))
	copy(out, o)
	return out
}

// ToMap converts an Object to a plain map, recursively converting nested
// Objects and slices.
func (o Object) ToMap() map[string]any {
	m := make(map[string]any, len(o))
	for _, f := range o {
		m[f.Key] = ToPlain(f.Value)
	}
	return m
}

// ToPlain converts ordered Objects into plain maps recursively.
func ToPlain(v any) any {
	switch t := v.(type) {
	case Object:
		return t.ToMap()
	case []Object:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = item.ToMap()
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = ToPlain(item)
		}
		return out
	default:
		return v
	}
}

// Emit writes payload like Python's _emit: it forces an "errors" list (kept in
// place when already present, appended otherwise) and prints indented JSON.
func Emit(w io.Writer, payload any) error {
	normalized, err := withErrors(payload)
	if err != nil {
		return err
	}
	b, err := Marshal(normalized)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = w.Write(b)
	return err
}

func withErrors(payload any) (Object, error) {
	switch p := payload.(type) {
	case Object:
		out := p.Clone()
		v, ok := out.Get("errors")
		if !ok {
			out.Set("errors", []any{})
			return out, nil
		}
		items, err := asList(v)
		if err != nil {
			return nil, err
		}
		out.Set("errors", items)
		return out, nil
	case map[string]any:
		keys := make([]string, 0, len(p))
		for k := range p {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make(Object, 0, len(keys))
		for _, k := range keys {
			out = append(out, Field{Key: k, Value: p[k]})
		}
		v, ok := out.Get("errors")
		if !ok {
			out.Set("errors", []any{})
			return out, nil
		}
		items, err := asList(v)
		if err != nil {
			return nil, err
		}
		out.Set("errors", items)
		return out, nil
	default:
		return nil, fmt.Errorf("output.Emit: payload must be output.Object or map[string]any, got %T", payload)
	}
}

func asList(v any) ([]any, error) {
	if v == nil {
		return []any{}, nil
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			return []any{}, nil
		}
		out := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out[i] = rv.Index(i).Interface()
		}
		return out, nil
	case reflect.String:
		// Python list("ab") -> ["a", "b"].
		out := make([]any, 0, utf8.RuneCountInString(rv.String()))
		for _, r := range rv.String() {
			out = append(out, string(r))
		}
		return out, nil
	case reflect.Map:
		keys := rv.MapKeys()
		out := make([]any, 0, len(keys))
		for _, k := range keys {
			out = append(out, k.Interface())
		}
		return out, nil
	default:
		return nil, fmt.Errorf("output.Emit: errors must be a list, got %T", v)
	}
}

// Marshal renders v as JSON with Python json.dumps(..., ensure_ascii=False,
// indent=2) formatting, without the trailing newline.
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeValue(&buf, v, 0); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeIndent(buf *bytes.Buffer, depth int) {
	for i := 0; i < depth; i++ {
		buf.WriteString("  ")
	}
}

func writeValue(buf *bytes.Buffer, v any, depth int) error {
	if v == nil {
		buf.WriteString("null")
		return nil
	}
	switch t := v.(type) {
	case Object:
		return writeObject(buf, t, depth)
	case *Object:
		if t == nil {
			buf.WriteString("null")
			return nil
		}
		return writeObject(buf, *t, depth)
	case []Field:
		return writeObject(buf, Object(t), depth)
	case []any:
		return writeArray(buf, t, depth)
	case []Object:
		arr := make([]any, len(t))
		for i := range t {
			arr[i] = t[i]
		}
		return writeArray(buf, arr, depth)
	case string:
		writeString(buf, t)
		return nil
	case bool:
		if t {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
		return nil
	case int:
		buf.WriteString(strconv.FormatInt(int64(t), 10))
		return nil
	case int8:
		buf.WriteString(strconv.FormatInt(int64(t), 10))
		return nil
	case int16:
		buf.WriteString(strconv.FormatInt(int64(t), 10))
		return nil
	case int32:
		buf.WriteString(strconv.FormatInt(int64(t), 10))
		return nil
	case int64:
		buf.WriteString(strconv.FormatInt(t, 10))
		return nil
	case uint:
		buf.WriteString(strconv.FormatUint(uint64(t), 10))
		return nil
	case uint8:
		buf.WriteString(strconv.FormatUint(uint64(t), 10))
		return nil
	case uint16:
		buf.WriteString(strconv.FormatUint(uint64(t), 10))
		return nil
	case uint32:
		buf.WriteString(strconv.FormatUint(uint64(t), 10))
		return nil
	case uint64:
		buf.WriteString(strconv.FormatUint(t, 10))
		return nil
	case float32:
		buf.WriteString(formatFloat(float64(t)))
		return nil
	case float64:
		buf.WriteString(formatFloat(t))
		return nil
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		obj := make(Object, 0, len(keys))
		for _, k := range keys {
			obj = append(obj, Field{Key: k, Value: t[k]})
		}
		return writeObject(buf, obj, depth)
	case map[string]int:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		obj := make(Object, 0, len(keys))
		for _, k := range keys {
			obj = append(obj, Field{Key: k, Value: t[k]})
		}
		return writeObject(buf, obj, depth)
	}

	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface:
		if rv.IsNil() {
			buf.WriteString("null")
			return nil
		}
		return writeValue(buf, rv.Elem().Interface(), depth)
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			buf.WriteString("[]")
			return nil
		}
		arr := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			arr[i] = rv.Index(i).Interface()
		}
		return writeArray(buf, arr, depth)
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			return fmt.Errorf("output.Marshal: unsupported map key type %s", rv.Type().Key())
		}
		keys := rv.MapKeys()
		names := make([]string, len(keys))
		for i, k := range keys {
			names[i] = k.String()
		}
		sort.Strings(names)
		obj := make(Object, 0, len(names))
		for _, name := range names {
			obj = append(obj, Field{Key: name, Value: rv.MapIndex(reflect.ValueOf(name)).Interface()})
		}
		return writeObject(buf, obj, depth)
	case reflect.Struct:
		fields := structFields(rv)
		return writeObject(buf, fields, depth)
	default:
		return fmt.Errorf("output.Marshal: unsupported type %T", v)
	}
}

func structFields(rv reflect.Value) Object {
	rt := rv.Type()
	fields := make(Object, 0, rt.NumField())
	for i := 0; i < rt.NumField(); i++ {
		sf := rt.Field(i)
		if sf.PkgPath != "" {
			continue // unexported
		}
		tag := sf.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name := sf.Name
		omitempty := false
		if tag != "" {
			parts := strings.Split(tag, ",")
			if parts[0] != "" {
				name = parts[0]
			}
			for _, option := range parts[1:] {
				if option == "omitempty" {
					omitempty = true
				}
			}
		}
		fv := rv.Field(i)
		if omitempty && fv.IsZero() {
			continue
		}
		fields = append(fields, Field{Key: name, Value: fv.Interface()})
	}
	return fields
}

func writeObject(buf *bytes.Buffer, obj Object, depth int) error {
	if len(obj) == 0 {
		buf.WriteString("{}")
		return nil
	}
	buf.WriteString("{\n")
	for i, f := range obj {
		writeIndent(buf, depth+1)
		writeString(buf, f.Key)
		buf.WriteString(": ")
		if err := writeValue(buf, f.Value, depth+1); err != nil {
			return err
		}
		if i < len(obj)-1 {
			buf.WriteByte(',')
		}
		buf.WriteByte('\n')
	}
	writeIndent(buf, depth)
	buf.WriteByte('}')
	return nil
}

func writeArray(buf *bytes.Buffer, arr []any, depth int) error {
	if len(arr) == 0 {
		buf.WriteString("[]")
		return nil
	}
	buf.WriteString("[\n")
	for i, item := range arr {
		writeIndent(buf, depth+1)
		if err := writeValue(buf, item, depth+1); err != nil {
			return err
		}
		if i < len(arr)-1 {
			buf.WriteByte(',')
		}
		buf.WriteByte('\n')
	}
	writeIndent(buf, depth)
	buf.WriteByte(']')
	return nil
}

func writeString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(buf, `\u%04x`, r)
			} else if r == utf8.RuneError {
				buf.WriteRune(r)
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
}

// formatFloat matches Python repr(float) closely enough for JSON output:
// integral floats keep ".0" and the scientific threshold is 1e16 / 1e-05.
func formatFloat(f float64) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if math.IsInf(f, 1) {
		return "Infinity"
	}
	if math.IsInf(f, -1) {
		return "-Infinity"
	}
	neg := math.Signbit(f)
	abs := math.Abs(f)
	if abs == 0 {
		if neg {
			return "-0.0"
		}
		return "0.0"
	}
	formatted := strconv.FormatFloat(abs, 'e', -1, 64)
	epos := strings.IndexByte(formatted, 'e')
	mantissa := formatted[:epos]
	exp, _ := strconv.Atoi(formatted[epos+1:])
	digits := strings.Replace(mantissa, ".", "", 1)
	var out string
	if exp < -4 || exp >= 16 {
		if len(digits) == 1 {
			out = digits + "e" + formatExponent(exp)
		} else {
			out = digits[:1] + "." + digits[1:] + "e" + formatExponent(exp)
		}
	} else if exp >= 0 {
		if exp+1 >= len(digits) {
			out = digits + strings.Repeat("0", exp+1-len(digits)) + ".0"
		} else {
			out = digits[:exp+1] + "." + digits[exp+1:]
		}
	} else {
		out = "0." + strings.Repeat("0", -exp-1) + digits
	}
	if neg {
		return "-" + out
	}
	return out
}

func formatExponent(exp int) string {
	sign := "+"
	if exp < 0 {
		sign = "-"
		exp = -exp
	}
	digits := strconv.Itoa(exp)
	if len(digits) < 2 {
		digits = "0" + digits
	}
	return sign + digits
}

// Decode parses JSON preserving object key order. Objects become Object,
// arrays []any, integral numbers int64, other numbers float64, strings string,
// booleans bool and null nil.
func Decode(data []byte) (any, error) {
	p := &parser{data: data}
	p.skipSpace()
	v, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	return v, nil
}

type parser struct {
	data []byte
	pos  int
}

func (p *parser) skipSpace() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *parser) parseValue() (any, error) {
	if p.pos >= len(p.data) {
		return nil, errors.New("unexpected end of JSON input")
	}
	switch c := p.data[p.pos]; {
	case c == '{':
		return p.parseObject()
	case c == '[':
		return p.parseArray()
	case c == '"':
		return p.parseString()
	case c == 't':
		if p.consumeLiteral("true") {
			return true, nil
		}
		return nil, p.errAt("invalid literal")
	case c == 'f':
		if p.consumeLiteral("false") {
			return false, nil
		}
		return nil, p.errAt("invalid literal")
	case c == 'n':
		if p.consumeLiteral("null") {
			return nil, nil
		}
		return nil, p.errAt("invalid literal")
	case c == '-' || (c >= '0' && c <= '9'):
		return p.parseNumber()
	default:
		return nil, p.errAt(fmt.Sprintf("unexpected character %q", c))
	}
}

func (p *parser) errAt(msg string) error {
	return fmt.Errorf("invalid JSON at position %d: %s", p.pos, msg)
}

func (p *parser) consumeLiteral(lit string) bool {
	if len(p.data)-p.pos < len(lit) || string(p.data[p.pos:p.pos+len(lit)]) != lit {
		return false
	}
	p.pos += len(lit)
	return true
}

func (p *parser) parseObject() (Object, error) {
	p.pos++ // {
	obj := Object{}
	p.skipSpace()
	if p.pos < len(p.data) && p.data[p.pos] == '}' {
		p.pos++
		return obj, nil
	}
	for {
		p.skipSpace()
		if p.pos >= len(p.data) || p.data[p.pos] != '"' {
			return nil, p.errAt("object key must be a string")
		}
		key, err := p.parseString()
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		if p.pos >= len(p.data) || p.data[p.pos] != ':' {
			return nil, p.errAt("expected ':' after object key")
		}
		p.pos++
		p.skipSpace()
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		obj.Set(key, val)
		p.skipSpace()
		if p.pos >= len(p.data) {
			return nil, p.errAt("unterminated object")
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
			continue
		case '}':
			p.pos++
			return obj, nil
		default:
			return nil, p.errAt("expected ',' or '}' in object")
		}
	}
}

func (p *parser) parseArray() ([]any, error) {
	p.pos++ // [
	arr := []any{}
	p.skipSpace()
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		return arr, nil
	}
	for {
		p.skipSpace()
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		arr = append(arr, val)
		p.skipSpace()
		if p.pos >= len(p.data) {
			return nil, p.errAt("unterminated array")
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
			continue
		case ']':
			p.pos++
			return arr, nil
		default:
			return nil, p.errAt("expected ',' or ']' in array")
		}
	}
}

func (p *parser) parseString() (string, error) {
	start := p.pos
	p.pos++ // opening quote
	var sb strings.Builder
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		if c == '"' {
			p.pos++
			return sb.String(), nil
		}
		if c == '\\' {
			p.pos++
			if p.pos >= len(p.data) {
				return "", p.errAt("unterminated escape")
			}
			esc := p.data[p.pos]
			p.pos++
			switch esc {
			case '"', '\\', '/':
				sb.WriteByte(esc)
			case 'b':
				sb.WriteByte('\b')
			case 'f':
				sb.WriteByte('\f')
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			case 'u':
				r, err := p.parseHex4()
				if err != nil {
					return "", err
				}
				if r >= 0xD800 && r <= 0xDBFF {
					if p.pos+1 < len(p.data) && p.data[p.pos] == '\\' && p.data[p.pos+1] == 'u' {
						p.pos += 2
						low, err := p.parseHex4()
						if err != nil {
							return "", err
						}
						if low >= 0xDC00 && low <= 0xDFFF {
							r = 0x10000 + ((r - 0xD800) << 10) + (low - 0xDC00)
						} else {
							sb.WriteRune(utf8.RuneError)
							r = low
						}
					} else {
						sb.WriteRune(utf8.RuneError)
						continue
					}
				}
				sb.WriteRune(r)
			default:
				return "", p.errAt("invalid escape sequence")
			}
			continue
		}
		if c < 0x20 {
			return "", p.errAt("control character in string")
		}
		if c < utf8.RuneSelf {
			sb.WriteByte(c)
			p.pos++
			continue
		}
		r, size := utf8.DecodeRune(p.data[p.pos:])
		if r == utf8.RuneError && size == 1 {
			sb.WriteRune(utf8.RuneError)
			p.pos++
			continue
		}
		sb.Write(p.data[p.pos : p.pos+size])
		p.pos += size
	}
	p.pos = start
	return "", p.errAt("unterminated string")
}

func (p *parser) parseHex4() (rune, error) {
	if p.pos+4 > len(p.data) {
		return 0, p.errAt("incomplete \\u escape")
	}
	v, err := strconv.ParseUint(string(p.data[p.pos:p.pos+4]), 16, 32)
	if err != nil {
		return 0, p.errAt("invalid \\u escape")
	}
	p.pos += 4
	return rune(v), nil
}

func (p *parser) parseNumber() (any, error) {
	start := p.pos
	if p.data[p.pos] == '-' {
		p.pos++
	}
	if p.pos >= len(p.data) || p.data[p.pos] < '0' || p.data[p.pos] > '9' {
		return nil, p.errAt("invalid number")
	}
	if p.data[p.pos] == '0' {
		p.pos++
	} else {
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
	}
	isFloat := false
	if p.pos < len(p.data) && p.data[p.pos] == '.' {
		isFloat = true
		p.pos++
		if p.pos >= len(p.data) || p.data[p.pos] < '0' || p.data[p.pos] > '9' {
			return nil, p.errAt("invalid number fraction")
		}
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
	}
	if p.pos < len(p.data) && (p.data[p.pos] == 'e' || p.data[p.pos] == 'E') {
		isFloat = true
		p.pos++
		if p.pos < len(p.data) && (p.data[p.pos] == '+' || p.data[p.pos] == '-') {
			p.pos++
		}
		if p.pos >= len(p.data) || p.data[p.pos] < '0' || p.data[p.pos] > '9' {
			return nil, p.errAt("invalid number exponent")
		}
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
	}
	text := string(p.data[start:p.pos])
	if !isFloat {
		if i, err := strconv.ParseInt(text, 10, 64); err == nil {
			return i, nil
		}
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return nil, p.errAt("invalid number")
	}
	return f, nil
}
