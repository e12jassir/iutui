package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/e12jassir/iutui/internal/model"
)

const playlistsFileName = "playlists.json"

// UserPlaylist represents a persistent user-curated playlist stored locally in playlists.json.
type UserPlaylist struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	Videos    []model.Video `json:"videos"`
	UpdatedAt time.Time     `json:"updated_at"`
}

// PlaylistStore manages persistent local playlists in $XDG_STATE_HOME/iutui/playlists.json.
type PlaylistStore struct {
	StateDir string
	mu       sync.Mutex
	loaded   bool
	items    []UserPlaylist
	seq      int64
}

// NewPlaylistStore constructs a PlaylistStore rooted at stateDir.
func NewPlaylistStore(stateDir string) *PlaylistStore {
	return &PlaylistStore{StateDir: stateDir}
}

func (ps *PlaylistStore) path() string {
	if ps == nil || strings.TrimSpace(ps.StateDir) == "" {
		return ""
	}
	return filepath.Join(ps.StateDir, playlistsFileName)
}

func (ps *PlaylistStore) lockPath() string {
	p := ps.path()
	if p == "" {
		return ""
	}
	return p + ".lock"
}

func (ps *PlaylistStore) reloadFromDiskLocked() error {
	p := ps.path()
	if p == "" {
		ps.loaded = true
		return nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			ps.items = nil
			ps.loaded = true
			return nil
		}
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		ps.items = nil
		ps.loaded = true
		return nil
	}
	var items []UserPlaylist
	if err := json.Unmarshal(raw, &items); err != nil {
		return err
	}
	ps.items = items
	ps.loaded = true
	return nil
}

func (ps *PlaylistStore) persistLocked() error {
	p := ps.path()
	if p == "" {
		return nil
	}
	data, err := json.MarshalIndent(ps.items, "", "  ")
	if err != nil {
		return err
	}
	return writeBytesAtomic(p, data)
}

func cloneUserPlaylist(pl UserPlaylist) UserPlaylist {
	if len(pl.Videos) > 0 {
		pl.Videos = append([]model.Video(nil), pl.Videos...)
	}
	return pl
}

