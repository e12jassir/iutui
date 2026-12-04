package innertube

import (
	"errors"
	"fmt"
)

var (
	// ErrRateLimited indicates YouTube InnerTube rejected a request with HTTP 429.
	ErrRateLimited = errors.New("innertube rate limited")
	// ErrUnavailable indicates the requested InnerTube resource is unavailable or forbidden (403/404/410).
	ErrUnavailable = errors.New("innertube resource unavailable")
	// ErrNetwork indicates a transport failure, timeout, or upstream 5xx response.
	ErrNetwork = errors.New("innertube network failure")
	// ErrInvalidPayload indicates the InnerTube JSON payload could not be decoded.
	ErrInvalidPayload = errors.New("innertube invalid json payload")
)

// StatusError captures a non-2xx InnerTube HTTP response paired with a sentinel category.
type StatusError struct {
	StatusCode int
	Endpoint   string
}

// Error implements error.
func (e *StatusError) Error() string {
	if e == nil {
		return "innertube error"
	}
	if e.Endpoint != "" {
		return fmt.Sprintf("innertube status %d (%s)", e.StatusCode, e.Endpoint)
	}
	return fmt.Sprintf("innertube status %d", e.StatusCode)
}

// Unwrap exposes the classified sentinel error for errors.Is.
func (e *StatusError) Unwrap() error {
	if e == nil {
		return nil
	}
	switch {
	case e.StatusCode == 429:
		return ErrRateLimited
	case e.StatusCode == 403 || e.StatusCode == 404 || e.StatusCode == 410:
		return ErrUnavailable
	case e.StatusCode >= 500 && e.StatusCode <= 599:
		return ErrNetwork
	default:
		return nil
	}
}

// IsRetryable reports whether an HTTP status code is safe to retry with backoff.
func IsRetryable(status int) bool {
	switch status {
	case 429, 500, 502, 503, 504:
		return true
	default:
		return false
	}
}
