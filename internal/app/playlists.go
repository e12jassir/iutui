package app

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/catalog"
	"github.com/e12jassir/iutui/internal/i18n"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/store"
)

const localPlaylistPrefix = "localpl:"

type playlistCatalog interface {
	PlaylistVideos(ctx context.Context, playlistID, lang string) (catalog.PlaylistPage, error)
}

type playlistContinuer interface {
	PlaylistContinue(ctx context.Context, continuation, lang string) (catalog.PlaylistPage, error)
}

// PlaylistLoadedMsg delivers tracks for a YouTube or local playlist view.
type PlaylistLoadedMsg struct {
	Seq          uint64
	ID           string
	Title        string
	IsLocal      bool
	Videos       []model.Video
	Continuation string
	Err          error
}

// PlaylistMoreDoneMsg delivers the next page of YouTube playlist tracks.
type PlaylistMoreDoneMsg struct {
	Seq          uint64
	ID           string
	Videos       []model.Video
	Continuation string
	Err          error
}

// IsLocalPlaylistID reports whether id refers to a user-curated local playlist card.
func IsLocalPlaylistID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), localPlaylistPrefix)
}

func stripLocalPlaylistID(id string) string {
	return strings.TrimPrefix(strings.TrimSpace(id), localPlaylistPrefix)
}

func (s *State) buildPlaylistsFeed() []model.Video {
	var pls []model.Video
	vs := s.Catalog().Views
	if s.Deps.Playlists != nil {
		if localLists, err := s.Deps.Playlists.List(); err == nil {
			for _, pl := range localLists {
				thumb := ""
				if len(pl.Videos) > 0 {
					thumb = pl.Videos[0].ID
				}
				pls = append(pls, model.Video{
					ID:        localPlaylistPrefix + pl.ID,
					Title:     pl.Name,
					Channel:   vs.PlaylistLocalTag,
					Duration:  i18n.Format(vs.PlaylistCountFmt, map[string]string{"n": strconvItoa(len(pl.Videos))}),
					Views:     "Playlist",
					Thumbnail: thumb,
				})
			}
		}
	}
	seen := make(map[string]bool, len(pls))
	for _, p := range pls {
		seen[p.ID] = true
	}
	for _, v := range s.Feeds[model.TabHome] {
		if seen[v.ID] {
			continue
		}
		if model.IsPlaylistID(v.ID) || strings.Contains(strings.ToLower(v.Title), "mix") || strings.Contains(strings.ToLower(v.Title), "playlist") {
			seen[v.ID] = true
			pls = append(pls, v)
		}
	}
	return pls
}

// OpenPlaylist opens ViewPlaylist for a local playlist card or YouTube playlist ID.
func (s *State) OpenPlaylist(v model.Video) (*State, tea.Cmd) {
	defer s.syncMouseSnapshot()
	if s.View != ViewPlaylist {
		s.PrevView = s.View
	}
	s.View = ViewPlaylist
	s.Focus = FocusMain
	s.PlaylistID = strings.TrimSpace(v.ID)
	s.PlaylistTitle = strings.TrimSpace(v.Title)
	if s.PlaylistTitle == "" {
		s.PlaylistTitle = s.PlaylistID
	}
	s.PlaylistVideos = nil
	s.PlaylistIdx = 0
	s.PlaylistScroll = 0
	s.PlaylistContinuation = ""
	s.PlaylistMoreLoading = false

	if IsLocalPlaylistID(s.PlaylistID) {
		s.PlaylistIsLocal = true
		s.PlaylistPending = false
		if s.Deps.Playlists != nil {
			if pl, ok, err := s.Deps.Playlists.Get(stripLocalPlaylistID(s.PlaylistID)); err == nil && ok {
				s.PlaylistTitle = pl.Name
				s.PlaylistVideos = pl.Videos
				s.prefetchTop(pl.Videos, 4)
			}
		}
		return s, s.enrichVisibleMetadataCmd(s.PlaylistVideos, 0)
	}

	s.PlaylistIsLocal = false
	pc, ok := s.Deps.Catalog.(playlistCatalog)
	if !ok {
		s.PlaylistPending = false
		return s, s.toastCmd(s.Catalog().App.ToastPlaylistUnavail)
	}
	if s.playlistCancel != nil {
		s.playlistCancel()
	}
	s.playlistSeq++
	seq := s.playlistSeq
	s.PlaylistPending = true
	pid := s.PlaylistID
	lang := s.Lang
	ctx, cancel := context.WithTimeout(s.appCtx, channelTimeout)
	s.playlistCancel = cancel

	cmd := func() tea.Msg {
		defer cancel()
		page, err := pc.PlaylistVideos(ctx, pid, lang)
		return PlaylistLoadedMsg{
			Seq:          seq,
			ID:           pid,
			Title:        page.Title,
			Videos:       page.Videos,
			Continuation: page.Continuation,
			Err:          err,
		}
	}
	return s, tea.Batch(cmd, s.ensureAnimTick())
}

