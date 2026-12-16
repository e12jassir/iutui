package catalog

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	accountSessionTTL = 30 * time.Minute
	guestHomeAuthKey  = "guest"
)

type cookieJarFingerprint struct {
	path      string
	mtimeNano int64
	size      int64
}

func statCookieJarFingerprint(jarPath string) (cookieJarFingerprint, bool) {
	p := strings.TrimSpace(jarPath)
	if p == "" {
		return cookieJarFingerprint{}, false
	}
	info, err := os.Stat(p)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return cookieJarFingerprint{}, false
	}
	return cookieJarFingerprint{
		path:      p,
		mtimeNano: info.ModTime().UnixNano(),
		size:      info.Size(),
	}, true
}

// youtubeAccountSession caches the active Google account slot (SESSION_INDEX,
// optional DELEGATED_SESSION_ID for Brand Accounts, and web clientVersion)
// discovered from authenticated YouTube pages so Home, Music, Subscriptions,
// and live Home filter chips all query the same active account.
type youtubeAccountSession struct {
	clientVersion string
	sessionIndex  string
	delegatedID   string
	discoveredAt  time.Time
	jarFP         cookieJarFingerprint
}

type youtubeAuthCookies struct {
	header  string
	sapisid string
	p1      string
	p3      string
}

func parseYouTubeAuthCookies(jarPath string) (youtubeAuthCookies, bool) {
	cookieHeader, sapisid, ok := parseYouTubeCookies(jarPath)
	if !ok {
		return youtubeAuthCookies{}, false
	}
	res := youtubeAuthCookies{
		header:  cookieHeader,
		sapisid: sapisid,
	}
	for _, part := range strings.Split(cookieHeader, "; ") {
		k, v, found := strings.Cut(part, "=")
		if !found {
			continue
		}
		switch k {
		case "__Secure-1PAPISID":
			res.p1 = v
		case "__Secure-3PAPISID":
			res.p3 = v
		}
	}
	return res, true
}

func hasYouTubeAuthCookies(jarPath string) bool {
	if !hasValidCookieFile(jarPath) {
		return false
	}
	_, ok := parseYouTubeAuthCookies(jarPath)
	return ok
}

// HasValidAuthCookies reports whether this catalog has a readable cookie jar
// containing valid YouTube SAPISID authentication cookies.
func (c *YTDLPCatalog) HasValidAuthCookies() bool {
	if c == nil {
		return false
	}
	return hasYouTubeAuthCookies(c.cookieJarPath())
}

func computeHomeAuthKeyFromCookies(auth youtubeAuthCookies) string {
	if auth.header == "" || auth.sapisid == "" {
		return guestHomeAuthKey
	}
	sum := sha256.Sum256([]byte("yt-home-auth\x00" + auth.header))
	return "yt:" + hex.EncodeToString(sum[:16])
}

func (c *YTDLPCatalog) currentHomeAuthKey() string {
	if c == nil {
		return guestHomeAuthKey
	}
	jar := c.cookieJarPath()
	if jar == "" {
		return guestHomeAuthKey
	}
	auth, ok := parseYouTubeAuthCookies(jar)
	if !ok {
		return guestHomeAuthKey
	}
	return computeHomeAuthKeyFromCookies(auth)
}

func buildYouTubeSAPISIDAuth(ts int64, auth youtubeAuthCookies, origin string) string {
	parts := make([]string, 0, 3)
	if auth.sapisid != "" {
		parts = append(parts, buildSAPISIDHash(ts, auth.sapisid, origin))
	}
	if auth.p1 != "" {
		digest := sha1.Sum([]byte(fmt.Sprintf("%d %s %s", ts, auth.p1, origin)))
		parts = append(parts, fmt.Sprintf("SAPISID1PHASH %d_%x", ts, digest))
	}
	if auth.p3 != "" {
		digest := sha1.Sum([]byte(fmt.Sprintf("%d %s %s", ts, auth.p3, origin)))
		parts = append(parts, fmt.Sprintf("SAPISID3PHASH %d_%x", ts, digest))
	}
	return strings.Join(parts, " ")
}

