package lyrics

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseLRC_HardeningAndBreaks(t *testing.T) {
	t.Run("strips BOM, enhanced LRC word and syllable tags, ANSI escapes, colon/comma timestamps, inline timestamps, and applies offset", func(t *testing.T) {
		raw := "\ufeff" +
			"[offset:-500]\n" +
			"[00:05:25] <00:05.25>Hola <00:05.80>mundo\n" +
			"[00:08.00] <00:08.00>Per<00:08.30>sia<00:08.60>na <00:09.00>a<00:09.20>me<00:09.50>ri<00:09.80>ca<00:10.00>na\n" +
			"[00:10,50] \x1b[31m♪ Verso con ruido [Música] ♪\x1b[0m\n" +
			"[00:15.00]   \n" +
			"[00:40.00] Primera parte [00:42.50] Segunda parte\n" +
			"[1:02:03.40] Hora larga\n"

		got := ParseLRC(raw)
		want := []Line{
			{Time: 5.75, Text: "Hola mundo"},
			{Time: 8.5, Text: "Persiana americana"},
			{Time: 11.0, EndTime: 15.5, Text: "Verso con ruido"},
			{Time: 40.5, Text: "Primera parte"},
			{Time: 43.0, Text: "Segunda parte"},
			{Time: 3723.9, Text: "Hora larga"},
		}
		if len(got) != len(want) {
			t.Fatalf("ParseLRC len = %d, want %d; got=%+v", len(got), len(want), got)
		}
		for i := range want {
			if math.Abs(got[i].Time-want[i].Time) > 1e-6 ||
				math.Abs(got[i].EndTime-want[i].EndTime) > 1e-6 ||
				got[i].Text != want[i].Text {
				t.Errorf("line[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	})

	t.Run("preserves words across both syllable-level and word-level Enhanced LRC tags", func(t *testing.T) {
		cases := []struct {
			name string
			in   string
			want string
		}{
			{
				name: "syllable-level karaoke tags join cleanly into single words",
				in:   "[00:12.00]<00:12.00>Per<00:12.30>sia<00:12.60>na <00:13.00>a<00:13.20>me<00:13.50>ri<00:13.80>ca<00:14.00>na",
				want: "Persiana americana",
			},
			{
				name: "word-level karaoke tags preserve inter-word spaces",
				in:   "[00:01.00]<00:01.00>Hello <00:01.50>world<00:02.00>",
				want: "Hello world",
			},
			{
				name: "hour-format enhanced tags collapse redundant surrounding spaces",
				in:   "[01:02:03.00] <01:02:03.10>  De  <01:02:03.50>mú<01:02:03.70>si<01:02:03.90>ca   <01:02:04.20>li<01:02:04.40>ge<01:02:04.60>ra ",
				want: "De música ligera",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := ParseLRC(tc.in)
				if len(got) != 1 || got[0].Text != tc.want {
					t.Fatalf("ParseLRC(%q) = %+v, want single line %q", tc.in, got, tc.want)
				}
			})
		}
	})
}

func TestExtractArtistTrack(t *testing.T) {
	tests := []struct {
		name       string
		title      string
		channel    string
		wantArtist string
		wantTrack  string
	}{
		{
			name:       "strips year and catalog code from KISS video",
			title:      "KISS - I Was Made For Lovin' You (1979) [4K] [FTD-1083]",
			channel:    "FT Depot",
			wantArtist: "KISS",
			wantTrack:  "I Was Made For Lovin' You",
		},
		{
			name:       "strips pipe suffix and Audio tag",
			title:      "El Afinaito - Maicol El Traqueto (Audio) | Champetas Viejas",
			channel:    "Rey de Rocha",
			wantArtist: "El Afinaito",
			wantTrack:  "Maicol El Traqueto",
		},
		{
			name:       "preserves full multi-artist credit before fallback split",
			title:      "La Suerte Esta Echada",
			channel:    "Diomedes Díaz & Ivan Zuleta",
			wantArtist: "Diomedes Díaz & Ivan Zuleta",
			wantTrack:  "La Suerte Esta Echada",
		},
		{
			name:       "flips reversed Track - Artist and preserves band with e conjunction",
			title:      "Bye Bye - Vilma Palma e vampiros (Video Remasterizado 2025)",
			channel:    "Vilma Palma e vampiros - Topic",
			wantArtist: "Vilma Palma e vampiros",
			wantTrack:  "Bye Bye",
		},
		{
			name:       "preserves artist containing comma",
			title:      "Tyler, The Creator - EARFQUAKE (Official Video)",
			channel:    "Tyler, The Creator",
			wantArtist: "Tyler, The Creator",
			wantTrack:  "EARFQUAKE",
		},
		{
			name:       "preserves duo with ampersand and strips Topic suffix",
			title:      "The Sound of Silence (Official Audio)",
			channel:    "Simon & Garfunkel - Topic",
			wantArtist: "Simon & Garfunkel",
			wantTrack:  "The Sound of Silence",
		},
		{
			name:       "preserves duo with y conjunction and strips Oficial suffix",
			title:      "Wisín y Yandel - Rakata (Video Oficial)",
			channel:    "Wisín y Yandel Oficial",
			wantArtist: "Wisín y Yandel",
			wantTrack:  "Rakata",
		},
		{
			name:       "strips explicit feat markers and VEVO suffix from artist",
			title:      "Get Lucky",
			channel:    "DaftPunkVEVO (feat. Pharrell Williams)",
			wantArtist: "DaftPunk",
			wantTrack:  "Get Lucky",
		},
		{
			name:       "strips inline ft. and feat. clauses from Artist - Track title",
			title:      "Daft Punk ft. Pharrell Williams - Get Lucky feat. Nile Rodgers (Official Audio)",
			channel:    "Daft Punk",
			wantArtist: "Daft Punk",
			wantTrack:  "Get Lucky",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotArtist, gotTrack := ExtractArtistTrack(tc.title, tc.channel)
			if gotArtist != tc.wantArtist || gotTrack != tc.wantTrack {
				t.Fatalf("ExtractArtistTrack(%q, %q) = (%q, %q), want (%q, %q)",
					tc.title, tc.channel, gotArtist, gotTrack, tc.wantArtist, tc.wantTrack)
			}
		})
	}
}

func TestSelectBestLyrics_RejectsInstrumentalAndIncomplete(t *testing.T) {
	fullPlain := "L1\nL2\nL3\nL4\nL5\nL6\nL7\nL8\nL9\nL10\nL11\nL12\nL13\nL14\nL15\nL16\nL17\nL18\nL19\nL20"
	items := []lrclibSearchItem{
		{
			ArtistName:   "Vilma Palma e Vampiros",
			TrackName:    "Bye Bye",
			Duration:     344.0,
			Instrumental: true,
			SyncedLyrics: "[00:10.00] Fake instrumental",
		},
		{
			ArtistName:   "Vilma Palma e Vampiros",
			TrackName:    "Bye Bye",
			Duration:     344.5,
			SyncedLyrics: "[00:27.00] Line 1\n[00:30.00] Line 2\n[00:35.00] Line 3\n[01:20.00] Truncated early",
			PlainLyrics:  fullPlain,
		},
		{
			ArtistName:   "Vilma Palma e Vampiros",
			TrackName:    "Bye Bye",
			Duration:     346.0,
			SyncedLyrics: "[00:27.00] Line 1\n[00:40.00] Line 2\n[01:00.00] Line 3\n[01:20.00] Line 4\n[01:40.00] Line 5\n[02:00.00] Line 6\n[02:20.00] Line 7\n[02:40.00] Line 8\n[03:00.00] Line 9\n[03:20.00] Line 10\n[04:10.00] Line 11\n[05:15.00] Final chorus",
			PlainLyrics:  fullPlain,
		},
	}

	got, ok := selectBestLyrics(items, "Vilma Palma e Vampiros Bye Bye", "Vilma Palma", "Bye Bye", 344.0)
	if !ok {
		t.Fatal("expected match")
	}
	if len(got.Synced) != 12 || got.Synced[len(got.Synced)-1].Text != "Final chorus" {
		t.Fatalf("expected complete 12-line synced lyrics, got len=%d last=%+v", len(got.Synced), got.Synced)
	}
}

func TestFetchWithOptions_UsesExactGetAndYouTubeLengthSeconds(t *testing.T) {
	lrcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/get" && r.URL.Query().Get("duration") == "277" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"trackName":    "I Was Made For Lovin' You",
				"artistName":   "KISS",
				"duration":     277.8,
				"syncedLyrics": "[00:14.65] Exact 277s match\n[04:20.00] Outro",
			})
			return
		}
		// /api/search when duration==0 returns a wrong 238s edit first.
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"trackName":    "I Was Made For Lovin' You",
				"artistName":   "KISS",
				"duration":     238.0,
				"syncedLyrics": "[00:12.03] Wrong 238s edit\n[03:50.00] Early outro",
			},
		})
	}))
	defer lrcSrv.Close()

	ytSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"videoDetails": map[string]any{
				"title":         "KISS - I Was Made For Lovin' You (1979) [4K] [FTD-1083]",
				"author":        "FT Depot",
				"lengthSeconds": "277",
			},
		})
	}))
	defer ytSrv.Close()

	c := NewClient()
	c.BaseURL = lrcSrv.URL
	c.YouTubeEndpointURL = ytSrv.URL + "/player"

	// Caller passes Duration: 0 (as on Music feed cards). YouTube lengthSeconds=277 must trigger exact /api/get upgrade.
	got, err := c.FetchWithOptions(context.Background(), "pwSs5wpVBU4", "KISS - I Was Made For Lovin' You (1979) [4K] [FTD-1083]", "FT Depot", FetchOptions{
		Duration: 0,
		Lang:     "es",
	})
	if err != nil {
		t.Fatalf("FetchWithOptions error: %v", err)
	}
	if len(got.Synced) == 0 || got.Synced[0].Text != "Exact 277s match" {
		t.Fatalf("expected 277s exact match via /api/get after learning YT lengthSeconds, got %+v", got)
	}
}

