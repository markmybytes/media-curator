package organize

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/fileops"
	"github.com/markmybytes/media-curator/internal/mapping"
	"github.com/markmybytes/media-curator/internal/media"
	"github.com/markmybytes/media-curator/internal/split"
)

const fixturesRoot = "../testdata/fixtures"

type fixtureSpec struct {
	id             string
	topLevelVideos int
	totalVideos    int
	subtitles      int
	requiredFiles  []string
	requiredDirs   []string
	tokenCounts    map[string]int
}

var fixtureSpecs = []fixtureSpec{
	{
		id: "FX-01", topLevelVideos: 13, totalVideos: 25, subtitles: 0,
		requiredFiles: []string{
			"[Kagerou-Works] Yoiyami Tentei Yakumo - 01 (BD 1920x1080 x265-10Bit FLAC_QAAC).mkv",
			"[Kagerou-Works] Yoiyami Tantei Yakumo - 03 (BD 1920x1080 x265-10Bit Flac).mkv",
			"[Kagerou-Works] Yoiyami Tantei Yakumo - 12 END (BD 1920x1080 x265-10Bit FLAC_QAAC).mkv",
			"[Kagerou-Works] Yoiyami Tantei Yakumo OVA - Akatsuki no Kai (BD 1920x1080 x265-10Bit FLAC_QAAC).mkv",
			"EXTRA/[Kagerou-Works] Yoiyami Tantei Yakumo [SP01] NCOP - 01 (BD 1920x1080 x265-10Bit Flac).mkv",
			"EXTRA/[Kagerou-Works] Yoiyami Tantei Yakumo [SP00] Menu - 09 (BD 1920x1080 x265-10Bit Flac).mkv",
			"ScreenShot/01. BD.png", "ScreenShot/12. MKV.png",
			"[Kagerou-Works] Yoiyami Tantei Yakumo - TV + OVA.md5",
		},
		requiredDirs: []string{"EXTRA", "ScreenShot"},
		tokenCounts: map[string]int{
			"Tentei": 1, "[SP01]": 1, "[SP02]": 1, "[SP00]": 10,
			"FLAC_QAAC": 8, "Flac": 16, ".png": 12, ".md5": 1,
		},
	},
	{
		id: "FX-02", topLevelVideos: 24, totalVideos: 49, subtitles: 48,
		requiredFiles: []string{
			"[5³XWG-Raws][Shoumetsu Sensorium S2][01][1080P][BDRip][HEVC-10bit][FLAC].mkv",
			"[5³XWG-Raws][Shoumetsu Sensorium S2][01][1080P][BDRip][HEVC-10bit][FLAC].scjp.ass",
			"[5³XWG-Raws][Shoumetsu Sensorium S2][01][1080P][BDRip][HEVC-10bit][FLAC].tcjp.ass",
			"[5³XWG-Raws][Shoumetsu Sensorium S2][05][1080P][BDRip][HEVC-10bit][FLACx2].mkv",
			"羊的呢喃/[5³XWG-Raws][Merumo no Yumegoto S2][12][1080P][BDRip][HEVC-10bit][FLAC].mkv",
			"NCOP&NCED/[5³XWG-Raws][Shoumetsu Sensorium S2][NCOP2][1080P][BDRip][HEVC-10bit][FLAC].mkv",
			"PV/[PV][05].mkv", "menu/[menu][04].mkv", "Fonts/Fonts.7z", "Scans/07.jpg",
		},
		requiredDirs: []string{"羊的呢喃", "NCOP&NCED", "PV", "menu", "Fonts", "Scans"},
		tokenCounts: map[string]int{
			".scjp.ass": 24, ".tcjp.ass": 24, "[FLACx2]": 9, "[menu]": 4,
			"[PV]": 5, ".jpg": 7, "Fonts.7z": 1,
		},
	},
	{
		id: "FX-03", topLevelVideos: 0, totalVideos: 127, subtitles: 0,
		requiredFiles: []string{
			"[TA&KME] Ama no Jacaranda [Ma10p_1080p]/[TA&KME] Ama no Jacaranda [01][Ma10p_1080p][x265_flac].mkv",
			"[TA&KME] Ama no Jacaranda [Ma10p_1080p]/[TA&KME] Ama no Jacaranda [25][Ma10p_1080p][x265_flac].mkv",
			"[TA&KME] Ama no Jacaranda [Ma10p_1080p]/SPs/[TA&KME] Ama no Jacaranda [Chaya Gekijou 09][Ma10p_1080p][x265_flac].mkv",
			"[KME] Ama no Jacaranda Season 2 [Ma10p_1080p]/[KME] Ama no Jacaranda [25.9][Ma10p_1080p][x265_flac].mkv",
			"[KME] Ama no Jacaranda Season 2 [Ma10p_1080p]/[KME] Ama no Jacaranda [37][Ma10p_1080p][x265_flac].mkv",
			"[TA&KME] Ama no Jacaranda Season 3 [Ma10p_1080p]/[TA&KME] Ama no Jacaranda [38.5][Ma10p_1080p][x265_flac].mkv",
			"[TA&KME] Ama no Jacaranda Season 3 [Ma10p_1080p]/SPs/[TA&KME] Ama no Jacaranda Season 3 [Chaya Gekijou 07][Ma10p_1080p][x265_flac].mkv",
			"[NRZ&TA&KME] Ama no Jacaranda OADs [Ma10p_1080p]/[NRZ&TA&KME] Ama no Jacaranda [OAD04(1.5A)][Ma10p_1080p][x265_flac].mkv",
			"[NRZ&TA&KME] Ama no Jacaranda OADs [Ma10p_1080p]/[NRZ&TA&KME] Ama no Jacaranda [OAD08(？？？)][Ma10p_1080p][x265_flac].mkv",
			"[NRZ&KME] Ama no Jacaranda The Last Arc [Ma10p_1080p]/[NRZ&KME] Ama no Jacaranda [60][Ma10p_1080p][x265_flac].mkv",
			"[NRZ&KME] Ama no Jacaranda The Last Arc [Ma10p_1080p]/[NRZ&KME] Ama no Jacaranda [89-91(Kanketsu-hen Zenpen)][Ma10p_1080p][x265_flac].mkv",
			"[NRZ&KME] Ama no Jacaranda The Last Arc [Ma10p_1080p]/[NRZ&KME] Ama no Jacaranda [92-95(Kanketsu-hen Kouhen)][Ma10p_1080p][x265_flac].mkv",
			"[TA&KME] Jacaranda Movie - Hoshi no Hashi [Ma10p_1080p]/[TA&KME] Jacaranda Movie - Hoshi no Hashi [Ma10p_1080p][x265_flac].mkv",
		},
		requiredDirs: []string{
			"[TA&KME] Ama no Jacaranda [Ma10p_1080p]", "[KME] Ama no Jacaranda Season 2 [Ma10p_1080p]",
			"[TA&KME] Ama no Jacaranda Season 3 [Ma10p_1080p]", "[NRZ&TA&KME] Ama no Jacaranda OADs [Ma10p_1080p]",
			"[NRZ&KME] Ama no Jacaranda The Last Arc [Ma10p_1080p]", "[TA&KME] Jacaranda Movie - Hoshi no Hashi [Ma10p_1080p]",
		},
		tokenCounts: map[string]int{
			"[25.9]": 1, "[38.5]": 1, "[OAD": 8, "[Chaya Gekijou": 16,
			"Kanketsu-hen": 2, "[3DCG Making]": 1, "[Staff Talk]": 1, "[NRZ&KME]": 36,
		},
	},
	{
		id: "FX-04", topLevelVideos: 0, totalVideos: 96, subtitles: 0,
		requiredFiles: []string{
			"Kuroneko Archive - Neko no Shou [Ma10p_1080p]/[Shizuku&NekoHouse] Kuroneko Archive - Neko no Shou [01][Ma10p_1080p][x265_flac].mkv",
			"Kuroneko Archive - Neko no Shou [Ma10p_1080p]/SPs/[EP03-04(On Air Ver.)].mkv",
			"Kuroneko Archive - Mori no Shou [Ma10p_1080p]/SPs/Transformation Sence 01.mkv",
			"Kuroneko Archive - Inu no Shou [Ma10p_1080p]/[Shizuku&NekoHouse] Kuroneko Archive - Inu no Shou [00][Ma10p_1080p][x265_flac].mkv",
			"Kuroneko Archive - Shinka no Shou [Ma10p_1080p]/SPs/[Shizuku&NekoHouse] Kuroneko Archive - Nyakatto [12][Ma10p_1080p][x265_flac].mkv",
			"Kuroneko Archive - Movie [Ma10p_1080p]/SPs/[Shizuku&NekoHouse] Kuroneko Archive - Movie [Nekobu03][Ma10p_1080p][x265_flac].mkv",
		},
		requiredDirs: []string{
			"Kuroneko Archive - Neko no Shou [Ma10p_1080p]", "Kuroneko Archive - Mori no Shou [Ma10p_1080p]",
			"Kuroneko Archive - Inu no Shou [Ma10p_1080p]", "Kuroneko Archive - Shinka no Shou [Ma10p_1080p]",
			"Kuroneko Archive - Movie [Ma10p_1080p]",
		},
		tokenCounts: map[string]int{
			"Transformation Sence": 3, "Nyakatto": 12, "Nekobu": 3, "Announcement": 12,
			"Blu-ray CM": 1, "Game CM": 3, "Web Preview": 1, "[00]": 1, ".png": 3,
		},
	},
	{
		id: "FX-05", topLevelVideos: 0, totalVideos: 10, subtitles: 0,
		requiredFiles: []string{
			"[yukiware] Frontier Melon Pan [Ma10p_1080p]/[yukiware] Frontier Melon Pan [Ma10p_1080p][x265_flac].mkv",
			"[yukiware] Frontier Melon Pan [Ma10p_2160p]/[yukiware] Frontier Melon Pan [Ma10p_2160p_DoVi_P8.1][x265_flac].mkv",
			"[yukiware] Frontier Melon Pan [Ma10p_2160p]/[yukiware] Frontier Melon Pan [Ma10p_2160p_SDR][x265_flac].mkv",
			"[yukiware] Frontier Melon Pan [Ma10p_2160p]/SPs/[yukiware] Frontier Melon Pan [Menu03][Ma10p_2160p_DoVi_P8.1][x265_flac].mkv",
			"[yukiware] Frontier Melon Pan [Ma10p_1080p]/CDs/03.flac",
			"[yukiware] Frontier Melon Pan [Ma10p_1080p]/Scans/04.jpg",
		},
		tokenCounts: map[string]int{
			"DoVi_P8.1": 4, "Ma10p_2160p_SDR": 1, ".flac": 3, ".jpg": 4, ".mkv": 10,
		},
	},
	{
		id: "FX-06", topLevelVideos: 6, totalVideos: 6, subtitles: 0,
		requiredFiles: []string{
			"[Aozora] Denji-hime [TV x264 1920x1080 AAC Sub(GB,BIG5,EN)].mkv",
			"[Aozora] Denji-hime [DVD x264 680x480 AC3(JP,EN) Sub(GB,BIG5,JP,EN)].mkv",
			"[Aozora] Garasu no Ame [BD x264 1920x1080 DTS(5.1ch) Sub(BIG5,GB,JP)].mkv",
			"[Aozora] Neko to Denki [DVD 640×480 DivX AC3 Sub(GB,BIG5,EN)].mkv",
			"[Aozora] Shuuden Aura [BD x264 1920x1080 DTS(5.1ch,JP,EN) Sub(BIG5,GB,EN,JP)].mkv",
			"[Aozora] Tokei-jaya no Shoujo [BD x264 1920x1080 AC3(5. 1ch) Sub(BIG5,GB,en,jp)].mkv",
		},
		tokenCounts: map[string]int{
			"Denji-hime": 2, "Sub(": 6, "5. 1ch": 1, "640×480": 1, "en,jp": 1,
		},
	},
	{
		id: "FX-07", topLevelVideos: 1, totalVideos: 1, subtitles: 1,
		requiredFiles: []string{
			"[HJG-Raws][4K_HDR][軌道喫茶][2160P][BDRip][HEVC-10bit][FLAC].mkv",
			"[HJG-Raws][4K_HDR][軌道喫茶][2160P][BDRip][HEVC-10bit][FLAC].ass",
		},
		tokenCounts: map[string]int{".mkv": 1, ".ass": 1},
	},
	{
		id: "FX-08", topLevelVideos: 1, totalVideos: 1, subtitles: 0,
		requiredFiles: []string{"[Pudding&InuHouse] Mochiduki Relay - 11 [WebRip 1080p HEVC-10bit AAC ASS].mkv"},
		tokenCounts:   map[string]int{".mkv": 1},
	},
	{
		id: "FX-09", topLevelVideos: 0, totalVideos: 58, subtitles: 0,
		requiredFiles: []string{
			"DISC1/BDMV/STREAM/00000.m2ts", "DISC1/BDMV/STREAM/00033.m2ts",
			"DISC1/BDMV/PLAYLIST/00000.mpls", "DISC1/BDMV/CLIPINF/00000.clpi",
			"DISC1/BDMV/index.bdmv", "DISC1/BDMV/MovieObject.bdmv", "DISC1/BDMV/BACKUP/index.bdmv",
			"DISC1/CERTIFICATE/id.bdmv", "DISC2/BDMV/STREAM/00000.m2ts", "DISC3/BDMV/STREAM/00001.m2ts",
			"DISC4/BDMV/STREAM/00000.m2ts", "DISC5/BDMV/STREAM/00005.m2ts",
		},
		requiredDirs: []string{"DISC1", "DISC2", "DISC3", "DISC4", "DISC5"},
		tokenCounts: map[string]int{
			".m2ts": 58, ".mpls": 15, ".clpi": 15, "MovieObject.bdmv": 10, "index.bdmv": 10,
		},
	},
	{
		id: "FX-10", topLevelVideos: 13, totalVideos: 13, subtitles: 0,
		requiredFiles: []string{
			"Tsukiyo no Marionette 2018 S01E01-[1080p][BDRIP][x265.AAC].mkv",
			"Tsukiyo no Marionette 2018 S01E13-[1080p][BDRIP][x265.AAC].mkv",
		},
		tokenCounts: map[string]int{"S01E": 13, ".mkv": 13},
	},
	{
		id: "FX-11", topLevelVideos: 14, totalVideos: 32, subtitles: 0,
		requiredFiles: []string{
			"[Aozora] Gensou Nekosai [01][Ma10p_1080p][x265_flac_aac].mkv",
			"[Aozora] Gensou Nekosai [10][Ma10p_1080p][x265_flac_aac].mkv",
			"[Aozora] Gensou Nekosai [EX Stage 01][Ma10p_1080p][x265_flac].mkv",
			"[Aozora] Gensou Nekosai [Neko／Prototype][Ma10p_1080p][x265_flac].mkv",
			"[Aozora] Gensou Nekosai [Festival Stage][Ma10p_1080p][x265_flac].mkv",
			"SPs/[Aozora] Gensou Nekosai [CM01][Ma10p_1080p][x265_flac].mkv",
			"SPs/[Aozora] Gensou Nekosai [CM08][Ma10p_1080p][x265_flac].mkv",
			"SPs/[Aozora] Gensou Nekosai [NCOP][Ma10p_1080p][x265_flac].mkv",
			"SPs/[Aozora] Gensou Nekosai [PV03][Ma10p_1080p][x265_flac].mkv",
			"SPs/[Aozora] Gensou Nekosai [SP01][Ma10p_1080p][x265_flac].mkv",
			"SPs/[Aozora] Gensou Nekosai [SP02][Ma10p_1080p][x265_flac].mkv",
			"SPs/[Aozora] Gensou Nekosai [SP03][Ma10p_1080p][x265_flac].mkv",
			"CDs/03.flac", "CDs/Scans/03.jpg", "readme.txt",
		},
		tokenCounts: map[string]int{
			"[SP0": 3, "[CM": 8, "[Menu": 2, "[NCOP]": 1, "[NCED]": 1, "[PV": 3,
			"[EX Stage": 2, "[Festival Stage]": 1, "Neko／Prototype": 1,
			".flac": 3, ".jpg": 3, "readme.txt": 1,
		},
	},
	{
		id: "FX-12", topLevelVideos: 12, totalVideos: 18, subtitles: 0,
		requiredFiles: []string{
			"[Kagerou-Works] Kagami no Sekai [01][Ma10p_1080p][x265_flac].mkv",
			"[Kagerou-Works] Kagami no Sekai [12][Ma10p_1080p][x265_flac].mkv",
			"SPs/[Kagerou-Works] Kagami no Sekai [SP01-1][Ma10p_1080p][x265_flac].mkv",
			"SPs/[Kagerou-Works] Kagami no Sekai [SP01-2][Ma10p_1080p][x265_flac].mkv",
			"SPs/[Kagerou-Works] Kagami no Sekai [SP02][Ma10p_1080p][x265_flac].mkv",
			"SPs/[Kagerou-Works] Kagami no Sekai [Menu01][Ma10p_1080p][x265_flac].mkv",
			"SPs/[Kagerou-Works] Kagami no Sekai [NCOP][Ma10p_1080p][x265_flac].mkv",
			"SPs/[Kagerou-Works] Kagami no Sekai [PV01-02][Ma10p_1080p][x265_flac].mkv",
			"CDs/01.flac", "Scans/01.jpg",
		},
		requiredDirs: []string{"SPs", "CDs", "Scans"},
		tokenCounts: map[string]int{
			"[SP01-1]": 1, "[SP01-2]": 1, "[SP02]": 1, "[Menu01]": 1,
			"[NCOP]": 1, "[PV01-02]": 1, ".mkv": 18, ".flac": 2, ".jpg": 2,
		},
	},
	{
		id: "FX-13", topLevelVideos: 4, totalVideos: 4, subtitles: 0,
		requiredFiles: []string{
			"Meitantei Kagami S01E1284 [1080p][CR WEB-DL][AAC].mkv",
			"Meitantei Kagami S01E1285 [1080p][CR WEB-DL][AAC].mkv",
			"Meitantei Kagami S01E1286 [1080p][CR WEB-DL][AAC].mkv",
			"Meitantei Kagami S01E1287 [1080p][CR WEB-DL][AAC].mkv",
		},
		tokenCounts: map[string]int{
			"S01E1284": 1, "S01E1285": 1, "S01E1286": 1, "S01E1287": 1, "S01E": 4, ".mkv": 4,
		},
	},
	{
		id: "FX-14", topLevelVideos: 12, totalVideos: 12, subtitles: 0,
		requiredFiles: []string{
			"[Yuki-Raws] Kagami no Tabi 第01話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
			"[Yuki-Raws] Kagami no Tabi 第 05 話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
			"[Yuki-Raws] Kagami no Tabi 第10話(BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
			"[Yuki-Raws] Kagami no Tabi 第12話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
		},
		tokenCounts: map[string]int{
			"第 05 話": 1, "第10話(": 1, "第": 12, "話": 12, "HEVC-YUV420P10": 12, ".mkv": 12,
		},
	},
	{
		id: "FX-15", topLevelVideos: 13, totalVideos: 13, subtitles: 0,
		requiredFiles: []string{
			"[Kagamisub]_Kagami_no_Yuki_Ep01_[720p]_(A1B2C3D4).mkv",
			"[Kagamisub]_Kagami_no_Yuki_Ep05_[720p]_(F6A7B8C9).mkv",
			"[Kagamisub]_Kagami_no_Yuki_Ep05v2_[720p]_(E5F6A7B8).mkv",
			"[Kagamisub]_Kagami_no_Yuki_Ep12_[720p]_(708192A3).mkv",
		},
		tokenCounts: map[string]int{
			"Ep05v2": 1, "_Ep05_": 1, "_Ep01_": 1, "_Ep12_": 1,
			"[720p]": 13, "[Kagamisub]": 13, ".mkv": 13,
		},
	},
	{
		id: "FX-16", topLevelVideos: 0, totalVideos: 15, subtitles: 0,
		requiredFiles: []string{
			"Kagami Rider Zi-Ou Complementation Project/Kagami Rider Zi-Ou Complementation Project E01 [1080p].mkv",
			"Kagami Rider Zi-Ou Complementation Project/Kagami Rider Zi-Ou Complementation Project E12 [1080p].mkv",
			"Kagami Rider Zi-Ou Complementation Project/Kagami Rider Zi-Ou Complementation Project E01.5 'What's in the Box' [1080p].mkv",
			"Kagami Rider Zi-Ou Complementation Project/Kagami Rider Zi-Ou Complementation Project E02.5 'Rules of the Mirror' [1080p][v2].mkv",
			"Kagami Rider Zi-Ou Complementation Project/Kagami Rider Zi-Ou Complementation Project E03.5 [1080p].mkv",
		},
		requiredDirs: []string{"Kagami Rider Zi-Ou Complementation Project"},
		tokenCounts: map[string]int{
			"E01.5": 1, "E02.5": 1, "E03.5": 1, ".5": 3, "[v2]": 1, "[1080p]": 15, ".mkv": 15,
		},
	},
}

