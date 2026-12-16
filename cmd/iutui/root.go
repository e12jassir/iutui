package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/app"
	"github.com/e12jassir/iutui/internal/catalog"
	"github.com/e12jassir/iutui/internal/config"
	"github.com/e12jassir/iutui/internal/cookies"
	"github.com/e12jassir/iutui/internal/download"
	"github.com/e12jassir/iutui/internal/lyrics"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/platform"
	"github.com/e12jassir/iutui/internal/player"
	"github.com/e12jassir/iutui/internal/quick"
	"github.com/e12jassir/iutui/internal/store"
	"github.com/e12jassir/iutui/internal/tui"
	"github.com/e12jassir/iutui/internal/tui/theme"
	"github.com/e12jassir/iutui/internal/tui/thumbs"
	"github.com/spf13/cobra"
)

var version = "0.5.4"

type nativeThumbs struct {
	mu      sync.RWMutex
	backend thumbs.Backend
}

func newNativeThumbs() *nativeThumbs {
	b := thumbs.DetectBackendEnv(
		os.Getenv("YT_PREVIEW"),
		os.Getenv("KITTY_WINDOW_ID"),
		os.Getenv("TERM"),
		os.Getenv("TERM_PROGRAM"),
		os.Getenv("COLORTERM"),
		os.Getenv("NO_COLOR"),
	)
	return &nativeThumbs{backend: b}
}

func (n *nativeThumbs) SetPreviewMode(mode string) {
	next := thumbs.DetectBackendEnv(
		mode,
		os.Getenv("KITTY_WINDOW_ID"),
		os.Getenv("TERM"),
		os.Getenv("TERM_PROGRAM"),
		os.Getenv("COLORTERM"),
		os.Getenv("NO_COLOR"),
	)
	n.mu.Lock()
	n.backend = next
	n.mu.Unlock()
	tui.ClearThumbCache()
}

func (n *nativeThumbs) Render(id string, width, height int) string {
	if n.Backend() == thumbs.BackendText {
		return thumbs.NewTextRenderer().Render(id, width, height)
	}
	return tui.RenderThumbnailANSI(id, width, height)
}

func (n *nativeThumbs) Prefetch(id string) {
	if n.Backend() != thumbs.BackendText {
		tui.FetchThumbnailAsync(id)
	}
}

func (n *nativeThumbs) Backend() thumbs.Backend {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.backend
}

type syncOutputWriter struct {
	*os.File
	mu sync.Mutex
}

func (s *syncOutputWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.File.Write(p)
}

// syncFrameWriter serializes Bubble Tea output with Kitty APC writes and wraps
// alt-screen frame flushes (starting with CSI H) in balanced DEC 2026 Begin/End
// Synchronized Update sequences at flush time, avoiding Bubble Tea's line diffing
// ever emitting an unmatched Begin (\x1b[?2026h) without End (\x1b[?2026l).
type syncFrameWriter struct {
	*os.File
	out *syncOutputWriter
}

func (w *syncFrameWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.out.mu.Lock()
	defer w.out.mu.Unlock()
	if bytes.HasPrefix(p, []byte("\x1b[H")) {
		frame := make([]byte, 0, len(p)+16)
		frame = append(frame, "\x1b[?2026h"...)
		frame = append(frame, p...)
		frame = append(frame, "\x1b[?2026l"...)
		if _, err := w.out.File.Write(frame); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	return w.out.File.Write(p)
}

type systemAdapter struct {
	sys platform.System
}

func (a systemAdapter) OpenURL(url string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.sys.OpenURL(ctx, url)
}

func (a systemAdapter) CopyText(text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.sys.CopyText(ctx, text)
}

func (a systemAdapter) Notify(title, body string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.sys.Notify(ctx, title, body)
}

func newRootCmd() *cobra.Command {
	var (
		quickMode    bool
		debugLog     bool
		debugLogFile *os.File
	)

	closeDebugLog := func() {
		slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
		if debugLogFile != nil {
			_ = debugLogFile.Close()
			debugLogFile = nil
		}
	}

	root := &cobra.Command{
		Use:     "iutui",
		Short:   "YouTube TUI & CLI powered by mpv IPC and yt-dlp",
		Version: version,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			closeDebugLog()
			if !debugLog {
				return nil
			}
			paths := platform.ResolvePaths()
			if err := os.MkdirAll(paths.StateDir, 0o755); err != nil {
				return err
			}
			logPath := filepath.Join(paths.StateDir, "debug.log")
			f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
			if err != nil {
				return err
			}
			debugLogFile = f
			handler := slog.NewJSONHandler(f, &slog.HandlerOptions{Level: slog.LevelDebug})
			slog.SetDefault(slog.New(handler))
			slog.Info("iutui starting",
				"version", version,
				"state_dir", paths.StateDir,
				"socket_path", paths.SocketPath,
			)
			return nil
		},
		PersistentPostRun: func(cmd *cobra.Command, args []string) {
			closeDebugLog()
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := platform.ResolvePaths()
			_, _ = platform.MigrateFromYT(paths)

			if quickMode {
				return runQuickSelector(paths)
			}
			return runTUI(paths)
		},
	}
	root.Flags().BoolVarP(&quickMode, "quick", "q", false, "Open fast interactive selector")
	root.PersistentFlags().BoolVar(&debugLog, "debug-log", false, "Write structured debug logs to $XDG_STATE_HOME/iutui/debug.log")

	root.AddCommand(
		newPlayCmd(),
		newStatusCmd(),
		newSeekCmd(),
		newTransportCmd("pause", "Toggle mpv pause", player.TogglePause),
		newTransportCmd("next", "Skip to next item in queue", player.Next),
		newTransportCmd("prev", "Return to previous item in queue", player.Prev),
		newSubscribeCmd(),
		newChannelsCmd(),
		newFeedCmd(),
		newQueueCmd(),
		newPlaylistsCmd(),
		newBackupCmd(),
		newCompletionCmd(),
		newDoctorCmd(),
	)

	return root
}

func isCookiesDisabled(mode string) bool {
	return strings.EqualFold(mode, "off") || mode == "0" || strings.EqualFold(mode, "false") || strings.EqualFold(mode, "none")
}

func resolveCookieJar(cfg config.Config, paths platform.Paths) string {
	if isCookiesDisabled(cfg.Cookies) {
		return ""
	}
	if cfg.CookiesFile != "" {
		if f, err := os.Open(cfg.CookiesFile); err == nil {
			filtered, ferr := cookies.FilterNetscape(f)
			_ = f.Close()
			if ferr == nil && len(filtered) > 0 && paths.CacheDir != "" {
				if err := os.MkdirAll(paths.CacheDir, 0o700); err == nil {
					jar := filepath.Join(paths.CacheDir, "cookies.txt")
					if err := os.WriteFile(jar, filtered, 0o600); err == nil {
						_ = os.Chmod(jar, 0o600)
						return jar
					}
				}
			}
		}
	}
	if paths.CacheDir != "" {
		candidates := []string{
			filepath.Join(paths.CacheDir, "cookies.txt"),
			filepath.Join(filepath.Dir(paths.CacheDir), "ytx", "cookies.txt"),
			filepath.Join(filepath.Dir(paths.CacheDir), "yt_terminal", "cookies.txt"),
		}
		var bestPath string
		var bestMod time.Time
		for _, candidate := range candidates {
			info, err := os.Stat(candidate)
			if err != nil || info.IsDir() || info.Size() <= 0 {
				continue
			}
			if bestPath == "" || info.ModTime().After(bestMod) {
				bestPath = candidate
				bestMod = info.ModTime()
			}
		}
		if bestPath != "" {
			return bestPath
		}
	}
	return ""
}