func TestYouTubeCaptions_SanitizesNoiseAndPrefersOriginalAudioLang(t *testing.T) {
	t.Run("prefers original English manual CC over Spanish translation when ASR is English", func(t *testing.T) {
		tracks := []ytCaptionTrack{
			{BaseURL: "https://ex/es", VssID: ".es-419", LanguageCode: "es-419", Kind: ""},
			{BaseURL: "https://ex/asr", VssID: "a.en", LanguageCode: "en", Kind: "asr"},
			{BaseURL: "https://ex/en", VssID: ".en-US", LanguageCode: "en-US", Kind: ""},
		}
		got, ok := selectCaptionTrackOriginalFirst(tracks, "es")
		if !ok || got.LanguageCode != "en-US" {
			t.Fatalf("got %+v, want original en-US manual CC", got)
		}
	})

	t.Run("strips inline and standalone music cues, preserves repeated choruses, and coalesces choppy ASR", func(t *testing.T) {
		raw := []byte(`{"events":[
			{"tStartMs":1000,"segs":[{"utf8":"[Música]"}]},
			{"tStartMs":2000,"segs":[{"utf8":"♪ On a dark desert [música] highway ♪"}]},
			{"tStartMs":5000,"segs":[{"utf8":"Yeah yeah"}]},
			{"tStartMs":8000,"segs":[{"utf8":"Yeah yeah"}]},
			{"tStartMs":10000,"segs":[{"utf8":"[Aplausos]"}]}
		]}`)
		lines := ParseYouTubeJSON3(raw)
		if len(lines) != 3 {
			t.Fatalf("got %d lines, want 3 (noise dropped, repeated chorus kept): %+v", len(lines), lines)
		}
		if lines[0].Text != "On a dark desert highway" {
			t.Errorf("line[0] = %q, want sanitized text", lines[0].Text)
		}
		if lines[1].Text != "Yeah yeah" || lines[2].Text != "Yeah yeah" {
			t.Errorf("repeated chorus lines dropped: %+v", lines)
		}

		asr := coalesceASRLines([]Line{
			{Time: 1.0, Text: "una"},
			{Time: 1.8, Text: "madre que llora"},
			{Time: 6.0, Text: "otra estrofa completa"},
		})
		if len(asr) != 2 || asr[0].Text != "una madre que llora" {
			t.Fatalf("expected choppy ASR fragment merged, got %+v", asr)
		}
	})
}