func allFiles(root string) []string {
	files := make([]string, 0)
	entries := fileops.WalkEntries(root)
	for _, path := range entries {
		if fileops.IsFile(path) {
			files = append(files, path)
		}
	}
	return files
}

func TestFixtureStructure(t *testing.T) {
	for _, spec := range fixtureSpecs {
		root := filepath.Join(fixturesRoot, spec.id)
		readme := filepath.Join(root, "README.md")
		data, err := os.ReadFile(readme)
		if err != nil {
			t.Errorf("%s README: %v", spec.id, err)
			continue
		}
		if lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n"); len(lines) != 3 {
			t.Errorf("%s README has %d lines, want 3", spec.id, len(lines))
		}
		for _, rel := range spec.requiredDirs {
			if !fileops.IsDir(filepath.Join(root, filepath.FromSlash(rel))) {
				t.Errorf("%s missing dir %s", spec.id, rel)
			}
		}
		for _, rel := range spec.requiredFiles {
			if !fileops.IsFile(filepath.Join(root, filepath.FromSlash(rel))) {
				t.Errorf("%s missing file %s", spec.id, rel)
			}
		}
		files := allFiles(root)
		var contentFiles []string
		for _, p := range files {
			if p == readme {
				continue
			}
			contentFiles = append(contentFiles, p)
			info, _ := os.Stat(p)
			if info.Size() != 0 {
				t.Errorf("%s file %s not empty", spec.id, p)
			}
		}
		videos := 0
		topLevel := 0
		subtitles := 0
		for _, p := range contentFiles {
			if media.IsVideo(p) {
				videos++
				if filepath.Dir(p) == root {
					topLevel++
				}
			}
			if media.IsSubtitle(p) {
				subtitles++
			}
		}
		if videos != spec.totalVideos || topLevel != spec.topLevelVideos || subtitles != spec.subtitles {
			t.Errorf("%s counts videos=%d top=%d subs=%d want %d/%d/%d",
				spec.id, videos, topLevel, subtitles, spec.totalVideos, spec.topLevelVideos, spec.subtitles)
		}
		basenames := make([]string, len(contentFiles))
		for i, p := range contentFiles {
			basenames[i] = filepath.Base(p)
		}
		for token, expected := range spec.tokenCounts {
			count := 0
			for _, name := range basenames {
				if strings.Contains(name, token) {
					count++
				}
			}
			if count != expected {
				t.Errorf("%s token %q count=%d want %d", spec.id, token, count, expected)
			}
		}
	}
}

