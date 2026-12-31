package subtitles_test

import (
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/mapping"
	"github.com/markmybytes/media-curator/internal/subtitles"
)

func randText(rng *rand.Rand, alphabet string, minLen, maxLen int) string {
	n := minLen + rng.Intn(maxLen-minLen+1)
	var sb strings.Builder
	for i := 0; i < n; i++ {
		sb.WriteByte(alphabet[rng.Intn(len(alphabet))])
	}
	return sb.String()
}

func TestNormalizeLocaleTokenTotal(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	alphabet := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 -_繁簡"
	for i := 0; i < 200; i++ {
		token := randText(rng, alphabet, 1, 10)
		result := subtitles.NormalizeLocaleToken(token)
		if result == "" {
			t.Fatalf("empty normalization for %q", token)
		}
	}
}

func TestNormalizedSubtitleNameSafe(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	safe := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 ()-_"
	exts := []string{".srt", ".SRT", ".ass", ".Ass", ".vtt"}
	langs := []*string{nil, strPtr("zh"), strPtr("ja"), strPtr("en")}
	for i := 0; i < 300; i++ {
		base := randText(rng, safe, 1, 8)
		ext := exts[rng.Intn(len(exts))]
		videoStem := randText(rng, safe, 1, 8)
		lang := langs[rng.Intn(len(langs))]
		subtitle := filepath.Join("staging", "S"+base+ext)
		name, notes := subtitles.NormalizedSubtitleNameWithNotes(subtitle, videoStem, lang)
		if name == "" || !strings.HasSuffix(name, strings.ToLower(ext)) ||
			strings.Contains(name, "/") || strings.Contains(name, "\\") || notes == nil {
			t.Fatalf("unsafe name %q notes=%v (base=%q stem=%q)", name, notes, base, videoStem)
		}
	}
}

func TestExplicitRegionalNeverCollapses(t *testing.T) {
	for _, tag := range []string{"zh-tw", "zh-hk", "zh-cn"} {
		for _, cased := range []string{tag, strings.ToUpper(tag), mixedCase(tag)} {
			for _, left := range []string{"", " ", "\t"} {
				for _, right := range []string{"", " ", "\t"} {
					token := left + cased + right
					if got := subtitles.NormalizeLocaleToken(token); got != tag {
						t.Fatalf("NormalizeLocaleToken(%q) = %q want %q", token, got, tag)
					}
				}
			}
		}
	}
}

func mixedCase(s string) string {
	out := []byte(s)
	for i := 0; i < len(out); i += 2 {
		if out[i] >= 'a' && out[i] <= 'z' {
			out[i] -= 32
		}
	}
	return string(out)
}

func TestChineseFamilyClosure(t *testing.T) {
	zhTokens := []string{"zh-hant", "zh-hans", "zh-tw", "zh-hk", "zh-cn", "cht", "tc", "chs", "sc", "big5"}
	canonical := map[string]bool{"zh-hant": true, "zh-hans": true, "zh-tw": true, "zh-hk": true, "zh-cn": true}
	zh := "zh"
	rng := rand.New(rand.NewSource(3))
	for i := 0; i < 200; i++ {
		var tokens []string
		n := 1 + rng.Intn(5)
		for j := 0; j < n; j++ {
			tokens = append(tokens, zhTokens[rng.Intn(len(zhTokens))])
		}
		tag, notes := subtitles.ResolveSubtitleLocale(tokens, &zh)
		if !canonical[tag] || !reflect.DeepEqual(notes, []string{"native_only_possible_sdh"}) {
			t.Fatalf("tokens %v -> %q %v", tokens, tag, notes)
		}
	}
	nonNative := []string{"eng", "en", "jpn", "ja", "jp", "fr", "de", "EN-US"}
	for i := 0; i < 200; i++ {
		var tokens []string
		zhCount := rng.Intn(5)
		for j := 0; j < zhCount; j++ {
			tokens = append(tokens, zhTokens[rng.Intn(len(zhTokens))])
		}
		otherCount := 1 + rng.Intn(2)
		for j := 0; j < otherCount; j++ {
			tokens = append(tokens, nonNative[rng.Intn(len(nonNative))])
		}
		tag, notes := subtitles.ResolveSubtitleLocale(tokens, &zh)
		if canonical[tag] || notes == nil {
			t.Fatalf("tokens %v -> %q %v", tokens, tag, notes)
		}
	}
}