func shouldRefreshCookies(cfg config.Config, cacheDir, currentJar string) bool {
	if cacheDir == "" || isCookiesDisabled(cfg.Cookies) || strings.TrimSpace(cfg.CookiesFile) != "" {
		return false
	}
	if info, err := os.Stat(filepath.Join(cacheDir, "cookies.none")); err == nil && time.Since(info.ModTime()) < 15*time.Minute {
		return false
	}
	ownJar := filepath.Join(cacheDir, "cookies.txt")
	if currentJar == "" || filepath.Clean(currentJar) != filepath.Clean(ownJar) {
		return true
	}
	ttl := time.Duration(cfg.CookieTTL) * time.Second
	if ttl <= 0 {
		ttl = 6 * time.Hour
	}
	info, err := os.Stat(currentJar)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return true
	}
	refTime := info.ModTime()
	if stampInfo, stampErr := os.Stat(filepath.Join(cacheDir, cookies.StampFileName)); stampErr == nil && !stampInfo.IsDir() {
		refTime = stampInfo.ModTime()
	}
	return time.Since(refTime) >= ttl
}

func startCookieBootstrap(ctx context.Context, cfg config.Config, paths platform.Paths, currentJar string, force bool, onReady func(jarPath string)) {
	if paths.CacheDir == "" || isCookiesDisabled(cfg.Cookies) || strings.TrimSpace(cfg.CookiesFile) != "" {
		return
	}
	if force {
		if err := os.Remove(filepath.Join(paths.CacheDir, "cookies.none")); err != nil && !os.IsNotExist(err) {
			slog.Debug("remove stale cookies.none marker", "err", err)
		}
	} else if !shouldRefreshCookies(cfg, paths.CacheDir, currentJar) {
		return
	}
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		return
	}
	specs := cookies.BrowserSpecs(homeDir, os.Getenv("XDG_CONFIG_HOME"), cfg.Browser, cfg.Browsers, exec.LookPath)
	if len(specs) == 0 {
		return
	}
	go func() {
		bootCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		jar, err := cookies.RefreshJarFromBrowsers(bootCtx, paths.CacheDir, cfg.YtdlpBin, specs)
		if err != nil {
			slog.Warn("cookie bootstrap failed", "err", err)
			return
		}
		if jar == "" {
			slog.Debug("cookie bootstrap found no logged-in browser cookies", "specs", specs)
			return
		}
		slog.Info("cookie bootstrap ready", "jar", jar)
		if onReady != nil {
			onReady(jar)
		}
	}()
}

func resolvePlayTarget(target string, mixFlag bool) (url string, allowPlaylist bool) {
	trimmed := strings.TrimSpace(target)
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		return trimmed, mixFlag || strings.Contains(trimmed, "list=")
	}
	targetURL, allowPlaylist, _ := model.BuildTargetURL(trimmed, mixFlag)
	return targetURL, allowPlaylist
}

func missingRequiredBins(lookPath func(string) (string, error), bins ...string) []string {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	var missing []string
	for _, bin := range bins {
		if _, err := lookPath(bin); err != nil {
			missing = append(missing, bin)
		}
	}
	return missing
}

func installDepsHint(goos, osRelease string, deps []string) string {
	if len(deps) == 0 {
		return ""
	}
	pkgList := strings.Join(deps, " ")
	switch goos {
	case "darwin":
		return "brew install " + pkgList
	case "linux":
		var idTokens, idLikeTokens []string
		for _, line := range strings.Split(osRelease, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			key, val, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			key = strings.TrimSpace(key)
			val = strings.Trim(strings.TrimSpace(val), `"'`)
			fields := strings.Fields(strings.ToLower(val))
			if strings.EqualFold(key, "ID") {
				idTokens = append(idTokens, fields...)
			} else if strings.EqualFold(key, "ID_LIKE") {
				idLikeTokens = append(idLikeTokens, fields...)
			}
		}
		for _, tok := range append(idTokens, idLikeTokens...) {
			switch {
			case tok == "arch" || tok == "manjaro" || tok == "endeavouros" || tok == "cachyos" || tok == "artix":
				return "sudo pacman -S --needed " + pkgList
			case tok == "ubuntu" || tok == "debian" || tok == "pop" || tok == "linuxmint" || tok == "zorin" || tok == "elementary":
				return "sudo apt install " + pkgList
			case tok == "fedora" || tok == "rhel" || tok == "centos" || tok == "rocky" || tok == "almalinux":
				return "sudo dnf install " + pkgList
			case tok == "opensuse" || strings.HasPrefix(tok, "opensuse-") || tok == "suse" || tok == "sles":
				return "sudo zypper install " + pkgList
			case tok == "alpine":
				return "sudo apk add " + pkgList
			}
		}
		return "install " + pkgList + " using your package manager"
	default:
		return "install " + pkgList + " (see https://mpv.io and https://github.com/yt-dlp/yt-dlp)"
	}
}

func checkRequiredDeps(bins ...string) error {
	missing := missingRequiredBins(exec.LookPath, bins...)
	if len(missing) == 0 {
		return nil
	}
	raw, _ := os.ReadFile("/etc/os-release")
	hint := installDepsHint(runtime.GOOS, string(raw), missing)
	return fmt.Errorf("missing required dependencies (%s)\nInstall with: %s\nOr run: curl -fsSL https://raw.githubusercontent.com/e12jassir/iutui/main/install.sh | bash", strings.Join(missing, ", "), hint)
}

func resolveDownloadDir(cfg config.Config) string {
	if cfg.DownloadDir != "" {
		return cfg.DownloadDir
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, "Videos", "yt")
	}
	return ""
}