func TestFixtureInventoryRoles(t *testing.T) {
	for _, spec := range fixtureSpecs {
		root := filepath.Join(fixturesRoot, spec.id)
		videos := map[string]bool{}
		subtitles := map[string]bool{}
		for _, p := range allFiles(root) {
			rel, _ := fileops.RelativeTo(root, p)
			rel = filepath.ToSlash(rel)
			if media.IsVideo(p) {
				videos[rel] = true
			}
			if media.IsSubtitle(p) {
				subtitles[rel] = true
			}
		}
		if len(videos) != spec.totalVideos || len(subtitles) != spec.subtitles {
			t.Errorf("%s roles videos=%d subs=%d", spec.id, len(videos), len(subtitles))
		}
	}
}

func copyFixture(t *testing.T, fixtureID, tmp string) string {
	t.Helper()
	src := filepath.Join(fixturesRoot, fixtureID)
	dst := filepath.Join(tmp, fixtureID)
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o777)
		}
		if d.Name() == "README.md" {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		return os.WriteFile(filepath.Join(dst, rel), data, 0o666)
	})
	if err != nil {
		t.Fatal(err)
	}
	return fileops.Resolve(dst)
}

func TestFX10DryRun(t *testing.T) {
	dir := fileops.Resolve(t.TempDir())
	source := copyFixture(t, "FX-10", dir)
	library := filepath.Join(dir, "library")
	var names []string
	for _, p := range allFiles(source) {
		if filepath.Dir(p) == source && media.IsVideo(p) {
			names = append(names, filepath.Base(p))
		}
	}
	sort.Strings(names)
	if len(names) != 13 {
		t.Fatalf("names = %d", len(names))
	}
	episodes := make([]any, 0, len(names))
	for i, name := range names {
		if !strings.Contains(name, "S01E") {
			t.Fatalf("name %s", name)
		}
		episodes = append(episodes, map[string]any{
			"file": name, "season": 1, "episode": i + 1, "title": "Episode " + itoa(i+1),
		})
	}
	episodeMap, err := mapping.FromDict(map[string]any{
		"series":   map[string]any{"title": "Tsukiyo no Marionette", "year": 2018, "tmdb_id": 990010},
		"episodes": episodes,
	})
	if err != nil {
		t.Fatal(err)
	}
	opts := NewMappedSeriesOptions()
	opts.DryRun = true
	result := OrganizeMappedSeries(source, library, episodeMap, opts)
	seasonDir := filepath.Join(library, "Tsukiyo no Marionette (2018) [tmdbid-990010]", "Season 01")
	if len(result.Errors) != 0 || len(result.NFOs.Errors) != 0 || len(result.Extras) != 0 || len(result.Subtitles.Placed) != 0 || len(result.FilesPlaced) != len(names) {
		t.Fatalf("result = %+v", result)
	}
	for i, name := range names {
		if result.FilesPlaced[i].Source != filepath.Join(source, name) || result.FilesPlaced[i].Destination != filepath.Join(seasonDir, name) {
			t.Fatalf("placed[%d] = %+v", i, result.FilesPlaced[i])
		}
		wantNFO := filepath.Join(seasonDir, strings.TrimSuffix(name, filepath.Ext(name))+".nfo")
		if result.NFOs.Created[i] != wantNFO {
			t.Fatalf("nfo[%d] = %s want %s", i, result.NFOs.Created[i], wantNFO)
		}
	}
	if len(result.NFOs.Updated) != 0 || len(result.NFOs.Skipped) != 0 || fileops.Exists(library) {
		t.Fatal("dry run wrote")
	}
}