func TestClient_DiskLRUCacheOfflineHit(t *testing.T) {
	dir := t.TempDir()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"trackName":    "Persiana Americana",
			"artistName":   "Soda Stereo",
			"duration":     295.0,
			"syncedLyrics": "[00:23.70] Yo te prefiero\n[00:27.10] Fuera de foco",
		})
	}))
	defer srv.Close()

	c1 := NewClient()
	c1.BaseURL = srv.URL
	c1.CacheDir = dir
	got1, err := c1.FetchWithOptions(context.Background(), "soda1234567", "Soda Stereo - Persiana Americana", "Soda Stereo", FetchOptions{Duration: 295})
	if err != nil || len(got1.Synced) != 2 {
		t.Fatalf("first fetch failed: %+v err=%v", got1, err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 HTTP call, got %d", calls)
	}

	// Brand-new Client pointing at closed server must still serve lyrics in 0ms from disk cache.
	srv.Close()
	c2 := NewClient()
	c2.BaseURL = srv.URL
	c2.CacheDir = dir
	got2, err := c2.FetchWithOptions(context.Background(), "soda1234567", "Soda Stereo - Persiana Americana", "Soda Stereo", FetchOptions{Duration: 295})
	if err != nil {
		t.Fatalf("expected disk cache hit after server closed, got err=%v", err)
	}
	if len(got2.Synced) != 2 || got2.Synced[0].Text != "Yo te prefiero" {
		t.Fatalf("unexpected disk cached lyrics: %+v", got2)
	}
}

