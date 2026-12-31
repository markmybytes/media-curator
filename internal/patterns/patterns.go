// Package patterns ports media_curator/core/patterns.py.
package patterns

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var EpisodePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bS(\d{1,2})E(\d{1,3})\b`),
	regexp.MustCompile(`\[(\d{1,3})\]`),
}

// HasEpisodePattern reports whether name matches an episode pattern.
func HasEpisodePattern(name string) bool {
	for _, pattern := range EpisodePatterns {
		if pattern.MatchString(name) {
			return true
		}
	}
	return false
}

// NaturalKey is one component of Python's natural_sort_key tuple.
type NaturalKey struct {
	IsInt bool
	Int   int64
	Str   string
}

// NaturalSortKey mirrors natural_sort_key: split on digit runs, ints numeric,
// other parts lowercased.
func NaturalSortKey(path string) []NaturalKey {
	name := filepath.Base(path)
	parts := regexp.MustCompile(`(\d+)`).Split(name, -1)
	// re.split(r"(\d+)", name) keeps the capturing digit groups interleaved.
	segs := regexp.MustCompile(`(\d+)`).FindAllString(name, -1)
	out := make([]NaturalKey, 0, len(parts)+len(segs))
	// recreate alternating split order
	re := regexp.MustCompile(`(\d+)`)
	matches := re.FindAllStringIndex(name, -1)
	last := 0
	for _, m := range matches {
		if m[0] > last {
			out = append(out, NaturalKey{Str: strings.ToLower(name[last:m[0]])})
		}
		digit := name[m[0]:m[1]]
		if n, err := strconv.ParseInt(digit, 10, 64); err == nil {
			out = append(out, NaturalKey{IsInt: true, Int: n})
		} else {
			out = append(out, NaturalKey{Str: strings.ToLower(digit)})
		}
		last = m[1]
	}
	if last < len(name) {
		out = append(out, NaturalKey{Str: strings.ToLower(name[last:])})
	}
	return out
}

// CompareNatural compares two paths by natural sort key.
func CompareNatural(a, b string) int {
	ka, kb := NaturalSortKey(a), NaturalSortKey(b)
	n := len(ka)
	if len(kb) < n {
		n = len(kb)
	}
	for i := 0; i < n; i++ {
		x, y := ka[i], kb[i]
		if x.IsInt != y.IsInt {
			// Python int vs str comparison raises TypeError; strings before
			// ints is the stable deterministic fallback.
			if x.IsInt {
				return 1
			}
			return -1
		}
		if x.IsInt {
			if x.Int < y.Int {
				return -1
			}
			if x.Int > y.Int {
				return 1
			}
		} else {
			if x.Str < y.Str {
				return -1
			}
			if x.Str > y.Str {
				return 1
			}
		}
	}
	if len(ka) < len(kb) {
		return -1
	}
	if len(ka) > len(kb) {
		return 1
	}
	return 0
}