func itoa(n int) string {
	return strconv.Itoa(n)
}

func TestFX06SplitDryRun(t *testing.T) {
	dir := t.TempDir()
	source := copyFixture(t, "FX-06", dir)
	items := []struct {
		name  string
		files []string
	}{
		{"Denji-hime", []string{
			"[Aozora] Denji-hime [TV x264 1920x1080 AAC Sub(GB,BIG5,EN)].mkv",
			"[Aozora] Denji-hime [DVD x264 680x480 AC3(JP,EN) Sub(GB,BIG5,JP,EN)].mkv",
		}},
		{"Garasu no Ame", []string{"[Aozora] Garasu no Ame [BD x264 1920x1080 DTS(5.1ch) Sub(BIG5,GB,JP)].mkv"}},
		{"Neko to Denki", []string{"[Aozora] Neko to Denki [DVD 640×480 DivX AC3 Sub(GB,BIG5,EN)].mkv"}},
		{"Shuuden Aura", []string{"[Aozora] Shuuden Aura [BD x264 1920x1080 DTS(5.1ch,JP,EN) Sub(BIG5,GB,EN,JP)].mkv"}},
		{"Tokei-jaya no Shoujo", []string{"[Aozora] Tokei-jaya no Shoujo [BD x264 1920x1080 AC3(5. 1ch) Sub(BIG5,GB,en,jp)].mkv"}},
	}
	var planItems []any
	for _, item := range items {
		var files []any
		for _, f := range item.files {
			files = append(files, f)
			if !fileops.IsFile(filepath.Join(source, f)) {
				t.Fatalf("missing %s", f)
			}
		}
		planItems = append(planItems, map[string]any{"name": item.name, "files": files})
	}
	result := split.SplitStaging(source, map[string]any{"items": planItems}, true, false)
	if len(result.Errors) != 0 || result.Planned != 6 || len(result.Items) != len(items) {
		t.Fatalf("result = %+v", result)
	}
	for i, item := range items {
		itemDir := filepath.Join(source, "_items", item.name)
		if result.Items[i].Name != item.name || result.Items[i].Destination != itemDir || len(result.Items[i].FilesSkipped) != 0 {
			t.Fatalf("item %d = %+v", i, result.Items[i])
		}
		if !reflect.DeepEqual(result.Items[i].FilesMoved, func() []string {
			out := make([]string, 0, len(item.files))
			for _, f := range item.files {
				out = append(out, filepath.Join(itemDir, filepath.FromSlash(f)))
			}
			return out
		}()) {
			t.Fatalf("item %d moved = %v", i, result.Items[i].FilesMoved)
		}
	}
	for _, item := range items {
		for _, f := range item.files {
			if !fileops.IsFile(filepath.Join(source, f)) {
				t.Fatalf("source moved in dry run: %s", f)
			}
		}
	}
	if fileops.Exists(filepath.Join(source, "_items")) {
		t.Fatal("_items created")
	}
}

