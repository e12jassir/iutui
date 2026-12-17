package dlna

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/e12jassir/iutui/internal/cast"
)

// Device controls a UPnP/DLNA MediaRenderer via SOAP (AVTransport + RenderingControl).
type Device struct {
	info                cast.DeviceInfo
	avTransportURL      string
	renderingControlURL string
	httpClient          *http.Client
}

// Info returns metadata about this DLNA device.
func (d *Device) Info() cast.DeviceInfo {
	return d.info
}

// Load sets the active stream URI and DIDL-Lite metadata on the renderer and begins playback.
func (d *Device) Load(ctx context.Context, item cast.MediaItem) error {
	if strings.TrimSpace(item.URL) == "" {
		return errors.New("dlna load: empty media URL")
	}
	// Samsung Tizen requires Stop before SetAVTransportURI when replacing an active
	// or transitioning stream; bound Stop to 2s so a stuck renderer cannot burn the
	// full Load timeout.
	stopCtx, stopCancel := context.WithTimeout(ctx, 2*time.Second)
	_ = d.Stop(stopCtx)
	stopCancel()

	didl := BuildDIDLLite(item)
	body := fmt.Sprintf(
		`<InstanceID>0</InstanceID><CurrentURI>%s</CurrentURI><CurrentURIMetaData>%s</CurrentURIMetaData>`,
		xmlEscape(item.URL),
		xmlEscape(didl),
	)
	if _, err := d.soapCall(ctx, d.avTransportURL, avTransportURN, "SetAVTransportURI", body); err != nil {
		return fmt.Errorf("dlna SetAVTransportURI: %w", err)
	}
	return d.playAfterLoad(ctx)
}

// SetNext preloads the upcoming track URI on the renderer via SetNextAVTransportURI
// so the TV can auto-advance and respond to the physical remote's Next (>>|) button.
func (d *Device) SetNext(ctx context.Context, item cast.MediaItem) error {
	if strings.TrimSpace(item.URL) == "" {
		return nil
	}
	didl := BuildDIDLLite(item)
	body := fmt.Sprintf(
		`<InstanceID>0</InstanceID><NextURI>%s</NextURI><NextURIMetaData>%s</NextURIMetaData>`,
		xmlEscape(item.URL),
		xmlEscape(didl),
	)
	if _, err := d.soapCall(ctx, d.avTransportURL, avTransportURN, "SetNextAVTransportURI", body); err != nil {
		return fmt.Errorf("dlna SetNextAVTransportURI: %w", err)
	}
	return nil
}

