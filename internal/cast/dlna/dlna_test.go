package dlna

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/e12jassir/iutui/internal/cast"
)

const sampleSamsungXML = `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
  <device>
    <deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType>
    <friendlyName>Samsung AU9000 55 TV</friendlyName>
    <manufacturer>Samsung Electronics</manufacturer>
    <modelName>UN55AU9000KXZL</modelName>
    <UDN>uuid:e5121fa7-789a-46dd-99b6-1afafc89956e</UDN>
    <serviceList>
      <service>
        <serviceType>urn:schemas-upnp-org:service:RenderingControl:1</serviceType>
        <controlURL>/upnp/control/RenderingControl1</controlURL>
      </service>
      <service>
        <serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType>
        <controlURL>/upnp/control/AVTransport1</controlURL>
      </service>
    </serviceList>
  </device>
</root>`

func TestParseDeviceDescription(t *testing.T) {
	pd, err := ParseDeviceDescription("http://192.168.1.35:9197/dmr", []byte(sampleSamsungXML))
	if err != nil {
		t.Fatalf("ParseDeviceDescription() error = %v", err)
	}
	if pd.Info.Name != "Samsung AU9000 55 TV" {
		t.Errorf("Name = %q, want Samsung AU9000 55 TV", pd.Info.Name)
	}
	if pd.Info.Host != "192.168.1.35" {
		t.Errorf("Host = %q, want 192.168.1.35", pd.Info.Host)
	}
	if pd.Info.Protocol != cast.ProtocolDLNA {
		t.Errorf("Protocol = %q, want dlna", pd.Info.Protocol)
	}
	if pd.AVTransportURL != "http://192.168.1.35:9197/upnp/control/AVTransport1" {
		t.Errorf("AVTransportURL = %q", pd.AVTransportURL)
	}
	if pd.RenderingControlURL != "http://192.168.1.35:9197/upnp/control/RenderingControl1" {
		t.Errorf("RenderingControlURL = %q", pd.RenderingControlURL)
	}
}

func TestBuildDIDLLite(t *testing.T) {
	t.Run("audio-only sets musicTrack class and album art", func(t *testing.T) {
		xmlStr := BuildDIDLLite(cast.MediaItem{
			URL:         "http://192.168.1.86:4444/stream/abc.mp3",
			ContentType: "audio/mpeg",
			Title:       "Pink Floyd & Time",
			Artist:      "Pink Floyd",
			ArtworkURL:  "https://i.ytimg.com/vi/abc/hqdefault.jpg",
			AudioOnly:   true,
			Duration:    6*time.Minute + 53*time.Second,
		})
		for _, want := range []string{
			"object.item.audioItem.musicTrack",
			"Pink Floyd &amp; Time",
			"<upnp:artist>Pink Floyd</upnp:artist>",
			"<upnp:albumArtURI>https://i.ytimg.com/vi/abc/hqdefault.jpg</upnp:albumArtURI>",
			`duration="00:06:53"`,
			"http-get:*:audio/mpeg:",
		} {
			if !strings.Contains(xmlStr, want) {
				t.Errorf("DIDL missing %q:\n%s", want, xmlStr)
			}
		}
	})

	t.Run("video sets videoItem class", func(t *testing.T) {
		xmlStr := BuildDIDLLite(cast.MediaItem{
			URL:         "http://192.168.1.86:4444/stream/xyz.mkv",
			ContentType: "video/x-mkv",
			Title:       "Concert",
			AudioOnly:   false,
		})
		if !strings.Contains(xmlStr, "object.item.videoItem.movie") {
			t.Errorf("expected videoItem class in %s", xmlStr)
		}
		if !strings.Contains(xmlStr, "http-get:*:video/x-mkv:") {
			t.Errorf("expected video/x-mkv protocolInfo in %s", xmlStr)
		}
	})

	t.Run("audio MIME forces musicTrack class even when AudioOnly is false", func(t *testing.T) {
		xmlStr := BuildDIDLLite(cast.MediaItem{
			URL:         "http://192.168.1.86:39681/stream/song.mp3",
			ContentType: "audio/mpeg",
			Title:       "La Pelusa",
			AudioOnly:   false,
		})
		if !strings.Contains(xmlStr, "object.item.audioItem.musicTrack") {
			t.Errorf("expected musicTrack class for audio/mpeg item, got:\n%s", xmlStr)
		}
	})
}

