<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./assets/banner-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="./assets/banner-light.svg" />
    <img src="./assets/banner-dark.svg" alt="iutui — Fast, keyboard-first YouTube TUI and CLI" width="100%" />
  </picture>

  <br /><br />

  <a href="#quick-install">Quick Install</a>
  &nbsp;&nbsp;·&nbsp;&nbsp;
  <a href="#highlights">Highlights</a>
  &nbsp;&nbsp;·&nbsp;&nbsp;
  <a href="#hi-fi-audio-engine">Hi-Fi Audio</a>
  &nbsp;&nbsp;·&nbsp;&nbsp;
  <a href="#architecture">Architecture</a>
  &nbsp;&nbsp;·&nbsp;&nbsp;
  <a href="#capabilities">Capabilities</a>
  &nbsp;&nbsp;·&nbsp;&nbsp;
  <a href="#cli-commands">CLI Commands</a>
</div>

<br />

**A native-speed YouTube & YouTube Music client in your terminal.** Browse a personalized Home feed, play Opus 48 kHz audio with live studio DSP profiles, view HD thumbnails, word-by-word karaoke lyrics, comments, and DJ live queues, cast directly to DLNA Smart TVs, control playback with hardware media keys, or download tracks for offline listening — all inside a single static Go binary around `mpv` and `yt-dlp`.

## Quick Install

```sh
curl -fsSL https://raw.githubusercontent.com/e12jassir/iutui/main/install.sh | bash
```

Auto-detects Linux/macOS (`amd64`/`arm64`), verifies SHA-256 checksums, and automatically installs missing `mpv` + `yt-dlp` via your package manager (`pacman`/`apt`/`dnf`/`zypper`/`apk`/`brew`; supports `-y`, `--no-deps`, `--uninstall`).

**Prebuilt binaries & packages**

