package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/e12jassir/iutui/internal/model"
)

const (
	defaultYTHomePageURL   = "https://www.youtube.com/"
	defaultYTSubsPageURL   = "https://www.youtube.com/feed/subscriptions"
	defaultYTHomeBrowseURL = "https://www.youtube.com/youtubei/v1/browse?prettyPrint=false"
	defaultYTHomeOrigin    = "https://www.youtube.com"
	defaultYTHomeClientVer = "2.20260401.01.00"
	maxYTHomeResponseBytes = 20 << 20
	ytInitialDataMarkerVar = "var ytInitialData = "
	ytInitialDataMarkerWin = `window["ytInitialData"] = `
	homeChipsCacheFile     = "feed_home_chips.json"
)

// HomeChip represents a dynamic YouTube Home filter chip (e.g. "Gaming",
// "Software Development", "AI") with its InnerTube continuation token.
type HomeChip struct {
	Label string `json:"label"`
	Token string `json:"token"`
}

var (
	ytHomeLoggedInRe      = regexp.MustCompile(`"LOGGED_IN"\s*:\s*(true|false)`)
	ytHomeClientVersionRe = regexp.MustCompile(`"INNERTUBE_CLIENT_VERSION"\s*:\s*"([^"]+)"`)
	ytHomeSessionIndexRe  = regexp.MustCompile(`"SESSION_INDEX"\s*:\s*"([^"]*)"`)
	ytHomeDelegatedIDRe   = regexp.MustCompile(`"DELEGATED_SESSION_ID"\s*:\s*"([^"]*)"`)
)

type homeAuthSession struct {
	authKey       string
	jarFP         cookieJarFingerprint
	clientVersion string
	sessionIndex  string
	delegatedID   string
	continuation  string
	lang          string
	initialized   bool
	authFailed    bool
}

type homeCacheEnvelope struct {
	Videos        []model.Video `json:"videos"`
	Continuation  string        `json:"continuation,omitempty"`
	Chips         []HomeChip    `json:"chips,omitempty"`
	AuthKey       string        `json:"authKey,omitempty"`
	ClientVersion string        `json:"clientVersion,omitempty"`
	SessionIndex  string        `json:"sessionIndex,omitempty"`
	DelegatedID   string        `json:"delegatedId,omitempty"`
	Lang          string        `json:"lang,omitempty"`

	isLegacy bool `json:"-"`
}

type homeChipsCacheEnvelope struct {
	AuthKey string     `json:"authKey,omitempty"`
	Chips   []HomeChip `json:"chips"`
}

func (c *YTDLPCatalog) markHomeAuthFailed(authKey string, jarFP cookieJarFingerprint) {
	if c == nil {
		return
	}
	c.homeSessionMu.Lock()
	c.homeSession = homeAuthSession{
		authKey:    authKey,
		jarFP:      jarFP,
		authFailed: true,
	}
	c.homeSessionMu.Unlock()
}