// LoadMorePlaylist fetches the next page of YouTube playlist tracks.
func (s *State) LoadMorePlaylist() (*State, tea.Cmd) {
	if s.View != ViewPlaylist || s.PlaylistIsLocal || s.PlaylistPending || s.PlaylistMoreLoading {
		return s, nil
	}
	tok := strings.TrimSpace(s.PlaylistContinuation)
	if tok == "" {
		return s, s.toastCmd(s.Catalog().App.ToastNoMoreResults)
	}
	pc, ok := s.Deps.Catalog.(playlistContinuer)
	if !ok {
		return s, s.toastCmd(s.Catalog().App.ToastNoMoreResults)
	}
	s.playlistMoreSeq++
	seq := s.playlistMoreSeq
	s.PlaylistMoreLoading = true
	pid := s.PlaylistID
	lang := s.Lang
	ctx, cancel := context.WithTimeout(s.appCtx, channelTimeout)

	cmd := func() tea.Msg {
		defer cancel()
		page, err := pc.PlaylistContinue(ctx, tok, lang)
		return PlaylistMoreDoneMsg{
			Seq:          seq,
			ID:           pid,
			Videos:       page.Videos,
			Continuation: page.Continuation,
			Err:          err,
		}
	}
	return s, tea.Batch(cmd, s.ensureAnimTick())
}

func (s *State) maybeAutoLoadMorePlaylist() tea.Cmd {
	if s.View != ViewPlaylist || s.PlaylistIsLocal || s.PlaylistPending || s.PlaylistMoreLoading || strings.TrimSpace(s.PlaylistContinuation) == "" {
		return nil
	}
	if len(s.PlaylistVideos) > 0 && s.PlaylistIdx >= len(s.PlaylistVideos)-3 {
		_, cmd := s.LoadMorePlaylist()
		return cmd
	}
	return nil
}

// PlayPlaylistTrack plays the highlighted track in ViewPlaylist and queues following tracks.
func (s *State) PlayPlaylistTrack(mode string) (*State, tea.Cmd) {
	if s.View != ViewPlaylist || len(s.PlaylistVideos) == 0 {
		return s, nil
	}
	idx := s.PlaylistIdx
	if idx < 0 || idx >= len(s.PlaylistVideos) {
		idx = 0
	}
	selected := s.PlaylistVideos[idx]
	next, playCmd := s.playVideo(selected, mode)
	var cmds []tea.Cmd
	if playCmd != nil {
		cmds = append(cmds, playCmd)
	}
	if s.Deps.Engine != nil && idx+1 < len(s.PlaylistVideos) {
		rest := append([]model.Video(nil), s.PlaylistVideos[idx+1:min(len(s.PlaylistVideos), idx+16)]...)
		for _, item := range rest {
			next.Queue = append(next.Queue, item)
		}
		eng := s.Deps.Engine
		ctx := s.appCtx
		cmds = append(cmds, func() tea.Msg {
			for _, item := range rest {
				if ctx.Err() != nil {
					break
				}
				_ = eng.Enqueue(ctx, item)
			}
			return nil
		})
	}
	return next, tea.Batch(cmds...)
}