// playAfterLoad handles Samsung Tizen's UPnPError 701 ("Transition not available")
// when Play is called while the TV is still in TRANSITIONING right after SetAVTransportURI.
func (d *Device) playAfterLoad(ctx context.Context) error {
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		err := d.Play(ctx)
		if err == nil {
			return nil
		}
		lastErr = err
		if !strings.Contains(err.Error(), "<errorCode>701</errorCode>") {
			return err
		}
		if tiRaw, tiErr := d.soapCall(ctx, d.avTransportURL, avTransportURN, "GetTransportInfo", `<InstanceID>0</InstanceID>`); tiErr == nil {
			st := parseTransportState(extractXMLTagValue(tiRaw, "CurrentTransportState"))
			if st == cast.StatePlaying {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return lastErr
}

// Play resumes or starts playback at 1x speed.
func (d *Device) Play(ctx context.Context) error {
	_, err := d.soapCall(ctx, d.avTransportURL, avTransportURN, "Play", `<InstanceID>0</InstanceID><Speed>1</Speed>`)
	if err != nil {
		return fmt.Errorf("dlna Play: %w", err)
	}
	return nil
}

// Pause pauses playback on the renderer.
func (d *Device) Pause(ctx context.Context) error {
	_, err := d.soapCall(ctx, d.avTransportURL, avTransportURN, "Pause", `<InstanceID>0</InstanceID>`)
	if err != nil {
		return fmt.Errorf("dlna Pause: %w", err)
	}
	return nil
}

// Stop stops playback on the renderer.
func (d *Device) Stop(ctx context.Context) error {
	_, err := d.soapCall(ctx, d.avTransportURL, avTransportURN, "Stop", `<InstanceID>0</InstanceID>`)
	if err != nil {
		return fmt.Errorf("dlna Stop: %w", err)
	}
	return nil
}

// Seek jumps to pos using REL_TIME.
func (d *Device) Seek(ctx context.Context, pos time.Duration) error {
	if pos < 0 {
		pos = 0
	}
	body := fmt.Sprintf(
		`<InstanceID>0</InstanceID><Unit>REL_TIME</Unit><Target>%s</Target>`,
		FormatDLNADuration(pos),
	)
	_, err := d.soapCall(ctx, d.avTransportURL, avTransportURN, "Seek", body)
	if err != nil {
		return fmt.Errorf("dlna Seek: %w", err)
	}
	return nil
}

// SetVolume sets the master volume (0..100) on RenderingControl:1.
func (d *Device) SetVolume(ctx context.Context, percent int) error {
	if d.renderingControlURL == "" {
		return errors.New("device does not expose RenderingControl")
	}
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	body := fmt.Sprintf(`<InstanceID>0</InstanceID><Channel>Master</Channel><DesiredVolume>%d</DesiredVolume>`, percent)
	_, err := d.soapCall(ctx, d.renderingControlURL, renderControlURN, "SetVolume", body)
	if err != nil {
		return fmt.Errorf("dlna SetVolume: %w", err)
	}
	return nil
}

// GetVolume queries the current master volume (0..100) from RenderingControl:1.
func (d *Device) GetVolume(ctx context.Context) (int, error) {
	if d.renderingControlURL == "" {
		return 0, errors.New("device does not expose RenderingControl")
	}
	raw, err := d.soapCall(ctx, d.renderingControlURL, renderControlURN, "GetVolume", `<InstanceID>0</InstanceID><Channel>Master</Channel>`)
	if err != nil {
		return 0, fmt.Errorf("dlna GetVolume: %w", err)
	}
	valStr := extractXMLTagValue(raw, "CurrentVolume")
	v, err := strconv.Atoi(strings.TrimSpace(valStr))
	if err != nil {
		return 0, fmt.Errorf("parse volume %q: %w", valStr, err)
	}
	return v, nil
}

// Position queries current transport state, timeline position/duration, and volume.
func (d *Device) Position(ctx context.Context) (cast.PlaybackPosition, error) {
	var pos cast.PlaybackPosition
	tiRaw, err := d.soapCall(ctx, d.avTransportURL, avTransportURN, "GetTransportInfo", `<InstanceID>0</InstanceID>`)
	if err != nil {
		return pos, fmt.Errorf("dlna GetTransportInfo: %w", err)
	}
	pos.State = parseTransportState(extractXMLTagValue(tiRaw, "CurrentTransportState"))

	piRaw, err := d.soapCall(ctx, d.avTransportURL, avTransportURN, "GetPositionInfo", `<InstanceID>0</InstanceID>`)
	if err == nil {
		pos.Position = ParseDLNADuration(extractXMLTagValue(piRaw, "RelTime"))
		pos.Duration = ParseDLNADuration(extractXMLTagValue(piRaw, "TrackDuration"))
		pos.CurrentURI = extractXMLTagValue(piRaw, "TrackURI")
	}
	if d.renderingControlURL != "" {
		if vol, err := d.GetVolume(ctx); err == nil {
			pos.Volume = vol
		}
	}
	return pos, nil
}

// Close releases local resources (does not forcefully turn off the TV).
func (d *Device) Close() error {
	return nil
}

func (d *Device) soapCall(ctx context.Context, endpoint, serviceURN, action, innerXML string) (string, error) {
	if strings.TrimSpace(endpoint) == "" {
		return "", fmt.Errorf("missing SOAP endpoint for %s", action)
	}
	envelope := fmt.Sprintf(
		`<?xml version="1.0" encoding="utf-8"?>`+
			`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">`+
			`<s:Body><u:%s xmlns:u="%s">%s</u:%s></s:Body>`+
			`</s:Envelope>`,
		action, serviceURN, innerXML, action,
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(envelope))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPACTION", fmt.Sprintf(`"%s#%s"`, serviceURN, action))

	client := d.httpClient
	if client == nil {
		client = &http.Client{Timeout: 4 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("SOAP %s HTTP %d: %s", action, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return string(data), nil
}

// BuildDIDLLite creates UPnP DIDL-Lite metadata distinguishing audio-only and video items.
func BuildDIDLLite(item cast.MediaItem) string {
	mime := strings.TrimSpace(item.ContentType)
	isAudio := item.AudioOnly || strings.HasPrefix(strings.ToLower(mime), "audio/")
	upnpClass := "object.item.videoItem.movie"
	if isAudio {
		upnpClass = "object.item.audioItem.musicTrack"
		if mime == "" {
			mime = "audio/mpeg"
		}
	} else if mime == "" {
		mime = "video/mp4"
	}

	title := strings.TrimSpace(item.Title)
	if title == "" {
		title = "iutui stream"
	}

	var b strings.Builder
	b.WriteString(`<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/">`)
	b.WriteString(`<item id="0" parentID="-1" restricted="1">`)
	b.WriteString(`<dc:title>`)
	b.WriteString(xmlEscape(title))
	b.WriteString(`</dc:title>`)
	if artist := strings.TrimSpace(item.Artist); artist != "" {
		b.WriteString(`<upnp:artist>`)
		b.WriteString(xmlEscape(artist))
		b.WriteString(`</upnp:artist>`)
	}
	if art := strings.TrimSpace(item.ArtworkURL); art != "" {
		b.WriteString(`<upnp:albumArtURI>`)
		b.WriteString(xmlEscape(art))
		b.WriteString(`</upnp:albumArtURI>`)
	}
	b.WriteString(`<upnp:class>`)
	b.WriteString(upnpClass)
	b.WriteString(`</upnp:class>`)

	dlnaFlags := "DLNA.ORG_OP=00;DLNA.ORG_CI=1;DLNA.ORG_FLAGS=01700000000000000000000000000000"
	if item.Seekable {
		dlnaFlags = "DLNA.ORG_OP=01;DLNA.ORG_CI=0;DLNA.ORG_FLAGS=01700000000000000000000000000000"
	}
	protoInfo := fmt.Sprintf("http-get:*:%s:%s", mime, dlnaFlags)
	b.WriteString(`<res protocolInfo="`)
	b.WriteString(xmlEscape(protoInfo))
	b.WriteString(`"`)
	if item.Duration > 0 {
		b.WriteString(` duration="`)
		b.WriteString(FormatDLNADuration(item.Duration))
		b.WriteString(`"`)
	}
	b.WriteString(`>`)
	b.WriteString(xmlEscape(item.URL))
	b.WriteString(`</res></item></DIDL-Lite>`)
	return b.String()
}

// FormatDLNADuration formats a duration as HH:MM:SS for UPnP AVTransport.
func FormatDLNADuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalSec := int(d.Seconds())
	h := totalSec / 3600
	m := (totalSec % 3600) / 60
	s := totalSec % 60
	return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
}

// ParseDLNADuration parses HH:MM:SS (with optional fractional seconds) into time.Duration.
func ParseDLNADuration(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "NOT_IMPLEMENTED") {
		return 0
	}
	parts := strings.Split(raw, ":")
	if len(parts) != 3 {
		return 0
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	secFloat, err3 := strconv.ParseFloat(parts[2], 64)
	if err1 != nil || err2 != nil || err3 != nil || h < 0 || m < 0 || secFloat < 0 {
		return 0
	}
	total := float64(h*3600+m*60) + secFloat
	return time.Duration(total * float64(time.Second))
}

func parseTransportState(raw string) cast.TransportState {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "PLAYING":
		return cast.StatePlaying
	case "PAUSED_PLAYBACK", "PAUSED_RECORDING", "PAUSED":
		return cast.StatePaused
	case "TRANSITIONING":
		return cast.StateTransitioning
	case "NO_MEDIA_PRESENT":
		return cast.StateNoMedia
	default:
		return cast.StateStopped
	}
}

var soapXMLReplacer = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&quot;",
	"'", "&apos;",
)

func xmlEscape(s string) string {
	return soapXMLReplacer.Replace(s)
}

func extractXMLTagValue(raw, tag string) string {
	dec := xml.NewDecoder(strings.NewReader(raw))
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok && strings.EqualFold(se.Name.Local, tag) {
			var val string
			if err := dec.DecodeElement(&val, &se); err == nil {
				return strings.TrimSpace(val)
			}
			return ""
		}
	}
}