func TestParseLRC_EnhancedWordCues(t *testing.T) {
	t.Run("extracts word-level and syllable-level cues with offset and trailing end cue", func(t *testing.T) {
		raw := "[offset:-500]\n" +
			"[00:05.25] <00:05.25>Hola <00:05.80>mundo<00:06.40>\n" +
			"[00:08.00] <00:08.00>Per<00:08.30>sia<00:08.60>na <00:09.00>a<00:09.20>me<00:09.50>ri<00:09.80>ca<00:10.00>na\n" +
			"[00:12.00] Plain line without word cues\n"

		got := ParseLRC(raw)
		if len(got) != 3 {
			t.Fatalf("ParseLRC len = %d, want 3; got=%+v", len(got), got)
		}

		// Line 0: word-level with offset -500ms (+0.5s shift) and trailing end cue 6.40+0.5 = 6.90.
		if got[0].Text != "Hola mundo" {
			t.Fatalf("line[0].Text = %q, want %q", got[0].Text, "Hola mundo")
		}
		if math.Abs(got[0].EndTime-6.90) > 1e-6 {
			t.Errorf("line[0].EndTime = %.3f, want 6.900", got[0].EndTime)
		}
		wantWords0 := []WordCue{
			{Time: 5.75, Text: "Hola "},
			{Time: 6.30, Text: "mundo"},
		}
		if len(got[0].Words) != len(wantWords0) {
			t.Fatalf("line[0].Words len = %d, want %d: %+v", len(got[0].Words), len(wantWords0), got[0].Words)
		}
		for i, w := range wantWords0 {
			if math.Abs(got[0].Words[i].Time-w.Time) > 1e-6 || got[0].Words[i].Text != w.Text {
				t.Errorf("line[0].Words[%d] = %+v, want %+v", i, got[0].Words[i], w)
			}
		}

		// Line 1: syllable-level cues preserve exact text and count.
		if got[1].Text != "Persiana americana" {
			t.Fatalf("line[1].Text = %q, want %q", got[1].Text, "Persiana americana")
		}
		if len(got[1].Words) != 8 {
			t.Fatalf("line[1].Words len = %d, want 8: %+v", len(got[1].Words), got[1].Words)
		}
		if math.Abs(got[1].Words[0].Time-8.50) > 1e-6 || got[1].Words[0].Text != "Per" {
			t.Errorf("line[1].Words[0] = %+v, want {8.50 Per}", got[1].Words[0])
		}
		if math.Abs(got[1].Words[2].Time-9.10) > 1e-6 || got[1].Words[2].Text != "na " {
			t.Errorf("line[1].Words[2] = %+v, want {9.10 \"na \"}", got[1].Words[2])
		}

		// Line 2: plain synced line has no WordCues.
		if len(got[2].Words) != 0 {
			t.Errorf("expected no Words for plain line, got %+v", got[2].Words)
		}
	})
}

func TestParseYouTubeJSON3_WordCues(t *testing.T) {
	raw := []byte(`{"events":[
		{
			"tStartMs": 10000,
			"dDurationMs": 2500,
			"segs": [
				{"utf8": "Hello"},
				{"utf8": " world", "tOffsetMs": 600},
				{"utf8": " today", "tOffsetMs": 1400}
			]
		},
		{
			"tStartMs": 14000,
			"dDurationMs": 2000,
			"segs": [{"utf8": "No word offsets here"}]
		}
	]}`)

	lines := ParseYouTubeJSON3(raw)
	if len(lines) != 2 {
		t.Fatalf("ParseYouTubeJSON3 len = %d, want 2: %+v", len(lines), lines)
	}
	if lines[0].Text != "Hello world today" {
		t.Fatalf("lines[0].Text = %q, want %q", lines[0].Text, "Hello world today")
	}
	wantWords := []WordCue{
		{Time: 10.0, Text: "Hello"},
		{Time: 10.6, Text: " world"},
		{Time: 11.4, Text: " today"},
	}
	if len(lines[0].Words) != len(wantWords) {
		t.Fatalf("lines[0].Words len = %d, want %d: %+v", len(lines[0].Words), len(wantWords), lines[0].Words)
	}
	for i, w := range wantWords {
		if math.Abs(lines[0].Words[i].Time-w.Time) > 1e-6 || lines[0].Words[i].Text != w.Text {
			t.Errorf("lines[0].Words[%d] = %+v, want %+v", i, lines[0].Words[i], w)
		}
	}
	if len(lines[1].Words) != 0 {
		t.Errorf("expected no Words when tOffsetMs absent, got %+v", lines[1].Words)
	}
}
