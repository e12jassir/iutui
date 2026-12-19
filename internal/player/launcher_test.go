package player

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBuildMPVArgs_Modes(t *testing.T) {
	baseURL := "https://www.youtube.com/watch?v=dQw4w9WgXcQ"

	tests := []struct {
		name     string
		mode     string
		wantArgs []string
		denyArgs []string
	}{
		{
			name:     "audio mode",
			mode:     "audio",
			wantArgs: []string{"--no-video", "--force-window=no"},
			denyArgs: []string{"--force-window=yes", "--ontop", "--fs"},
		},
		{
			name:     "pip mode",
			mode:     "pip",
			wantArgs: []string{"--force-window=yes", "--ontop", "--autofit=35%"},
			denyArgs: []string{"--no-video", "--fs"},
		},
		{
			name:     "fs mode",
			mode:     "fs",
			wantArgs: []string{"--force-window=yes", "--fs"},
			denyArgs: []string{"--no-video", "--ontop"},
		},
		{
			name:     "window mode",
			mode:     "window",
			wantArgs: []string{"--force-window=yes"},
			denyArgs: []string{"--no-video", "--ontop", "--fs"},
		},
		{
			name:     "auto mode",
			mode:     "auto",
			wantArgs: []string{"--force-window=yes"},
			denyArgs: []string{"--no-video", "--ontop", "--fs"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildMPVArgs(LaunchOpts{
				Mode: tc.mode,
				URL:  baseURL,
			})
			for _, want := range tc.wantArgs {
				if !slices.Contains(got, want) {
					t.Errorf("BuildMPVArgs(mode=%q) = %v, missing %q", tc.mode, got, want)
				}
			}
			for _, deny := range tc.denyArgs {
				if slices.Contains(got, deny) {
					t.Errorf("BuildMPVArgs(mode=%q) = %v, should not contain %q", tc.mode, got, deny)
				}
			}
		})
	}

	t.Run("audioOnly flag overrides window mode", func(t *testing.T) {
		got := BuildMPVArgs(LaunchOpts{
			Mode:      "window",
			AudioOnly: true,
			URL:       baseURL,
		})
		for _, want := range []string{"--no-video", "--force-window=no", "--ytdl-format=bestaudio/best"} {
			if !slices.Contains(got, want) {
				t.Errorf("BuildMPVArgs(AudioOnly=true) = %v, missing %q", got, want)
			}
		}
		if slices.Contains(got, "--force-window=yes") {
			t.Errorf("BuildMPVArgs(AudioOnly=true) = %v, should not contain --force-window=yes", got)
		}
	})

	t.Run("startPos and startPaused emit resume flags", func(t *testing.T) {
		got := BuildMPVArgs(LaunchOpts{
			Mode:        "window",
			URL:         baseURL,
			StartPos:    42.5,
			StartPaused: true,
		})
		for _, want := range []string{"--start=42.5", "--pause=yes"} {
			if !slices.Contains(got, want) {
				t.Errorf("BuildMPVArgs(StartPos/StartPaused) = %v, missing %q", got, want)
			}
		}
	})

	t.Run("isLive uses single-mux live HLS format selector", func(t *testing.T) {
		got := BuildMPVArgs(LaunchOpts{
			Mode:    "window",
			Quality: 720,
			IsLive:  true,
			URL:     baseURL,
		})
		want := "--ytdl-format=best[height<=720]/bestvideo[height<=720]+bestaudio/best"
		if !slices.Contains(got, want) {
			t.Errorf("BuildMPVArgs(IsLive=true) = %v, missing %q", got, want)
		}
	})
}

