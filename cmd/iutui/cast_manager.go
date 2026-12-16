package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/e12jassir/iutui/internal/cast"
	"github.com/e12jassir/iutui/internal/cast/dlna"
	castserver "github.com/e12jassir/iutui/internal/cast/server"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/player"
)

type runtimeCastManager struct {
	router     *player.RouterEngine
	local      *player.IPCClient
	discoverer cast.Discoverer

	mu     sync.Mutex
	srv    *castserver.Server
	active *cast.DeviceInfo
}

func newRuntimeCastManager(router *player.RouterEngine, local *player.IPCClient) *runtimeCastManager {
	return &runtimeCastManager{
		router:     router,
		local:      local,
		discoverer: dlna.NewDiscoverer(),
	}
}

func (m *runtimeCastManager) Discover(ctx context.Context) ([]cast.DeviceInfo, error) {
	return m.discoverer.Discover(ctx, 2500*time.Millisecond)
}

func (m *runtimeCastManager) Connect(ctx context.Context, dev cast.DeviceInfo, handoff *model.Video, mode string, startPos float64) error {
	m.mu.Lock()
	if m.srv == nil {
		srv, err := castserver.New("ffmpeg")
		if err != nil {
			m.mu.Unlock()
			return fmt.Errorf("start local cast server: %w", err)
		}
		m.srv = srv
	}
	srv := m.srv
	m.mu.Unlock()

	remoteDev, err := m.discoverer.Connect(ctx, dev)
	if err != nil {
		return err
	}

	// Pause local mpv cleanly before handing playback over to the TV.
	if m.local != nil && m.local.Status().IsRunning {
		_ = m.local.Pause(ctx)
	}

	var resolver cast.StreamSource
	if m.local != nil {
		resolver = m.local.Resolver()
	}
	castEng := cast.NewEngine(remoteDev, srv, resolver)

	if handoff != nil && (handoff.ID != "" || handoff.LocalPath != "") {
		if err := castEng.PlayFrom(ctx, *handoff, mode, startPos); err != nil {
			_ = castEng.Close()
			return err
		}
	}

	m.router.SetRemote(castEng)
	m.mu.Lock()
	devCopy := dev
	m.active = &devCopy
	m.mu.Unlock()
	return nil
}

func (m *runtimeCastManager) Disconnect(_ context.Context) error {
	m.router.SetRemote(nil)
	m.mu.Lock()
	m.active = nil
	m.mu.Unlock()
	return nil
}

func (m *runtimeCastManager) ActiveDevice() *cast.DeviceInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active == nil {
		return nil
	}
	cp := *m.active
	return &cp
}

func (m *runtimeCastManager) Close() error {
	m.mu.Lock()
	srv := m.srv
	m.srv = nil
	m.active = nil
	m.mu.Unlock()
	if srv != nil {
		return srv.Close()
	}
	return nil
}