func (c *YTDLPCatalog) fetchYouTubeAuthHome(ctx context.Context) (videos []model.Video, loggedOut bool, err error) {
	jar := c.cookieJarPath()
	if jar == "" {
		return nil, false, nil
	}
	auth, ok := parseYouTubeAuthCookies(jar)
	if !ok {
		return nil, false, nil
	}
	authKey := computeHomeAuthKeyFromCookies(auth)
	jarFP, _ := statCookieJarFingerprint(jar)

	c.cfgMu.RLock()
	homeURL := strings.TrimSpace(c.homeEndpoint)
	browseURL := strings.TrimSpace(c.BrowseEndpoint)
	client := c.homeHTTPClient
	if client == nil {
		client = c.HTTPClient
	}
	c.cfgMu.RUnlock()

	if homeURL == "" {
		homeURL = defaultYTHomePageURL
	}
	if browseURL == "" {
		browseURL = defaultYTHomeBrowseURL
	}
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, homeURL, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", defaultYTMusicUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "es-CO,es;q=0.9,en;q=0.8")
	req.Header.Set("Cookie", auth.header)

	resp, err := client.Do(req)
	if err != nil {
		c.markHomeAuthFailed(authKey, jarFP)
		return nil, false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.markHomeAuthFailed(authKey, jarFP)
		return nil, false, fmt.Errorf("youtube home HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxYTHomeResponseBytes))
	if err != nil {
		c.markHomeAuthFailed(authKey, jarFP)
		return nil, false, err
	}

	html := string(body)
	if m := ytHomeLoggedInRe.FindStringSubmatch(html); len(m) == 2 && m[1] == "false" {
		c.markHomeAuthFailed(authKey, jarFP)
		return nil, true, nil
	}

	acctSess := extractAccountSessionFromHTML(html)
	acctSess.jarFP = jarFP
	c.storeAccountSession(acctSess)

	session := homeAuthSession{
		authKey:       authKey,
		jarFP:         jarFP,
		clientVersion: acctSess.clientVersion,
		sessionIndex:  acctSess.sessionIndex,
		delegatedID:   acctSess.delegatedID,
		lang:          "es",
		initialized:   true,
	}

	initJSON, found := extractYTInitialData(html)
	if !found {
		c.markHomeAuthFailed(authKey, jarFP)
		return nil, false, fmt.Errorf("youtube home: ytInitialData not found")
	}

	var doc map[string]any
	if err := json.Unmarshal([]byte(initJSON), &doc); err != nil {
		c.markHomeAuthFailed(authKey, jarFP)
		return nil, false, fmt.Errorf("youtube home: decode ytInitialData: %w", err)
	}
	if isBrowseLoggedOut(doc) {
		c.markHomeAuthFailed(authKey, jarFP)
		return nil, true, nil
	}

	chips := extractHomeChips(doc)
	if len(chips) > 0 {
		c.storeHomeChipsWithAuth(chips, authKey)
	} else {
		c.clearHomeChips()
	}

	limit := c.feedSize()
	seen := make(map[string]bool, limit)
	videos, cont := parseYouTubeHomeDoc(doc, seen, limit)
	session.continuation = cont

	// Fetch one continuation page when the initial HTML fold has fewer items than FeedSize.
	if len(videos) < limit && session.continuation != "" && ctx.Err() == nil {
		more, nextCont, contLoggedOut, contErr := fetchYouTubeHomeContinuation(ctx, client, browseURL, auth, session, seen, limit-len(videos))
		if contErr == nil && !contLoggedOut {
			videos = append(videos, more...)
			session.continuation = nextCont
		}
	}

	c.homeSessionMu.Lock()
	c.homeSession = session
	c.homeSessionMu.Unlock()

	if len(videos) == 0 {
		return nil, false, nil
	}
	return videos, false, nil
}

// fetchYouTubeAuthSubscriptions fetches the user's real authenticated YouTube
// Subscriptions feed in pure Go from /feed/subscriptions.
func (c *YTDLPCatalog) fetchYouTubeAuthSubscriptions(ctx context.Context) (videos []model.Video, loggedOut bool, err error) {
	jar := c.cookieJarPath()
	if jar == "" {
		return nil, false, nil
	}
	auth, ok := parseYouTubeAuthCookies(jar)
	if !ok {
		return nil, false, nil
	}

	c.cfgMu.RLock()
	subsURL := strings.TrimSpace(c.subsEndpoint)
	client := c.homeHTTPClient
	if client == nil {
		client = c.HTTPClient
	}
	c.cfgMu.RUnlock()

	if subsURL == "" {
		subsURL = defaultYTSubsPageURL
	}
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, subsURL, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", defaultYTMusicUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "es-CO,es;q=0.9,en;q=0.8")
	req.Header.Set("Cookie", auth.header)

	resp, err := client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false, fmt.Errorf("youtube subs HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxYTHomeResponseBytes))
	if err != nil {
		return nil, false, err
	}

	html := string(body)
	if m := ytHomeLoggedInRe.FindStringSubmatch(html); len(m) == 2 && m[1] == "false" {
		return nil, true, nil
	}
	c.storeAccountSession(extractAccountSessionFromHTML(html))

	initJSON, found := extractYTInitialData(html)
	if !found {
		return nil, false, fmt.Errorf("youtube subs: ytInitialData not found")
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(initJSON), &doc); err != nil {
		return nil, false, fmt.Errorf("youtube subs: decode ytInitialData: %w", err)
	}
	if isBrowseLoggedOut(doc) {
		return nil, true, nil
	}

	limit := c.feedSize()
	seen := make(map[string]bool, limit)
	videos, _ = parseYouTubeHomeDoc(doc, seen, limit)
	if len(videos) == 0 {
		return nil, false, nil
	}
	return videos, false, nil
}

// HomeChips returns the authenticated YouTube Home filter chips (from memory or disk cache).
func (c *YTDLPCatalog) HomeChips() []HomeChip {
	if c == nil {
		return nil
	}
	curKey := c.currentHomeAuthKey()
	if curKey == guestHomeAuthKey {
		return nil
	}

	c.homeSessionMu.Lock()
	if len(c.homeChips) > 0 && (c.homeChipsAuthKey == "" || c.homeChipsAuthKey == curKey) {
		out := append([]HomeChip(nil), c.homeChips...)
		c.homeSessionMu.Unlock()
		return out
	}
	c.homeSessionMu.Unlock()

	if _, cacheDisabled := c.cacheTTLConfig(); cacheDisabled {
		return nil
	}
	if cachePath := c.cacheFilePath(homeChipsCacheFile); cachePath != "" {
		if raw, err := os.ReadFile(cachePath); err == nil && len(raw) > 0 {
			trimmed := bytes.TrimSpace(raw)
			var loaded []HomeChip
			if len(trimmed) > 0 && trimmed[0] == '{' {
				var env homeChipsCacheEnvelope
				if json.Unmarshal(trimmed, &env) == nil && (env.AuthKey == "" || env.AuthKey == curKey) {
					loaded = env.Chips
				}
			} else {
				_ = json.Unmarshal(trimmed, &loaded)
			}
			if len(loaded) > 0 {
				c.homeSessionMu.Lock()
				if len(c.homeChips) == 0 || c.homeChipsAuthKey != curKey {
					c.homeChips = loaded
					c.homeChipsAuthKey = curKey
				}
				out := append([]HomeChip(nil), c.homeChips...)
				c.homeSessionMu.Unlock()
				return out
			}
		}
	}
	return nil
}

func (c *YTDLPCatalog) storeHomeChips(chips []HomeChip) {
	c.storeHomeChipsWithAuth(chips, c.currentHomeAuthKey())
}

func (c *YTDLPCatalog) storeHomeChipsWithAuth(chips []HomeChip, authKey string) {
	if c == nil || len(chips) == 0 {
		return
	}
	copied := append([]HomeChip(nil), chips...)
	c.homeSessionMu.Lock()
	c.homeChips = copied
	c.homeChipsAuthKey = authKey
	c.homeSessionMu.Unlock()

	if _, cacheDisabled := c.cacheTTLConfig(); cacheDisabled {
		return
	}
	if cachePath := c.cacheFilePath(homeChipsCacheFile); cachePath != "" {
		env := homeChipsCacheEnvelope{
			AuthKey: authKey,
			Chips:   copied,
		}
		if data, err := json.Marshal(env); err == nil {
			_ = os.MkdirAll(filepath.Dir(cachePath), 0o755)
			_ = os.WriteFile(cachePath, data, 0o600)
		}
	}
}

func (c *YTDLPCatalog) clearHomeChips() {
	if c == nil {
		return
	}
	c.homeSessionMu.Lock()
	c.homeChips = nil
	c.homeChipsAuthKey = ""
	c.homeSessionMu.Unlock()
	if cachePath := c.cacheFilePath(homeChipsCacheFile); cachePath != "" {
		_ = os.Remove(cachePath)
	}
}

func (c *YTDLPCatalog) restoreWarmHomeCache(env homeCacheEnvelope, modTime time.Time) {
	if c == nil || env.isLegacy || env.AuthKey == "" || env.AuthKey == guestHomeAuthKey {
		return
	}
	fp, fpOK := statCookieJarFingerprint(c.cookieJarPath())
	clientVer := env.ClientVersion
	if clientVer == "" {
		clientVer = defaultYTHomeClientVer
	}
	sessIdx := env.SessionIndex
	if sessIdx == "" {
		sessIdx = "0"
	}
	lang := env.Lang
	if lang == "" {
		lang = "es"
	}

	c.homeSessionMu.Lock()
	if !c.homeSession.initialized || c.homeSession.authKey != env.AuthKey {
		c.homeSession = homeAuthSession{
			authKey:       env.AuthKey,
			jarFP:         fp,
			clientVersion: clientVer,
			sessionIndex:  sessIdx,
			delegatedID:   env.DelegatedID,
			continuation:  env.Continuation,
			lang:          lang,
			initialized:   true,
		}
	}
	if len(env.Chips) > 0 && (len(c.homeChips) == 0 || c.homeChipsAuthKey != env.AuthKey) {
		c.homeChips = append([]HomeChip(nil), env.Chips...)
		c.homeChipsAuthKey = env.AuthKey
	}
	if fpOK && c.accountSession.sessionIndex == "" && env.SessionIndex != "" && !modTime.IsZero() && time.Since(modTime) <= accountSessionTTL {
		c.accountSession = youtubeAccountSession{
			clientVersion: clientVer,
			sessionIndex:  sessIdx,
			delegatedID:   env.DelegatedID,
			discoveredAt:  modTime,
			jarFP:         fp,
		}
	}
	c.homeSessionMu.Unlock()
}

func (c *YTDLPCatalog) buildHomeCacheEnvelope(videos []model.Video) homeCacheEnvelope {
	curKey := c.currentHomeAuthKey()
	if curKey == guestHomeAuthKey {
		return homeCacheEnvelope{
			Videos:  videos,
			AuthKey: guestHomeAuthKey,
		}
	}
	c.homeSessionMu.Lock()
	sess := c.homeSession
	var chips []HomeChip
	if len(c.homeChips) > 0 && (c.homeChipsAuthKey == "" || c.homeChipsAuthKey == curKey) {
		chips = append([]HomeChip(nil), c.homeChips...)
	}
	c.homeSessionMu.Unlock()

	if !sess.initialized || sess.authFailed || (sess.authKey != "" && sess.authKey != curKey) {
		return homeCacheEnvelope{
			Videos:  videos,
			AuthKey: guestHomeAuthKey,
		}
	}
	return homeCacheEnvelope{
		Videos:        videos,
		Continuation:  sess.continuation,
		Chips:         chips,
		AuthKey:       curKey,
		ClientVersion: sess.clientVersion,
		SessionIndex:  sess.sessionIndex,
		DelegatedID:   sess.delegatedID,
		Lang:          sess.lang,
	}
}

// FeedByChip fetches videos for a specific YouTube Home filter chip continuation token.
func (c *YTDLPCatalog) FeedByChip(ctx context.Context, token string) ([]model.Video, error) {
	if c == nil || strings.TrimSpace(token) == "" {
		return nil, nil
	}
	jar := c.cookieJarPath()
	if jar == "" {
		return nil, nil
	}
	auth, ok := parseYouTubeAuthCookies(jar)
	if !ok {
		return nil, nil
	}

	c.cfgMu.RLock()
	browseURL := strings.TrimSpace(c.BrowseEndpoint)
	isCustom := browseURL != "" && browseURL != defaultYTHomeBrowseURL
	client := c.homeHTTPClient
	if client == nil {
		client = c.HTTPClient
	}
	c.cfgMu.RUnlock()

	if browseURL == "" {
		browseURL = defaultYTHomeBrowseURL
	}
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}

	acct := c.resolveAccountSession(ctx, auth, isCustom)
	sess := homeAuthSession{
		clientVersion: acct.clientVersion,
		sessionIndex:  acct.sessionIndex,
		delegatedID:   acct.delegatedID,
		continuation:  strings.TrimSpace(token),
		lang:          "es",
	}

	seen := make(map[string]bool, c.feedSize())
	videos, _, loggedOut, err := fetchYouTubeHomeContinuation(ctx, client, browseURL, auth, sess, seen, c.feedSize())
	if err != nil {
		return nil, err
	}
	if loggedOut {
		c.notifyCookiesStale()
		return nil, nil
	}
	c.applyCachedMeta(videos)
	return videos, nil
}

func extractHomeChips(doc map[string]any) []HomeChip {
	var chips []HomeChip
	seen := make(map[string]bool, 16)
	var walk func(node any)
	walk = func(node any) {
		if len(chips) >= 10 {
			return
		}
		switch x := node.(type) {
		case map[string]any:
			if chip := asMap(x["chipCloudChipRenderer"]); chip != nil {
				label := strings.TrimSpace(extractText(chip["text"]))
				tok := strings.TrimSpace(asString(asMap(asMap(chip["navigationEndpoint"])["continuationCommand"])["token"]))
				if label != "" && tok != "" && !isIgnoredHomeChipLabel(label) {
					key := strings.ToLower(label)
					if !seen[key] {
						seen[key] = true
						chips = append(chips, HomeChip{Label: label, Token: tok})
					}
				}
				return
			}
			for _, child := range x {
				walk(child)
			}
		case []any:
			for _, item := range x {
				walk(item)
			}
		}
	}
	walk(doc)
	return chips
}

func isIgnoredHomeChipLabel(label string) bool {
	low := strings.ToLower(strings.TrimSpace(label))
	switch low {
	case "", "all", "todo", "todos", "custom feed", "live", "en directo", "en vivo",
		"recently uploaded", "subidos recientemente", "watched", "vistos",
		"new to you", "novedades para ti", "posts", "publicaciones":
		return true
	}
	return false
}

// ContinueAuthHome fetches the next page of the authenticated YouTube Home feed
// using the continuation token and account session captured during the last Home load.
func (c *YTDLPCatalog) ContinueAuthHome(ctx context.Context, excludeIDs map[string]bool) ([]model.Video, bool, error) {
	if c == nil {
		return nil, false, nil
	}
	jar := c.cookieJarPath()
	if jar == "" {
		return nil, false, nil
	}
	auth, ok := parseYouTubeAuthCookies(jar)
	if !ok {
		return nil, false, nil
	}
	curKey := computeHomeAuthKeyFromCookies(auth)
	curFP, fpOK := statCookieJarFingerprint(jar)

	c.homeSessionMu.Lock()
	session := c.homeSession
	if (session.authKey != "" && session.authKey != curKey) || (fpOK && session.jarFP.path != "" && session.jarFP != curFP) {
		c.homeSession = homeAuthSession{}
		c.homeSessionMu.Unlock()
		return nil, false, nil
	}
	c.homeSessionMu.Unlock()

	if strings.TrimSpace(session.continuation) == "" {
		return nil, false, nil
	}

	c.cfgMu.RLock()
	browseURL := strings.TrimSpace(c.BrowseEndpoint)
	client := c.homeHTTPClient
	if client == nil {
		client = c.HTTPClient
	}
	c.cfgMu.RUnlock()

	if browseURL == "" {
		browseURL = defaultYTHomeBrowseURL
	}
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}

	seen := make(map[string]bool, len(excludeIDs)+32)
	for id := range excludeIDs {
		if id != "" {
			seen[id] = true
		}
	}

	limit := min(24, max(12, c.feedSize()))
	more, nextCont, loggedOut, err := fetchYouTubeHomeContinuation(ctx, client, browseURL, auth, session, seen, limit)
	if err != nil {
		return nil, false, err
	}
	if loggedOut {
		c.notifyCookiesStale()
		c.homeSessionMu.Lock()
		c.homeSession.continuation = ""
		c.homeSession.authFailed = true
		c.homeSessionMu.Unlock()
		return nil, false, nil
	}

	c.homeSessionMu.Lock()
	if c.homeSession.continuation == session.continuation {
		c.homeSession.continuation = nextCont
	}
	c.homeSessionMu.Unlock()

	return more, len(more) > 0, nil
}

// feedMoreAuthHome advances authenticated Home pagination and distinguishes
// genuine end-of-stream (or legacy warm cache without envelope continuation)
// from actual authentication failures so HybridCatalog.FeedMore never pollutes
// an authenticated Home grid with unauthenticated local recommendations.
func (c *YTDLPCatalog) feedMoreAuthHome(ctx context.Context, excludeIDs map[string]bool) (more []model.Video, authHandled bool, err error) {
	if c == nil {
		return nil, false, nil
	}
	jar := c.cookieJarPath()
	if jar == "" {
		return nil, false, nil
	}
	auth, ok := parseYouTubeAuthCookies(jar)
	if !ok {
		return nil, false, nil
	}
	curKey := computeHomeAuthKeyFromCookies(auth)
	curFP, fpOK := statCookieJarFingerprint(jar)

	c.homeSessionMu.Lock()
	session := c.homeSession
	if (session.authKey != "" && session.authKey != curKey) || (fpOK && session.jarFP.path != "" && session.jarFP != curFP) {
		c.homeSession = homeAuthSession{}
		session = homeAuthSession{}
	}
	c.homeSessionMu.Unlock()

	if session.authFailed {
		return nil, false, nil
	}

	if strings.TrimSpace(session.continuation) != "" {
		more, _, err := c.ContinueAuthHome(ctx, excludeIDs)
		if err != nil {
			return nil, true, err
		}
		c.homeSessionMu.Lock()
		failed := c.homeSession.authFailed
		c.homeSessionMu.Unlock()
		if failed {
			return nil, false, nil
		}
		return more, true, nil
	}

	if session.initialized {
		// Authenticated Home reached genuine end-of-stream.
		return nil, true, nil
	}

	// Legacy plain-array warm cache on disk had no continuation metadata:
	// bootstrap authenticated Home once without falling back to guest SmartHome.
	fresh, loggedOut, bootErr := c.fetchYouTubeAuthHome(ctx)
	if ctx.Err() != nil {
		return nil, true, ctx.Err()
	}
	if loggedOut {
		c.notifyCookiesStale()
		return nil, false, nil
	}
	if bootErr != nil {
		return nil, false, nil
	}

	if cachePath := c.cacheFilePath("feed_home.json"); cachePath != "" && len(fresh) > 0 {
		if _, cacheDisabled := c.cacheTTLConfig(); !cacheDisabled {
			_ = c.writeTabCacheFile(model.TabHome, cachePath, fresh)
		}
	}

	out := make([]model.Video, 0, len(fresh))
	for _, v := range fresh {
		if v.ID != "" && !excludeIDs[v.ID] {
			out = append(out, v)
		}
	}
	if len(out) > 0 {
		return out, true, nil
	}

	c.homeSessionMu.Lock()
	hasCont := strings.TrimSpace(c.homeSession.continuation) != ""
	c.homeSessionMu.Unlock()
	if !hasCont {
		return nil, true, nil
	}

	contMore, _, contErr := c.ContinueAuthHome(ctx, excludeIDs)
	if contErr != nil {
		return nil, true, contErr
	}
	c.homeSessionMu.Lock()
	failed := c.homeSession.authFailed
	c.homeSessionMu.Unlock()
	if failed {
		return nil, false, nil
	}
	return contMore, true, nil
}

func fetchYouTubeHomeContinuation(
	ctx context.Context,
	client *http.Client,
	browseURL string,
	auth youtubeAuthCookies,
	session homeAuthSession,
	seen map[string]bool,
	limit int,
) ([]model.Video, string, bool, error) {
	clientVer := session.clientVersion
	if clientVer == "" {
		clientVer = defaultYTHomeClientVer
	}
	lang := normalizeInnerTubeLang(session.lang)
	payloadObj := map[string]any{
		"context": map[string]any{
			"client": map[string]any{
				"clientName":    "WEB",
				"clientVersion": clientVer,
				"hl":            lang,
				"gl":            "CO",
			},
		},
		"continuation": session.continuation,
	}
	payload, err := json.Marshal(payloadObj)
	if err != nil {
		return nil, "", false, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, browseURL, bytes.NewReader(payload))
	if err != nil {
		return nil, "", false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", defaultYTMusicUserAgent)
	req.Header.Set("Origin", defaultYTHomeOrigin)
	req.Header.Set("Referer", defaultYTHomeOrigin+"/")
	req.Header.Set("X-Origin", defaultYTHomeOrigin)
	req.Header.Set("X-Goog-AuthUser", session.sessionIndex)
	if session.delegatedID != "" {
		req.Header.Set("X-Goog-PageId", session.delegatedID)
	}
	req.Header.Set("X-YouTube-Client-Name", "1")
	req.Header.Set("X-YouTube-Client-Version", clientVer)
	req.Header.Set("Authorization", buildYouTubeSAPISIDAuth(time.Now().Unix(), auth, defaultYTHomeOrigin))
	req.Header.Set("Cookie", auth.header)

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", false, fmt.Errorf("youtube home continuation HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxYTHomeResponseBytes))
	if err != nil {
		return nil, "", false, err
	}

	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, "", false, err
	}
	if isBrowseLoggedOut(doc) {
		return nil, "", true, nil
	}

	videos, nextCont := parseYouTubeHomeDoc(doc, seen, limit)
	return videos, nextCont, false, nil
}

