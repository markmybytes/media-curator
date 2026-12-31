package subtitles

import (
	"reflect"
	"testing"
)

func TestPairsWithStem(t *testing.T) {
	cases := map[string]bool{
		"Show - 01.srt":         true,
		"Show - 01.cht.srt":     true,
		"Show - 01_chs.ass":     true,
		"Show - 01 - signs.ass": true,
		"Show - 010.cht.srt":    false,
		"Show - 02.cht.srt":     false,
		"Other.cht.srt":         false,
	}
	for name, want := range cases {
		if got := PairsWithStem(name, "Show - 01"); got != want {
			t.Errorf("PairsWithStem(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestNormalizedSubtitleName(t *testing.T) {
	cases := map[string]string{
		"Show - 01.srt":                  "Show - 01.srt",
		"Show - 01.cht.srt":              "Show - 01.zh-hant.srt",
		"Show - 01.CHT.srt":              "Show - 01.zh-hant.srt",
		"Show - 01_chs.ass":              "Show - 01.zh-hans.ass",
		"Show - 01 - signs.ass":          "Show - 01.signs.ass",
		"Show - 01.chs.forced.srt":       "Show - 01.zh-hans.forced.srt",
		"Show - 01.eng.sdh.srt":          "Show - 01.en.sdh.srt",
		"Show - 01.zho.SRT":              "Show - 01.zho.srt",
		"Show - 01.chs.1080p.srt":        "Show - 01.1080p.zh-hans.srt",
		"Show - 01.1080p.chs.forced.srt": "Show - 01.1080p.zh-hans.forced.srt",
	}
	for name, want := range cases {
		if got := NormalizedSubtitleName(name, "Show - 01", nil); got != want {
			t.Errorf("NormalizedSubtitleName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestLocaleAliases(t *testing.T) {
	cases := map[string]string{
		"Movie.zh-tw.srt": "Movie.zh-tw.srt",
		"Movie.zh-hk.srt": "Movie.zh-hk.srt",
		"Movie.zh-cn.srt": "Movie.zh-cn.srt",
		"Movie.sc.srt":    "Movie.zh-hans.srt",
		"Movie.jpn.srt":   "Movie.ja.srt",
	}
	for name, want := range cases {
		if got := NormalizedSubtitleName(name, "Movie", nil); got != want {
			t.Errorf("NormalizedSubtitleName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestNormalizeLocaleToken(t *testing.T) {
	cases := map[string]string{
		"chs": "zh-hans", "sc": "zh-hans", "gb": "zh-hans",
		"big5": "zh-hant", "cht": "zh-hant", "tc": "zh-hant", "繁": "zh-hant",
		"CHT": "zh-hant", "ZH-CN": "zh-cn", "zh-TW": "zh-tw", "zh-Hans": "zh-hans",
		"EN-US": "en-us", "eng": "en", "jpn": "ja", "foo": "foo", "forced": "forced",
	}
	for token, want := range cases {
		if got := NormalizeLocaleToken(token); got != want {
			t.Errorf("NormalizeLocaleToken(%q) = %q, want %q", token, got, want)
		}
	}
}

func TestCompoundAndContext(t *testing.T) {
	if got := NormalizedSubtitleName("Movie.chs&cht.srt", "Movie", nil); got != "Movie.zh-hant.srt" {
		t.Errorf("compound = %q", got)
	}
	ja := "ja"
	if got := NormalizedSubtitleName("Show - 01.jpn.eng.srt", "Show - 01", &ja); got != "Show - 01.en.srt" {
		t.Errorf("context = %q", got)
	}
	if got := NormalizedSubtitleName("Show - 01.jpn.srt", "Show - 01", &ja); got != "Show - 01.ja.srt" {
		t.Errorf("native = %q", got)
	}
	zh := "zh"
	if got := NormalizedSubtitleName("Show - 01.cht&eng.srt", "Show - 01", &zh); got != "Show - 01.en.srt" {
		t.Errorf("zh bilingual = %q", got)
	}
}

func TestResolveSubtitleLocale(t *testing.T) {
	zh := "zh"
	ja := "ja"
	cases := []struct {
		tokens []string
		orig   *string
		tag    string
		notes  []string
	}{
		{[]string{"chs", "cht"}, nil, "zh-hant", []string{}},
		{[]string{"chs&cht"}, nil, "zh-hant", []string{}},
		{[]string{"zh-cn", "zh-tw"}, nil, "zh-hant", []string{}},
		{[]string{"cht", "eng"}, &zh, "en", []string{}},
		{[]string{"cht"}, &zh, "zh-hant", []string{"native_only_possible_sdh"}},
		{[]string{"jp", "en"}, nil, "ja", []string{"ambiguous_multi_language"}},
		{[]string{"jp", "en"}, &ja, "en", []string{}},
		{[]string{"jpn"}, &ja, "ja", []string{"native_only_possible_sdh"}},
		{[]string{"jpn", "ja"}, &ja, "ja", []string{"native_only_possible_sdh"}},
		{[]string{"chs"}, nil, "zh-hans", []string{}},
		{[]string{}, nil, "", []string{}},
	}
	for _, c := range cases {
		tag, notes := ResolveSubtitleLocale(c.tokens, c.orig)
		if tag != c.tag || !reflect.DeepEqual(notes, c.notes) {
			t.Errorf("Resolve(%v) = %q %v, want %q %v", c.tokens, tag, notes, c.tag, c.notes)
		}
	}
}

func TestLanguageTagRightmost(t *testing.T) {
	if got := NormalizedSubtitleName("Movie.chs.1080p.srt", "Movie", nil); got != "Movie.1080p.zh-hans.srt" {
		t.Errorf("got %q", got)
	}
	if got := NormalizedSubtitleName("Movie.chs.forced.srt", "Movie", nil); got != "Movie.zh-hans.forced.srt" {
		t.Errorf("got %q", got)
	}
}