// OpenPlaylistModal opens the Add-to-Playlist modal for the selected or active video.
func (s *State) OpenPlaylistModal() (*State, tea.Cmd) {
	defer s.syncMouseSnapshot()
	if s.Deps.Playlists == nil {
		return s, s.toastCmd(s.Catalog().App.ToastPlaylistUnavail)
	}
	v, ok := s.SelectedVideo()
	if !ok || strings.TrimSpace(v.ID) == "" || IsLocalPlaylistID(v.ID) || model.IsPlaylistID(v.ID) {
		if strings.TrimSpace(s.CurrentPlaying.ID) != "" {
			v = s.CurrentPlaying
		} else {
			return s, s.toastCmd(s.Catalog().App.ToastPlaylistUnavail)
		}
	}
	lists, err := s.Deps.Playlists.List()
	if err != nil {
		return s, s.toastCmd(err.Error())
	}
	s.PlaylistModalTarget = v
	s.PlaylistModalItems = lists
	s.PlaylistModalIdx = 0
	s.PlaylistNewName = ""
	s.OpenExclusiveModal(ModalPlaylist)
	return s, nil
}

// DeleteSelectedLocalPlaylist removes the highlighted local playlist in TabPlaylists.
func (s *State) DeleteSelectedLocalPlaylist() (*State, tea.Cmd) {
	if s.View != ViewHome || s.ActiveTab != model.TabPlaylists || s.Deps.Playlists == nil {
		return s, nil
	}
	v, ok := s.SelectedVideo()
	if !ok || !IsLocalPlaylistID(v.ID) {
		return s, nil
	}
	if err := s.Deps.Playlists.Delete(stripLocalPlaylistID(v.ID)); err != nil {
		return s, s.toastCmd(err.Error())
	}
	s.Feeds[model.TabPlaylists] = s.buildPlaylistsFeed()
	s.visibleKey = visibleCacheKey{}
	s.SetSelection(s.SelectedIdx)
	return s, s.toastCmd(i18n.Format(s.Catalog().App.ToastPlaylistDeleted, map[string]string{"name": v.Title}))
}

// RemoveSelectedFromLocalPlaylist removes the highlighted video when inspecting a local playlist.
func (s *State) RemoveSelectedFromLocalPlaylist() (*State, tea.Cmd) {
	if s.View != ViewPlaylist || !s.PlaylistIsLocal || s.Deps.Playlists == nil {
		return s, nil
	}
	if s.PlaylistIdx < 0 || s.PlaylistIdx >= len(s.PlaylistVideos) {
		return s, nil
	}
	v := s.PlaylistVideos[s.PlaylistIdx]
	if err := s.Deps.Playlists.RemoveVideo(stripLocalPlaylistID(s.PlaylistID), v.ID); err != nil {
		return s, s.toastCmd(err.Error())
	}
	s.PlaylistVideos = removeVideoByID(s.PlaylistVideos, v.ID)
	s.SetSelection(s.PlaylistIdx)
	s.Feeds[model.TabPlaylists] = s.buildPlaylistsFeed()
	s.visibleKey = visibleCacheKey{}
	return s, s.toastCmd(i18n.Format(s.Catalog().App.ToastPlaylistRemoved, map[string]string{"name": s.PlaylistTitle}))
}

func (s *State) refreshPlaylistModalItems() {
	if s.Deps.Playlists == nil {
		return
	}
	if lists, err := s.Deps.Playlists.List(); err == nil {
		s.PlaylistModalItems = lists
	}
	if s.View == ViewHome && s.ActiveTab == model.TabPlaylists {
		s.Feeds[model.TabPlaylists] = s.buildPlaylistsFeed()
		s.visibleKey = visibleCacheKey{}
	}
	if s.View == ViewPlaylist && s.PlaylistIsLocal {
		if pl, ok, err := s.Deps.Playlists.Get(stripLocalPlaylistID(s.PlaylistID)); err == nil && ok {
			s.PlaylistVideos = pl.Videos
		}
	}
}