func runTUI(paths platform.Paths) error {
	if err := checkRequiredDeps("mpv", "yt-dlp"); err != nil {
		return err
	}
	cfgPath := filepath.Join(paths.ConfigDir, "config")
	cfg, _ := config.Load(cfgPath)
	tui.SetThumbQuality(cfg.ThumbQuality)
	tui.SetPrefetchLimit(cfg.Prefetch)
	cookieJar := resolveCookieJar(cfg, paths)
	bootCtx, bootCancel := context.WithCancel(context.Background())
	defer bootCancel()

	dlDir := resolveDownloadDir(cfg)

	bashCat := catalog.NewBashCatalog(paths.CacheDir, paths.StateDir, "")
	ytdlpCat := catalog.NewYTDLPCatalog(paths.CacheDir, time.Duration(cfg.CacheTTL)*time.Second, cfg.YtdlpBin)
	ytdlpCat.FeedSize = cfg.FeedSize
	ytdlpCat.SearchSize = cfg.SearchSize
	ytdlpCat.SetQuality(cfg.Quality)
	ytdlpCat.SetExtraArgs(cfg.YtdlpArgs)
	ytdlpCat.EnableInnerTube()
	catalogCookieJar := cookieJar
	if catalogCookieJar == "" && !isCookiesDisabled(cfg.Cookies) && paths.CacheDir != "" {
		catalogCookieJar = filepath.Join(paths.CacheDir, "cookies.txt")
	}
	ytdlpCat.CookieJarPath = catalogCookieJar
	cat := catalog.NewHybridCatalog(bashCat, ytdlpCat)
	cat.SetDisableCookieAuthSubs(isCookiesDisabled(cfg.Cookies))

	st := store.NewTSVStore(paths.StateDir)
	playlistStore := store.NewPlaylistStore(paths.StateDir)
	musicStats := store.NewListeningStats(paths.StateDir)
	searchHist := store.NewSearchHistory(paths.StateDir)
	cat.SubscriptionsProvider = st.Subscriptions
	cat.LocalMusicProvider = func(ctx context.Context) (catalog.LocalMusicData, error) {
		liked, _ := st.Liked(ctx)
		hist, _ := st.History(ctx)
		return catalog.LocalMusicData{
			Liked:   liked,
			History: hist,
			Stats:   musicStats.Snapshot(),
		}, nil
	}
	cat.HomeSignalsProvider = func(ctx context.Context) (catalog.HomeSignals, error) {
		liked, _ := st.Liked(ctx)
		saved, _ := st.Saved(ctx)
		hist, _ := st.History(ctx)
		subs, _ := st.Subscriptions(ctx)
		queries, _ := searchHist.List()
		var plVideos []model.Video
		if pls, err := playlistStore.List(); err == nil {
			for _, pl := range pls {
				plVideos = append(plVideos, pl.Videos...)
			}
		}
		return catalog.HomeSignals{
			Liked:          liked,
			Saved:          saved,
			History:        hist,
			PlaylistVideos: plVideos,
			Subscriptions:  subs,
			SearchQueries:  queries,
			Stats:          musicStats.Snapshot(),
			Lang:           cfg.Lang,
		}, nil
	}
	eng := player.NewIPCClient(
		player.WithSocketPath(paths.SocketPath),
		player.WithCacheDir(paths.CacheDir, cfg.AudioCacheMB),
		player.WithInnerTubeResolver(true),
		player.WithRadioClient(player.NewRadioClient(player.WithRadioCookiesPath(cookieJar))),
		player.WithLaunchDefaults(player.LaunchOpts{
			Mode:          cfg.DefaultMode,
			SocketPath:    paths.SocketPath,
			Quality:       cfg.Quality,
			Volume:        cfg.AudioVolume,
			Speed:         cfg.Speed,
			CookieJarPath: cookieJar,
			YtdlpBin:      cfg.YtdlpBin,
			YtdlpArgs:     cfg.YtdlpArgs,
			FastPlayback:  true,
			AudioProfile:  cfg.AudioProfile,
			Lang:          cfg.Lang,
		}),
	)
	defer func() { _ = eng.Close() }()
	eng.SetPrefetchLimit(cfg.Prefetch)
	eng.SetSponsorBlock(cfg.SponsorBlock)
	eng.SetAutoplay(cfg.Autoplay)
	eng.CleanupOrphanSocket()
	go eng.WarmUp()
	router := player.NewRouterEngine(eng)
	castMgr := newRuntimeCastManager(router, eng)
	defer func() { _ = castMgr.Close() }()
	dl := download.NewManager(paths.StateDir, dlDir, cfg.YtdlpBin)
	dl.SetCookieJar(cookieJar)
	dl.SetQuality(cfg.Quality)
	dl.SetExtraArgs(cfg.YtdlpArgs)
	resumeStore := store.NewResumeStore(paths.StateDir)
	suggestClient := catalog.NewSuggestClient()
	thumbRenderer := newNativeThumbs()

	sbEnabled := cfg.SponsorBlock
	notifyEnabled := cfg.Notify
	hideShorts := cfg.HideShorts
	interleave := cfg.Interleave
	autoplay := cfg.Autoplay
	cacheTTL := cfg.CacheTTL
	dlAudio := cfg.DownloadAudio
	var p *tea.Program
	var programDone atomic.Bool
	var cookiesDisabled atomic.Bool
	cookiesDisabled.Store(isCookiesDisabled(cfg.Cookies))
	notifyCookiesReady := func(jar string, reloadFeed bool) {
		if jar == "" {
			return
		}
		ytdlpCat.SetCookieJar(jar)
		eng.SetCookieJar(jar)
		dl.SetCookieJar(jar)
		if reloadFeed && paths.CacheDir != "" {
			for _, name := range []string{"feed_home.json", "feed_home_smart.json", "feed_music.json", "feed_music_local.json", "feed_subs.json"} {
				_ = os.Remove(filepath.Join(paths.CacheDir, name))
			}
		}
		if p != nil && !programDone.Load() {
			p.Send(app.CookiesReadyMsg{JarPath: jar, ReloadFeed: reloadFeed})
		}
	}
	var lastStaleRefresh atomic.Int64
	ytdlpCat.OnCookiesStale = func() {
		if cookiesDisabled.Load() || strings.TrimSpace(cfg.CookiesFile) != "" {
			return
		}
		now := time.Now().Unix()
		prev := lastStaleRefresh.Load()
		if prev != 0 && now-prev < 120 {
			return
		}
		if !lastStaleRefresh.CompareAndSwap(prev, now) {
			return
		}
		slog.Info("authenticated feed returned empty; refreshing browser cookies")
		startCookieBootstrap(bootCtx, cfg, paths, "", true, func(jar string) {
			notifyCookiesReady(jar, true)
		})
	}
	lyricsClient := lyrics.NewClient()
	lyricsClient.EnableYouTubeCaptions(paths.CacheDir)
	state := app.NewState(app.Dependencies{
		Catalog:              cat,
		Engine:               router,
		Cast:                 castMgr,
		Store:                st,
		Playlists:            playlistStore,
		Downloader:           dl,
		LyricsClient:         lyricsClient,
		Details:              catalog.NewDetailsClient(),
		SuggestProvider:      suggestClient,
		SearchHistory:        searchHist,
		ResumeStore:          resumeStore,
		ListeningStats:       musicStats,
		System:               systemAdapter{sys: platform.NewSystem()},
		InitialHome:          cfg.Home,
		InitialHomeChips:     cfg.HomeChips,
		InitialNotify:        &notifyEnabled,
		InitialQuality:       cfg.Quality,
		InitialAudioOnly:     cfg.DefaultMode == "audio",
		InitialDefaultMode:   cfg.DefaultMode,
		InitialAudioProfile:  cfg.AudioProfile,
		InitialVolume:        cfg.AudioVolume,
		InitialPreview:       cfg.Preview,
		InitialHideShorts:    &hideShorts,
		InitialInterleave:    &interleave,
		InitialCookies:       cfg.Cookies,
		InitialTheme:         cfg.Theme,
		InitialLang:          cfg.Lang,
		InitialSponsorBlock:  &sbEnabled,
		InitialThumbQuality:  cfg.ThumbQuality,
		InitialAutoplay:      &autoplay,
		InitialSpeed:         cfg.Speed,
		InitialFeedSize:      cfg.FeedSize,
		InitialSearchSize:    cfg.SearchSize,
		InitialCacheTTL:      &cacheTTL,
		InitialDownloadAudio: &dlAudio,
		AppVersion:           version,
		OnQualityChange: func(q int) error {
			ytdlpCat.SetQuality(q)
			dl.SetQuality(q)
			return config.SaveVal(cfgPath, "YT_QUALITY", strconv.Itoa(q))
		},
		OnAudioOnlyChange: func(audioOnly bool) error {
			mode := "window"
			if audioOnly {
				mode = "audio"
			}
			return config.SaveVal(cfgPath, "YT_DEFAULT_MODE", mode)
		},
		OnThemeChange: func(name string) error {
			return config.SaveVal(cfgPath, "YT_THEME", name)
		},
		OnSponsorBlockChange: func(enabled bool) error {
			val := "0"
			if enabled {
				val = "1"
			}
			return config.SaveVal(cfgPath, "YT_SPONSORBLOCK", val)
		},
		OnConfigChange: func(key, val string) error {
			if err := config.SaveVal(cfgPath, key, val); err != nil {
				return err
			}
			switch key {
			case "YT_PREVIEW":
				if val == "auto" {
					_ = os.Unsetenv("YT_PREVIEW")
				} else {
					_ = os.Setenv("YT_PREVIEW", val)
				}
				thumbRenderer.SetPreviewMode(val)
			case "YT_THUMB_QUALITY":
				tui.SetThumbQuality(val)
				tui.ClearThumbCache()
			case "YT_PREFETCH":
				if n, err := strconv.Atoi(val); err == nil && n >= 0 {
					tui.SetPrefetchLimit(n)
					eng.SetPrefetchLimit(n)
				}
			case "YT_FEED_SIZE":
				if n, err := strconv.Atoi(val); err == nil && n > 0 {
					ytdlpCat.SetFeedSize(n)
				}
			case "YT_SEARCH_SIZE":
				if n, err := strconv.Atoi(val); err == nil && n > 0 {
					ytdlpCat.SetSearchSize(n)
				}
			case "YT_CACHE_TTL":
				if n, err := strconv.Atoi(val); err == nil && n >= 0 {
					ytdlpCat.SetCacheTTL(time.Duration(n) * time.Second)
				}
			case "YT_COOKIES":
				cfgNext := cfg
				cfgNext.Cookies = val
				if isCookiesDisabled(val) {
					cookiesDisabled.Store(true)
					ytdlpCat.SetCookieJar("")
					cat.SetDisableCookieAuthSubs(true)
					eng.SetCookieJar("")
					dl.SetCookieJar("")
				} else {
					cookiesDisabled.Store(false)
					nextJar := resolveCookieJar(cfgNext, paths)
					catJar := nextJar
					if catJar == "" && paths.CacheDir != "" {
						catJar = filepath.Join(paths.CacheDir, "cookies.txt")
					}
					ytdlpCat.SetCookieJar(catJar)
					cat.SetDisableCookieAuthSubs(false)
					eng.SetCookieJar(nextJar)
					dl.SetCookieJar(nextJar)
					if nextJar != "" {
						go func() {
							notifyCookiesReady(nextJar, true)
						}()
						startCookieBootstrap(bootCtx, cfgNext, paths, nextJar, false, func(jar string) {
							notifyCookiesReady(jar, true)
						})
					} else {
						startCookieBootstrap(bootCtx, cfgNext, paths, "", true, func(jar string) {
							notifyCookiesReady(jar, true)
						})
					}
				}
			}
			return nil
		},
	})
	defer state.Close()

	initTheme := theme.DefaultTheme()
	if cfg.Theme != "" && !strings.EqualFold(cfg.Theme, "youtube-dark") {
		initTheme = theme.ThemeFromPalette(theme.ByName(cfg.Theme))
	}

	ttyOut := &syncOutputWriter{File: os.Stdout}
	teaOut := &syncFrameWriter{File: ttyOut.File, out: ttyOut}
	tui.SetTTYWriter(ttyOut)
	defer tui.SetTTYWriter(nil)

	p = tea.NewProgram(
		teaModel{
			state:  state,
			theme:  initTheme,
			thumbs: thumbRenderer,
		},
		tea.WithOutput(teaOut),
		tea.WithAltScreen(),
		tea.WithMouseAllMotion(),
		tea.WithFilter(app.NewBubbleTeaProgramFilter(state)),
	)
	startCookieBootstrap(bootCtx, cfg, paths, cookieJar, false, func(jar string) {
		notifyCookiesReady(jar, true)
	})
	dl.OnProgress = func(it download.Item) {
		if !programDone.Load() {
			p.Send(app.DownloadProgressMsg{Item: it})
		}
	}
	defer func() { dl.OnProgress = nil }()

	mprisCtx, mprisCancel := context.WithCancel(context.Background())
	mpris := platform.NewMPRISBridge(platform.MPRISCallbacks{
		OnPlayPause: func() {
			ctx, cancel := context.WithTimeout(mprisCtx, 2*time.Second)
			defer cancel()
			_ = eng.TogglePause(ctx)
		},
		OnPlay: func() {
			if eng.Status().Paused {
				ctx, cancel := context.WithTimeout(mprisCtx, 2*time.Second)
				defer cancel()
				_ = eng.TogglePause(ctx)
			}
		},
		OnPause: func() {
			ctx, cancel := context.WithTimeout(mprisCtx, 2*time.Second)
			defer cancel()
			_ = eng.Pause(ctx)
		},
		OnNext: func() {
			ctx, cancel := context.WithTimeout(mprisCtx, 2*time.Second)
			defer cancel()
			_ = eng.Next(ctx)
		},
		OnPrevious: func() {
			ctx, cancel := context.WithTimeout(mprisCtx, 2*time.Second)
			defer cancel()
			_ = eng.Prev(ctx)
		},
		OnSeek: func(d time.Duration) {
			ctx, cancel := context.WithTimeout(mprisCtx, 2*time.Second)
			defer cancel()
			_ = eng.Seek(ctx, int(d.Seconds()))
		},
		SeekAbsolute: func(posSec float64) {
			ctx, cancel := context.WithTimeout(mprisCtx, 2*time.Second)
			defer cancel()
			_ = eng.SeekAbsolute(ctx, posSec)
		},
		SetLoop: func(loop bool) {
			if eng.Status().LoopFile == loop {
				return
			}
			ctx, cancel := context.WithTimeout(mprisCtx, 2*time.Second)
			defer cancel()
			_, _ = eng.ToggleLoop(ctx)
		},
		SetVolume: func(vol float64) {
			ctx, cancel := context.WithTimeout(mprisCtx, 2*time.Second)
			defer cancel()
			_ = eng.SetVolume(ctx, int(math.Round(vol*100)))
		},
		OnStop: func() {
			ctx, cancel := context.WithTimeout(mprisCtx, 2*time.Second)
			defer cancel()
			_ = eng.Pause(ctx)
		},
	})
	defer func() { _ = mpris.Close() }()
	defer mprisCancel()
	if mpris.Active() {
		slog.Info("mpris bridge status", "active", true)
		mprisCh := eng.Subscribe(mprisCtx)
		go func() {
			for st := range mprisCh {
				trackID := st.VideoID
				if trackID == "" {
					trackID = st.Title
				}
				artist := ""
				if a, _, ok := strings.Cut(st.Title, " - "); ok {
					artist = strings.TrimSpace(a)
				}
				artURL := ""
				if st.VideoID != "" {
					if localThumb := tui.GetThumbnailFile(st.VideoID); localThumb != "" {
						artURL = "file://" + localThumb
					} else {
						artURL = "https://i.ytimg.com/vi/" + st.VideoID + "/hqdefault.jpg"
					}
				}
				mpris.UpdateStatus(platform.MPRISStatus{
					IsRunning: st.IsRunning,
					Paused:    st.Paused,
					Title:     st.Title,
					Artist:    artist,
					ArtURL:    artURL,
					Duration:  st.Duration,
					Position:  st.TimePos,
					Volume:    st.Volume,
					Rate:      st.Speed,
					Loop:      st.LoopFile,
					TrackID:   trackID,
				})
			}
		}()
	} else {
		slog.Debug("mpris bridge status", "active", false)
	}

	slog.Debug("tui starting",
		"version", version,
		"theme", cfg.Theme,
		"quality", cfg.Quality,
		"default_mode", cfg.DefaultMode,
		"has_cookies", cookieJar != "",
	)

	var (
		thumbCoalesceMu    sync.Mutex
		thumbCoalesceTimer *time.Timer
	)
	tui.SetOnThumbReady(func(id string) {
		if programDone.Load() {
			return
		}
		thumbCoalesceMu.Lock()
		if thumbCoalesceTimer == nil {
			thumbCoalesceTimer = time.AfterFunc(45*time.Millisecond, func() {
				thumbCoalesceMu.Lock()
				thumbCoalesceTimer = nil
				thumbCoalesceMu.Unlock()
				if !programDone.Load() {
					p.Send(app.ThumbReadyMsg{ID: id})
				}
			})
		}
		thumbCoalesceMu.Unlock()
	})
	defer func() {
		tui.SetOnThumbReady(nil)
		thumbCoalesceMu.Lock()
		if thumbCoalesceTimer != nil {
			thumbCoalesceTimer.Stop()
			thumbCoalesceTimer = nil
		}
		thumbCoalesceMu.Unlock()
	}()
	defer programDone.Store(true)

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigCh)
	sigDone := make(chan struct{})
	defer close(sigDone)
	go func() {
		select {
		case <-sigCh:
			if p != nil {
				p.Quit()
			}
		case <-sigDone:
		}
	}()

	_, err := p.Run()
	programDone.Store(true)
	slog.Info("tui exited", "err", err)
	return err
}

