package dlna

import (
	"bufio"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/e12jassir/iutui/internal/cast"
	castserver "github.com/e12jassir/iutui/internal/cast/server"
)

const (
	ssdpMulticastAddr = "239.255.255.250:1900"
	avTransportURN    = "urn:schemas-upnp-org:service:AVTransport:1"
	renderControlURN  = "urn:schemas-upnp-org:service:RenderingControl:1"
	mediaRendererURN  = "urn:schemas-upnp-org:device:MediaRenderer:1"
)

// Discoverer finds DLNA/UPnP MediaRenderer devices on the local network via SSDP.
type Discoverer struct {
	httpClient *http.Client
}

// NewDiscoverer creates a DLNA Discoverer with sensible timeouts.
func NewDiscoverer() *Discoverer {
	return &Discoverer{
		httpClient: &http.Client{Timeout: 3 * time.Second},
	}
}

type upnpRootXML struct {
	URLBase string        `xml:"URLBase"`
	Device  upnpDeviceXML `xml:"device"`
}

type upnpDeviceXML struct {
	DeviceType   string          `xml:"deviceType"`
	FriendlyName string          `xml:"friendlyName"`
	Manufacturer string          `xml:"manufacturer"`
	ModelName    string          `xml:"modelName"`
	UDN          string          `xml:"UDN"`
	Services     []upnpService   `xml:"serviceList>service"`
	Devices      []upnpDeviceXML `xml:"deviceList>device"`
}

type upnpService struct {
	ServiceType string `xml:"serviceType"`
	ControlURL  string `xml:"controlURL"`
}

type parsedDevice struct {
	Info                cast.DeviceInfo
	AVTransportURL      string
	RenderingControlURL string
}

// Discover scans the local network for DLNA AVTransport renderers.
func (d *Discoverer) Discover(ctx context.Context, timeout time.Duration) ([]cast.DeviceInfo, error) {
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
	}
	locations, err := ssdpSearch(ctx, timeout)
	if err != nil {
		return nil, err
	}

	var out []cast.DeviceInfo
	seenID := make(map[string]bool)
	for _, loc := range locations {
		pd, err := d.fetchDescription(ctx, loc)
		if err != nil || pd.AVTransportURL == "" {
			continue
		}
		if seenID[pd.Info.ID] {
			continue
		}
		seenID[pd.Info.ID] = true
		out = append(out, pd.Info)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Host < out[j].Host
	})
	return out, nil
}

// Connect resolves the UPnP control URLs for info and returns an active DLNA Device.
func (d *Discoverer) Connect(ctx context.Context, info cast.DeviceInfo) (cast.Device, error) {
	if strings.TrimSpace(info.Location) == "" {
		return nil, errors.New("dlna device info missing location URL")
	}
	pd, err := d.fetchDescription(ctx, info.Location)
	if err != nil {
		return nil, err
	}
	if pd.AVTransportURL == "" {
		return nil, fmt.Errorf("device %q does not expose AVTransport:1", pd.Info.Name)
	}
	return &Device{
		info:                pd.Info,
		avTransportURL:      pd.AVTransportURL,
		renderingControlURL: pd.RenderingControlURL,
		// SetAVTransportURI blocks on Samsung while the TV tears down any previous
		// decoder and probes our HTTP stream server, easily taking 4-8 seconds.
		httpClient: &http.Client{Timeout: 25 * time.Second},
	}, nil
}