func TestFX05BlocksMultiVersion(t *testing.T) {
	dir := fileops.Resolve(t.TempDir())
	source := copyFixture(t, "FX-05", dir)
	library := filepath.Join(dir, "library")
	opts := NewMovieOptions()
	opts.DryRun = true
	result := OrganizeMovie(source, library, "Frontier Melon Pan", opts)
	if len(result.Errors) != 1 || !strings.HasPrefix(result.Errors[0], "Multiple videos found and no main video was designated:") ||
		len(result.FilesPlaced) != 0 || len(result.Extras) != 0 || result.MovieRoot != nil || fileops.Exists(library) {
		t.Fatalf("result = %+v", result)
	}
}

var fx14EpisodeFiles = []string{
	"[Yuki-Raws] Kagami no Tabi 第01話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
	"[Yuki-Raws] Kagami no Tabi 第02話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
	"[Yuki-Raws] Kagami no Tabi 第03話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
	"[Yuki-Raws] Kagami no Tabi 第04話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
	"[Yuki-Raws] Kagami no Tabi 第 05 話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
	"[Yuki-Raws] Kagami no Tabi 第06話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
	"[Yuki-Raws] Kagami no Tabi 第07話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
	"[Yuki-Raws] Kagami no Tabi 第08話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
	"[Yuki-Raws] Kagami no Tabi 第09話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
	"[Yuki-Raws] Kagami no Tabi 第10話(BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
	"[Yuki-Raws] Kagami no Tabi 第11話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
	"[Yuki-Raws] Kagami no Tabi 第12話 (BD 1920x1080 HEVC-YUV420P10 FLAC).mkv",
}

