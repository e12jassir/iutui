package player

import (
	"context"
	"sync"

	"github.com/e12jassir/iutui/internal/model"
)

// RouterEngine implements Engine and dynamically routes playback commands and
// status updates between a primary local Engine (mpv) and an optional active
// remote Engine (such as a DLNA or Chromecast device).
type RouterEngine struct {
	local Engine

	mu           sync.RWMutex
	remote       Engine
	remoteCancel context.CancelFunc
	subs         map[chan Status]struct{}
	closed       bool
}

// NewRouterEngine creates a RouterEngine initially targeting local.
func NewRouterEngine(local Engine) *RouterEngine {
	r := &RouterEngine{
		local: local,
		subs:  make(map[chan Status]struct{}),
	}
	if local != nil {
		ch := local.Subscribe(context.Background())
		go r.forwardLoop(context.Background(), ch, local, false)
	}
	return r
}

// Local returns the underlying primary local Engine.
func (r *RouterEngine) Local() Engine {
	return r.local
}

// IsRemote reports whether playback is currently routed to a remote Engine.
func (r *RouterEngine) IsRemote() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.remote != nil
}

// SetRemote switches active playback routing to remote. Passing nil returns to local.
func (r *RouterEngine) SetRemote(remote Engine) {
	r.mu.Lock()
	if r.remoteCancel != nil {
		r.remoteCancel()
		r.remoteCancel = nil
	}
	oldRemote := r.remote
	r.remote = remote
	var subCtx context.Context
	if remote != nil {
		subCtx, r.remoteCancel = context.WithCancel(context.Background())
	}
	r.mu.Unlock()

	if oldRemote != nil && oldRemote != remote {
		_ = oldRemote.Close()
	}
	if remote != nil {
		ch := remote.Subscribe(subCtx)
		go r.forwardLoop(subCtx, ch, remote, true)
		r.broadcast(remote.Status())
	} else if r.local != nil {
		r.broadcast(r.local.Status())
	}
}

func (r *RouterEngine) active() Engine {
	r.mu.RLock()
	rem := r.remote
	r.mu.RUnlock()
	if rem != nil {
		return rem
	}
	return r.local
}

func (r *RouterEngine) forwardLoop(ctx context.Context, ch <-chan Status, src Engine, isRemote bool) {
	for {
		select {
		case <-ctx.Done():
			return
		case st, ok := <-ch:
			if !ok {
				return
			}
			r.mu.RLock()
			match := (isRemote && r.remote == src) || (!isRemote && r.remote == nil)
			closed := r.closed
			r.mu.RUnlock()
			if closed {
				return
			}
			if match {
				r.broadcast(st)
			}
		}
	}
}

func (r *RouterEngine) broadcast(st Status) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for ch := range r.subs {
		select {
		case ch <- st:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- st:
			default:
			}
		}
	}
}

// Core Engine methods

func (r *RouterEngine) Play(ctx context.Context, v model.Video, mode string) error {
	return r.active().Play(ctx, v, mode)
}

func (r *RouterEngine) Enqueue(ctx context.Context, v model.Video) error {
	return r.active().Enqueue(ctx, v)
}

func (r *RouterEngine) TogglePause(ctx context.Context) error {
	return r.active().TogglePause(ctx)
}

func (r *RouterEngine) Next(ctx context.Context) error {
	return r.active().Next(ctx)
}

func (r *RouterEngine) Prev(ctx context.Context) error {
	return r.active().Prev(ctx)
}

func (r *RouterEngine) Seek(ctx context.Context, seconds int) error {
	return r.active().Seek(ctx, seconds)
}

func (r *RouterEngine) AddVolume(ctx context.Context, delta float64) error {
	return r.active().AddVolume(ctx, delta)
}

func (r *RouterEngine) Status() Status {
	if act := r.active(); act != nil {
		return act.Status()
	}
	return Status{}
}

func (r *RouterEngine) Subscribe(ctx context.Context) <-chan Status {
	ch := make(chan Status, 8)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		close(ch)
		return ch
	}
	r.subs[ch] = struct{}{}
	r.mu.Unlock()

	go func() {
		<-ctx.Done()
		r.mu.Lock()
		delete(r.subs, ch)
		r.mu.Unlock()
	}()
	return ch
}

