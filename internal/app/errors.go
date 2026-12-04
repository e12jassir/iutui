package app

import (
	"context"
	"errors"
	"net"

	"github.com/e12jassir/iutui/internal/innertube"
	"github.com/e12jassir/iutui/internal/player"
)

// friendlyError maps classified sentinel errors (InnerTube HTTP status, network timeouts,
// and mpv IPC disconnection) into localized, user-facing messages.
func (s *State) friendlyError(err error) string {
	if err == nil {
		return ""
	}
	as := s.Catalog().App
	switch {
	case errors.Is(err, innertube.ErrRateLimited):
		return as.ErrRateLimited
	case errors.Is(err, innertube.ErrUnavailable):
		return as.ErrUnavailable
	case errors.Is(err, innertube.ErrNetwork), errors.Is(err, context.DeadlineExceeded):
		return as.ErrNetworkTimeout
	case errors.Is(err, player.ErrNotConnected):
		return as.ErrMPVDisconnected
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return as.ErrNetworkTimeout
	}
	return err.Error()
}
