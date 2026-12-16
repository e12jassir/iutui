package cast

import (
	"context"
	"time"
)

// Protocol identifies the casting transport protocol of a remote device.
type Protocol string

const (
	ProtocolDLNA       Protocol = "dlna"
	ProtocolChromecast Protocol = "chromecast"
)

// DeviceInfo describes a discovered casting target on the local network.
type DeviceInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Manufacturer string   `json:"manufacturer,omitempty"`
	Model        string   `json:"model,omitempty"`
	Host         string   `json:"host"`
	Location     string   `json:"location"`
	Protocol     Protocol `json:"protocol"`
}

// MediaItem holds metadata and the LAN-reachable stream URL for a cast request.
type MediaItem struct {
	URL         string
	ContentType string
	Title       string
	Artist      string
	ArtworkURL  string
	AudioOnly   bool
	Seekable    bool
	Duration    time.Duration
}

// TransportState represents the playback state reported by a remote device.
type TransportState string

const (
	StateStopped       TransportState = "STOPPED"
	StatePlaying       TransportState = "PLAYING"
	StatePaused        TransportState = "PAUSED"
	StateTransitioning TransportState = "TRANSITIONING"
	StateNoMedia       TransportState = "NO_MEDIA"
)

// PlaybackPosition represents the current timeline and transport state on a remote device.
type PlaybackPosition struct {
	State      TransportState
	Position   time.Duration
	Duration   time.Duration
	Volume     int
	Muted      bool
	CurrentURI string
}

// NextURISetter is an optional capability implemented by devices (such as DLNA
// MediaRenderers) that support gapless/remote-control "Next" via SetNextAVTransportURI.
type NextURISetter interface {
	SetNext(ctx context.Context, item MediaItem) error
}

// Device defines the protocol-agnostic control surface for a remote playback target.
// Phase 1 implements DLNA/UPnP; Phase 2 plugs Chromecast into this same contract.
type Device interface {
	Info() DeviceInfo
	Load(ctx context.Context, item MediaItem) error
	Play(ctx context.Context) error
	Pause(ctx context.Context) error
	Stop(ctx context.Context) error
	Seek(ctx context.Context, pos time.Duration) error
	SetVolume(ctx context.Context, percent int) error
	GetVolume(ctx context.Context) (int, error)
	Position(ctx context.Context) (PlaybackPosition, error)
	Close() error
}

// Discoverer scans the local network for compatible cast devices.
type Discoverer interface {
	Discover(ctx context.Context, timeout time.Duration) ([]DeviceInfo, error)
	Connect(ctx context.Context, info DeviceInfo) (Device, error)
}