// List returns all local playlists ordered as stored.
func (ps *PlaylistStore) List() ([]UserPlaylist, error) {
	if ps == nil {
		return nil, nil
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if err := ps.reloadFromDiskLocked(); err != nil {
		return nil, err
	}
	out := make([]UserPlaylist, len(ps.items))
	for i, pl := range ps.items {
		out[i] = cloneUserPlaylist(pl)
	}
	return out, nil
}

// Get returns a single local playlist by ID.
func (ps *PlaylistStore) Get(id string) (UserPlaylist, bool, error) {
	if ps == nil {
		return UserPlaylist{}, false, nil
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if err := ps.reloadFromDiskLocked(); err != nil {
		return UserPlaylist{}, false, err
	}
	for _, pl := range ps.items {
		if pl.ID == id {
			return cloneUserPlaylist(pl), true, nil
		}
	}
	return UserPlaylist{}, false, nil
}

// Create creates a new local playlist with name and persists it.
func (ps *PlaylistStore) Create(name string) (UserPlaylist, error) {
	if ps == nil {
		return UserPlaylist{}, errors.New("playlist store is nil")
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return UserPlaylist{}, errors.New("playlist name is required")
	}

	ps.mu.Lock()
	defer ps.mu.Unlock()

	var created UserPlaylist
	err := withFileLock(ps.lockPath(), func() error {
		if err := ps.reloadFromDiskLocked(); err != nil {
			return err
		}
		ps.seq++
		pl := UserPlaylist{
			ID:        fmt.Sprintf("pl-%d-%d", time.Now().UTC().UnixNano(), ps.seq),
			Name:      trimmed,
			UpdatedAt: time.Now().UTC(),
		}
		ps.items = append([]UserPlaylist{pl}, ps.items...)
		if err := ps.persistLocked(); err != nil {
			return err
		}
		created = cloneUserPlaylist(pl)
		return nil
	})
	return created, err
}

// Delete removes the local playlist identified by id.
func (ps *PlaylistStore) Delete(id string) error {
	if ps == nil {
		return nil
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()

	return withFileLock(ps.lockPath(), func() error {
		if err := ps.reloadFromDiskLocked(); err != nil {
			return err
		}
		filtered := make([]UserPlaylist, 0, len(ps.items))
		removed := false
		for _, pl := range ps.items {
			if pl.ID == id {
				removed = true
				continue
			}
			filtered = append(filtered, pl)
		}
		if !removed {
			return nil
		}
		ps.items = filtered
		return ps.persistLocked()
	})
}

// ToggleVideo adds v to playlistID if absent or removes it if present, returning added=true when added.
func (ps *PlaylistStore) ToggleVideo(playlistID string, v model.Video) (bool, error) {
	if ps == nil {
		return false, errors.New("playlist store is nil")
	}
	vid := strings.TrimSpace(v.ID)
	if vid == "" {
		return false, errors.New("video id is empty")
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()

	var added bool
	err := withFileLock(ps.lockPath(), func() error {
		if err := ps.reloadFromDiskLocked(); err != nil {
			return err
		}
		for idx := range ps.items {
			if ps.items[idx].ID != playlistID {
				continue
			}
			found := -1
			for vi, item := range ps.items[idx].Videos {
				if item.ID == vid {
					found = vi
					break
				}
			}
			if found >= 0 {
				ps.items[idx].Videos = append(ps.items[idx].Videos[:found], ps.items[idx].Videos[found+1:]...)
				ps.items[idx].UpdatedAt = time.Now().UTC()
				added = false
				return ps.persistLocked()
			}
			ps.items[idx].Videos = append(ps.items[idx].Videos, v)
			ps.items[idx].UpdatedAt = time.Now().UTC()
			added = true
			return ps.persistLocked()
		}
		return fmt.Errorf("playlist %q not found", playlistID)
	})
	return added, err
}

// RemoveVideo removes videoID from playlistID if present.
func (ps *PlaylistStore) RemoveVideo(playlistID, videoID string) error {
	if ps == nil {
		return nil
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()

	return withFileLock(ps.lockPath(), func() error {
		if err := ps.reloadFromDiskLocked(); err != nil {
			return err
		}
		for idx := range ps.items {
			if ps.items[idx].ID != playlistID {
				continue
			}
			out := make([]model.Video, 0, len(ps.items[idx].Videos))
			changed := false
			for _, item := range ps.items[idx].Videos {
				if item.ID == videoID {
					changed = true
					continue
				}
				out = append(out, item)
			}
			if !changed {
				return nil
			}
			ps.items[idx].Videos = out
			ps.items[idx].UpdatedAt = time.Now().UTC()
			return ps.persistLocked()
		}
		return nil
	})
}

// ExportM3U exports playlistID as an Extended M3U playlist file compatible with mpv/VLC.
func (ps *PlaylistStore) ExportM3U(playlistID, destPath string) error {
	if ps == nil {
		return errors.New("playlist store is nil")
	}
	dest := strings.TrimSpace(destPath)
	if dest == "" {
		return errors.New("destination path is required")
	}
	pl, ok, err := ps.Get(playlistID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("playlist %q not found", playlistID)
	}

	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	b.WriteString("#PLAYLIST:")
	b.WriteString(strings.ReplaceAll(strings.TrimSpace(pl.Name), "\n", " "))
	b.WriteByte('\n')
	for _, v := range pl.Videos {
		vid := strings.TrimSpace(v.ID)
		if vid == "" {
			continue
		}
		title := strings.ReplaceAll(strings.TrimSpace(v.Title), "\n", " ")
		if title == "" {
			title = vid
		}
		ch := strings.ReplaceAll(strings.TrimSpace(v.Channel), "\n", " ")
		label := title
		if ch != "" {
			label = ch + " - " + title
		}
		b.WriteString("#EXTINF:-1,")
		b.WriteString(label)
		b.WriteByte('\n')
		url, _, _ := model.BuildTargetURL(vid, false)
		b.WriteString(url)
		b.WriteByte('\n')
	}
	return writeBytesAtomic(dest, []byte(b.String()))
}