func (r *RouterEngine) Close() error {
	r.mu.Lock()
	r.closed = true
	if r.remoteCancel != nil {
		r.remoteCancel()
		r.remoteCancel = nil
	}
	rem := r.remote
	r.remote = nil
	for ch := range r.subs {
		close(ch)
		delete(r.subs, ch)
	}
	r.mu.Unlock()

	var err error
	if rem != nil {
		err = rem.Close()
	}
	if r.local != nil {
		if lerr := r.local.Close(); err == nil {
			err = lerr
		}
	}
	return err
}

// Optional capability forwarding so internal/app assertions keep working seamlessly.

func (r *RouterEngine) Pause(ctx context.Context) error {
	if p, ok := r.active().(interface{ Pause(context.Context) error }); ok {
		return p.Pause(ctx)
	}
	return r.active().TogglePause(ctx)
}

func (r *RouterEngine) SetVolume(ctx context.Context, vol float64) error {
	if v, ok := r.active().(interface {
		SetVolume(context.Context, float64) error
	}); ok {
		return v.SetVolume(ctx, vol)
	}
	return nil
}

func (r *RouterEngine) PlayFrom(ctx context.Context, v model.Video, mode string, startPos float64) error {
	if p, ok := r.active().(interface {
		PlayFrom(context.Context, model.Video, string, float64) error
	}); ok {
		return p.PlayFrom(ctx, v, mode, startPos)
	}
	return r.active().Play(ctx, v, mode)
}

func (r *RouterEngine) ToggleVideoMode(ctx context.Context) (bool, error) {
	if t, ok := r.active().(interface {
		ToggleVideoMode(context.Context) (bool, error)
	}); ok {
		return t.ToggleVideoMode(ctx)
	}
	return false, nil
}

func (r *RouterEngine) ToggleMute(ctx context.Context) (bool, error) {
	if t, ok := r.active().(interface {
		ToggleMute(context.Context) (bool, error)
	}); ok {
		return t.ToggleMute(ctx)
	}
	return false, nil
}

func (r *RouterEngine) SeekAbsolute(ctx context.Context, pos float64) error {
	if s, ok := r.active().(interface {
		SeekAbsolute(context.Context, float64) error
	}); ok {
		return s.SeekAbsolute(ctx, pos)
	}
	cur := r.Status().TimePos
	return r.active().Seek(ctx, int(pos-cur))
}

func (r *RouterEngine) Playlist(ctx context.Context) ([]PlaylistItem, error) {
	if p, ok := r.active().(interface {
		Playlist(context.Context) ([]PlaylistItem, error)
	}); ok {
		return p.Playlist(ctx)
	}
	return nil, nil
}

func (r *RouterEngine) PlayPlaylistIndex(ctx context.Context, index int) error {
	if p, ok := r.active().(interface {
		PlayPlaylistIndex(context.Context, int) error
	}); ok {
		return p.PlayPlaylistIndex(ctx, index)
	}
	return nil
}

func (r *RouterEngine) RemovePlaylistIndex(ctx context.Context, index int) error {
	if p, ok := r.active().(interface {
		RemovePlaylistIndex(context.Context, int) error
	}); ok {
		return p.RemovePlaylistIndex(ctx, index)
	}
	return nil
}

func (r *RouterEngine) ClearPlaylist(ctx context.Context) error {
	if p, ok := r.active().(interface{ ClearPlaylist(context.Context) error }); ok {
		return p.ClearPlaylist(ctx)
	}
	return nil
}

func (r *RouterEngine) MovePlaylistIndex(ctx context.Context, fromIdx, toIdx int) error {
	if p, ok := r.active().(interface {
		MovePlaylistIndex(context.Context, int, int) error
	}); ok {
		return p.MovePlaylistIndex(ctx, fromIdx, toIdx)
	}
	return nil
}

func (r *RouterEngine) ShufflePlaylist(ctx context.Context) error {
	if p, ok := r.active().(interface{ ShufflePlaylist(context.Context) error }); ok {
		return p.ShufflePlaylist(ctx)
	}
	return nil
}

func (r *RouterEngine) EnqueueNext(ctx context.Context, v model.Video) error {
	if p, ok := r.active().(interface {
		EnqueueNext(context.Context, model.Video) error
	}); ok {
		return p.EnqueueNext(ctx, v)
	}
	return r.active().Enqueue(ctx, v)
}

func (r *RouterEngine) EnqueueBatch(ctx context.Context, videos []model.Video) error {
	if p, ok := r.active().(interface {
		EnqueueBatch(context.Context, []model.Video) error
	}); ok {
		return p.EnqueueBatch(ctx, videos)
	}
	for _, v := range videos {
		if err := r.active().Enqueue(ctx, v); err != nil {
			return err
		}
	}
	return nil
}