// PlaylistModalBounds returns screen coordinates for the Add-to-Playlist modal.
func (s *State) PlaylistModalBounds() (leftX, topY, boxW, boxH, listStartY int) {
	n := len(s.PlaylistModalItems) + 1 // +1 for "Create new"
	vis := min(10, max(3, n))
	boxW = min(64, max(38, s.Width-8))
	boxH = vis + 6
	if s.PlaylistCreating {
		boxH = 8
	}
	leftX = (s.Width - boxW) / 2
	topY = (s.Height - boxH) / 2
	listStartY = topY + 3
	return leftX, topY, boxW, boxH, listStartY
}

func (s *State) handlePlaylistModalKey(msg tea.KeyMsg) (*State, tea.Cmd) {
	key := msg.String()
	if s.PlaylistCreating {
		switch key {
		case "esc":
			s.PlaylistCreating = false
			s.PlaylistNewName = ""
			return s, nil
		case "enter":
			name := strings.TrimSpace(s.PlaylistNewName)
			if name == "" {
				return s, s.toastCmd(s.Catalog().App.ToastPlaylistNameEmpty)
			}
			pl, err := s.Deps.Playlists.Create(name)
			if err != nil {
				return s, s.toastCmd(err.Error())
			}
			if s.PlaylistModalTarget.ID != "" {
				_, _ = s.Deps.Playlists.ToggleVideo(pl.ID, s.PlaylistModalTarget)
			}
			s.PlaylistCreating = false
			s.PlaylistNewName = ""
			s.ShowPlaylistModal = false
			s.refreshPlaylistModalItems()
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ToastPlaylistCreated, map[string]string{"name": pl.Name}))
		case "backspace", "ctrl+h":
			r := []rune(s.PlaylistNewName)
			if len(r) > 0 {
				s.PlaylistNewName = string(r[:len(r)-1])
			}
			return s, nil
		case " ":
			s.PlaylistNewName += " "
			return s, nil
		default:
			if msg.Type == tea.KeySpace {
				s.PlaylistNewName += " "
			} else if msg.Type == tea.KeyRunes && !msg.Alt {
				s.PlaylistNewName += sanitizeSearchRunes(msg.Runes)
			}
			return s, nil
		}
	}

	totalRows := len(s.PlaylistModalItems) + 1 // last is "+ Create new"
	switch key {
	case "esc", "E", "q":
		s.ShowPlaylistModal = false
		return s, nil
	case "j", "down":
		s.PlaylistModalIdx = (s.PlaylistModalIdx + 1) % totalRows
		return s, nil
	case "k", "up":
		s.PlaylistModalIdx = (s.PlaylistModalIdx + totalRows - 1) % totalRows
		return s, nil
	case "d", "delete":
		if s.PlaylistModalIdx >= 0 && s.PlaylistModalIdx < len(s.PlaylistModalItems) {
			pl := s.PlaylistModalItems[s.PlaylistModalIdx]
			if err := s.Deps.Playlists.Delete(pl.ID); err != nil {
				return s, s.toastCmd(err.Error())
			}
			s.refreshPlaylistModalItems()
			if s.PlaylistModalIdx >= len(s.PlaylistModalItems)+1 {
				s.PlaylistModalIdx = max(0, len(s.PlaylistModalItems))
			}
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ToastPlaylistDeleted, map[string]string{"name": pl.Name}))
		}
		return s, nil
	case "enter", " ":
		if s.PlaylistModalIdx == len(s.PlaylistModalItems) {
			s.PlaylistCreating = true
			s.PlaylistNewName = ""
			return s, nil
		}
		if s.PlaylistModalIdx >= 0 && s.PlaylistModalIdx < len(s.PlaylistModalItems) {
			pl := s.PlaylistModalItems[s.PlaylistModalIdx]
			added, err := s.Deps.Playlists.ToggleVideo(pl.ID, s.PlaylistModalTarget)
			if err != nil {
				return s, s.toastCmd(err.Error())
			}
			s.refreshPlaylistModalItems()
			if added {
				return s, s.toastCmd(i18n.Format(s.Catalog().App.ToastPlaylistAdded, map[string]string{"name": pl.Name}))
			}
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ToastPlaylistRemoved, map[string]string{"name": pl.Name}))
		}
	}
	return s, nil
}