func stopExistingSocketMPV(socketPath string) {
	sock := strings.TrimSpace(socketPath)
	if sock == "" {
		return
	}
	if _, err := os.Stat(sock); err != nil {
		return
	}
	c := player.NewIPCClient(player.WithSocketPath(sock))
	c.CleanupOrphanSocket()
	_ = c.Close()
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sock); os.IsNotExist(err) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func resolveDirectCLIStream(cfg config.Config, paths platform.Paths, cookieJar, targetURL string, allowPlaylist bool, mode string) (playURL, audioFile, title string) {
	playURL = targetURL
	if allowPlaylist {
		return playURL, "", ""
	}
	vid := player.ExtractYouTubeID(targetURL)
	if vid == "" {
		return playURL, "", ""
	}
	wantAudio := mode == "audio"
	if wantAudio && paths.CacheDir != "" && cfg.AudioCacheMB > 0 {
		ac := player.NewAudioDiskCache(filepath.Join(paths.CacheDir, "audio"), cfg.AudioCacheMB)
		if localPath, ok := ac.Lookup(vid); ok {
			ac.Close()
			return localPath, "", ""
		}
		ac.Close()
	}
	r := player.NewStreamResolver(cfg.YtdlpBin, cfg.Quality)
	r.SetCookieJar(cookieJar)
	r.SetExtraArgs(cfg.YtdlpArgs)
	r.SetLang(cfg.Lang)
	if paths.CacheDir != "" {
		r.SetDiskCachePath(filepath.Join(paths.CacheDir, "streams.json"))
	}
	r.EnableInnerTube()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if st, ok := r.WaitOrGetForMode(ctx, vid, wantAudio, 10*time.Second); ok {
		if wantAudio && st.AudioURL != "" {
			return st.AudioURL, "", st.Title
		}
		if !wantAudio && st.VideoURL != "" {
			return st.VideoURL, st.AudioURL, st.Title
		}
	}
	return playURL, "", ""
}