func isBrowseLoggedOut(doc map[string]any) bool {
	rc := asMap(doc["responseContext"])
	ma := asMap(rc["mainAppWebResponseContext"])
	if b, ok := ma["loggedOut"].(bool); ok && b {
		return true
	}
	return false
}

func extractYTInitialData(html string) (string, bool) {
	for _, marker := range []string{ytInitialDataMarkerVar, ytInitialDataMarkerWin} {
		idx := strings.Index(html, marker)
		if idx < 0 {
			continue
		}
		start := idx + len(marker)
		for start < len(html) && (html[start] == ' ' || html[start] == '\t' || html[start] == '\n' || html[start] == '\r') {
			start++
		}
		if start >= len(html) || html[start] != '{' {
			continue
		}
		if obj, ok := sliceBalancedJSONObject(html[start:]); ok {
			return obj, true
		}
	}
	return "", false
}

func sliceBalancedJSONObject(s string) (string, bool) {
	depth := 0
	inString := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[:i+1], true
			}
		}
	}
	return "", false
}

func parseYouTubeHomeDoc(doc map[string]any, seen map[string]bool, limit int) ([]model.Video, string) {
	if limit <= 0 {
		limit = 36
	}
	if seen == nil {
		seen = make(map[string]bool, limit)
	}
	var videos []model.Video
	var continuation string

	var walk func(node any)
	walk = func(node any) {
		switch x := node.(type) {
		case map[string]any:
			// Skip promoted ad slots and Shorts shelves/items completely.
			if _, isAd := x["adSlotRenderer"]; isAd {
				return
			}
			if _, isReel := x["reelShelfRenderer"]; isReel {
				return
			}
			if _, isReelItem := x["reelItemRenderer"]; isReelItem {
				return
			}
			if _, isShortsLockup := x["shortsLockupViewModel"]; isShortsLockup {
				return
			}
			if rs := asMap(x["richShelfRenderer"]); rs != nil {
				if isShortsRichShelf(rs) {
					return
				}
				walk(rs["contents"])
				return
			}

			if ci := asMap(x["continuationItemRenderer"]); ci != nil {
				if continuation == "" {
					ce := asMap(ci["continuationEndpoint"])
					cc := asMap(ce["continuationCommand"])
					if tok := strings.TrimSpace(asString(cc["token"])); tok != "" {
						continuation = tok
					}
				}
				return
			}

			if vr := asMap(x["videoRenderer"]); vr != nil {
				if len(videos) < limit {
					if v, ok := parseHomeVideoRenderer(vr); ok && !seen[v.ID] {
						seen[v.ID] = true
						videos = append(videos, v)
					}
				}
				return
			}

			if lv := asMap(x["lockupViewModel"]); lv != nil {
				if len(videos) < limit {
					if v, ok := parseHomeLockupViewModel(lv); ok && !seen[v.ID] {
						seen[v.ID] = true
						videos = append(videos, v)
					}
				}
				return
			}

			for _, child := range x {
				walk(child)
			}
		case []any:
			for _, item := range x {
				walk(item)
			}
		}
	}

	walk(doc)
	return videos, continuation
}