func (c *YTDLPCatalog) cachedAccountSession() (youtubeAccountSession, bool) {
	if c == nil {
		return youtubeAccountSession{}, false
	}
	curFP, fpOK := statCookieJarFingerprint(c.cookieJarPath())
	c.homeSessionMu.Lock()
	sess := c.accountSession
	if sess.sessionIndex != "" && (!fpOK || sess.jarFP != curFP) {
		c.accountSession = youtubeAccountSession{}
		c.homeSession = homeAuthSession{}
		c.homeChips = nil
		c.homeChipsAuthKey = ""
		c.homeSessionMu.Unlock()
		return youtubeAccountSession{}, false
	}
	c.homeSessionMu.Unlock()
	if sess.sessionIndex == "" || sess.discoveredAt.IsZero() || time.Since(sess.discoveredAt) > accountSessionTTL {
		return youtubeAccountSession{}, false
	}
	return sess, true
}

func (c *YTDLPCatalog) storeAccountSession(sess youtubeAccountSession) {
	if c == nil || sess.sessionIndex == "" {
		return
	}
	if sess.discoveredAt.IsZero() {
		sess.discoveredAt = time.Now()
	}
	if sess.jarFP.path == "" {
		if fp, ok := statCookieJarFingerprint(c.cookieJarPath()); ok {
			sess.jarFP = fp
		}
	}
	c.homeSessionMu.Lock()
	c.accountSession = sess
	c.homeSessionMu.Unlock()
}

// resolveAccountSession returns the cached active account session or probes the
// authenticated YouTube homepage once (only against default endpoints so custom
// test endpoints stay isolated and deterministic).
func (c *YTDLPCatalog) resolveAccountSession(ctx context.Context, auth youtubeAuthCookies, isCustomEndpoint bool) youtubeAccountSession {
	if sess, ok := c.cachedAccountSession(); ok {
		return sess
	}
	fallback := youtubeAccountSession{
		clientVersion: defaultYTHomeClientVer,
		sessionIndex:  "0",
	}
	if isCustomEndpoint {
		return fallback
	}

	c.cfgMu.RLock()
	homeURL := strings.TrimSpace(c.homeEndpoint)
	client := c.homeHTTPClient
	if client == nil {
		client = c.HTTPClient
	}
	c.cfgMu.RUnlock()

	if homeURL == "" {
		homeURL = defaultYTHomePageURL
	}
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}

	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, homeURL, nil)
	if err != nil {
		return fallback
	}
	req.Header.Set("User-Agent", defaultYTMusicUserAgent)
	req.Header.Set("Accept", "text/html")
	req.Header.Set("Cookie", auth.header)

	resp, err := client.Do(req)
	if err != nil {
		return fallback
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fallback
	}
	// ytcfg sits in the first ~128 KB of HTML; avoid reading the entire page when probing session metadata.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return fallback
	}
	html := string(body)
	sess := extractAccountSessionFromHTML(html)
	c.storeAccountSession(sess)
	return sess
}

func extractAccountSessionFromHTML(html string) youtubeAccountSession {
	sess := youtubeAccountSession{
		clientVersion: defaultYTHomeClientVer,
		sessionIndex:  "0",
		discoveredAt:  time.Now(),
	}
	if m := ytHomeClientVersionRe.FindStringSubmatch(html); len(m) == 2 && strings.TrimSpace(m[1]) != "" {
		sess.clientVersion = strings.TrimSpace(m[1])
	}
	if m := ytHomeSessionIndexRe.FindStringSubmatch(html); len(m) == 2 && strings.TrimSpace(m[1]) != "" {
		sess.sessionIndex = strings.TrimSpace(m[1])
	}
	if m := ytHomeDelegatedIDRe.FindStringSubmatch(html); len(m) == 2 {
		sess.delegatedID = strings.TrimSpace(m[1])
	}
	return sess
}