func (r *RouterEngine) SetAutoplay(enabled bool) {
	if a, ok := r.local.(interface{ SetAutoplay(bool) }); ok {
		a.SetAutoplay(enabled)
	}
}

func (r *RouterEngine) SetAutoplayFallback(ids []string) {
	if a, ok := r.local.(interface{ SetAutoplayFallback([]string) }); ok {
		a.SetAutoplayFallback(ids)
	}
}

func (r *RouterEngine) SetRadioTaste(tp TasteProfile) {
	if a, ok := r.local.(interface{ SetRadioTaste(TasteProfile) }); ok {
		a.SetRadioTaste(tp)
	}
}

func (r *RouterEngine) RecordFastSkip(v model.Video) {
	if a, ok := r.local.(interface{ RecordFastSkip(model.Video) }); ok {
		a.RecordFastSkip(v)
	}
}

func (r *RouterEngine) RecordCompletedTrack(v model.Video) {
	if a, ok := r.local.(interface{ RecordCompletedTrack(model.Video) }); ok {
		a.RecordCompletedTrack(v)
	}
}

func (r *RouterEngine) SetQuality(ctx context.Context, quality int) {
	if q, ok := r.local.(interface{ SetQuality(context.Context, int) }); ok {
		q.SetQuality(ctx, quality)
	}
	r.mu.RLock()
	rem := r.remote
	r.mu.RUnlock()
	if rem != nil {
		if q, ok := rem.(interface{ SetQuality(context.Context, int) }); ok {
			q.SetQuality(ctx, quality)
		}
	}
}

func (r *RouterEngine) SetPlaybackProfile(ctx context.Context, quality int, audioOnly bool) error {
	var err error
	if q, ok := r.local.(interface {
		SetPlaybackProfile(context.Context, int, bool) error
	}); ok {
		err = q.SetPlaybackProfile(ctx, quality, audioOnly)
	}
	r.mu.RLock()
	rem := r.remote
	r.mu.RUnlock()
	if rem != nil {
		if q, ok := rem.(interface {
			SetPlaybackProfile(context.Context, int, bool) error
		}); ok {
			return q.SetPlaybackProfile(ctx, quality, audioOnly)
		}
	}
	return err
}

func (r *RouterEngine) LocalFile(videoID string) string {
	if l, ok := r.local.(interface{ LocalFile(string) string }); ok {
		return l.LocalFile(videoID)
	}
	return ""
}

func (r *RouterEngine) SetSpeed(ctx context.Context, speed float64) error {
	if s, ok := r.active().(interface {
		SetSpeed(context.Context, float64) error
	}); ok {
		return s.SetSpeed(ctx, speed)
	}
	return nil
}

func (r *RouterEngine) ToggleLoop(ctx context.Context) (bool, error) {
	if l, ok := r.active().(interface {
		ToggleLoop(context.Context) (bool, error)
	}); ok {
		return l.ToggleLoop(ctx)
	}
	return false, nil
}

func (r *RouterEngine) SetSponsorBlock(enabled bool) {
	if s, ok := r.local.(interface{ SetSponsorBlock(bool) }); ok {
		s.SetSponsorBlock(enabled)
	}
}

func (r *RouterEngine) SponsorBlockEnabled() bool {
	if s, ok := r.local.(interface{ SponsorBlockEnabled() bool }); ok {
		return s.SponsorBlockEnabled()
	}
	return false
}

func (r *RouterEngine) Prefetch(ctx context.Context, v model.Video) {
	if p, ok := r.local.(interface {
		Prefetch(context.Context, model.Video)
	}); ok {
		p.Prefetch(ctx, v)
	}
}

func (r *RouterEngine) SetAudioProfile(ctx context.Context, profile string) error {
	if a, ok := r.local.(interface {
		SetAudioProfile(context.Context, string) error
	}); ok {
		return a.SetAudioProfile(ctx, profile)
	}
	return nil
}

func (r *RouterEngine) SetCookieJar(path string) {
	if c, ok := r.local.(interface{ SetCookieJar(string) }); ok {
		c.SetCookieJar(path)
	}
}

func (r *RouterEngine) Chapters(ctx context.Context) ([]Chapter, error) {
	if c, ok := r.active().(interface {
		Chapters(context.Context) ([]Chapter, error)
	}); ok {
		return c.Chapters(ctx)
	}
	return nil, nil
}