func TestDurationParsing(t *testing.T) {
	tests := []struct {
		raw  string
		want time.Duration
	}{
		{"00:00:00", 0},
		{"00:04:15", 4*time.Minute + 15*time.Second},
		{"01:02:03.5", time.Hour + 2*time.Minute + 3*time.Second + 500*time.Millisecond},
		{"NOT_IMPLEMENTED", 0},
		{"", 0},
	}
	for _, tt := range tests {
		if got := ParseDLNADuration(tt.raw); got != tt.want {
			t.Errorf("ParseDLNADuration(%q) = %v, want %v", tt.raw, got, tt.want)
		}
	}
	if got := FormatDLNADuration(time.Hour + 5*time.Minute + 9*time.Second); got != "01:05:09" {
		t.Errorf("FormatDLNADuration = %q, want 01:05:09", got)
	}
}

func TestDeviceSOAPControlFlow(t *testing.T) {
	var actions []string
	var lastBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := strings.Trim(r.Header.Get("SOAPACTION"), `"`)
		if idx := strings.LastIndexByte(action, '#'); idx >= 0 {
			action = action[idx+1:]
		}
		actions = append(actions, action)
		b, _ := io.ReadAll(r.Body)
		lastBody = string(b)

		switch action {
		case "GetTransportInfo":
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetTransportInfoResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><CurrentTransportState>PLAYING</CurrentTransportState></u:GetTransportInfoResponse></s:Body></s:Envelope>`))
		case "GetPositionInfo":
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetPositionInfoResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><TrackDuration>00:05:00</TrackDuration><RelTime>00:01:30</RelTime></u:GetPositionInfoResponse></s:Body></s:Envelope>`))
		case "GetVolume":
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetVolumeResponse xmlns:u="urn:schemas-upnp-org:service:RenderingControl:1"><CurrentVolume>35</CurrentVolume></u:GetVolumeResponse></s:Body></s:Envelope>`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body/></s:Envelope>`))
		}
	}))
	defer srv.Close()

	dev := &Device{
		info:                cast.DeviceInfo{ID: "tv-1", Name: "Samsung AU9000", Host: "127.0.0.1", Protocol: cast.ProtocolDLNA},
		avTransportURL:      srv.URL + "/av",
		renderingControlURL: srv.URL + "/rc",
		httpClient:          srv.Client(),
	}

	ctx := context.Background()
	if err := dev.Load(ctx, cast.MediaItem{
		URL:         "http://192.168.1.86:9999/stream/test.mp3",
		ContentType: "audio/mpeg",
		Title:       "Test Song",
		AudioOnly:   true,
	}); err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if err := dev.Seek(ctx, 90*time.Second); err != nil {
		t.Fatalf("Seek() error = %v", err)
	}
	if !strings.Contains(lastBody, "<Target>00:01:30</Target>") {
		t.Errorf("Seek body missing target time: %s", lastBody)
	}
	if err := dev.SetVolume(ctx, 42); err != nil {
		t.Fatalf("SetVolume() error = %v", err)
	}
	pos, err := dev.Position(ctx)
	if err != nil {
		t.Fatalf("Position() error = %v", err)
	}
	if pos.State != cast.StatePlaying || pos.Position != 90*time.Second || pos.Duration != 5*time.Minute || pos.Volume != 35 {
		t.Fatalf("unexpected Position(): %+v", pos)
	}
	wantPrefix := []string{"Stop", "SetAVTransportURI", "Play", "Seek", "SetVolume", "GetTransportInfo", "GetPositionInfo", "GetVolume"}
	if len(actions) != len(wantPrefix) {
		t.Fatalf("actions = %v, want %v", actions, wantPrefix)
	}
	for i := range wantPrefix {
		if actions[i] != wantPrefix[i] {
			t.Errorf("action[%d] = %q, want %q", i, actions[i], wantPrefix[i])
		}
	}
}

func TestLiveDiscover(t *testing.T) {
	if os.Getenv("IUTUI_LIVE_DLNA") == "" {
		t.Skip("set IUTUI_LIVE_DLNA=1 to run live LAN SSDP discovery")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	devs, err := NewDiscoverer().Discover(ctx, 2500*time.Millisecond)
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	t.Logf("Discovered %d DLNA device(s):", len(devs))
	for _, d := range devs {
		t.Logf("  - %s (%s %s) @ %s [%s]", d.Name, d.Manufacturer, d.Model, d.Host, d.Location)
	}
	if len(devs) == 0 {
		t.Fatalf("expected at least 1 DLNA device on LAN")
	}
}
