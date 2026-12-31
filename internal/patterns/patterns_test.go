package patterns

import (
	"fmt"
	"math/rand"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func TestEpisodePatterns(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"Show.S1E1.mkv", true},
		{"Show.S01E01.mkv", true},
		{"show.s01e01.mkv", true},
		{"Show.S01e01.mkv", true},
		{"Show.[1].mkv", true},
		{"[1].mkv", true},
		{"Show.S01E999.mkv", true},
		{"Show.S01E100.mkv", true},
		{"Show.name.S99E123.mkv", true},
		{"", false},
		{"[]", false},
		{"[ ]", false},
		{"Some Episode", false},
		{"Season Episode", false},
		{"plain text", false},
	}
	for _, c := range cases {
		if got := HasEpisodePattern(c.name); got != c.want {
			t.Errorf("HasEpisodePattern(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestNaturalSortNumeric(t *testing.T) {
	paths := []string{"file10.txt", "file2.txt", "file1.txt"}
	sort.SliceStable(paths, func(i, j int) bool { return CompareNatural(paths[i], paths[j]) < 0 })
	want := []string{"file1.txt", "file2.txt", "file10.txt"}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("got %v, want %v", paths, want)
		}
	}
}

func TestNaturalSortEpisodes(t *testing.T) {
	eps := []int{10, 2, 1, 13, 3}
	paths := make([]string, 0, len(eps))
	for _, ep := range eps {
		paths = append(paths, fmt.Sprintf("Show.S01E%02d.mkv", ep))
	}
	sort.SliceStable(paths, func(i, j int) bool { return CompareNatural(paths[i], paths[j]) < 0 })
	re := regexp.MustCompile(`S01E(\d+)`)
	for i, p := range paths {
		m := re.FindStringSubmatch(p)
		if m[1] != fmt.Sprintf("%02d", []int{1, 2, 3, 10, 13}[i]) {
			t.Fatalf("sorted %v", paths)
		}
	}
}

func TestNaturalSortCaseInsensitiveAndStable(t *testing.T) {
	paths := []string{"Beta.txt", "alpha.txt"}
	sort.SliceStable(paths, func(i, j int) bool { return CompareNatural(paths[i], paths[j]) < 0 })
	if paths[0] != "alpha.txt" {
		t.Fatalf("got %v", paths)
	}
	// idempotent / stable
	same := []string{"same.txt", "same.txt", "same.txt"}
	cp := append([]string{}, same...)
	sort.SliceStable(cp, func(i, j int) bool { return CompareNatural(cp[i], cp[j]) < 0 })
	for i := range same {
		if cp[i] != same[i] {
			t.Fatalf("stable sort broken")
		}
	}
	if got := CompareNatural("same.txt", "same.txt"); got != 0 {
		t.Fatalf("equal compare = %d", got)
	}
}

// Deterministic pseudo-random loop replacing the hypothesis properties.
func TestNaturalSortRandomInvariants(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	alphabet := "abcdefghijklmnopqrstuvwxyz0123456789.-_ "
	for i := 0; i < 100; i++ {
		n := 1 + rng.Intn(20)
		var sb strings.Builder
		for j := 0; j < n; j++ {
			sb.WriteByte(alphabet[rng.Intn(len(alphabet))])
		}
		name := strings.TrimSpace(sb.String())
		if name == "" {
			name = "x"
		}
		key := NaturalSortKey(name)
		if key == nil {
			t.Fatalf("nil key for %q", name)
		}
		// case insensitivity
		if CompareNatural(strings.ToLower(name), strings.ToUpper(name)) != 0 {
			t.Fatalf("case sensitivity for %q", name)
		}
	}
	// Episode pattern pseudo-random loops.
	for season := 1; season <= 20; season++ {
		for episode := 1; episode <= 50; episode++ {
			for _, name := range []string{
				fmt.Sprintf("Show.S%dE%d.mkv", season, episode),
				fmt.Sprintf("Show.S%02dE%02d.mkv", season, episode),
				fmt.Sprintf("show.s%dE%d.mkv", season, episode),
				fmt.Sprintf("Show.[%d].mkv", episode),
			} {
				if !HasEpisodePattern(name) {
					t.Fatalf("expected match: %s", name)
				}
			}
		}
	}
	for i := 0; i < 100; i++ {
		n := 1 + rng.Intn(30)
		var sb strings.Builder
		for j := 0; j < n; j++ {
			sb.WriteByte("abcdefghijklmnopqrstuvwxyz. -_"[rng.Intn(30)])
		}
		text := sb.String()
		if !strings.Contains(strings.ToLower(text), "s") || !strings.Contains(strings.ToLower(text), "e") {
			if strings.Contains(text, "[") {
				continue
			}
			if HasEpisodePattern(text) {
				t.Fatalf("false positive: %q", text)
			}
		}
	}
}

func TestNaturalSortNumericRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 50; i++ {
		nums := map[int]bool{}
		for len(nums) < 10 {
			nums[1+rng.Intn(1000)] = true
		}
		var paths []string
		for n := range nums {
			paths = append(paths, fmt.Sprintf("file%d.txt", n))
		}
		sort.SliceStable(paths, func(i, j int) bool { return CompareNatural(paths[i], paths[j]) < 0 })
		prev := -1
		for _, p := range paths {
			var n int
			fmt.Sscanf(p, "file%d.txt", &n)
			if n <= prev {
				t.Fatalf("not numeric order: %v", paths)
			}
			prev = n
		}
	}
}