func parseHomeVideoRenderer(vr map[string]any) (model.Video, bool) {
	id := strings.TrimSpace(asString(vr["videoId"]))
	if !isSingleYouTubeID(id) {
		return model.Video{}, false
	}
	title := strings.TrimSpace(extractText(vr["title"]))
	if title == "" {
		return model.Video{}, false
	}
	channel := strings.TrimSpace(extractText(vr["ownerText"]))
	if channel == "" {
		channel = strings.TrimSpace(extractText(vr["longBylineText"]))
	}
	if channel == "" {
		channel = strings.TrimSpace(extractText(vr["shortBylineText"]))
	}
	channelID := extractBrowseID(vr["ownerText"])
	if channelID == "" {
		channelID = extractBrowseID(vr["longBylineText"])
	}
	duration := strings.TrimSpace(extractText(vr["lengthText"]))
	isLive := isLiveDurationLabel(duration)
	if !isLive {
		if badges, ok := vr["badges"].([]any); ok {
			for _, b := range badges {
				bm := asMap(asMap(b)["metadataBadgeRenderer"])
				if bm != nil && strings.Contains(strings.ToUpper(asString(bm["style"])), "LIVE") {
					isLive = true
					break
				}
			}
		}
	}
	views := strings.TrimSpace(extractText(vr["shortViewCountText"]))
	if views == "" {
		views = strings.TrimSpace(extractText(vr["viewCountText"]))
	}
	published := strings.TrimSpace(extractText(vr["publishedTimeText"]))
	thumb := extractThumbURL(vr["thumbnail"])

	return model.Video{
		ID:        id,
		Title:     title,
		Channel:   channel,
		ChannelID: channelID,
		Duration:  duration,
		Views:     views,
		Published: published,
		IsLive:    isLive,
		Thumbnail: thumb,
	}, true
}