func TestBuildMPVArgs_Quality(t *testing.T) {
	tests := []struct {
		name    string
		quality int
		want    string
	}{
		{
			name:    "quality 0 uses best",
			quality: 0,
			want:    "--ytdl-format=bestvideo+bestaudio/best",
		},
		{
			name:    "negative quality uses best",
			quality: -1,
			want:    "--ytdl-format=bestvideo+bestaudio/best",
		},
		{
			name:    "quality 1080",
			quality: 1080,
			want:    "--ytdl-format=bestvideo[height<=1080]+bestaudio/best[height<=1080]/best",
		},
		{
			name:    "quality 720",
			quality: 720,
			want:    "--ytdl-format=bestvideo[height<=720]+bestaudio/best[height<=720]/best",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildMPVArgs(LaunchOpts{
				Mode:    "window",
				Quality: tc.quality,
				URL:     "https://www.youtube.com/watch?v=abc123",
			})
			if !slices.Contains(got, tc.want) {
				t.Errorf("BuildMPVArgs(quality=%d) = %v, missing %q", tc.quality, got, tc.want)
			}
		})
	}
}

func TestBuildMPVArgs_OptionsAndFlagInjection(t *testing.T) {
	tests := []struct {
		name string
		opts LaunchOpts
		want []string
	}{
		{
			name: "cookies, socket, volume, and URL",
			opts: LaunchOpts{
				VideoID:       "abc123",
				URL:           "https://www.youtube.com/watch?v=abc123",
				Mode:          "window",
				SocketPath:    "/tmp/yt-1000/mpv.sock",
				Quality:       720,
				Volume:        80,
				CookieJarPath: "/tmp/cookies.txt",
			},
			want: []string{
				"--input-ipc-server=/tmp/yt-1000/mpv.sock",
				"--idle=yes",
				"--keep-open=no",
				"--volume=80",
				"--force-window=yes",
				"--ytdl-format=bestvideo[height<=720]+bestaudio/best[height<=720]/best",
				"--ytdl-raw-options=cookies=/tmp/cookies.txt,no-playlist=",
				"--",
				"https://www.youtube.com/watch?v=abc123",
			},
		},
		{
			name: "fast playback adds warm flags, no-playlist, and visionos extractor args",
			opts: LaunchOpts{
				URL:          "https://www.youtube.com/watch?v=abc123",
				Mode:         "window",
				SocketPath:   "/tmp/yt-1000/mpv.sock",
				FastPlayback: true,
			},
			want: []string{
				"--hwdec=auto-safe",
				"--really-quiet",
				"--cache=yes",
				"--cache-pause=no",
				"--demuxer-readahead-secs=15",
				"--demuxer-max-bytes=24MiB",
				"--demuxer-max-back-bytes=8MiB",
				"--demuxer-lavf-analyzeduration=0.4",
				"--demuxer-lavf-probesize=524288",
				"--demuxer-lavf-o-append=fflags=+nobuffer",
				"--demuxer-lavf-o-append=http_persistent=1",
				"--demuxer-lavf-o-append=http_multiple=1",
				"--demuxer-lavf-o-append=protocol_whitelist=file,http,https,tcp,tls,crypto",
				"--input-ipc-server=/tmp/yt-1000/mpv.sock",
				"--idle=yes",
				"--keep-open=no",
				"--force-window=immediate",
				"--ytdl-format=bestvideo+bestaudio/best",
				"--ytdl-raw-options=no-playlist=",
				"--ytdl-raw-options-append=extractor-args=youtube:player_client=visionos,web_embedded",
				"--",
				"https://www.youtube.com/watch?v=abc123",
			},
		},
		{
			name: "fast playback single video omits cookies to avoid JS solver",
			opts: LaunchOpts{
				URL:           "https://www.youtube.com/watch?v=abc123",
				Mode:          "window",
				CookieJarPath: "/tmp/cookies.txt",
				FastPlayback:  true,
			},
			want: []string{
				"--hwdec=auto-safe",
				"--really-quiet",
				"--cache=yes",
				"--cache-pause=no",
				"--demuxer-readahead-secs=15",
				"--demuxer-max-bytes=24MiB",
				"--demuxer-max-back-bytes=8MiB",
				"--demuxer-lavf-analyzeduration=0.4",
				"--demuxer-lavf-probesize=524288",
				"--demuxer-lavf-o-append=fflags=+nobuffer",
				"--demuxer-lavf-o-append=http_persistent=1",
				"--demuxer-lavf-o-append=http_multiple=1",
				"--demuxer-lavf-o-append=protocol_whitelist=file,http,https,tcp,tls,crypto",
				"--force-window=immediate",
				"--ytdl-format=bestvideo+bestaudio/best",
				"--ytdl-raw-options=no-playlist=",
				"--ytdl-raw-options-append=extractor-args=youtube:player_client=visionos,web_embedded",
				"--",
				"https://www.youtube.com/watch?v=abc123",
			},
		},
		{
			name: "fast playback with allow playlist and cookies preserves cookies and yes-playlist=",
			opts: LaunchOpts{
				URL:           "https://www.youtube.com/playlist?list=PL123",
				Mode:          "window",
				CookieJarPath: "/tmp/cookies.txt",
				FastPlayback:  true,
				AllowPlaylist: true,
			},
			want: []string{
				"--hwdec=auto-safe",
				"--really-quiet",
				"--cache=yes",
				"--cache-pause=no",
				"--demuxer-readahead-secs=15",
				"--demuxer-max-bytes=24MiB",
				"--demuxer-max-back-bytes=8MiB",
				"--demuxer-lavf-analyzeduration=0.4",
				"--demuxer-lavf-probesize=524288",
				"--demuxer-lavf-o-append=fflags=+nobuffer",
				"--demuxer-lavf-o-append=http_persistent=1",
				"--demuxer-lavf-o-append=http_multiple=1",
				"--demuxer-lavf-o-append=protocol_whitelist=file,http,https,tcp,tls,crypto",
				"--force-window=immediate",
				"--ytdl-format=bestvideo+bestaudio/best",
				"--ytdl-raw-options=cookies=/tmp/cookies.txt,yes-playlist=",
				"--",
				"https://www.youtube.com/playlist?list=PL123",
			},
		},
		{
			name: "allow playlist with fast playback uses yes-playlist=",
			opts: LaunchOpts{
				URL:           "https://www.youtube.com/playlist?list=PL123",
				Mode:          "window",
				FastPlayback:  true,
				AllowPlaylist: true,
			},
			want: []string{
				"--hwdec=auto-safe",
				"--really-quiet",
				"--cache=yes",
				"--cache-pause=no",
				"--demuxer-readahead-secs=15",
				"--demuxer-max-bytes=24MiB",
				"--demuxer-max-back-bytes=8MiB",
				"--demuxer-lavf-analyzeduration=0.4",
				"--demuxer-lavf-probesize=524288",
				"--demuxer-lavf-o-append=fflags=+nobuffer",
				"--demuxer-lavf-o-append=http_persistent=1",
				"--demuxer-lavf-o-append=http_multiple=1",
				"--demuxer-lavf-o-append=protocol_whitelist=file,http,https,tcp,tls,crypto",
				"--force-window=immediate",
				"--ytdl-format=bestvideo+bestaudio/best",
				"--ytdl-raw-options=yes-playlist=",
				"--",
				"https://www.youtube.com/playlist?list=PL123",
			},
		},
		{
			name: "allow playlist without fast playback or cookies emits yes-playlist=",
			opts: LaunchOpts{
				URL:           "https://www.youtube.com/playlist?list=PL123",
				Mode:          "window",
				AllowPlaylist: true,
			},
			want: []string{
				"--force-window=yes",
				"--ytdl-format=bestvideo+bestaudio/best",
				"--ytdl-raw-options=yes-playlist=",
				"--",
				"https://www.youtube.com/playlist?list=PL123",
			},
		},
		{
			name: "cookies with allow playlist preserves cookies and yes-playlist=",
			opts: LaunchOpts{
				URL:           "https://www.youtube.com/playlist?list=PL123",
				Mode:          "window",
				CookieJarPath: "/tmp/cookies.txt",
				AllowPlaylist: true,
			},
			want: []string{
				"--force-window=yes",
				"--ytdl-format=bestvideo+bestaudio/best",
				"--ytdl-raw-options=cookies=/tmp/cookies.txt,yes-playlist=",
				"--",
				"https://www.youtube.com/playlist?list=PL123",
			},
		},
		{
			name: "flag injection guard places -- before dash-prefixed URL",
			opts: LaunchOpts{
				Mode: "window",
				URL:  "--ytdl-raw-options=evil=1",
			},
			want: []string{
				"--force-window=yes",
				"--ytdl-format=bestvideo+bestaudio/best",
				"--",
				"--ytdl-raw-options=evil=1",
			},
		},
		{
			name: "omits optional flags when empty or zero",
			opts: LaunchOpts{
				Mode: "auto",
				URL:  "-evil",
			},
			want: []string{
				"--force-window=yes",
				"--ytdl-format=bestvideo+bestaudio/best",
				"--",
				"-evil",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildMPVArgs(tc.opts)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("BuildMPVArgs() =\n  %v\nwant:\n  %v", got, tc.want)
			}
		})
	}
}