func (d *Discoverer) fetchDescription(ctx context.Context, location string) (parsedDevice, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return parsedDevice{}, err
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return parsedDevice{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parsedDevice{}, fmt.Errorf("upnp description HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return parsedDevice{}, err
	}
	return ParseDeviceDescription(location, body)
}

// ParseDeviceDescription parses a UPnP device XML document and extracts control URLs.
func ParseDeviceDescription(location string, data []byte) (parsedDevice, error) {
	var root upnpRootXML
	if err := xml.Unmarshal(data, &root); err != nil {
		return parsedDevice{}, fmt.Errorf("parse upnp xml: %w", err)
	}
	baseStr := strings.TrimSpace(root.URLBase)
	if baseStr == "" {
		baseStr = location
	}
	baseURL, err := url.Parse(baseStr)
	if err != nil {
		return parsedDevice{}, fmt.Errorf("parse base URL %q: %w", baseStr, err)
	}

	var avURL, rcURL string
	var walk func(dev upnpDeviceXML)
	walk = func(dev upnpDeviceXML) {
		for _, svc := range dev.Services {
			st := strings.TrimSpace(svc.ServiceType)
			cu := strings.TrimSpace(svc.ControlURL)
			if cu == "" {
				continue
			}
			resolved := resolveControlURL(baseURL, cu)
			if avURL == "" && strings.EqualFold(st, avTransportURN) {
				avURL = resolved
			}
			if rcURL == "" && strings.EqualFold(st, renderControlURN) {
				rcURL = resolved
			}
		}
		for _, child := range dev.Devices {
			walk(child)
		}
	}
	walk(root.Device)

	name := strings.TrimSpace(root.Device.FriendlyName)
	if name == "" {
		name = baseURL.Hostname()
	}
	id := strings.TrimSpace(root.Device.UDN)
	if id == "" {
		id = location
	}
	return parsedDevice{
		Info: cast.DeviceInfo{
			ID:           id,
			Name:         name,
			Manufacturer: strings.TrimSpace(root.Device.Manufacturer),
			Model:        strings.TrimSpace(root.Device.ModelName),
			Host:         baseURL.Hostname(),
			Location:     location,
			Protocol:     cast.ProtocolDLNA,
		},
		AVTransportURL:      avURL,
		RenderingControlURL: rcURL,
	}, nil
}

func resolveControlURL(base *url.URL, raw string) string {
	ref, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return base.ResolveReference(ref).String()
}

func ssdpSearch(ctx context.Context, timeout time.Duration) ([]string, error) {
	lanIP, _ := castserver.LocalIPForTarget("")
	var localAddr *net.UDPAddr
	if lanIP != "" {
		localAddr = &net.UDPAddr{IP: net.ParseIP(lanIP), Port: 0}
	}
	conn, err := net.ListenUDP("udp4", localAddr)
	if err != nil {
		// Fall back to wildcard bind if binding the specific LAN IP fails.
		conn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
		if err != nil {
			return nil, fmt.Errorf("ssdp listen udp: %w", err)
		}
	}
	defer func() { _ = conn.Close() }()

	dst, err := net.ResolveUDPAddr("udp4", ssdpMulticastAddr)
	if err != nil {
		return nil, err
	}

	sendBurst := func() {
		for _, st := range []string{avTransportURN, mediaRendererURN} {
			payload := fmt.Sprintf(
				"M-SEARCH * HTTP/1.1\r\nHOST: %s\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: %s\r\n\r\n",
				ssdpMulticastAddr, st,
			)
			_, _ = conn.WriteToUDP([]byte(payload), dst)
		}
	}
	sendBurst()

	hardDeadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(hardDeadline) {
		hardDeadline = ctxDeadline
	}

	seen := make(map[string]bool)
	var locations []string
	buf := make([]byte, 4096)
	sentRetry := false
	startTime := time.Now()
	const quietWindow = 320 * time.Millisecond

	for ctx.Err() == nil {
		now := time.Now()
		if !now.Before(hardDeadline) {
			break
		}
		stepDeadline := hardDeadline
		if len(locations) > 0 {
			if q := now.Add(quietWindow); q.Before(stepDeadline) {
				stepDeadline = q
			}
		} else if !sentRetry {
			if retryAt := startTime.Add(220 * time.Millisecond); now.Before(retryAt) && retryAt.Before(stepDeadline) {
				stepDeadline = retryAt
			}
		}
		_ = conn.SetReadDeadline(stepDeadline)
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				if len(locations) > 0 {
					// At least one DLNA device responded and no new device arrived within quietWindow.
					break
				}
				if !sentRetry && time.Now().Before(hardDeadline) {
					sentRetry = true
					sendBurst()
					continue
				}
			}
			break
		}
		loc := extractSSDPHeader(string(buf[:n]), "LOCATION")
		if loc != "" && !seen[loc] {
			seen[loc] = true
			locations = append(locations, loc)
		}
	}
	sort.Strings(locations)
	return locations, nil
}

func extractSSDPHeader(raw, header string) string {
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := scanner.Text()
		idx := strings.IndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(line[:idx]), header) {
			return strings.TrimSpace(line[idx+1:])
		}
	}
	return ""
}