func runQuickSelector(paths platform.Paths) error {
	if err := checkRequiredDeps("mpv", "yt-dlp"); err != nil {
		return err
	}
	cfgPath := filepath.Join(paths.ConfigDir, "config")
	cfg, _ := config.Load(cfgPath)
	cookieJar := resolveCookieJar(cfg, paths)

	bashCat := catalog.NewBashCatalog(paths.CacheDir, paths.StateDir, "")
	ytdlpCat := catalog.NewYTDLPCatalog(paths.CacheDir, time.Duration(cfg.CacheTTL)*time.Second, cfg.YtdlpBin)
	ytdlpCat.CookieJarPath = cookieJar
	ytdlpCat.SetExtraArgs(cfg.YtdlpArgs)
	ytdlpCat.EnableInnerTube()
	cat := catalog.NewHybridCatalog(bashCat, ytdlpCat)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	videos, err := cat.Feed(ctx, model.TabHome)
	if err != nil {
		return err
	}
	chosen, ok, err := quick.RunWithLang(videos, cfg.Lang)
	if err != nil || !ok {
		return err
	}
	targetURL, allowPlaylist, _ := model.BuildTargetURL(chosen.ID, false)
	playURL, audioFile, resolvedTitle := resolveDirectCLIStream(cfg, paths, cookieJar, targetURL, allowPlaylist, cfg.DefaultMode)
	title := chosen.Title
	if title == "" {
		title = resolvedTitle
	}
	stopExistingSocketMPV(paths.SocketPath)
	return player.LaunchMPV("mpv", player.LaunchOpts{
		VideoID:       chosen.ID,
		Title:         title,
		URL:           playURL,
		AudioFile:     audioFile,
		AllowPlaylist: allowPlaylist,
		Mode:          cfg.DefaultMode,
		SocketPath:    paths.SocketPath,
		Quality:       cfg.Quality,
		Volume:        cfg.AudioVolume,
		Speed:         cfg.Speed,
		AudioProfile:  cfg.AudioProfile,
		Lang:          cfg.Lang,
		CookieJarPath: cookieJar,
		YtdlpBin:      cfg.YtdlpBin,
		YtdlpArgs:     cfg.YtdlpArgs,
		FastPlayback:  true,
	})
}