func TestBuildMPVArgs_FastPlaybackDemuxerLimits(t *testing.T) {
	demuxerFlags := []string{
		"--demuxer-max-bytes=24MiB",
		"--demuxer-max-back-bytes=8MiB",
		"--demuxer-lavf-o-append=fflags=+nobuffer",
		"--demuxer-lavf-probesize=524288",
	}

	tests := []struct {
		name         string
		fastPlayback bool
		wantPresent  bool
	}{
		{
			name:         "emits demuxer limits when FastPlayback is true",
			fastPlayback: true,
			wantPresent:  true,
		},
		{
			name:         "omits demuxer limits when FastPlayback is false",
			fastPlayback: false,
			wantPresent:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildMPVArgs(LaunchOpts{
				Mode:         "window",
				URL:          "https://www.youtube.com/watch?v=abc123",
				FastPlayback: tc.fastPlayback,
			})
			for _, flag := range demuxerFlags {
				hasFlag := slices.Contains(got, flag)
				if hasFlag != tc.wantPresent {
					t.Errorf("BuildMPVArgs(FastPlayback=%v) contains %q = %v, want %v (args=%v)",
						tc.fastPlayback, flag, hasFlag, tc.wantPresent, got)
				}
			}
		})
	}
}

func TestLaunchMPV(t *testing.T) {
	t.Run("starts detached process with built args", func(t *testing.T) {
		tmpDir := t.TempDir()
		outFile := filepath.Join(tmpDir, "args.txt")
		scriptPath := filepath.Join(tmpDir, "fake-mpv.sh")

		script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"" + outFile + "\"\n"
		if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake mpv script: %v", err)
		}

		opts := LaunchOpts{
			URL:  "https://www.youtube.com/watch?v=test",
			Mode: "pip",
		}
		if err := LaunchMPV(scriptPath, opts); err != nil {
			t.Fatalf("LaunchMPV() unexpected error: %v", err)
		}

		deadline := time.Now().Add(2 * time.Second)
		var content []byte
		var err error
		for time.Now().Before(deadline) {
			content, err = os.ReadFile(outFile)
			if err == nil && len(content) > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("read recorded args: %v", err)
		}

		gotArgs := strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
		wantArgs := BuildMPVArgs(opts)
		if !reflect.DeepEqual(gotArgs, wantArgs) {
			t.Errorf("launched args = %v, want %v", gotArgs, wantArgs)
		}
	})

	t.Run("returns error for missing binary", func(t *testing.T) {
		missingBin := filepath.Join(t.TempDir(), "does-not-exist")
		if err := LaunchMPV(missingBin, LaunchOpts{URL: "https://example.com"}); err == nil {
			t.Fatal("expected error for missing mpv binary, got nil")
		}
	})
}