func TestFX14CJKMappingDryRun(t *testing.T) {
	dir := fileops.Resolve(t.TempDir())
	source := copyFixture(t, "FX-14", dir)
	library := filepath.Join(dir, "library")
	episodes := make([]any, 0, len(fx14EpisodeFiles))
	for i, name := range fx14EpisodeFiles {
		if !fileops.IsFile(filepath.Join(source, name)) {
			t.Fatalf("missing %s", name)
		}
		episodes = append(episodes, map[string]any{
			"file": name, "season": 1, "episode": i + 1, "title": "Episode " + itoa(i+1),
		})
	}
	episodeMap, err := mapping.FromDict(map[string]any{
		"series":   map[string]any{"title": "Kagami no Tabi", "year": 2024, "tmdb_id": 990014},
		"episodes": episodes,
	})
	if err != nil {
		t.Fatal(err)
	}
	opts := NewMappedSeriesOptions()
	opts.DryRun = true
	result := OrganizeMappedSeries(source, library, episodeMap, opts)
	seasonDir := filepath.Join(library, "Kagami no Tabi (2024) [tmdbid-990014]", "Season 01")
	if len(result.Errors) != 0 || len(result.NFOs.Errors) != 0 || len(result.Extras) != 0 || len(result.Subtitles.Placed) != 0 {
		t.Fatalf("result = %+v", result)
	}
	if len(result.FilesPlaced) != len(fx14EpisodeFiles) || len(result.NFOs.Created) != len(fx14EpisodeFiles) ||
		len(result.NFOs.Updated) != 0 || len(result.NFOs.Skipped) != 0 || fileops.Exists(library) {
		t.Fatalf("counts = %+v", result)
	}
	for i, name := range fx14EpisodeFiles {
		if result.FilesPlaced[i].Destination != filepath.Join(seasonDir, name) {
			t.Fatalf("placed[%d] = %+v", i, result.FilesPlaced[i])
		}
		wantNFO := filepath.Join(seasonDir, strings.TrimSuffix(name, filepath.Ext(name))+".nfo")
		if result.NFOs.Created[i] != wantNFO {
			t.Fatalf("nfo[%d] = %s", i, result.NFOs.Created[i])
		}
	}
}

func TestFX13SceneEpisodeListing(t *testing.T) {
	root := filepath.Join(fixturesRoot, "FX-13")
	var names []string
	for _, p := range allFiles(root) {
		if media.IsVideo(p) {
			names = append(names, filepath.Base(p))
		}
	}
	sort.Strings(names)
	want := []string{
		"Meitantei Kagami S01E1284 [1080p][CR WEB-DL][AAC].mkv",
		"Meitantei Kagami S01E1285 [1080p][CR WEB-DL][AAC].mkv",
		"Meitantei Kagami S01E1286 [1080p][CR WEB-DL][AAC].mkv",
		"Meitantei Kagami S01E1287 [1080p][CR WEB-DL][AAC].mkv",
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("names = %v", names)
	}
}