Download `.deb`, `.rpm`, or `.tar.gz` archives for `linux` or `darwin` (`amd64` or `arm64`) from [GitHub Releases](https://github.com/e12jassir/iutui/releases) (`.deb` and `.rpm` declare `mpv` and `yt-dlp` dependencies automatically).

**With Go (`1.27.3+`)**

```sh
go install github.com/e12jassir/iutui/cmd/iutui@latest
```

**From source**

```sh
git clone https://github.com/e12jassir/iutui.git && cd iutui
make install          # builds bin/iutui and installs iutui + uitui to ~/.local/bin
```

Verify runtime dependencies, browser cookie status, and socket paths with:

```sh
iutui doctor
```

## Highlights

- **Pure-Go InnerTube Engine**: Instant search, suggestions, channels, playlists, video details, curated Home topic chips (`YT_HOME_CHIPS`), and paginated comments without spawning Python for every browse action.
- **2-Stage YouTube-Style Recommender**: Blends subscriptions, watch history, likes, saved lists, playlists, and search intent with creator diversity, silent Shorts filtering, instant `Ctrl+F` fuzzy view filtering, and continuous infinite pagination (`N` or scroll).
- **Hi-Fi Audio, Gapless Pre-Cache & Live DSP (`H`)**: Prioritizes Opus 48 kHz (`itag 251`) with loudness metadata (`loudnessDb`), gapless lookahead audio pre-caching, and 6 `mpv` `lavfi` mastering/EQ profiles hot-swapped in 0 ms over IPC.
- **Interactive Zen Lyrics & Karaoke (`Ctrl+L`)**: Fullscreen synced lyrics player with word-by-word karaoke sweep, docked transport controls, clickable verses, and drag-scrubbing alongside 3-layer caption/LRCLIB resolution (`L`).
- **Pure-Go DLNA Smart TV Casting (`D`)**: Built-in SSDP discovery, SOAP AVTransport control, and a local LAN HTTP stream server (`RouterEngine`) to cast video or audio straight to DLNA TVs without external tools.
- **HD Terminal Visuals & Responsive Layout**: Native Kitty/Ghostty pixel graphics and 24-bit ANSI quadrant thumbnails (including YouTube Mix covers), seek bar chapter ticks, adaptive widescreen sidebar + framed Mini-Guide, DJ Live Queue (`u` / `U` play-next), and full mouse support.
- **Zero-Bloat Performance**: Single static Go binary, `24 MiB` bounded `mpv` demuxer cache, conditional RSS `ETag`/`304` caching, file-locked TSV state with JSON backup/restore, shell completions, and deduplicated desktop notifications.

## Play your first track

1. Run `iutui`, press `/`, type a query (or paste any YouTube video, playlist, or `@channel` URL), and press `Enter`.
2. Highlight a result and press `Enter` to play (`a` for audio-only, `m` for Mix Radio, `d` to download offline).
3. Press `H` while listening to switch Hi-Fi audio profiles live (`Studio`, `Direct`, `Punch`, `Bass`, `Vocal`, `Acoustic`), `L` / `Ctrl+L` for synced karaoke lyrics, `D` to cast to a DLNA TV, or `u` / `U` to manage the DJ live queue.

For direct audio-only playback from the shell, run `iutui play -a '<youtube-url>'`.

## Hi-Fi Audio Engine

`iutui` prioritizes **Opus 48 kHz** (`itag 251`) over equivalent-bitrate AAC in both InnerTube and `yt-dlp` resolution (`-S proto:https,acodec:opus,abr`), keeps `--audio-pitch-correction=yes` active across speed changes, and lets you switch DSP chains live with **`H`**, **Settings (`S`)**, or the **Command Palette (`Ctrl+P`)**.

| Profile | Config Key (`YT_AUDIO_PROFILE`) | DSP Chain (`mpv lavfi`) | Best For |
|---|---|---|---|
| **Studio** *(default)* | `studio` | `dynaudnorm` (Sound Check) + `alimiter` | Consistent loudness across tracks with zero clipping |
| **Direct** | `direct` | Bit-pure bypass (`af=""`) | Untouched Opus signal straight to your DAC |
| **Punch** | `punch` | Gentle bass/air shelf + `dynaudnorm` + `alimiter` | Modern streaming warmth and clarity |
| **Bass** | `bass` | Clean `65 Hz` / `140 Hz` lift + `alimiter` | Deep low-end without distorting drums |
| **Vocal** | `vocal` | `80 Hz` high-pass + `3 kHz` presence + `dynaudnorm` | Podcasts, interviews, and vocal clarity |
| **Acoustic** | `acoustic` | Warm mid-high balance + `dynaudnorm` + `alimiter` | Guitars, live sessions, and acoustic instruments |

## Architecture

<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./assets/architecture-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="./assets/architecture-light.svg" />
    <img src="./assets/architecture-dark.svg" alt="iutui runtime architecture diagram" width="100%" />
  </picture>
</div>

<br />

Single-video playback resolves through a pure-Go HTTP/2 `VISIONOS` InnerTube HLS fast path (with JS-less `visionos,web_embedded` `yt-dlp` fallback) paired with asynchronous lookahead prefetching and bounded LRU disk caches. The UI runs inside a single static Go binary built with Bubble Tea and Lip Gloss, keeping the `mpv` demuxer cache bounded to `24 MiB` and leaving zero Python or Node runtime processes behind.

## Capabilities

| Area | Behavior |
|---|---|
| **Playback, Opus & Live DSP** | Cookieless stream resolution with Opus 48 kHz priority, gapless lookahead audio pre-caching, `loudnessDb` awareness, live `mpv` playlist CDN hot-swapping, bounded LRU disk caches, smooth `volume-gain` fades, seek bar chapter ticks, and 6 hot-swappable `lavfi` DSP audio profiles (`H`). |
| **DLNA Smart TV Casting** | Pure-Go SSDP device discovery, SOAP transport control, and local LAN HTTP range stream server (`D`) to route playback seamlessly between local `mpv` and DLNA TVs. |
| **Smart Home & Infinite Feeds** | 2-stage YouTube-style Home recommender driven by local listening signals, curated Home topic chips (`YT_HOME_CHIPS`), subscriptions, likes, playlists, and search intent, with creator diversity, silent Shorts filtering, `Ctrl+F` fuzzy library filtering, and continuous pagination (`N` or scroll). |
| **Linux MPRIS2 & Notifications** | Full MPRIS2 D-Bus bridge (`org.mpris.MediaPlayer2.iutui`) exporting metadata, cover art, seek/volume/loop, and transport controls for `playerctl`, lock screens, and media keys, plus deduplicated desktop notifications. |
| **DJ Live Queue & Search** | Redesigned Live Queue overlay (`u`) with Play Next (`U`), numbered tracks, instant mouse hover/click sync, and DJ `mpv` playlist controls; pure-Go InnerTube search (`/`) with direct URL jumping, persisted history, live suggestions (`Tab`), YouTube filters (`\`), and pagination (`N`). |
| **Details, Channels & Playlists** | Docked `Info \| Comments \| Related` panel (`i` / `I`) with full descriptions, likes, paginated comments (`top`/`newest`), related videos, and seekable timestamps; channel tabs (`Videos`, `Popular`, `Live`, `Playlists` via `[` / `]`); plus file-locked local playlists (`E`), M3U export, and JSON library backups. |
| **Command Palette & Transport** | Fuzzy Command Palette (`Ctrl+P` / `:`) for every action; playback speed (`0.5x`–`2.0x`), mute (`M`), single-track loop (`R`), custom `A-B` loops (`K`), sleep timers (`e`), and cross-instance safe auto-resume (`resume.json`). |
| **Offline Downloads & Music** | Background downloads (`d`) with live progress, speed, and ETA that play directly from disk offline. Blends authenticated YouTube Music (`FEmusic_home`) with local curation, Watch Later (`w`), Liked (`W`), and conditional `ETag`/`304` RSS subscriptions (`s`, including `@handles`) with concurrent file locking. |
| **SponsorBlock, Zen Lyrics & Video** | Reactive SponsorBlock skipping (`B`), fullscreen interactive Zen Lyrics player (`Ctrl+L`) with word-by-word karaoke sweep, clickable verses, and drag-scrubbing, 3-layer synced lyrics/captions (`L` — InnerTube `captionTracks` + duration-aware `LRCLIB` + disk LRU cache, live offset `z`/`Z`/`Y`, source toggle `y`), `mpv` subtitles (`C`), Picture-in-Picture (`P`), chapters (`o`), quality presets (`f` / `c`), and live video/audio switching (`V` / `x`). |
| **Themes, i18n, CLI & Settings** | Bilingual `es`/`en` UI (`YT_LANG`), 18 live settings in Settings Studio (`S`), 6 built-in themes (`youtube-dark`, `catppuccin`, `tokyonight`, `gruvbox`, `kanagawa`, `terminal` via `t`), `NO_COLOR` support, shell completions (`bash`/`zsh`/`fish`/`powershell`), and JSON `slog` diagnostics (`--debug-log`). |

## Requirements

| Dependency | Status | Purpose |
|---|---|---|
| [`mpv`](https://mpv.io/) | Required | Hardware-accelerated playback, `lavfi` audio DSP, and JSON IPC transport |
| [`yt-dlp`](https://github.com/yt-dlp/yt-dlp) | Required | Stream resolution, metadata fallbacks, and background downloads (`yt-dlp -U` to update) |
| `deno` / `node` / `bun` | Optional | JS runtime for `yt-dlp` web extractor fallbacks |
| Kitty / Ghostty or truecolor terminal | Built-in | Native pure-Go thumbnails: HD Kitty pixel graphics in Kitty/Ghostty and 24-bit ANSI quadrant blocks elsewhere (no `chafa` required) |
| `playerctl` / D-Bus | Optional | Linux hardware media keys and MPRIS2 integration |
| `wl-copy` / `xclip` / `pbcopy` | Optional | Clipboard support on Wayland, X11, or macOS |

## CLI Commands

| Command | Description |
|---|---|
| `iutui` | Launch the interactive TUI |
| `iutui --debug-log` | Enable JSON `slog` diagnostics in `$XDG_STATE_HOME/iutui/debug.log` (`0600`) |
| `iutui --version` | Print installed version |
| `iutui -q` (`--quick`) | Open the interactive quick selector |
| `iutui play [-a\|-m\|--pip\|--fs] <id\|url>` | Play a video or URL directly (`-a` audio, `-m` Mix Radio, `--pip`, `--fs`) |
| `iutui status [--json\|--waybar]` | Print live `mpv` playback state (`plain`, `--json`, or `--waybar`) |
| `iutui seek <seconds>` | Seek relative seconds in the active `mpv` instance (for example `-10`, `30`) |
| `iutui pause\|next\|prev` | Toggle pause or skip tracks via `mpv` IPC |
| `iutui subscribe <id\|handle\|url>` | Subscribe to a channel via local RSS |
| `iutui channels` | List subscribed channels |
| `iutui feed [--since 24h\|7d] [--limit N] [--json]` | Fetch latest videos from subscribed channels via conditional RSS (`ETag`/`304`) |
| `iutui queue` | Show background and completed downloads |
| `iutui playlists [export <id\|name> <file.m3u>]` | List local playlists or export one to an M3U playlist |
| `iutui backup export [file]` / `import <file>` | Export or non-destructively merge local library state (history, likes, watch-later, subs, playlists) as JSON |
| `iutui completion <bash\|zsh\|fish\|powershell>` | Generate shell completion script |
| `iutui doctor` | Verify dependencies (with install hints), check browser cookie status, and print resolved XDG and socket paths |

---

<details>
<summary><strong>Keybindings</strong></summary>

Mouse clicks, hover highlighting, and wheel scrolling work across cards, sidebar tabs, overlays, Live Queue, and the player bar.

| Key | Action | Key | Action |
|---|---|---|---|
| `j` / `k` / `h` / `l` / Arrows | Navigate grid, list, or sidebar | `w` | Save or remove in Watch Later |
| `Enter` | Play (`auto` mode) | `W` | Like or unlike video (`liked.tsv`) |
| `a` / `v` | Play audio-only or video window | `s` | Subscribe or unsubscribe channel (RSS) |
| `V` / `x` | Toggle live video or audio mode | `g` / `G` | Open highlighted video's channel |
| `m` | Play YouTube Mix Radio | `q` | Enqueue video to `mpv` playlist |
| `Space` | Pause or resume playback | `u` / `U` | Open Live Queue overlay / Play Next (DJ queue) |
| `n` / `p` | Next or previous item in queue | `d` / `D` | Download in background / Cast to DLNA Smart TV |
| `,` / `.` (`<` / `>`) | Seek `-10s` / `+10s` | `o` | Open interactive chapters overlay |
| `-` / `+` (`=`) | Volume `-5%` / `+5%` | `C` / `P` | Toggle `mpv` CC subtitles / Picture-in-Picture |
| `H` | Cycle Hi-Fi audio DSP profile live | `O` / `Ctrl+O` | Open video in default browser |
| `l` / `L` / `Ctrl+L` | Synced lyrics / Fullscreen Zen karaoke player | `y` | Copy video URL (or switch lyrics source when `L` open) |
| `z` / `Z` / `Y` | Shift lyrics sync `-0.5s` / `+0.5s` / reset | `b` / `B` | Toggle SponsorBlock skipping |
| `{` / `}` / `0` | Speed `-0.25x` / `+0.25x` / `1.0x` | `t` / `T` | Cycle color theme |
| `R` | Toggle single-track loop | `i` / `I` | Open video Info, Comments & Related panel |
| `M` / `K` / `e` | Mute / A–B loop / Sleep timer | `E` | Add to or create Local Playlist |
| `\` / `N` | Search filters modal / Load more items | `X` / `x` | Delete playlist (`TabPlaylists`) / remove track |
| `Ctrl+P` / `:` | Open fuzzy Command Palette | `f` / `F` | Open Quality & Audio-Only modal |
| `/` (`Tab` / `↓` / `↑`) | Focus search, URL jump & suggestions | `Ctrl+F` | Fuzzy filter current library / feed view |
| `[` / `]` | Cycle Home topic chips (or Channel tabs) | `c` | Cycle quality (`MAX`/`1080p`/`720p`/`480p`/`360p`/Audio) |
| `1`..`5` | Quick-switch main tabs | `A` | Toggle continuous Autoplay |
| `Tab` | Switch focus between view and sidebar | `r` | Force refresh current view |
| `S` | Toggle Settings Studio (18 live settings) | `?` | Open help overlay |
| `Esc` | Close overlay, clear filter, or return focus | `Q` | Quit `iutui` |

</details>

<details>
<summary><strong>Data Usage Reference</strong></summary>

| Quality Preset | Approximate Usage | Notes |
|---|---|---|
| `4K` (`MAX` / `2160p`) | `~15 GB/h` | Maximum resolution when available |
| `1080p` Full HD | `~2.5 GB/h` | High definition |
| `720p` HD *(default)* | `~1.0–1.2 GB/h` | Default balance between clarity and bandwidth |
| `360p` Data Saver | `~250–300 MB/h` | Low-bandwidth preset via `f` or `c` |
| Audio-only (`a` / `V` / `x`) | `~50–55 MB/h` | Opus 48 kHz music, podcasts, and background listening |

</details>

<details>
<summary><strong>XDG Paths &amp; Legacy Migration</strong></summary>

| Purpose | Default Path | Override Env Var |
|---|---|---|
| Configuration (`config`) | `~/.config/iutui` | `$XDG_CONFIG_HOME/iutui` |
| Cache & thumbnails (`feed_*.json`, `video_meta.json`, `cookies.txt`, `cookies.stamp`, `lyrics_offsets.json`) | `~/.cache/iutui` | `$XDG_CACHE_HOME/iutui` |
| State (`subscriptions.tsv`, `watchlater.tsv`, `liked.tsv`, `history.tsv`, `resume.json`, `search_history.tsv`, `downloads/`, `debug.log`) | `~/.local/state/iutui` | `$XDG_STATE_HOME/iutui` |
| Runtime `mpv` IPC socket | `$XDG_RUNTIME_DIR/iutui/mpv.sock` | Falls back to `/tmp/iutui-<uid>/mpv.sock` |

On first launch, `iutui` performs a one-time copy of subscriptions, watch-later lists, history, download records, and config from legacy `ytx` and `yt` directories (`~/.config/yt`, `~/.cache/yt_terminal`, `~/.local/state/yt`, and `ytx` XDG folders). Existing files remain untouched and browser cookie jars are skipped.

</details>

<details>
<summary><strong>Configuration &amp; Privacy Isolation</strong></summary>

`iutui` reads plain `KEY=value` pairs from `~/.config/iutui/config` (never executed as shell code). Environment variables take precedence. See [`config.example`](config.example) for the complete annotated template.

```ini
YT_QUALITY=720
YT_AUDIO_PROFILE=studio     # studio | direct | punch | bass | vocal | acoustic
YT_SPONSORBLOCK=1
YT_THEME=youtube-dark       # youtube-dark | catppuccin | tokyonight | gruvbox | kanagawa | terminal
YT_DEFAULT_MODE=window      # window | pip | fs | audio
YT_COOKIES=auto             # auto | off (guest mode: search + local RSS)
```

When authenticated feeds are enabled (`YT_COOKIES=auto`), browser cookies are read at most once per `YT_COOKIE_TTL` (6 hours by default), filtered strictly to Google/YouTube domains, and written with `0600` permissions. Set `YT_COOKIES=off` for pure guest mode.

</details>

<details>
<summary><strong>Development &amp; Verification</strong></summary>

```sh
make build   # compile pure-Go binary to bin/iutui
make lint    # verify gofmt cleanliness and run go vet ./...
make test    # run go test -race ./...
make verify  # run lint + full race test suite
```

Cross-compile targets:

```sh
CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -o /dev/null ./cmd/iutui
CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -o /dev/null ./cmd/iutui
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o /dev/null ./cmd/iutui
```

</details>

<br />

<p align="center">
  <sub>MIT License &nbsp;·&nbsp; <a href="https://github.com/e12jassir">Esteban Marrugo</a></sub>
</p>