// PlaylistHasVideo reports whether pl contains videoID.
func PlaylistHasVideo(pl store.UserPlaylist, videoID string) bool {
	for _, v := range pl.Videos {
		if v.ID == videoID {
			return true
		}
	}
	return false
}

// ChannelTabNames returns the ordered channel tab keys matching UI chips.
var ChannelTabKeys = []string{
	catalog.ChannelTabVideos,
	catalog.ChannelTabPopular,
	catalog.ChannelTabLive,
	catalog.ChannelTabPlaylists,
}

// ChannelTabLabel returns the localized label for channel tab index i (0..3).
func (s *State) ChannelTabLabel(idx int) string {
	vs := s.Catalog().Views
	switch idx {
	case 1:
		return vs.ChannelTabPopular
	case 2:
		return vs.ChannelTabLive
	case 3:
		return vs.ChannelTabPlaylists
	default:
		return vs.ChannelTabVideos
	}
}

// SwitchChannelTab switches the active channel tab and reloads channel items.
func (s *State) SwitchChannelTab(idx int) (*State, tea.Cmd) {
	if s.View != ViewChannel {
		return s, nil
	}
	n := len(ChannelTabKeys)
	s.ChannelTab = (idx%n + n) % n
	return s, s.fetchChannelTabCmd(model.Video{ChannelID: s.ChannelID, Channel: s.ChannelTitle}, ChannelTabKeys[s.ChannelTab])
}

// LoadMoreChannel fetches the next page of items in ViewChannel.
func (s *State) LoadMoreChannel() (*State, tea.Cmd) {
	if s.View != ViewChannel || s.ChannelPending || s.ChannelMoreLoading {
		return s, nil
	}
	tok := strings.TrimSpace(s.ChannelContinuation)
	if tok == "" {
		return s, s.toastCmd(s.Catalog().App.ToastNoMoreResults)
	}
	cc, ok := s.Deps.Catalog.(channelContinuer)
	if !ok {
		return s, s.toastCmd(s.Catalog().App.ToastNoMoreResults)
	}
	s.channelMoreSeq++
	seq := s.channelMoreSeq
	s.ChannelMoreLoading = true
	lang := s.Lang
	ctx, cancel := context.WithTimeout(s.appCtx, channelTimeout)

	cmd := func() tea.Msg {
		defer cancel()
		page, err := cc.ChannelContinue(ctx, tok, lang)
		return ChannelMoreDoneMsg{
			Seq:          seq,
			Videos:       page.Videos,
			Continuation: page.Continuation,
			Err:          err,
		}
	}
	return s, tea.Batch(cmd, s.ensureAnimTick())
}

func (s *State) maybeAutoLoadMoreChannel() tea.Cmd {
	if s.View != ViewChannel || s.ChannelPending || s.ChannelMoreLoading || strings.TrimSpace(s.ChannelContinuation) == "" {
		return nil
	}
	if len(s.ChannelVideos) > 0 && s.ChannelIdx >= len(s.ChannelVideos)-3 {
		_, cmd := s.LoadMoreChannel()
		return cmd
	}
	return nil
}

type channelTabCatalog interface {
	ChannelTab(ctx context.Context, v model.Video, tab, lang string) (catalog.ChannelPage, error)
}

type channelContinuer interface {
	ChannelContinue(ctx context.Context, continuation, lang string) (catalog.ChannelPage, error)
}

// ChannelMoreDoneMsg delivers the next page of channel videos.
type ChannelMoreDoneMsg struct {
	Seq          uint64
	Videos       []model.Video
	Continuation string
	Err          error
}

func formatTabCountLabel(n int) string {
	return fmt.Sprintf("%d", n)
}