func TestLanguageTokenRightmostRoundTrip(t *testing.T) {
	languageTokens := []string{
		"zh-tw", "ZH-TW", "zh-hk", "Zh-HK", "zh-cn", "zh-hant", "ZH-HANT",
		"zh-hans", "cht", "CHT", "tc", "sc", "chs", "CHS", "big5", "eng",
		"ENG", "jpn", "JP", "jp", "en", "ja", "en-us", "EN-US", "EN", "ZZ", "chs&cht", "CHT&ENG",
	}
	extraTokens := []string{
		"forced", "FORCED", "sdh", "signs", "cc", "hi", "sub", "subs", "foreign",
		"default", "1080p", "x264", "web", "Movie", "x265", "AAC",
	}
	langs := []*string{nil, strPtr("zh"), strPtr("ja"), strPtr("en")}
	rng := rand.New(rand.NewSource(4))
	for i := 0; i < 200; i++ {
		var tokens []string
		extraCount := rng.Intn(4)
		var extras []string
		for j := 0; j < extraCount; j++ {
			extras = append(extras, extraTokens[rng.Intn(len(extraTokens))])
		}
		splitAt := rng.Intn(len(extras) + 1)
		tokens = append(tokens, extras[:splitAt]...)
		langCount := 1 + rng.Intn(2)
		for j := 0; j < langCount; j++ {
			tokens = append(tokens, languageTokens[rng.Intn(len(languageTokens))])
		}
		tokens = append(tokens, extras[splitAt:]...)
		videoStem := "Show - 01 " + randText(rng, "abcdefghijklmnopqrstuvwxyz ", 0, 8)
		ext := []string{".srt", ".SRT", ".ass"}[rng.Intn(3)]
		subtitle := filepath.Join("staging", videoStem+"."+strings.Join(tokens, ".")+ext)
		name, _ := subtitles.NormalizedSubtitleNameWithNotes(subtitle, videoStem, langs[rng.Intn(len(langs))])
		stem := fileops.Stem(name)
		stemTokens := make([]string, 0)
		for _, token := range strings.Split(stem, ".") {
			if token != "" {
				stemTokens = append(stemTokens, token)
			}
		}
		for len(stemTokens) > 0 && subtitles.FlagTokens[strings.ToLower(stemTokens[len(stemTokens)-1])] {
			stemTokens = stemTokens[:len(stemTokens)-1]
		}
		recognized := false
		for _, token := range stemTokens {
			if subtitles.IsRecognizedLanguageToken(token) {
				recognized = true
			}
		}
		if recognized {
			last := stemTokens[len(stemTokens)-1]
			if !subtitles.IsRecognizedLanguageToken(last) || subtitles.NormalizeLocaleToken(last) != last {
				t.Fatalf("name %q tokens %v last %q", name, stemTokens, last)
			}
		}
	}
}

