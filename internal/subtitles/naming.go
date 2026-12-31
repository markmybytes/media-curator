// Package subtitles ports media_curator/features/subtitles/*.
package subtitles

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/media"
)

// VobSubExtensions mirrors naming.VOBSUB_EXTENSIONS.
var VobSubExtensions = media.VobSubExtensions

var explicitRegional = map[string]bool{"zh-cn": true, "zh-tw": true, "zh-hk": true}
var scriptGeneral = map[string]bool{"zh-hans": true, "zh-hant": true}
var simplified = map[string]bool{"chs": true, "sc": true, "gb": true, "gbk": true, "gb2312": true}
var traditional = map[string]bool{"cht": true, "tc": true, "big5": true, "繁": true}
var otherLanguages = map[string]string{"eng": "en", "jpn": "ja", "jp": "ja"}

var dottedTag = regexp.MustCompile(`^[a-z]{2}-[a-z]{2,4}$`)
var twoLetter = regexp.MustCompile(`^[a-z]{2}$`)

var chineseFamily = map[string]bool{
	"zh-cn": true, "zh-tw": true, "zh-hk": true, "zh-hans": true, "zh-hant": true,
}
var traditionalFamily = map[string]bool{"zh-hant": true, "zh-tw": true, "zh-hk": true}
var canonicalLanguages = map[string]bool{
	"zh-cn": true, "zh-tw": true, "zh-hk": true, "zh-hans": true, "zh-hant": true,
	"en": true, "ja": true,
}

// FlagTokens are subtitle flags that sit after the language token.
var FlagTokens = map[string]bool{
	"forced": true, "sdh": true, "signs": true, "hi": true, "cc": true,
	"sub": true, "subs": true, "foreign": true, "default": true,
}

// PairsWithStem reports whether a subtitle filename is prefixed by video stem.
func PairsWithStem(subtitle, videoStem string) bool {
	name := filepath.Base(subtitle)
	return strings.HasPrefix(name, videoStem+".") ||
		strings.HasPrefix(name, videoStem+"_") ||
		strings.HasPrefix(name, videoStem+" -")
}

// NormalizeLocaleToken normalizes one locale token through both tiers.
func NormalizeLocaleToken(token string) string {
	lowered := strings.ToLower(strings.TrimSpace(token))
	if explicitRegional[lowered] || scriptGeneral[lowered] {
		return lowered
	}
	if dottedTag.MatchString(lowered) {
		return lowered
	}
	if simplified[lowered] {
		return "zh-hans"
	}
	if traditional[lowered] {
		return "zh-hant"
	}
	if val, ok := otherLanguages[lowered]; ok {
		return val
	}
	return token
}

func isLanguageToken(token string) bool {
	lowered := strings.ToLower(token)
	if lowered == "" || FlagTokens[lowered] {
		return false
	}
	if explicitRegional[lowered] || scriptGeneral[lowered] || simplified[lowered] || traditional[lowered] {
		return true
	}
	if _, ok := otherLanguages[lowered]; ok {
		return true
	}
	return dottedTag.MatchString(lowered) || twoLetter.MatchString(lowered)
}