func buildPlayLaunchOpts(targetURL string, allowPlaylist bool, mode string, cfg config.Config, paths platform.Paths, cookieJar, playURL, audioFile, title string) player.LaunchOpts {
	return player.LaunchOpts{
		VideoID:       player.ExtractYouTubeID(targetURL),
		Title:         title,
		URL:           playURL,
		AudioFile:     audioFile,
		AllowPlaylist: allowPlaylist,
		Mode:          mode,
		SocketPath:    paths.SocketPath,
		Quality:       cfg.Quality,
		Volume:        cfg.AudioVolume,
		Speed:         cfg.Speed,
		AudioProfile:  cfg.AudioProfile,
		Lang:          cfg.Lang,
		CookieJarPath: cookieJar,
		YtdlpBin:      cfg.YtdlpBin,
		YtdlpArgs:     cfg.YtdlpArgs,
		FastPlayback:  true,
	}
}

func newPlayCmd() *cobra.Command {
	var audioOnly, pip, fs, mixMode bool
	cmd := &cobra.Command{
		Use:   "play <video-id-or-url>",
		Short: "Launch playback in mpv",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkRequiredDeps("mpv"); err != nil {
				return err
			}
			paths := platform.ResolvePaths()
			cfgPath := filepath.Join(paths.ConfigDir, "config")
			cfg, _ := config.Load(cfgPath)
			cookieJar := resolveCookieJar(cfg, paths)

			mode := cfg.DefaultMode
			if audioOnly {
				mode = "audio"
			} else if pip {
				mode = "pip"
			} else if fs {
				mode = "fs"
			}

			targetURL, allowPlaylist := resolvePlayTarget(args[0], mixMode)
			playURL, audioFile, title := resolveDirectCLIStream(cfg, paths, cookieJar, targetURL, allowPlaylist, mode)
			stopExistingSocketMPV(paths.SocketPath)

			return player.LaunchMPV("mpv", buildPlayLaunchOpts(targetURL, allowPlaylist, mode, cfg, paths, cookieJar, playURL, audioFile, title))
		},
	}
	cmd.Flags().BoolVarP(&audioOnly, "audio", "a", false, "Audio-only playback")
	cmd.Flags().BoolVar(&pip, "pip", false, "Picture-in-picture window")
	cmd.Flags().BoolVar(&fs, "fs", false, "Fullscreen playback")
	cmd.Flags().BoolVarP(&mixMode, "mix", "m", false, "Play YouTube Mix radio queue")
	return cmd
}

func newStatusCmd() *cobra.Command {
	var asJSON, asWaybar bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show current mpv playback status",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := player.GetStatus()
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(st)
			}
			if asWaybar {
				text := ""
				cls := "idle"
				if st.IsRunning {
					icon := "▶"
					cls = "playing"
					if st.Paused {
						icon = "⏸"
						cls = "paused"
					}
					text = fmt.Sprintf("%s %s", icon, st.Title)
				}
				return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]string{
					"text":  text,
					"class": cls,
				})
			}
			if !st.IsRunning {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "idle")
				return nil
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s (%s / %s)\n", st.Title, player.FormatTime(st.TimePos), player.FormatTime(st.Duration))
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	cmd.Flags().BoolVar(&asWaybar, "waybar", false, "Output Waybar JSON")
	return cmd
}

func newSeekCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "seek <seconds>",
		Short: "Seek relative seconds in mpv",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sec, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid seconds %q: %w", args[0], err)
			}
			return player.Seek(sec)
		},
	}
}

func newTransportCmd(use, short string, fn func() error) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		RunE: func(cmd *cobra.Command, args []string) error {
			return fn()
		},
	}
}

func newSubscribeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "subscribe <channel-id-handle-or-url>",
		Short: "Subscribe to a YouTube channel via RSS",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := platform.ResolvePaths()
			cfg, _ := config.Load(filepath.Join(paths.ConfigDir, "config"))
			cid, label, err := catalog.ResolveChannelReference(cmd.Context(), cfg.YtdlpBin, args[0])
			if err != nil {
				return fmt.Errorf("invalid channel reference %q: %w", args[0], err)
			}
			st := store.NewTSVStore(paths.StateDir)
			existing, err := st.Subscriptions(cmd.Context())
			if err != nil {
				return err
			}
			for _, sub := range existing {
				if strings.EqualFold(strings.TrimSpace(sub), cid) {
					if label != "" {
						_ = st.SetSubscriptionLabel(cmd.Context(), cid, label)
					}
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "subscribed: %s\n", cid)
					return nil
				}
			}
			if _, err := st.ToggleSubscriptionLabeled(cmd.Context(), cid, label); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "subscribed: %s\n", cid)
			return nil
		},
	}
}

func newChannelsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "channels",
		Short: "List subscribed channels",
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := platform.ResolvePaths()
			st := store.NewTSVStore(paths.StateDir)
			subs, err := st.Subscriptions(context.Background())
			if err != nil {
				return err
			}
			for _, s := range subs {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), s)
			}
			return nil
		},
	}
}

func newQueueCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "queue",
		Short: "Show download queue and saved downloads",
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := platform.ResolvePaths()
			cfgPath := filepath.Join(paths.ConfigDir, "config")
			cfg, _ := config.Load(cfgPath)
			mgr := download.NewManager(paths.StateDir, resolveDownloadDir(cfg), cfg.YtdlpBin)
			items, err := mgr.List()
			if err != nil {
				return err
			}
			if len(items) == 0 {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "(empty)")
				return nil
			}
			for _, it := range items {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", it.Video.ID, it.Status, it.Video.Title)
			}
			return nil
		},
	}
}

func newPlaylistsCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "playlists",
		Short: "List local playlists (or export one to M3U)",
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := platform.ResolvePaths()
			ps := store.NewPlaylistStore(paths.StateDir)
			lists, err := ps.List()
			if err != nil {
				return err
			}
			if len(lists) == 0 {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "(empty)")
				return nil
			}
			for _, pl := range lists {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s\t%d tracks\t%s\n", pl.ID, len(pl.Videos), pl.Name)
			}
			return nil
		},
	}

	exportCmd := &cobra.Command{
		Use:   "export <id-or-name> <dest.m3u>",
		Short: "Export a local playlist to an Extended M3U file",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := platform.ResolvePaths()
			ps := store.NewPlaylistStore(paths.StateDir)
			lists, err := ps.List()
			if err != nil {
				return err
			}
			target := strings.TrimSpace(args[0])
			var matchedID string
			for _, pl := range lists {
				if pl.ID == target || strings.EqualFold(pl.Name, target) {
					matchedID = pl.ID
					break
				}
			}
			if matchedID == "" {
				return fmt.Errorf("playlist %q not found", target)
			}
			if err := ps.ExportM3U(matchedID, args[1]); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "exported %s -> %s\n", matchedID, args[1])
			return nil
		},
	}
	root.AddCommand(exportCmd)
	return root
}

func newDoctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check system dependencies and iutui paths",
		Run: func(cmd *cobra.Command, args []string) {
			paths := platform.ResolvePaths()
			out := cmd.OutOrStdout()
			missingReq := []string{}
			for _, bin := range []string{"mpv", "yt-dlp"} {
				p, err := exec.LookPath(bin)
				if err != nil {
					_, _ = fmt.Fprintf(out, "missing  %s\n", bin)
					missingReq = append(missingReq, bin)
				} else {
					_, _ = fmt.Fprintf(out, "ok       %s (%s)\n", bin, p)
				}
			}
			if len(missingReq) > 0 {
				osRel, _ := os.ReadFile("/etc/os-release")
				_, _ = fmt.Fprintf(out, "hint     %s\n", installDepsHint(runtime.GOOS, string(osRel), missingReq))
			}
			cfgPath := filepath.Join(paths.ConfigDir, "config")
			cfg, _ := config.Load(cfgPath)
			previewMode := os.Getenv("YT_PREVIEW")
			if previewMode == "" {
				previewMode = cfg.Preview
			}
			switch thumbs.DetectBackendEnv(
				previewMode,
				os.Getenv("KITTY_WINDOW_ID"),
				os.Getenv("TERM"),
				os.Getenv("TERM_PROGRAM"),
				os.Getenv("COLORTERM"),
				os.Getenv("NO_COLOR"),
			) {
			case thumbs.BackendKitty:
				_, _ = fmt.Fprintf(out, "thumbs   ok (native kitty HD)\n")
			case thumbs.BackendChafa:
				_, _ = fmt.Fprintf(out, "thumbs   ok (native ansi blocks)\n")
			default:
				_, _ = fmt.Fprintf(out, "thumbs   text (plain terminal)\n")
			}
			_, _ = fmt.Fprintf(out, "config   %s\n", paths.ConfigDir)
			_, _ = fmt.Fprintf(out, "cache    %s\n", paths.CacheDir)
			_, _ = fmt.Fprintf(out, "state    %s\n", paths.StateDir)
			_, _ = fmt.Fprintf(out, "socket   %s\n", paths.SocketPath)

			if isCookiesDisabled(cfg.Cookies) {
				_, _ = fmt.Fprintf(out, "cookies  off\n")
			} else if jar := resolveCookieJar(cfg, paths); jar != "" {
				_, _ = fmt.Fprintf(out, "cookies  ok (%s)\n", jar)
			} else {
				homeDir, _ := os.UserHomeDir()
				specs := cookies.BrowserSpecs(homeDir, os.Getenv("XDG_CONFIG_HOME"), cfg.Browser, cfg.Browsers, exec.LookPath)
				_, _ = fmt.Fprintf(out, "cookies  none (browsers: %s)\n", strings.Join(specs, ", "))
			}
		},
	}
}

var newFeedRSSFetcher = func(cacheDir string) *catalog.RSSFetcher {
	f := catalog.NewRSSFetcher()
	f.CacheDir = cacheDir
	return f
}

func parseFeedSince(raw string) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, nil
	}
	if strings.HasSuffix(s, "d") || strings.HasSuffix(s, "D") {
		days, err := strconv.Atoi(strings.TrimSpace(s[:len(s)-1]))
		if err != nil || days < 0 {
			return 0, fmt.Errorf("invalid --since duration %q", raw)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid --since duration %q", raw)
	}
	return d, nil
}