func parseHomeLockupViewModel(lv map[string]any) (model.Video, bool) {
	contentType := strings.ToUpper(strings.TrimSpace(asString(lv["contentType"])))
	if contentType != "" && !strings.Contains(contentType, "VIDEO") {
		return model.Video{}, false
	}
	if shelfContentsContainShorts(lv["rendererContext"]) {
		return model.Video{}, false
	}
	id := strings.TrimSpace(asString(lv["contentId"]))
	if !isSingleYouTubeID(id) {
		return model.Video{}, false
	}

	meta := asMap(asMap(lv["metadata"])["lockupMetadataViewModel"])
	if meta == nil {
		return model.Video{}, false
	}
	title := strings.TrimSpace(asString(asMap(meta["title"])["content"]))
	if title == "" {
		return model.Video{}, false
	}

	var channel, views, published string
	cMeta := asMap(asMap(meta["metadata"])["contentMetadataViewModel"])
	if rows, ok := cMeta["metadataRows"].([]any); ok {
		for rowIdx, rawRow := range rows {
			rowMap := asMap(rawRow)
			parts, _ := rowMap["metadataParts"].([]any)
			if rowIdx == 0 && len(parts) > 0 {
				channel = strings.TrimSpace(asString(asMap(asMap(parts[0])["text"])["content"]))
			} else if rowIdx >= 1 {
				for partIdx, rawPart := range parts {
					txt := strings.TrimSpace(asString(asMap(asMap(rawPart)["text"])["content"]))
					if txt == "" {
						continue
					}
					switch classifyHomeMetadataPart(txt) {
					case homeMetaPublished:
						if published == "" {
							published = txt
						}
					case homeMetaViews:
						if views == "" {
							views = txt
						}
					default:
						if partIdx == 0 && views == "" {
							views = txt
						} else if published == "" {
							published = txt
						}
					}
				}
			}
		}
	}

	channelID := ""
	avatar := asMap(asMap(meta["image"])["decoratedAvatarViewModel"])
	if avatar != nil {
		onTap := asMap(asMap(asMap(avatar["rendererContext"])["commandContext"])["onTap"])
		browseEp := asMap(asMap(onTap["innertubeCommand"])["browseEndpoint"])
		channelID = strings.TrimSpace(asString(browseEp["browseId"]))
	}

	duration := ""
	isLive := false
	thumb := ""
	tVM := asMap(asMap(lv["contentImage"])["thumbnailViewModel"])
	if tVM != nil {
		if sources, ok := asMap(tVM["image"])["sources"].([]any); ok {
			for _, src := range sources {
				if u := strings.TrimSpace(asString(asMap(src)["url"])); u != "" {
					thumb = u
				}
			}
		}
		if overlays, ok := tVM["overlays"].([]any); ok {
			for _, ov := range overlays {
				bo := asMap(asMap(ov)["thumbnailBottomOverlayViewModel"])
				if bo == nil {
					continue
				}
				if badges, ok := bo["badges"].([]any); ok {
					for _, b := range badges {
						tb := asMap(asMap(b)["thumbnailBadgeViewModel"])
						if tb == nil {
							continue
						}
						txt := strings.TrimSpace(asString(tb["text"]))
						style := strings.ToUpper(asString(tb["badgeStyle"]))
						if strings.Contains(style, "LIVE") || isLiveDurationLabel(txt) {
							isLive = true
							if duration == "" {
								duration = txt
							}
						} else if txt != "" && duration == "" {
							duration = txt
						}
					}
				}
			}
		}
	}

	return model.Video{
		ID:        id,
		Title:     title,
		Channel:   channel,
		ChannelID: channelID,
		Duration:  duration,
		Views:     views,
		Published: published,
		IsLive:    isLive,
		Thumbnail: thumb,
	}, true
}