func TestMappingRangeInvariants(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	for i := 0; i < 200; i++ {
		count := 1 + rng.Intn(5)
		episodes := make([]any, 0, count)
		for j := 0; j < count; j++ {
			season := rng.Intn(4)
			episode := rng.Intn(9)
			span := rng.Intn(4)
			entry := map[string]any{
				"file": "Show - " + itoa(j) + ".mkv", "season": season,
				"episode": episode, "title": "Episode",
			}
			if span > 0 {
				entry["episode_end"] = episode + span
			}
			episodes = append(episodes, entry)
		}
		_, err := mapping.FromDict(map[string]any{
			"series": map[string]any{"title": "Show"}, "episodes": episodes,
		})
		if err != nil {
			continue
		}
		m, _ := mapping.FromDict(map[string]any{
			"series": map[string]any{"title": "Show"}, "episodes": episodes,
		})
		bySeason := map[int64][][2]int64{}
		for _, ep := range m.Episodes {
			end := ep.Episode
			if ep.EpisodeEnd != nil {
				end = *ep.EpisodeEnd
			}
			bySeason[ep.Season] = append(bySeason[ep.Season], [2]int64{ep.Episode, end})
		}
		for _, ranges := range bySeason {
			// sort by start
			for a := 0; a < len(ranges); a++ {
				for b := a + 1; b < len(ranges); b++ {
					if ranges[b][0] < ranges[a][0] {
						ranges[a], ranges[b] = ranges[b], ranges[a]
					}
				}
			}
			for k := 0; k+1 < len(ranges); k++ {
				if ranges[k+1][0] <= ranges[k][1] {
					t.Fatalf("overlap accepted: %v", ranges)
				}
			}
		}
	}

	// forced overlap rejected
	for i := 0; i < 100; i++ {
		season := rng.Intn(4)
		start := rng.Intn(21)
		width := 1 + rng.Intn(5)
		extra := rng.Intn(4)
		episodes := []any{
			map[string]any{"file": "Show - 01.mkv", "season": season, "episode": start, "episode_end": start + width, "title": "Batch one"},
			map[string]any{"file": "Show - 02.mkv", "season": season, "episode": start + 1, "episode_end": start + 1 + extra, "title": "Batch two"},
		}
		_, err := mapping.FromDict(map[string]any{"series": map[string]any{"title": "Show"}, "episodes": episodes})
		if err == nil || !strings.Contains(err.Error(), "overlap") {
			t.Fatalf("forced overlap not rejected: %v", err)
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

func strPtr(s string) *string { return &s }

func TestFolderNameErrorTotalAndRejects(t *testing.T) {
	devices := []string{"CON", "PRN", "AUX", "NUL"}
	for i := 1; i <= 9; i++ {
		devices = append(devices, "COM"+itoa(i), "LPT"+itoa(i))
	}
	badChars := []string{"/", "\\", "<", ">", ":", "\"", "|", "?", "*", "\x00"}
	for _, bad := range badChars {
		if fileops.FolderNameError("abc"+bad+"xyz") == "" {
			t.Errorf("bad char %q accepted", bad)
		}
	}
	for _, tail := range []string{".", " ", "..", " .", ". ", "  "} {
		if fileops.FolderNameError("Movie"+tail) == "" {
			t.Errorf("trailing %q accepted", tail)
		}
	}
	for _, name := range []string{".", ".."} {
		if fileops.FolderNameError(name) == "" {
			t.Errorf("dot name %q accepted", name)
		}
	}
	for _, device := range devices {
		for _, transform := range []func(string) string{strings.ToLower, strings.ToUpper, func(s string) string {
			if s == "" {
				return s
			}
			return strings.ToUpper(s[:1]) + strings.ToLower(s[1:])
		}} {
			for _, ext := range []string{"", ".txt", ".mkv", ".srt", ".part"} {
				name := transform(device) + ext
				if fileops.FolderNameError(name) == "" {
					t.Errorf("device name %q accepted", name)
				}
			}
		}
	}
	rng := rand.New(rand.NewSource(6))
	for i := 0; i < 200; i++ {
		body := randText(rng, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 ()-電影天地", 0, 20)
		if msg := fileops.FolderNameError("Movie " + body + " x"); msg != "" {
			t.Errorf("safe name %q rejected: %s", body, msg)
		}
	}
	// total function
	for i := 0; i < 300; i++ {
		name := randText(rng, "abc .<>:\"|?*/\\", 0, 15)
		msg := fileops.FolderNameError(name)
		if msg == "" {
			if strings.TrimSpace(name) == "" || name == "." || name == ".." ||
				name != strings.TrimRight(name, " .") || strings.ContainsRune(name, '\x00') ||
				strings.ContainsAny(name, `<>:"|?*/\`) {
				t.Errorf("unsafe name %q accepted", name)
			}
		}
	}
}

func TestResolvePlanSafety(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	snapshot := func(root string) map[string]string {
		out := map[string]string{}
		for _, p := range fileops.WalkFiles(root) {
			rel, _ := fileops.RelativeTo(root, p)
			data, _ := os.ReadFile(p)
			out[filepath.ToSlash(rel)] = string(data)
		}
		return out
	}
	for iter := 0; iter < 80; iter++ {
		dir := t.TempDir()
		staging := filepath.Join(dir, "staging")
		_ = os.MkdirAll(staging, 0o777)
		count := rng.Intn(5)
		tokenSet := map[string]bool{}
		var tokens []string
		for len(tokens) < count {
			token := randText(rng, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_", 1, 8)
			if !tokenSet[strings.ToLower(token)] {
				tokenSet[strings.ToLower(token)] = true
				tokens = append(tokens, token)
			}
		}
		var sources []string
		for i, token := range tokens {
			source := "s" + token + ".srt"
			sources = append(sources, source)
			_ = os.WriteFile(filepath.Join(staging, source), []byte("content-"+itoa(i)), 0o666)
		}
		before := snapshot(staging)
		var entries []any
		for _, source := range sources {
			if rng.Intn(2) == 0 {
				continue
			}
			var destToken string
			if len(tokens) > 0 && rng.Intn(2) == 0 {
				destToken = tokens[rng.Intn(len(tokens))]
				if rng.Intn(2) == 0 {
					destToken = strings.ToUpper(destToken)
				}
			} else {
				destToken = randText(rng, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_", 1, 8)
			}
			entries = append(entries, map[string]any{"file": source, "to": "s" + destToken + ".srt"})
		}
		if rng.Intn(2) == 0 {
			entries = append(entries, map[string]any{"file": "missing.srt", "to": "Missing.srt"})
		}
		if rng.Intn(2) == 0 {
			entries = append(entries, map[string]any{"file": "../escape.srt", "to": "Escape.srt"})
		}
		if rng.Intn(2) == 0 {
			file := "missing.srt"
			if len(sources) > 0 {
				file = sources[0]
			}
			entries = append(entries, map[string]any{"file": file, "to": "a.eng.b.srt"})
		}
		result := subtitles.ApplySubtitleRenames(staging, entries, false)
		after := snapshot(staging)
		if len(result.Errors) > 0 {
			if len(result.Renamed) != 0 || !reflect.DeepEqual(after, before) {
				t.Fatalf("iter %d partial mutation errors=%v renamed=%v", iter, result.Errors, result.Renamed)
			}
			continue
		}
		if len(result.Renamed) != len(entries) {
			t.Fatalf("iter %d renamed=%d entries=%d", iter, len(result.Renamed), len(entries))
		}
		preFolded := map[string]string{}
		for key := range before {
			preFolded[strings.ToLower(key)] = key
		}
		seenDest := map[string]bool{}
		for _, entry := range result.Renamed {
			rel, err := filepath.Rel(fileops.Resolve(staging), entry.Destination)
			if err != nil {
				t.Fatal(err)
			}
			key := strings.ToLower(filepath.ToSlash(rel))
			if seenDest[key] {
				t.Fatalf("duplicate destination %q", key)
			}
			seenDest[key] = true
			name := filepath.Base(entry.Destination)
			if pre, ok := preFolded[strings.ToLower(name)]; ok && strings.ToLower(name) != strings.ToLower(filepath.Base(entry.Source)) {
				t.Fatalf("collided with original %q", pre)
			}
			data, _ := os.ReadFile(entry.Destination)
			originalName := preFolded[strings.ToLower(filepath.Base(entry.Source))]
			if string(data) != before[originalName] {
				t.Fatalf("content mismatch for %s", entry.Destination)
			}
		}
		if len(after) != len(before) {
			t.Fatalf("file count changed")
		}
		// all content preserved
		beforeVals := make([]string, 0, len(before))
		for _, v := range before {
			beforeVals = append(beforeVals, v)
		}
		afterVals := make([]string, 0, len(after))
		for _, v := range after {
			afterVals = append(afterVals, v)
		}
		if !sameMultiset(beforeVals, afterVals) {
			t.Fatalf("values changed")
		}
	}
}

func sameMultiset(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[string]int{}
	for _, v := range a {
		m[v]++
	}
	for _, v := range b {
		m[v]--
		if m[v] < 0 {
			return false
		}
	}
	return true
}

var _ = json.Marshal