func newFeedCmd() *cobra.Command {
	var (
		sinceRaw string
		limit    int
		asJSON   bool
	)
	cmd := &cobra.Command{
		Use:   "feed",
		Short: "Fetch latest videos from subscribed channels via RSS",
		RunE: func(cmd *cobra.Command, args []string) error {
			since, err := parseFeedSince(sinceRaw)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			paths := platform.ResolvePaths()
			st := store.NewTSVStore(paths.StateDir)
			subs, err := st.Subscriptions(ctx)
			if err != nil {
				return err
			}

			videos := []model.Video{}
			if len(subs) > 0 {
				fetcher := newFeedRSSFetcher(paths.CacheDir)
				fetched, err := fetcher.FetchSubscriptions(ctx, subs)
				if err != nil {
					return err
				}
				videos = fetched
			}

			if since > 0 && len(videos) > 0 {
				cutoff := time.Now().Add(-since)
				filtered := make([]model.Video, 0, len(videos))
				for _, v := range videos {
					if pub, ok := catalog.ParsePublishedTime(v.Published); ok && !pub.Before(cutoff) {
						filtered = append(filtered, v)
					}
				}
				videos = filtered
			}

			if limit > 0 && len(videos) > limit {
				videos = videos[:limit]
			}

			if asJSON {
				if videos == nil {
					videos = []model.Video{}
				}
				data, err := json.MarshalIndent(videos, "", "  ")
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(cmd.OutOrStdout(), string(data))
				return err
			}

			for _, v := range videos {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", v.ID, v.Channel, v.Title)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&sinceRaw, "since", "", "Only include videos published within duration (e.g. 24h, 7d)")
	cmd.Flags().IntVar(&limit, "limit", 20, "Maximum number of videos to display")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON array")
	return cmd
}

type backupPayload struct {
	Version       int                  `json:"version"`
	ExportedAt    time.Time            `json:"exported_at"`
	History       []model.Video        `json:"history"`
	Liked         []model.Video        `json:"liked"`
	WatchLater    []model.Video        `json:"watch_later"`
	Subscriptions []string             `json:"subscriptions"`
	Playlists     []store.UserPlaylist `json:"playlists"`
}

func newBackupCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "backup",
		Short: "Export or import iutui local state as JSON",
	}

	exportCmd := &cobra.Command{
		Use:   "export [file]",
		Short: "Export history, liked, watch-later, subscriptions, and playlists to JSON",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			paths := platform.ResolvePaths()
			st := store.NewTSVStore(paths.StateDir)
			ps := store.NewPlaylistStore(paths.StateDir)

			history, err := st.History(ctx)
			if err != nil {
				return err
			}
			liked, err := st.Liked(ctx)
			if err != nil {
				return err
			}
			saved, err := st.Saved(ctx)
			if err != nil {
				return err
			}
			subs, err := st.Subscriptions(ctx)
			if err != nil {
				return err
			}
			playlists, err := ps.List()
			if err != nil {
				return err
			}

			if history == nil {
				history = []model.Video{}
			}
			if liked == nil {
				liked = []model.Video{}
			}
			if saved == nil {
				saved = []model.Video{}
			}
			if subs == nil {
				subs = []string{}
			}
			if playlists == nil {
				playlists = []store.UserPlaylist{}
			}

			payload := backupPayload{
				Version:       1,
				ExportedAt:    time.Now().UTC(),
				History:       history,
				Liked:         liked,
				WatchLater:    saved,
				Subscriptions: subs,
				Playlists:     playlists,
			}

			data, err := json.MarshalIndent(payload, "", "  ")
			if err != nil {
				return err
			}
			data = append(data, '\n')

			if len(args) == 0 || strings.TrimSpace(args[0]) == "" || args[0] == "-" {
				_, err = cmd.OutOrStdout().Write(data)
				return err
			}

			dest := strings.TrimSpace(args[0])
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(dest, data, 0o600); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "exported backup -> %s\n", dest)
			return nil
		},
	}

	importCmd := &cobra.Command{
		Use:   "import <file>",
		Short: "Merge a JSON backup non-destructively into local state",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			raw, err := os.ReadFile(strings.TrimSpace(args[0]))
			if err != nil {
				return err
			}
			var payload backupPayload
			if err := json.Unmarshal(raw, &payload); err != nil {
				return fmt.Errorf("invalid backup json: %w", err)
			}
			if payload.Version != 1 {
				return fmt.Errorf("unsupported backup version %d", payload.Version)
			}

			paths := platform.ResolvePaths()
			st := store.NewTSVStore(paths.StateDir)
			ps := store.NewPlaylistStore(paths.StateDir)

			existingHist, err := st.History(ctx)
			if err != nil {
				return err
			}
			seenHist := make(map[string]struct{}, len(existingHist))
			for _, v := range existingHist {
				seenHist[v.ID] = struct{}{}
			}
			addedHist := 0
			for i := len(payload.History) - 1; i >= 0; i-- {
				v := payload.History[i]
				if strings.TrimSpace(v.ID) == "" {
					continue
				}
				if _, dup := seenHist[v.ID]; dup {
					continue
				}
				if err := st.RecordHistory(ctx, v); err != nil {
					return err
				}
				seenHist[v.ID] = struct{}{}
				addedHist++
			}

			existingLiked, err := st.Liked(ctx)
			if err != nil {
				return err
			}
			seenLiked := make(map[string]struct{}, len(existingLiked))
			for _, v := range existingLiked {
				seenLiked[v.ID] = struct{}{}
			}
			addedLiked := 0
			for _, v := range payload.Liked {
				if strings.TrimSpace(v.ID) == "" {
					continue
				}
				if _, dup := seenLiked[v.ID]; dup {
					continue
				}
				if _, err := st.ToggleLiked(ctx, v); err != nil {
					return err
				}
				seenLiked[v.ID] = struct{}{}
				addedLiked++
			}

			existingSaved, err := st.Saved(ctx)
			if err != nil {
				return err
			}
			seenSaved := make(map[string]struct{}, len(existingSaved))
			for _, v := range existingSaved {
				seenSaved[v.ID] = struct{}{}
			}
			addedSaved := 0
			for _, v := range payload.WatchLater {
				if strings.TrimSpace(v.ID) == "" {
					continue
				}
				if _, dup := seenSaved[v.ID]; dup {
					continue
				}
				if _, err := st.ToggleSaved(ctx, v); err != nil {
					return err
				}
				seenSaved[v.ID] = struct{}{}
				addedSaved++
			}

			existingSubs, err := st.Subscriptions(ctx)
			if err != nil {
				return err
			}
			seenSubs := make(map[string]struct{}, len(existingSubs))
			for _, ref := range existingSubs {
				seenSubs[strings.ToLower(strings.TrimSpace(ref))] = struct{}{}
			}
			addedSubs := 0
			for _, ref := range payload.Subscriptions {
				trimmed := strings.TrimSpace(ref)
				if trimmed == "" {
					continue
				}
				key := strings.ToLower(trimmed)
				if _, dup := seenSubs[key]; dup {
					continue
				}
				if _, err := st.ToggleSubscription(ctx, trimmed); err != nil {
					return err
				}
				seenSubs[key] = struct{}{}
				addedSubs++
			}

			existingPls, err := ps.List()
			if err != nil {
				return err
			}
			byID := make(map[string]store.UserPlaylist, len(existingPls))
			byName := make(map[string]store.UserPlaylist, len(existingPls))
			for _, pl := range existingPls {
				byID[pl.ID] = pl
				byName[strings.ToLower(strings.TrimSpace(pl.Name))] = pl
			}
			addedPlaylists := 0
			for _, pl := range payload.Playlists {
				name := strings.TrimSpace(pl.Name)
				if name == "" {
					continue
				}
				target, ok := byID[pl.ID]
				if !ok {
					target, ok = byName[strings.ToLower(name)]
				}
				if !ok {
					created, err := ps.Create(name)
					if err != nil {
						return err
					}
					target = created
					byID[target.ID] = target
					byName[strings.ToLower(name)] = target
					addedPlaylists++
				}
				seenVids := make(map[string]struct{}, len(target.Videos))
				for _, v := range target.Videos {
					seenVids[v.ID] = struct{}{}
				}
				for _, v := range pl.Videos {
					if strings.TrimSpace(v.ID) == "" {
						continue
					}
					if _, dup := seenVids[v.ID]; dup {
						continue
					}
					if _, err := ps.ToggleVideo(target.ID, v); err != nil {
						return err
					}
					seenVids[v.ID] = struct{}{}
				}
			}

			_, _ = fmt.Fprintf(
				cmd.OutOrStdout(),
				"imported: history=%d liked=%d watch_later=%d subscriptions=%d playlists=%d\n",
				addedHist, addedLiked, addedSaved, addedSubs, addedPlaylists,
			)
			return nil
		},
	}

	root.AddCommand(exportCmd, importCmd)
	return root
}

func newCompletionCmd() *cobra.Command {
	return &cobra.Command{
		Use:                   "completion [bash|zsh|fish|powershell]",
		Short:                 "Generate shell completion script",
		DisableFlagsInUseLine: true,
		ValidArgs:             []string{"bash", "zsh", "fish", "powershell"},
		Args:                  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch strings.ToLower(strings.TrimSpace(args[0])) {
			case "bash":
				return cmd.Root().GenBashCompletionV2(cmd.OutOrStdout(), true)
			case "zsh":
				return cmd.Root().GenZshCompletion(cmd.OutOrStdout())
			case "fish":
				return cmd.Root().GenFishCompletion(cmd.OutOrStdout(), true)
			case "powershell":
				return cmd.Root().GenPowerShellCompletionWithDesc(cmd.OutOrStdout())
			default:
				return fmt.Errorf("unsupported shell %q (valid: bash, zsh, fish, powershell)", args[0])
			}
		},
	}
}