func isShortsRichShelf(shelf map[string]any) bool {
	if shelf == nil {
		return false
	}
	title := strings.ToLower(strings.TrimSpace(extractText(shelf["title"])))
	if title == "shorts" || title == "youtube shorts" {
		return true
	}
	iconType := strings.ToUpper(strings.TrimSpace(asString(asMap(shelf["icon"])["iconType"])))
	if strings.Contains(iconType, "SHORTS") || strings.Contains(iconType, "REEL") {
		return true
	}
	if shelfEndpointIsShorts(shelf["endpoint"]) {
		return true
	}
	return shelfContentsContainShorts(shelf["contents"])
}

func shelfEndpointIsShorts(node any) bool {
	m := asMap(node)
	if m == nil {
		return false
	}
	if _, ok := m["reelWatchEndpoint"]; ok {
		return true
	}
	wcm := asMap(asMap(m["commandMetadata"])["webCommandMetadata"])
	if strings.Contains(strings.ToLower(asString(wcm["url"])), "/shorts") {
		return true
	}
	return strings.Contains(strings.ToUpper(asString(wcm["webPageType"])), "SHORTS")
}

func shelfContentsContainShorts(node any) bool {
	switch x := node.(type) {
	case map[string]any:
		if _, ok := x["reelItemRenderer"]; ok {
			return true
		}
		if _, ok := x["shortsLockupViewModel"]; ok {
			return true
		}
		if _, ok := x["reelWatchEndpoint"]; ok {
			return true
		}
		for k, child := range x {
			switch k {
			case "url", "commandUrl":
				if strings.Contains(strings.ToLower(asString(child)), "/shorts/") {
					return true
				}
			case "webPageType":
				if strings.Contains(strings.ToUpper(asString(child)), "SHORTS") {
					return true
				}
			default:
				if shelfContentsContainShorts(child) {
					return true
				}
			}
		}
	case []any:
		for _, item := range x {
			if shelfContentsContainShorts(item) {
				return true
			}
		}
	}
	return false
}

