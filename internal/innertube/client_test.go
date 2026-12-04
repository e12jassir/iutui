package innertube

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func withFastRetry(t *testing.T) {
	t.Helper()
	prev := retryBaseDelay
	retryBaseDelay = 2 * time.Millisecond
	t.Cleanup(func() { retryBaseDelay = prev })
}

func TestPostJSON_RetryRecovery(t *testing.T) {
	withFastRetry(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		switch n {
		case 1:
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	res, err := PostJSON(context.Background(), srv.Client(), srv.URL, map[string]any{"x": 1})
	if err != nil {
		t.Fatalf("PostJSON failed: %v", err)
	}
	if hits.Load() != 3 {
		t.Fatalf("hits = %d, want 3", hits.Load())
	}
	if ok, _ := res["ok"].(bool); !ok {
		t.Fatalf("unexpected response: %#v", res)
	}
}

func TestPostJSON_SentinelErrors(t *testing.T) {
	withFastRetry(t)

	t.Run("non_retryable_404", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		_, err := PostJSON(context.Background(), srv.Client(), srv.URL, map[string]any{})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("expected fast-fail with 1 attempt, got %d", hits.Load())
		}
	})

	t.Run("rate_limit_exhausted", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		_, err := PostJSON(context.Background(), srv.Client(), srv.URL, map[string]any{})
		if !errors.Is(err, ErrRateLimited) {
			t.Fatalf("err = %v, want ErrRateLimited", err)
		}
		if hits.Load() != maxAttempts {
			t.Fatalf("expected %d attempts, got %d", maxAttempts, hits.Load())
		}
	})

	t.Run("invalid_json_payload", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{not-json`))
		}))
		defer srv.Close()

		_, err := PostJSON(context.Background(), srv.Client(), srv.URL, map[string]any{})
		if !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("err = %v, want ErrInvalidPayload", err)
		}
	})

	t.Run("context_canceled_during_retry", func(t *testing.T) {
		prev := retryBaseDelay
		retryBaseDelay = 200 * time.Millisecond
		defer func() { retryBaseDelay = prev }()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, err := PostJSON(ctx, srv.Client(), srv.URL, map[string]any{})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
	})
}

func TestDefaultClientSharedAndContext(t *testing.T) {
	c1 := DefaultClient()
	c2 := DefaultClient()
	if c1 == nil || c1 != c2 {
		t.Fatalf("expected singleton DefaultClient, got %p vs %p", c1, c2)
	}
	if c1.Timeout != defaultTimeout {
		t.Fatalf("DefaultClient().Timeout = %v, want %v", c1.Timeout, defaultTimeout)
	}
	ctx := WebContext("en-US")
	clientMap := ctx["client"].(map[string]any)
	if clientMap["hl"] != "en" {
		t.Fatalf("hl = %v, want en", clientMap["hl"])
	}
}
