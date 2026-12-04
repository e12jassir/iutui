package innertube

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// UserAgent matches the desktop WEB client persona used across InnerTube calls.
	UserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	// WebClientVersion identifies the InnerTube WEB client version.
	WebClientVersion = "2.20250101.00.00"

	defaultTimeout = 10 * time.Second
	maxPayloadSize = 12 << 20
	maxAttempts    = 3
)

var (
	defaultOnce    sync.Once
	defaultClient  *http.Client
	retryBaseDelay = 150 * time.Millisecond
)

// DefaultClient returns a shared HTTP/2 connection-pooled client with bounded timeouts.
func DefaultClient() *http.Client {
	defaultOnce.Do(func() {
		tr := &http.Transport{
			MaxIdleConns:        32,
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 5 * time.Second,
			ForceAttemptHTTP2:   true,
		}
		defaultClient = &http.Client{
			Timeout:   defaultTimeout,
			Transport: tr,
		}
	})
	return defaultClient
}

// NormalizeLang maps user locale strings to "en" or "es".
func NormalizeLang(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if strings.HasPrefix(l, "en") {
		return "en"
	}
	return "es"
}

// WebContext returns a standard InnerTube WEB client context object.
func WebContext(lang string) map[string]any {
	return map[string]any{
		"client": map[string]any{
			"clientName":    "WEB",
			"clientVersion": WebClientVersion,
			"hl":            NormalizeLang(lang),
			"gl":            "CO",
		},
	}
}

// PostJSON sends a POST JSON payload to an InnerTube endpoint, retrying transient 429/5xx/network errors.
func PostJSON(ctx context.Context, client *http.Client, endpoint string, body map[string]any) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if client == nil {
		client = DefaultClient()
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if attempt > 0 {
			delay := retryDelay(attempt)
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", UserAgent)

		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = fmt.Errorf("%w: %v", ErrNetwork, err)
			continue
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			stErr := &StatusError{StatusCode: resp.StatusCode, Endpoint: endpoint}
			if !IsRetryable(resp.StatusCode) {
				return nil, stErr
			}
			lastErr = stErr
			continue
		}

		payloadBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, maxPayloadSize))
		_ = resp.Body.Close()
		if readErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = fmt.Errorf("%w: %v", ErrNetwork, readErr)
			continue
		}

		var out map[string]any
		if err := json.Unmarshal(payloadBytes, &out); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPayload, err)
		}
		return out, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, ErrNetwork
}

func retryDelay(attempt int) time.Duration {
	base := retryBaseDelay
	if base <= 0 {
		base = time.Millisecond
	}
	shift := attempt - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 4 {
		shift = 4
	}
	// Deterministic small jitter based on monotonic attempt + time nanos low bits.
	jitter := time.Duration(time.Now().UnixNano() % int64(max(1, base/2)))
	return (base << shift) + jitter
}