type homeMetaKind uint8

const (
	homeMetaUnknown homeMetaKind = iota
	homeMetaViews
	homeMetaPublished
)

func classifyHomeMetadataPart(txt string) homeMetaKind {
	low := strings.ToLower(strings.TrimSpace(txt))
	if low == "" {
		return homeMetaUnknown
	}
	words := strings.FieldsFunc(low, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r < 128
	})
	hasWord := func(targets ...string) bool {
		for _, w := range words {
			for _, t := range targets {
				if w == t {
					return true
				}
			}
		}
		return false
	}

	if hasWord("views", "view", "vistas", "vista", "watching", "viendo") ||
		containsAny(low, "visualizaci", "reproducci", "espectador") {
		return homeMetaViews
	}
	if hasWord("ago", "hace", "streamed", "emitido", "transmitido", "premiere", "premiered", "premieres", "estreno", "scheduled", "programado", "yesterday", "ayer", "updated", "actualizado") ||
		containsAny(low, "estrenó", "transmitió", "emitió") {
		return homeMetaPublished
	}
	return homeMetaUnknown
}

func isLiveDurationLabel(s string) bool {
	u := strings.ToUpper(strings.TrimSpace(s))
	return u == "LIVE" || u == "EN DIRECTO" || u == "EN VIVO"
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func extractThumbURL(node any) string {
	m := asMap(node)
	if m == nil {
		return ""
	}
	thumbs, _ := m["thumbnails"].([]any)
	best := ""
	for _, raw := range thumbs {
		if u := strings.TrimSpace(asString(asMap(raw)["url"])); u != "" {
			best = u
		}
	}
	return best
}