func splitLanguageToken(token string) []string {
	parts := make([]string, 0)
	for _, part := range strings.FieldsFunc(token, func(r rune) bool { return r == '&' || r == '+' }) {
		if part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	for _, part := range parts {
		if !isLanguageToken(part) {
			return nil
		}
	}
	return parts
}

// IsRecognizedLanguageToken reports whether locale normalization recognizes token.
func IsRecognizedLanguageToken(token string) bool {
	normalized := NormalizeLocaleToken(token)
	lowered := strings.ToLower(normalized)
	return normalized != token || canonicalLanguages[lowered] || dottedTag.MatchString(lowered)
}

func isNative(token string, originalLanguage *string) bool {
	if originalLanguage == nil {
		return false
	}
	orig := *originalLanguage
	if token == orig {
		return true
	}
	if orig == "zh" {
		return token == "zh" || chineseFamily[token] || strings.HasPrefix(token, "zh-")
	}
	return false
}

// ResolveSubtitleLocale resolves filename language tokens to one tag plus notes.
func ResolveSubtitleLocale(tokens []string, originalLanguage *string) (string, []string) {
	var normalized []string
	for _, token := range tokens {
		parts := splitLanguageToken(token)
		if parts == nil {
			parts = []string{token}
		}
		for _, part := range parts {
			normalized = append(normalized, NormalizeLocaleToken(part))
		}
	}
	distinct := make([]string, 0, len(normalized))
	seen := map[string]bool{}
	for _, tag := range normalized {
		if !seen[tag] {
			seen[tag] = true
			distinct = append(distinct, tag)
		}
	}
	if len(distinct) == 0 {
		return "", []string{}
	}
	if len(distinct) == 1 {
		tag := distinct[0]
		if originalLanguage != nil {
			allNative := true
			for _, item := range distinct {
				if !isNative(item, originalLanguage) {
					allNative = false
				}
			}
			if allNative {
				return tag, []string{"native_only_possible_sdh"}
			}
		}
		return tag, []string{}
	}
	candidates := distinct
	if originalLanguage != nil {
		filtered := make([]string, 0, len(distinct))
		for _, item := range distinct {
			if !isNative(item, originalLanguage) {
				filtered = append(filtered, item)
			}
		}
		candidates = filtered
		if len(candidates) == 0 {
			return distinct[0], []string{"native_only_possible_sdh"}
		}
	}
	if len(candidates) == 1 {
		return candidates[0], []string{}
	}
	allChinese := true
	for _, item := range candidates {
		if !chineseFamily[item] {
			allChinese = false
		}
	}
	if allChinese {
		for _, item := range candidates {
			if traditionalFamily[item] {
				return "zh-hant", []string{}
			}
		}
		return "zh-hans", []string{}
	}
	return candidates[0], []string{"ambiguous_multi_language"}
}

// NormalizedSubtitleNameWithNotes rebuilds a subtitle name with locale tokens
// normalized, plus locale notes.
func NormalizedSubtitleNameWithNotes(subtitle, videoStem string, originalLanguage *string) (string, []string) {
	base := filepath.Base(subtitle)
	stem := fileops.Stem(base)
	suffix := stem
	if len(suffix) >= len(videoStem) {
		suffix = suffix[len(videoStem):]
	} else {
		suffix = ""
	}
	suffix = strings.TrimLeft(suffix, " ._-")
	rawTokens := make([]string, 0)
	for _, token := range strings.Split(suffix, ".") {
		if token != "" {
			rawTokens = append(rawTokens, token)
		}
	}
	languageTokens := make([]string, 0)
	nonLanguage := make([]string, 0)
	for _, token := range rawTokens {
		parts := splitLanguageToken(token)
		if parts == nil {
			nonLanguage = append(nonLanguage, token)
			continue
		}
		languageTokens = append(languageTokens, parts...)
	}
	lowerSuffix := strings.ToLower(fileops.PySuffix(base))
	if len(languageTokens) == 0 {
		parts := append([]string{videoStem}, nonLanguage...)
		return strings.Join(parts, ".") + lowerSuffix, []string{}
	}
	resolved, notes := ResolveSubtitleLocale(languageTokens, originalLanguage)
	flags := make([]string, 0)
	kept := make([]string, 0)
	for _, token := range nonLanguage {
		if FlagTokens[strings.ToLower(token)] {
			flags = append(flags, token)
		} else {
			kept = append(kept, token)
		}
	}
	parts := []string{videoStem}
	parts = append(parts, kept...)
	parts = append(parts, resolved)
	parts = append(parts, flags...)
	return strings.Join(parts, ".") + lowerSuffix, notes
}

// NormalizedSubtitleName rebuilds a subtitle name with normalized locale tokens.
func NormalizedSubtitleName(subtitle, videoStem string, originalLanguage *string) string {
	name, _ := NormalizedSubtitleNameWithNotes(subtitle, videoStem, originalLanguage)
	return name
}