func TestStartMPVProcess(t *testing.T) {
	t.Run("returns live process handle with positive PID", func(t *testing.T) {
		tmpDir := t.TempDir()
		pidFile := filepath.Join(tmpDir, "pid.txt")
		scriptPath := filepath.Join(tmpDir, "sleep-mpv.sh")

		script := "#!/bin/sh\necho $$ > \"" + pidFile + "\"\nsleep 10\n"
		if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake mpv script: %v", err)
		}

		proc, err := StartMPVProcess(scriptPath, LaunchOpts{
			URL:      "https://www.youtube.com/watch?v=test",
			YtdlpBin: "yt-dlp",
		})
		if err != nil {
			t.Fatalf("StartMPVProcess() unexpected error: %v", err)
		}
		if proc == nil || proc.Pid <= 0 {
			t.Fatalf("expected non-nil process with positive PID, got %+v", proc)
		}
		t.Cleanup(func() {
			_ = proc.Kill()
		})

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(pidFile); err == nil && len(strings.TrimSpace(string(b))) > 0 {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out waiting for started process to run")
	})

	t.Run("returns error for missing binary", func(t *testing.T) {
		missingBin := filepath.Join(t.TempDir(), "does-not-exist")
		proc, err := StartMPVProcess(missingBin, LaunchOpts{URL: "https://example.com"})
		if err == nil {
			if proc != nil {
				_ = proc.Kill()
			}
			t.Fatal("expected error for missing mpv binary, got nil")
		}
	})
}

