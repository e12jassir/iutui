package player

import (
	"slices"
	"strings"
	"testing"
)

func TestAudioProfileNormalizationAndFilters(t *testing.T) {
	if got := NormalizeAudioProfile(""); got != AudioProfileStudio {
		t.Fatalf("NormalizeAudioProfile(\"\") = %q, want %q", got, AudioProfileStudio)
	}
	if got := NormalizeAudioProfile("  BASS "); got != AudioProfileBass {
		t.Fatalf("NormalizeAudioProfile(\"  BASS \") = %q, want %q", got, AudioProfileBass)
	}
	if got := NormalizeAudioProfile("unknown-xyz"); got != AudioProfileStudio {
		t.Fatalf("NormalizeAudioProfile(\"unknown-xyz\") = %q, want %q", got, AudioProfileStudio)
	}

	order := AudioProfileOrder()
	if len(order) != 6 {
		t.Fatalf("AudioProfileOrder len = %d, want 6", len(order))
	}
	for _, p := range order {
		f := AudioProfileFilter(p)
		if p == AudioProfileDirect {
			if f != "" {
				t.Fatalf("AudioProfileFilter(direct) = %q, want empty", f)
			}
			continue
		}
		if !strings.HasPrefix(f, "lavfi=[") || !strings.HasSuffix(f, "]") {
			t.Fatalf("AudioProfileFilter(%q) = %q, want lavfi=[...]", p, f)
		}
		if strings.Contains(f, "alimiter=") && !strings.Contains(f, ":level=false") {
			t.Fatalf("AudioProfileFilter(%q) = %q, want alimiter with :level=false to preserve 0.95 headroom", p, f)
		}
	}
}

func TestBuildMPVArgsIncludesAudioProfileWhenConfigured(t *testing.T) {
	argsDefault := BuildMPVArgs(LaunchOpts{
		Mode:       "audio",
		SocketPath: "/tmp/test.sock",
		URL:        "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
	})
	for _, a := range argsDefault {
		if strings.HasPrefix(a, "--af=") {
			t.Fatalf("expected no --af flag when AudioProfile is empty, got %q", a)
		}
	}

	argsStudio := BuildMPVArgs(LaunchOpts{
		Mode:         "audio",
		SocketPath:   "/tmp/test.sock",
		URL:          "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		AudioProfile: AudioProfileStudio,
	})
	if !slices.Contains(argsStudio, "--audio-pitch-correction=yes") {
		t.Fatalf("expected --audio-pitch-correction=yes in args, got %v", argsStudio)
	}
	wantAF := "--af=" + AudioProfileFilter(AudioProfileStudio)
	if !slices.Contains(argsStudio, wantAF) {
		t.Fatalf("expected %q in args, got %v", wantAF, argsStudio)
	}

	argsDirect := BuildMPVArgs(LaunchOpts{
		Mode:         "audio",
		SocketPath:   "/tmp/test.sock",
		URL:          "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		AudioProfile: AudioProfileDirect,
	})
	if !slices.Contains(argsDirect, "--audio-pitch-correction=yes") {
		t.Fatalf("expected --audio-pitch-correction=yes in direct args, got %v", argsDirect)
	}
	for _, a := range argsDirect {
		if strings.HasPrefix(a, "--af=") {
			t.Fatalf("expected no --af flag for direct profile, got %q", a)
		}
	}
}

func TestPickInnerTubeStreamsPrefersOpusOverEqualBitrateAAC(t *testing.T) {
	var resp innerTubePlayerResp
	resp.StreamingData.AdaptiveFormats = []innerTubeFormat{
		{
			URL:      "https://example.com/aac-128",
			MimeType: `audio/mp4; codecs="mp4a.40.2"`,
			Bitrate:  130000,
		},
		{
			URL:      "https://example.com/opus-160",
			MimeType: `audio/webm; codecs="opus"`,
			Bitrate:  130000,
		},
	}
	res, ok := pickInnerTubeStreams(resp, true, 1080)
	if !ok || res.AudioURL != "https://example.com/opus-160" {
		t.Fatalf("expected Opus stream to win over equal-bitrate AAC, got ok=%v res=%+v", ok, res)
	}

	// Premium 256k AAC should still win over low-bitrate 50k Opus.
	var respHighAAC innerTubePlayerResp
	respHighAAC.StreamingData.AdaptiveFormats = []innerTubeFormat{
		{
			URL:      "https://example.com/aac-256",
			MimeType: `audio/mp4; codecs="mp4a.40.2"`,
			Bitrate:  256000,
		},
		{
			URL:      "https://example.com/opus-50",
			MimeType: `audio/webm; codecs="opus"`,
			Bitrate:  50000,
		},
	}
	res2, ok2 := pickInnerTubeStreams(respHighAAC, true, 1080)
	if !ok2 || res2.AudioURL != "https://example.com/aac-256" {
		t.Fatalf("expected 256k AAC to beat 50k Opus, got ok=%v res=%+v", ok2, res2)
	}
}