func TestBuildMPVArgs_PerFileOptionScoping(t *testing.T) {
	t.Run("scopes title, startPos, startPaused, and audioFile inside --{ ... --}", func(t *testing.T) {
		url := "https://www.youtube.com/watch?v=abc123"
		got := BuildMPVArgs(LaunchOpts{
			Mode:        "window",
			URL:         url,
			Title:       "Song One",
			StartPos:    24.5,
			StartPaused: true,
			AudioFile:   "https://cdn.example.com/audio.m4a",
		})

		openIdx := slices.Index(got, "--{")
		closeIdx := slices.Index(got, "--}")
		if openIdx < 0 || closeIdx <= openIdx+1 {
			t.Fatalf("expected --{ <url> per-file-args --}, got %v", got)
		}
		if got[openIdx+1] != url {
			t.Fatalf("expected URL immediately after --{, got %v", got[openIdx:closeIdx+1])
		}

		group := got[openIdx+1 : closeIdx]
		for _, want := range []string{
			"--force-media-title=Song One",
			"--start=24.5",
			"--pause=yes",
			"--audio-file=https://cdn.example.com/audio.m4a",
		} {
			if !slices.Contains(group, want) {
				t.Errorf("per-file group %v missing %q", group, want)
			}
		}
		if slices.Contains(got[:openIdx], "--") {
			t.Errorf("unexpected -- before --{ in %v", got)
		}
	})

	t.Run("fast playback scopes --ytdl=no on direct CDN or local HLS targets only", func(t *testing.T) {
		direct := BuildMPVArgs(LaunchOpts{
			Mode:         "audio",
			AudioOnly:    true,
			FastPlayback: true,
			URL:          "/tmp/cache/hls/abc12345678-a.m3u8",
		})
		openIdx := slices.Index(direct, "--{")
		closeIdx := slices.Index(direct, "--}")
		if openIdx < 0 || closeIdx <= openIdx+1 || !slices.Contains(direct[openIdx+1:closeIdx], "--ytdl=no") {
			t.Fatalf("expected --ytdl=no scoped inside --{ ... --} for local HLS target, got %v", direct)
		}

		watch := BuildMPVArgs(LaunchOpts{
			Mode:         "audio",
			AudioOnly:    true,
			FastPlayback: true,
			URL:          "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		})
		if slices.Contains(watch, "--ytdl=no") {
			t.Fatalf("did not expect --ytdl=no for watch?v= URL, got %v", watch)
		}
	})

	t.Run("dash-prefixed URL preserves -- guard instead of --{", func(t *testing.T) {
		got := BuildMPVArgs(LaunchOpts{
			Mode:     "window",
			URL:      "--evil-flag",
			Title:    "Guard Test",
			StartPos: 12.0,
		})
		if slices.Contains(got, "--{") || slices.Contains(got, "--}") {
			t.Fatalf("expected dash-prefixed URL to avoid --{ ... --}, got %v", got)
		}
		sepIdx := slices.Index(got, "--")
		if sepIdx < 0 || sepIdx+1 >= len(got) || got[sepIdx+1] != "--evil-flag" {
			t.Fatalf("expected -- before dash-prefixed URL, got %v", got)
		}
	})
}

func TestBuildMPVArgs_FastPlaybackExtractorArgsAndYtdlpArgs(t *testing.T) {
	const noPlaylistRaw = "--ytdl-raw-options=no-playlist="
	const visionosAppend = "--ytdl-raw-options-append=extractor-args=youtube:player_client=visionos,web_embedded"

	cases := []struct {
		name string
		opts LaunchOpts
		want string
	}{
		{
			name: "audio mode uses visionos,web_embedded without player_skip=configs",
			opts: LaunchOpts{Mode: "audio", FastPlayback: true, URL: "https://www.youtube.com/watch?v=abc"},
			want: visionosAppend,
		},
		{
			name: "AudioOnly flag uses visionos,web_embedded without player_skip=configs",
			opts: LaunchOpts{Mode: "window", AudioOnly: true, FastPlayback: true, URL: "https://www.youtube.com/watch?v=abc"},
			want: visionosAppend,
		},
		{
			name: "480p video uses visionos,web_embedded without player_skip=configs",
			opts: LaunchOpts{Mode: "window", Quality: 480, FastPlayback: true, URL: "https://www.youtube.com/watch?v=abc"},
			want: visionosAppend,
		},
		{
			name: "720p video uses visionos,web_embedded without player_skip=configs",
			opts: LaunchOpts{Mode: "window", Quality: 720, FastPlayback: true, URL: "https://www.youtube.com/watch?v=abc"},
			want: visionosAppend,
		},
		{
			name: "1080p video uses visionos,web_embedded without player_skip=configs",
			opts: LaunchOpts{Mode: "window", Quality: 1080, FastPlayback: true, URL: "https://www.youtube.com/watch?v=abc"},
			want: visionosAppend,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildMPVArgs(tc.opts)
			if !slices.Contains(got, noPlaylistRaw) {
				t.Fatalf("BuildMPVArgs() = %v, missing %q", got, noPlaylistRaw)
			}
			if !slices.Contains(got, tc.want) {
				t.Fatalf("BuildMPVArgs() = %v, want %q", got, tc.want)
			}
			for _, arg := range got {
				if strings.Contains(arg, "player_skip=configs") {
					t.Fatalf("BuildMPVArgs() emitted broken yt-dlp 2026.12+ player_skip=configs flag: %v", got)
				}
			}
		})
	}

	t.Run("YtdlpArgs appends ytdl-raw-options-append flags", func(t *testing.T) {
		got := BuildMPVArgs(LaunchOpts{
			Mode:      "window",
			URL:       "https://www.youtube.com/watch?v=abc",
			YtdlpArgs: []string{"--geo-bypass", "--proxy", "http://127.0.0.1:8080", "--extractor-retries=2"},
		})
		for _, want := range []string{
			"--ytdl-raw-options-append=geo-bypass=",
			"--ytdl-raw-options-append=proxy=http://127.0.0.1:8080",
			"--ytdl-raw-options-append=extractor-retries=2",
		} {
			if !slices.Contains(got, want) {
				t.Fatalf("BuildMPVArgs(YtdlpArgs) = %v, missing %q", got, want)
			}
		}
	})
}

func TestBuildMPVArgs_AcceptedByRealMPV(t *testing.T) {
	mpvBin, err := exec.LookPath("mpv")
	if err != nil {
		t.Skip("mpv not installed")
	}

	cases := []struct {
		name string
		opts LaunchOpts
	}{
		{
			name: "audio fast playback",
			opts: LaunchOpts{Mode: "audio", AudioOnly: true, Quality: 480, Volume: 80, FastPlayback: true},
		},
		{
			name: "480p video fast playback",
			opts: LaunchOpts{Mode: "window", Quality: 480, Volume: 80, FastPlayback: true},
		},
		{
			name: "1080p video fast playback",
			opts: LaunchOpts{Mode: "window", Quality: 1080, Volume: 80, FastPlayback: true},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"--no-config", "--vo=null", "--ao=null", "--idle=no"}, BuildMPVArgs(tc.opts)...)
			out, err := exec.Command(mpvBin, args...).CombinedOutput()
			if err != nil {
				t.Fatalf("mpv rejected BuildMPVArgs(%s): %v\nargs: %v\noutput:\n%s", tc.name, err, args, string(out))
			}
		})
	}
}
