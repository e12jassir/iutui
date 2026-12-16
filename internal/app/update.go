package app

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/e12jassir/iutui/internal/catalog"
	"github.com/e12jassir/iutui/internal/download"
	"github.com/e12jassir/iutui/internal/i18n"
	"github.com/e12jassir/iutui/internal/lyrics"
	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/player"
)

const (
	searchTimeout           = 45 * time.Second
	channelTimeout          = 20 * time.Second
	lyricsTimeout           = 10 * time.Second
	feedTimeout             = 30 * time.Second
	uiTickRate              = 250 * time.Millisecond // 4 Hz cap
	animTickRate            = 90 * time.Millisecond
	stillWatchingTrackLimit = 8
	stillWatchingIdleLimit  = 60 * time.Minute
)

var (
	toastTTL        = 4 * time.Second
	suggestDebounce = 100 * time.Millisecond
)

// FeedLoadedMsg arrives when a catalog feed finishes loading.
type FeedLoadedMsg struct {
	Tab    model.Tab
	Seq    uint64
	Videos []model.Video
	Err    error
}

// LiveLoadedMsg arrives when background live stream lookup for the En vivo chip finishes.
type LiveLoadedMsg struct {
	Tab    model.Tab
	Videos []model.Video
	Err    error
}

// SearchDoneMsg arrives when an asynchronous search finishes.
type SearchDoneMsg struct {
	Query        string
	Seq          uint64
	Videos       []model.Video
	Continuation string
	Err          error
}

// SavedLoadedMsg arrives when saved/liked/history/subscriptions finish loading.
type SavedLoadedMsg struct {
	Saved     []model.Video
	Liked     []model.Video
	History   []model.Video
	Subs      []string
	SubLabels map[string]string
}

// ToggledSaveMsg arrives after Store.ToggleSaved completes.
type ToggledSaveMsg struct {
	Video model.Video
	Saved bool
	Err   error
}

// ToggledLikeMsg arrives after Store.ToggleLiked completes.
type ToggledLikeMsg struct {
	Video model.Video
	Liked bool
	Err   error
}

// ThumbReadyMsg notifies the TUI that an async thumbnail finished downloading or uploading.
type ThumbReadyMsg struct {
	ID string
}

// PlayerStatusMsg carries a pushed status update from Engine.Subscribe.
type PlayerStatusMsg struct {
	Status player.Status
}

// ToastExpiredMsg clears the toast if its ID still matches.
type ToastExpiredMsg struct {
	ID int
}

// TickMsg drives bounded UI progress interpolation (4 Hz) when playing.
type TickMsg time.Time

// AnimTickMsg drives smooth spinner and comet loading animations while loading.
type AnimTickMsg time.Time

// PlayStartedMsg reports playback launch completion from Engine.Play.
type PlayStartedMsg struct {
	Err error
}

// ActionResultMsg surfaces async player or action errors/confirmations as a toast.
type ActionResultMsg struct {
	Info string
	Err  error
}

// DownloadDoneMsg arrives when a video download completes or fails.
type DownloadDoneMsg struct {
	Video model.Video
	Err   error
}

// VideoModeToggledMsg reports completion of hot Audio/Video toggling on mpv.
type VideoModeToggledMsg struct {
	VideoOn bool
	Err     error
}

// ChannelLoadedMsg arrives when an asynchronous channel video fetch completes.
type ChannelLoadedMsg struct {
	Channel      string
	ChannelID    string
	Subscribers  string
	Bio          string
	Continuation string
	Seq          uint64
	Videos       []model.Video
	Err          error
}

// SubscriptionToggledMsg arrives when Store toggles a channel subscription.
type SubscriptionToggledMsg struct {
	SubRef     string
	Channel    string
	Subscribed bool
	Subs       []string
	Err        error
}

// ChaptersLoadedMsg arrives after querying chapter-list from mpv.
type ChaptersLoadedMsg struct {
	Chapters []player.Chapter
	Err      error
}

// LyricsLoadedMsg arrives when a lyrics lookup completes.
type LyricsLoadedMsg struct {
	Seq    uint64
	Track  string
	Lyrics lyrics.TrackLyrics
	Err    error
}

// RemoteHomeChipMsg arrives when a dynamic YouTube Home filter chip finishes loading.
type RemoteHomeChipMsg struct {
	Seq    uint64
	Token  string
	Videos []model.Video
	Err    error
}

// MetadataEnrichedMsg delivers asynchronously enriched views and publish dates.
type MetadataEnrichedMsg struct {
	Meta map[string]catalog.VideoMeta
}

// SuggestTickMsg triggers a debounced autocomplete query when the user pauses typing.
type SuggestTickMsg struct {
	Seq   uint64
	Draft string
}

// SuggestionsLoadedMsg delivers search autocomplete results for the active search draft.
type SuggestionsLoadedMsg struct {
	Seq   uint64
	Query string
	Items []string
	Err   error
}

// QueueLoadedMsg delivers the live mpv playlist items for the Queue overlay.
type QueueLoadedMsg struct {
	Items []player.PlaylistItem
	Err   error
}

// LoopToggledMsg reports completion of toggling single-track repeat in the player engine.
type LoopToggledMsg struct {
	Enabled bool
	Err     error
}

// DownloadProgressMsg delivers incremental progress updates for active downloads.
type DownloadProgressMsg struct {
	Item download.Item
}

// CookiesReadyMsg notifies the TUI that browser cookie extraction completed.
type CookiesReadyMsg struct {
	JarPath    string
	ReloadFeed bool
}

// Init starts initial feed/store loading and subscribes to player status push updates.
func (s *State) Init() tea.Cmd {
	if s.Deps.Catalog != nil {
		s.Syncing = true
	}
	return tea.Batch(
		s.loadFeedCmd(s.ActiveTab, false),
		s.loadStoreCmd(),
		s.waitPlayerStatusCmd(),
		s.ensureAnimTick(),
	)
}

// Update handles Bubble Tea messages and returns updated state + next command.
func (s *State) Update(msg tea.Msg) (*State, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.Width = msg.Width
		s.Height = msg.Height
		s.Ready = true
		s.syncScrollToSelection()
		if s.ShowQueue {
			s.syncQueueScroll()
		}
		s.syncMouseSnapshot()
		return s, nil

	case FeedLoadedMsg:
		if msg.Seq != 0 && msg.Seq != s.feedSeq[msg.Tab] {
			return s, nil
		}
		s.Syncing = false
		if msg.Err != nil {
			s.syncMouseSnapshot()
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrLoadTab, map[string]string{"tab": s.TabName(msg.Tab), "err": msg.Err.Error()}))
		}
		s.Feeds[msg.Tab] = msg.Videos
		if msg.Tab == model.TabHome {
			if hp, ok := s.Deps.Catalog.(homeChipsProvider); ok {
				s.RemoteHomeChips = hp.HomeChips()
				s.RemoteChipVideos = make(map[string][]model.Video)
				s.RemoteChipLoading = ""
				if s.HomeChip >= len(s.ActiveHomeChips()) {
					s.HomeChip = 0
				}
			}
		}
		labelCmd := s.hydrateSubscriptionLabelsCmd(msg.Videos)
		if msg.Tab == s.ActiveTab {
			s.SetSelection(s.SelectedIdx)
			s.prefetchTop(msg.Videos, 4)
			s.syncMouseSnapshot()
			return s, tea.Batch(s.enrichVisibleMetadataCmd(msg.Videos, s.SelectedIdx), labelCmd)
		}
		s.syncMouseSnapshot()
		return s, tea.Batch(s.enrichVisibleMetadataCmd(msg.Videos, 0), labelCmd)

	case RemoteHomeChipMsg:
		if msg.Seq != 0 && msg.Seq != s.remoteChipSeq {
			return s, nil
		}
		s.RemoteChipLoading = ""
		if msg.Err != nil {
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrGeneric, map[string]string{"err": s.friendlyError(msg.Err)}))
		}
		if s.RemoteChipVideos == nil {
			s.RemoteChipVideos = make(map[string][]model.Video)
		}
		s.RemoteChipVideos[msg.Token] = msg.Videos
		s.SetSelection(0)
		s.prefetchTop(msg.Videos, 4)
		s.syncMouseSnapshot()
		return s, s.enrichVisibleMetadataCmd(msg.Videos, 0)

	case SearchDoneMsg:
		if (msg.Seq != 0 && msg.Seq != s.searchSeq) || msg.Query != s.SearchQuery {
			return s, nil // stale search result
		}
		s.SearchPending = false
		s.SearchMoreLoading = false
		if msg.Err != nil {
			if errors.Is(msg.Err, context.Canceled) {
				return s, nil
			}
			s.syncMouseSnapshot()
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrSearch, map[string]string{"err": s.friendlyError(msg.Err)}))
		}
		s.SearchResults = msg.Videos
		s.SearchContinuation = msg.Continuation
		s.ResultIdx = 0
		s.ResultScroll = 0
		s.SetSelection(0)
		s.prefetchTop(msg.Videos, 4)
		s.syncMouseSnapshot()
		return s, s.enrichVisibleMetadataCmd(msg.Videos, 0)

	case SearchMoreDoneMsg:
		if (msg.Seq != 0 && msg.Seq != s.searchMoreSeq) || msg.Query != s.SearchQuery {
			return s, nil
		}
		s.SearchMoreLoading = false
		if msg.Err != nil {
			if errors.Is(msg.Err, context.Canceled) {
				return s, nil
			}
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrSearch, map[string]string{"err": s.friendlyError(msg.Err)}))
		}
		s.SearchContinuation = msg.Page.Continuation
		s.SearchResults = appendUniqueVideos(s.SearchResults, msg.Page.Videos)
		s.syncMouseSnapshot()
		return s, s.enrichVisibleMetadataCmd(s.SearchResults, s.ResultIdx)

	case FeedMoreDoneMsg:
		if msg.Seq != 0 && msg.Seq != s.feedMoreSeq {
			return s, nil
		}
		if s.FeedMoreLoading != nil {
			s.FeedMoreLoading[msg.Tab] = false
		}
		if msg.Err != nil {
			if errors.Is(msg.Err, context.Canceled) || msg.Quiet {
				return s, nil
			}
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrLoadTab, map[string]string{"tab": s.TabName(msg.Tab), "err": s.friendlyError(msg.Err)}))
		}
		if len(msg.Videos) == 0 {
			if !msg.Quiet {
				return s, s.toastCmd(s.Catalog().App.ToastNoMoreResults)
			}
			return s, nil
		}
		s.Feeds[msg.Tab] = appendUniqueVideos(s.Feeds[msg.Tab], msg.Videos)
		s.savedVer++
		labelCmd := s.hydrateSubscriptionLabelsCmd(msg.Videos)
		s.syncMouseSnapshot()
		return s, tea.Batch(s.enrichVisibleMetadataCmd(s.Feeds[msg.Tab], s.SelectedIdx), labelCmd)

	case SavedLoadedMsg:
		s.SavedIDs = make(map[string]bool, len(msg.Saved))
		for _, v := range msg.Saved {
			s.SavedIDs[v.ID] = true
		}
		s.LikedIDs = make(map[string]bool, len(msg.Liked))
		for _, v := range msg.Liked {
			s.LikedIDs[v.ID] = true
		}
		s.HistoryIDs = make(map[string]bool, len(msg.History))
		for _, v := range msg.History {
			s.HistoryIDs[v.ID] = true
		}
		s.savedVer++
		s.histVer++
		s.Subscriptions = msg.Subs
		if len(msg.SubLabels) > 0 {
			if s.SubscriptionLabels == nil {
				s.SubscriptionLabels = make(map[string]string, len(msg.SubLabels))
			}
			for k, v := range msg.SubLabels {
				if strings.TrimSpace(v) != "" {
					s.SubscriptionLabels[k] = v
				}
			}
		}
		var labelCmds []tea.Cmd
		if c := s.hydrateSubscriptionLabelsCmd(msg.History); c != nil {
			labelCmds = append(labelCmds, c)
		}
		if c := s.hydrateSubscriptionLabelsCmd(msg.Saved); c != nil {
			labelCmds = append(labelCmds, c)
		}
		if c := s.hydrateSubscriptionLabelsCmd(msg.Liked); c != nil {
			labelCmds = append(labelCmds, c)
		}
		for _, feed := range s.Feeds {
			if c := s.hydrateSubscriptionLabelsCmd(feed); c != nil {
				labelCmds = append(labelCmds, c)
			}
		}
		if _, ok := s.Feeds[model.TabHistory]; !ok && len(msg.History) > 0 {
			s.Feeds[model.TabHistory] = msg.History
		}
		if _, ok := s.Feeds[model.TabWatchLater]; !ok {
			s.Feeds[model.TabWatchLater] = append([]model.Video(nil), msg.Saved...)
		}
		if _, ok := s.Feeds[model.TabLiked]; !ok {
			s.Feeds[model.TabLiked] = append([]model.Video(nil), msg.Liked...)
		}
		s.syncRadioTaste()
		labelCmds = append(labelCmds, s.enrichVisibleMetadataCmd(s.VisibleItems(), s.SelectedIdx))
		s.syncMouseSnapshot()
		return s, tea.Batch(labelCmds...)

	case ToggledSaveMsg:
		if msg.Err != nil {
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrSave, map[string]string{"err": msg.Err.Error()}))
		}
		if msg.Saved {
			s.SavedIDs[msg.Video.ID] = true
			s.savedVer++
			s.Feeds[model.TabWatchLater] = prependUniqueVideo(s.Feeds[model.TabWatchLater], msg.Video)
			s.SetSelection(s.SelectedIdx)
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ToastSaved, map[string]string{"title": msg.Video.Title}))
		}
		delete(s.SavedIDs, msg.Video.ID)
		s.savedVer++
		s.Feeds[model.TabWatchLater] = removeVideoByID(s.Feeds[model.TabWatchLater], msg.Video.ID)
		s.SetSelection(s.SelectedIdx)
		return s, s.toastCmd(s.Catalog().App.ToastUnsaved)

	case ToggledLikeMsg:
		if msg.Err != nil {
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrLike, map[string]string{"err": msg.Err.Error()}))
		}
		if msg.Liked {
			s.LikedIDs[msg.Video.ID] = true
			s.Feeds[model.TabLiked] = prependUniqueVideo(s.Feeds[model.TabLiked], msg.Video)
			s.syncRadioTaste()
			s.SetSelection(s.SelectedIdx)
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ToastLiked, map[string]string{"title": msg.Video.Title}))
		}
		delete(s.LikedIDs, msg.Video.ID)
		s.Feeds[model.TabLiked] = removeVideoByID(s.Feeds[model.TabLiked], msg.Video.ID)
		s.syncRadioTaste()
		s.SetSelection(s.SelectedIdx)
		return s, s.toastCmd(s.Catalog().App.ToastUnliked)

	case ThumbReadyMsg:
		return s, nil

	case CookiesReadyMsg:
		if strings.TrimSpace(msg.JarPath) == "" || s.CookiesMode == "off" {
			return s, nil
		}
		if !msg.ReloadFeed {
			return s, nil
		}
		delete(s.Feeds, model.TabHome)
		delete(s.Feeds, model.TabMusic)
		delete(s.Feeds, model.TabSubscriptions)
		if s.View == ViewHome && (s.ActiveTab == model.TabHome || s.ActiveTab == model.TabMusic || s.ActiveTab == model.TabSubscriptions) {
			s.Syncing = true
			s.syncMouseSnapshot()
			return s, tea.Batch(
				s.toastCmd(s.Catalog().App.ToastSessionFeed),
				s.loadFeedCmd(s.ActiveTab, true),
				s.ensureAnimTick(),
			)
		}
		return s, s.toastCmd(s.Catalog().App.ToastSessionFound)

	case CastDevicesMsg:
		s.CastLoading = false
		if msg.Err != nil {
			s.CastErr = msg.Err.Error()
			return s, nil
		}
		s.CastErr = ""
		s.CastDevices = msg.Devices
		if s.CastActive != nil {
			for i, d := range s.CastDevices {
				if d.ID == s.CastActive.ID {
					s.CastIdx = i + 1
					break
				}
			}
		}
		if s.CastIdx > len(s.CastDevices) {
			s.CastIdx = len(s.CastDevices)
		}
		if s.CastIdx < 0 {
			s.CastIdx = 0
		}
		return s, nil

	case CastConnectedMsg:
		if msg.Err != nil {
			return s, s.toastCmd("Cast error: " + s.friendlyError(msg.Err))
		}
		s.CastActive = msg.Device
		if msg.Device == nil {
			return s, s.toastCmd("Playback switched back to Local (mpv)")
		}
		return s, s.toastCmd("Casting to " + msg.Device.Name)

	case ActionResultMsg:
		if msg.Err != nil {
			s.PlayLoading = false
			s.playInFlight = false
			s.syncMouseSnapshot()
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrGeneric, map[string]string{"err": s.friendlyError(msg.Err)}))
		}
		if msg.Info != "" {
			return s, s.toastCmd(msg.Info)
		}
		return s, nil

	case LiveLoadedMsg:
		delete(s.LiveLoading, msg.Tab)
		if msg.Err != nil {
			s.syncMouseSnapshot()
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrLiveSearch, map[string]string{"err": msg.Err.Error()}))
		}
		if len(msg.Videos) == 0 {
			s.syncMouseSnapshot()
			return s, s.toastCmd(s.Catalog().App.ToastNoLiveNow)
		}
		existing := s.Feeds[msg.Tab]
		seen := make(map[string]bool, len(existing))
		merged := make([]model.Video, 0, len(existing)+len(msg.Videos))
		for _, v := range existing {
			seen[v.ID] = true
			merged = append(merged, v)
		}
		for _, v := range msg.Videos {
			v.IsLive = true
			if v.Duration == "" {
				v.Duration = "LIVE"
			}
			if !seen[v.ID] {
				seen[v.ID] = true
				merged = append(merged, v)
			}
		}
		s.Feeds[msg.Tab] = merged
		if msg.Tab == s.ActiveTab && len(s.VisibleItems()) > 0 {
			s.SetSelection(0)
			s.prefetchTop(s.VisibleItems(), 4)
			s.syncMouseSnapshot()
			return s, s.enrichVisibleMetadataCmd(s.VisibleItems(), 0)
		}
		s.syncMouseSnapshot()
		return s, s.enrichVisibleMetadataCmd(s.Feeds[msg.Tab], 0)

	case PlayStartedMsg:
		s.playInFlight = false
		if msg.Err != nil {
			s.PlayLoading = false
			s.syncMouseSnapshot()
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrGeneric, map[string]string{"err": msg.Err.Error()}))
		}
		if s.PlayerStatus.IsRunning {
			s.PlayLoading = false
		}
		if s.ShowQueue && !s.queueRefreshPending {
			if pc, ok := s.Deps.Engine.(playlistController); ok {
				s.queueRefreshPending = true
				ctx := s.appCtx
				s.syncMouseSnapshot()
				return s, func() tea.Msg {
					items, err := pc.Playlist(ctx)
					return QueueLoadedMsg{Items: items, Err: err}
				}
			}
		}
		s.syncMouseSnapshot()
		return s, nil

	case DownloadDoneMsg:
		delete(s.DownloadProgress, msg.Video.ID)
		if msg.Err != nil {
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrDownload, map[string]string{"err": msg.Err.Error()}))
		}
		delete(s.Feeds, model.TabDownloads)
		var reload tea.Cmd
		if s.ActiveTab == model.TabDownloads {
			reload = s.loadFeedCmd(model.TabDownloads, true)
		}
		s.syncMouseSnapshot()
		return s, tea.Batch(s.toastCmd(i18n.Format(s.Catalog().App.ToastDownloaded, map[string]string{"title": msg.Video.Title})), reload)

	case DownloadProgressMsg:
		if s.DownloadProgress == nil {
			s.DownloadProgress = make(map[string]download.Item)
		}
		if msg.Item.Video.ID != "" {
			s.DownloadProgress[msg.Item.Video.ID] = msg.Item
		}
		return s, nil

	case VideoModeToggledMsg:
		if msg.Err != nil {
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrToggleVideo, map[string]string{"err": msg.Err.Error()}))
		}
		s.AudioOnly = !msg.VideoOn
		if s.AudioOnly {
			s.DefaultMode = "audio"
		} else if s.DefaultMode == "audio" || s.DefaultMode == "" {
			s.DefaultMode = "window"
		}
		var saveCmd tea.Cmd
		if s.Deps.OnAudioOnlyChange != nil {
			fn := s.Deps.OnAudioOnlyChange
			audioOnly := s.AudioOnly
			saveCmd = func() tea.Msg {
				if err := fn(audioOnly); err != nil {
					return ActionResultMsg{Err: err}
				}
				return nil
			}
		}
		if msg.VideoOn {
			return s, tea.Batch(s.toastCmd(s.Catalog().App.ToastVideoEnabled), saveCmd)
		}
		return s, tea.Batch(s.toastCmd(s.Catalog().App.ToastAudioOnly), saveCmd)

	case ChannelLoadedMsg:
		if msg.Seq != 0 && msg.Seq != s.channelSeq {
			return s, nil
		}
		s.ChannelPending = false
		s.ChannelMoreLoading = false
		if msg.Err != nil {
			if errors.Is(msg.Err, context.Canceled) {
				return s, nil
			}
			s.syncMouseSnapshot()
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrLoadChannel, map[string]string{"err": s.friendlyError(msg.Err)}))
		}
		if msg.Channel != "" {
			s.ChannelTitle = msg.Channel
		}
		if msg.ChannelID != "" {
			s.ChannelID = msg.ChannelID
		}
		if msg.Subscribers != "" {
			s.ChannelSubscribers = msg.Subscribers
		}
		if msg.Bio != "" {
			s.ChannelBio = msg.Bio
		}
		s.ChannelContinuation = msg.Continuation
		s.ChannelVideos = msg.Videos
		s.ChannelIdx = 0
		s.ChannelScroll = 0
		s.SetSelection(0)
		s.prefetchTop(msg.Videos, 4)
		s.syncMouseSnapshot()
		return s, s.enrichVisibleMetadataCmd(msg.Videos, 0)

	case ChannelMoreDoneMsg:
		if msg.Seq != 0 && msg.Seq != s.channelMoreSeq {
			return s, nil
		}
		s.ChannelMoreLoading = false
		if msg.Err != nil {
			if errors.Is(msg.Err, context.Canceled) {
				return s, nil
			}
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrLoadChannel, map[string]string{"err": msg.Err.Error()}))
		}
		s.ChannelContinuation = msg.Continuation
		s.ChannelVideos = appendUniqueVideos(s.ChannelVideos, msg.Videos)
		s.syncMouseSnapshot()
		return s, s.enrichVisibleMetadataCmd(s.ChannelVideos, s.ChannelIdx)

	case PlaylistLoadedMsg:
		if msg.Seq != 0 && msg.Seq != s.playlistSeq {
			return s, nil
		}
		s.PlaylistPending = false
		s.PlaylistMoreLoading = false
		if msg.Err != nil {
			if errors.Is(msg.Err, context.Canceled) {
				return s, nil
			}
			s.syncMouseSnapshot()
			return s, s.toastCmd(s.friendlyError(msg.Err))
		}
		if msg.Title != "" {
			s.PlaylistTitle = msg.Title
		}
		s.PlaylistContinuation = msg.Continuation
		s.PlaylistVideos = msg.Videos
		s.PlaylistIdx = 0
		s.PlaylistScroll = 0
		s.SetSelection(0)
		s.prefetchTop(msg.Videos, 4)
		s.syncMouseSnapshot()
		return s, s.enrichVisibleMetadataCmd(msg.Videos, 0)

	case PlaylistMoreDoneMsg:
		if msg.Seq != 0 && msg.Seq != s.playlistMoreSeq {
			return s, nil
		}
		s.PlaylistMoreLoading = false
		if msg.Err != nil {
			if errors.Is(msg.Err, context.Canceled) {
				return s, nil
			}
			return s, s.toastCmd(msg.Err.Error())
		}
		s.PlaylistContinuation = msg.Continuation
		s.PlaylistVideos = appendUniqueVideos(s.PlaylistVideos, msg.Videos)
		s.syncMouseSnapshot()
		return s, s.enrichVisibleMetadataCmd(s.PlaylistVideos, s.PlaylistIdx)

	case SubscriptionToggledMsg:
		if msg.Err != nil {
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrSubscribe, map[string]string{"err": msg.Err.Error()}))
		}
		if msg.Subs != nil {
			s.Subscriptions = msg.Subs
		} else {
			key := msg.SubRef
			if key == "" {
				key = msg.Channel
			}
			s.Subscriptions = toggleLocalSub(s.Subscriptions, key, msg.Subscribed)
		}
		if msg.SubRef != "" {
			if s.SubscriptionLabels == nil {
				s.SubscriptionLabels = make(map[string]string)
			}
			if msg.Subscribed && msg.Channel != "" && !strings.EqualFold(msg.Channel, msg.SubRef) {
				s.SubscriptionLabels[msg.SubRef] = msg.Channel
			} else if !msg.Subscribed {
				delete(s.SubscriptionLabels, msg.SubRef)
			}
		}
		delete(s.Feeds, model.TabSubscriptions)
		var reload tea.Cmd
		if s.ActiveTab == model.TabSubscriptions {
			s.Syncing = true
			reload = tea.Batch(s.loadFeedCmd(model.TabSubscriptions, true), s.ensureAnimTick())
		}
		s.syncMouseSnapshot()
		if msg.Subscribed {
			return s, tea.Batch(s.toastCmd(i18n.Format(s.Catalog().App.ToastSubscribed, map[string]string{"channel": msg.Channel})), reload)
		}
		return s, tea.Batch(s.toastCmd(i18n.Format(s.Catalog().App.ToastUnsubscribed, map[string]string{"channel": msg.Channel})), reload)

	case ChaptersLoadedMsg:
		if msg.Err != nil {
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrReadChapters, map[string]string{"err": msg.Err.Error()}))
		}
		if len(msg.Chapters) == 0 {
			return s, s.toastCmd(s.Catalog().App.ToastNoChapters)
		}
		s.Chapters = msg.Chapters
		s.ChapterIdx = activeChapterIndex(msg.Chapters, s.PlayerStatus.TimePos)
		s.ShowChapters = true
		s.syncMouseSnapshot()
		return s, nil

	case LyricsLoadedMsg:
		return s.handleLyricsLoaded(msg)

	case DetailsLoadedMsg:
		if msg.Seq != 0 && msg.Seq != s.detailsSeq {
			return s, nil
		}
		s.DetailsLoading = false
		if msg.Err != nil {
			if errors.Is(msg.Err, context.Canceled) {
				return s, nil
			}
			s.DetailsErr = s.friendlyError(msg.Err)
			s.syncMouseSnapshot()
			return s, nil
		}
		s.Details = msg.Details
		s.DetailsErr = ""
		if msg.Details.CommentCount != "" {
			s.CommentsTotal = msg.Details.CommentCount
		}
		if len(msg.Details.CommentsSortTokens) > 0 {
			s.CommentsSortTokens = msg.Details.CommentsSortTokens
		}
		var nextCmd tea.Cmd
		if msg.Details.CommentsToken != "" && len(s.Comments) == 0 && !s.CommentsLoading {
			nextCmd = s.startCommentsFetch(msg.Details.CommentsToken, false)
		}
		s.syncMouseSnapshot()
		return s, nextCmd

	case CommentsLoadedMsg:
		if msg.Seq != 0 && msg.Seq != s.commentsSeq {
			return s, nil
		}
		s.CommentsLoading = false
		s.CommentsMoreLoading = false
		if msg.Err != nil {
			if errors.Is(msg.Err, context.Canceled) {
				return s, nil
			}
			if !msg.Append {
				s.CommentsErr = s.friendlyError(msg.Err)
			}
			s.syncMouseSnapshot()
			return s, nil
		}
		s.CommentsErr = ""
		if msg.Page.TotalCount != "" {
			s.CommentsTotal = msg.Page.TotalCount
		}
		if len(msg.Page.SortTokens) > 0 {
			s.CommentsSortTokens = msg.Page.SortTokens
		}
		s.CommentsNextToken = msg.Page.NextToken
		if msg.Append {
			seen := make(map[string]bool, len(s.Comments))
			for _, c := range s.Comments {
				if c.ID != "" {
					seen[c.ID] = true
				}
			}
			for _, c := range msg.Page.Comments {
				if c.ID != "" && seen[c.ID] {
					continue
				}
				if c.ID != "" {
					seen[c.ID] = true
				}
				s.Comments = append(s.Comments, c)
			}
		} else {
			s.Comments = msg.Page.Comments
		}
		s.syncMouseSnapshot()
		return s, nil

	case MetadataEnrichedMsg:
		s.applyEnrichedMetadata(msg.Meta)
		if s.View == ViewHome && s.ActiveTab == model.TabMusic {
			if vis := s.VisibleItems(); len(vis) > 0 && s.SelectedIdx >= len(vis) {
				s.SetSelection(len(vis) - 1)
			} else if len(vis) == 0 {
				s.SelectedIdx = 0
				s.ScrollOffset = 0
			}
		}
		return s, nil

	case SuggestTickMsg:
		if s.Focus != FocusSearch || msg.Seq != s.suggestSeq || msg.Draft != s.SearchDraft {
			return s, nil
		}
		return s, s.fetchSuggestionsCmd(msg.Seq, msg.Draft)

	case SuggestionsLoadedMsg:
		if s.Focus != FocusSearch || msg.Seq != s.suggestSeq || msg.Query != s.SearchDraft {
			return s, nil
		}
		if msg.Err != nil || len(msg.Items) == 0 {
			s.SearchSuggestions = nil
			s.SuggestIdx = -1
			s.syncMouseSnapshot()
			return s, nil
		}
		s.SearchSuggestions = msg.Items
		s.SuggestIdx = -1
		s.syncMouseSnapshot()
		return s, nil

	case QueueLoadedMsg:
		s.queueRefreshPending = false
		if msg.Err == nil && len(msg.Items) > 0 {
			for i := range msg.Items {
				it := &msg.Items[i]
				if it.VideoID == "" {
					it.VideoID = player.ExtractYouTubeID(it.Filename)
				}
				if it.VideoID != "" && (it.Artist == "" || it.Duration == "" || it.Title == it.Filename) {
					v := s.resolvePlayingVideo(it.VideoID, it.Title)
					if v.Title != "" && (it.Title == "" || it.Title == it.Filename || strings.HasPrefix(it.Title, "http")) {
						it.Title = v.Title
					}
					if it.Artist == "" && v.Channel != "" && !strings.EqualFold(v.Channel, "YouTube") {
						it.Artist = v.Channel
					}
					if it.Duration == "" && v.Duration != "" && v.Duration != "-" {
						it.Duration = v.Duration
					}
				}
			}
			s.MPVPlaylist = msg.Items
			curIdx := -1
			for i, it := range msg.Items {
				if it.Current {
					curIdx = i
					break
				}
			}
			if s.QueueIdx >= len(s.MPVPlaylist) || (s.QueueIdx == 0 && curIdx > 0) {
				if curIdx >= 0 {
					s.QueueIdx = curIdx
				} else {
					s.QueueIdx = max(0, len(s.MPVPlaylist)-1)
				}
			}
		} else if len(s.Queue) > 0 {
			s.MPVPlaylist = s.localQueuePlaylist()
		}
		if s.QueueIdx >= len(s.MPVPlaylist) {
			s.QueueIdx = max(0, len(s.MPVPlaylist)-1)
		}
		s.syncQueueScroll()
		s.syncMouseSnapshot()
		return s, nil

	case LoopToggledMsg:
		if msg.Err != nil {
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrRepeat, map[string]string{"err": msg.Err.Error()}))
		}
		s.PlayerStatus.LoopFile = msg.Enabled
		if msg.Enabled {
			return s, s.toastCmd(s.Catalog().App.ToastRepeatOn)
		}
		return s, s.toastCmd(s.Catalog().App.ToastRepeatOff)

	case MuteToggledMsg:
		if msg.Err != nil {
			return s, s.toastCmd(i18n.Format(s.Catalog().App.ErrGeneric, map[string]string{"err": msg.Err.Error()}))
		}
		s.PlayerStatus.Muted = msg.Muted
		if msg.Muted {
			return s, s.toastCmd(s.Catalog().App.ToastMuteOn)
		}
		return s, s.toastCmd(s.Catalog().App.ToastMuteOff)

	case SleepTimerTickMsg:
		if msg.Seq != s.sleepTimerSeq || s.SleepTimerMode == "" || s.SleepTimerMode == "track" {
			return s, nil
		}
		if !s.SleepTimerEndsAt.IsZero() && !time.Now().Before(s.SleepTimerEndsAt) {
			s.SleepTimerMode = ""
			s.SleepTimerEndsAt = time.Time{}
			s.sleepTimerSeq++
			return s, tea.Batch(s.pauseForSleepCmd(), s.toastCmd(s.Catalog().App.ToastSleepTriggered))
		}
		seq := s.sleepTimerSeq
		return s, tea.Tick(time.Second, func(time.Time) tea.Msg {
			return SleepTimerTickMsg{Seq: seq}
		})

	case PlayerStatusMsg:
		prevHasBar := s.HasPlayerBar()
		prevPlaylistLen := len(s.MPVPlaylist)
		prevRunning := s.PlayerStatus.IsRunning
		prevPos := s.PlayerStatus.TimePos
		prevDur := s.PlayerStatus.Duration
		var resumeSaveCmds []tea.Cmd
		if prevRunning && !msg.Status.IsRunning && !s.playInFlight && s.CurrentPlaying.ID != "" && s.Deps.ResumeStore != nil {
			rs := s.Deps.ResumeStore
			saveID := s.CurrentPlaying.ID
			resumeSaveCmds = append(resumeSaveCmds, func() tea.Msg {
				_ = rs.SavePosition(saveID, prevPos, prevDur)
				return nil
			})
		}
		expectedID := normalizedTrackID(s.CurrentPlaying.ID)
		msgID := normalizedTrackID(msg.Status.VideoID)
		isStaleID := s.playInFlight && expectedID != "" && msgID != "" && msgID != expectedID
		isStaleTitle := isStaleID || (s.playInFlight && s.PlayLoadingTitle != "" && msg.Status.Title != "" && msg.Status.Title != s.PlayLoadingTitle)
		if isStaleTitle {
			// Avoid flashing the outgoing track title/id/position while switching to the new video.
			if s.PlayLoadingTitle != "" {
				msg.Status.Title = s.PlayLoadingTitle
			}
			if expectedID != "" {
				msg.Status.VideoID = expectedID
			}
			msg.Status.TimePos = 0
		}
		s.PlayerStatus = msg.Status
		matchedTarget := !s.playInFlight ||
			(msgID != "" && expectedID != "" && msgID == expectedID) ||
			(msgID == "" && (msg.Status.Title == "" || msg.Status.Title == s.PlayLoadingTitle))
		if !isStaleTitle && msg.Status.IsRunning && matchedTarget {
			s.PlayLoading = false
			s.playInFlight = false
		}
		if !isStaleTitle && msg.Status.IsRunning && s.CurrentPlaying.ID != "" && msg.Status.Duration > 0 && msg.Status.TimePos >= 5 && s.Deps.ResumeStore != nil {
			diff := msg.Status.TimePos - s.lastResumeSavePos
			if diff < 0 {
				diff = -diff
			}
			if s.CurrentPlaying.ID != s.lastResumeSaveID || diff >= 10 {
				rs := s.Deps.ResumeStore
				saveID := s.CurrentPlaying.ID
				savePos := msg.Status.TimePos
				saveDur := msg.Status.Duration
				s.lastResumeSaveID = saveID
				s.lastResumeSavePos = savePos
				resumeSaveCmds = append(resumeSaveCmds, func() tea.Msg {
					_ = rs.SavePosition(saveID, savePos, saveDur)
					return nil
				})
			}
		}
		var historyCmd tea.Cmd
		var trackExtraCmds []tea.Cmd
		if !msg.Status.IsRunning {
			s.lastPlaylistPos = -1
			s.navigatingBack = false
			s.trackMaxPos = 0
			s.trackDur = 0
			if c := s.clearABLoopCmd(); c != nil {
				trackExtraCmds = append(trackExtraCmds, c)
			}
			if prevRunning && s.SleepTimerMode == "track" {
				s.SleepTimerMode = ""
				s.SleepTimerEndsAt = time.Time{}
				s.sleepTimerSeq++
				trackExtraCmds = append(trackExtraCmds, s.toastCmd(s.Catalog().App.ToastSleepTriggered))
			}
		} else if !isStaleTitle && !s.playInFlight {
			prevPosIdx := s.lastPlaylistPos
			posChanged := msg.Status.PlaylistPos >= 0 && prevPosIdx >= 0 && msg.Status.PlaylistPos != prevPosIdx
			idChanged := msgID != "" && expectedID != "" && msgID != expectedID
			posTrackChanged := posChanged && (msgID == "" || expectedID == "" || msgID != expectedID)
			if idChanged || posTrackChanged {
				if c := s.clearABLoopCmd(); c != nil {
					trackExtraCmds = append(trackExtraCmds, c)
				}
				if s.SleepTimerMode == "track" {
					s.SleepTimerMode = ""
					s.SleepTimerEndsAt = time.Time{}
					s.sleepTimerSeq++
					trackExtraCmds = append(trackExtraCmds, s.pauseForSleepCmd(), s.toastCmd(s.Catalog().App.ToastSleepTriggered))
				}
				titleHint := msg.Status.Title
				if idChanged && strings.TrimSpace(titleHint) == strings.TrimSpace(s.CurrentPlaying.Title) {
					titleHint = ""
					if msg.Status.PlaylistPos >= 0 && msg.Status.PlaylistPos < len(s.MPVPlaylist) && strings.TrimSpace(s.MPVPlaylist[msg.Status.PlaylistPos].Title) != "" {
						titleHint = s.MPVPlaylist[msg.Status.PlaylistPos].Title
					}
				}
				nextTrack := s.resolvePlayingVideo(msg.Status.VideoID, titleHint)
				prevTrack := s.CurrentPlaying
				movedBackward := s.navigatingBack || (posChanged && msg.Status.PlaylistPos < prevPosIdx)
				s.navigatingBack = false

				if !movedBackward && prevTrack.ID != "" && prevTrack.ID != nextTrack.ID {
					pos := max(s.trackMaxPos, prevPos)
					dur := max(s.trackDur, prevDur)
					if pos >= 45.0 || (dur > 30 && pos/dur >= 0.45) {
						if fb, ok := s.Deps.Engine.(radioSessionFeedback); ok {
							fb.RecordCompletedTrack(prevTrack)
						}
						if s.Deps.ListeningStats != nil {
							stats := s.Deps.ListeningStats
							recPrev := prevTrack
							go func() { _ = stats.RecordComplete(recPrev) }()
						}
					}
				}
				s.trackMaxPos = 0
				s.trackDur = 0

				if movedBackward {
					if nextTrack.ID != "" && len(s.PlayStack) > 0 && s.PlayStack[len(s.PlayStack)-1].ID == nextTrack.ID {
						s.PlayStack = s.PlayStack[:len(s.PlayStack)-1]
					}
				} else if prevTrack.ID != "" && prevTrack.ID != nextTrack.ID {
					s.PlayStack = append(s.PlayStack, prevTrack)
					if len(s.PlayStack) > 50 {
						s.PlayStack = s.PlayStack[len(s.PlayStack)-50:]
					}
				}

				if nextTrack.ID != "" {
					s.Queue = removeVideoByID(s.Queue, nextTrack.ID)
					s.CurrentPlaying = nextTrack
					s.HistoryIDs[nextTrack.ID] = true
					s.histVer++
					if hist, ok := s.Feeds[model.TabHistory]; ok {
						s.Feeds[model.TabHistory] = prependUniqueVideo(hist, nextTrack)
					}
					if s.Deps.Store != nil {
						rec := nextTrack
						st := s.Deps.Store
						ctx := s.appCtx
						stats := s.Deps.ListeningStats
						historyCmd = func() tea.Msg {
							_ = st.RecordHistory(ctx, rec)
							if stats != nil {
								_ = stats.RecordPlay(rec)
							}
							return nil
						}
					}
				} else if msg.Status.Title != "" {
					s.CurrentPlaying = model.Video{Title: msg.Status.Title}
				}
			} else {
				if curTitle := strings.TrimSpace(msg.Status.Title); curTitle != "" && !isTransientStreamTitle(curTitle) && !strings.EqualFold(strings.TrimSpace(s.CurrentPlaying.Title), curTitle) {
					prevPlaying := s.CurrentPlaying
					resolved := s.resolvePlayingVideo(msg.Status.VideoID, curTitle)
					if resolved.Title == "" {
						resolved.Title = curTitle
					}
					if resolved.ID == "" {
						if msg.Status.VideoID != "" {
							resolved.ID = msg.Status.VideoID
						} else {
							resolved.ID = prevPlaying.ID
						}
					}
					if resolved.Channel == "" && resolved.ID == prevPlaying.ID {
						resolved.Channel = prevPlaying.Channel
					}
					if resolved.Duration == "" && resolved.ID == prevPlaying.ID {
						resolved.Duration = prevPlaying.Duration
					}
					s.CurrentPlaying = resolved
				}
				if msg.Status.TimePos > s.trackMaxPos {
					s.trackMaxPos = msg.Status.TimePos
				}
				if msg.Status.Duration > s.trackDur {
					s.trackDur = msg.Status.Duration
				}
			}
			if msg.Status.PlaylistPos >= 0 {
				s.lastPlaylistPos = msg.Status.PlaylistPos
				for i := range s.MPVPlaylist {
					matchIdx := s.MPVPlaylist[i].Index
					if matchIdx < 0 {
						matchIdx = i
					}
					s.MPVPlaylist[i].Current = (matchIdx == msg.Status.PlaylistPos)
				}
			}
			s.maybeNotifyStatusTrack(msg.Status)
		}
		if msg.Status.IsRunning && msg.Status.Title != "" && msg.Status.Title != s.lastTrackTitle {
			if s.lastTrackTitle != "" && time.Since(s.LastInteractionAt) > 12*time.Second {
				s.AutoplayTracksSinceInput++
			}
			s.lastTrackTitle = msg.Status.Title
		}
		cmds := []tea.Cmd{s.waitPlayerStatusCmd()}
		cmds = append(cmds, resumeSaveCmds...)
		if historyCmd != nil {
			cmds = append(cmds, historyCmd)
		}
		cmds = append(cmds, trackExtraCmds...)
		if s.ShowQueue && msg.Status.IsRunning && !isStaleTitle && !s.playInFlight &&
			msg.Status.PlaylistCount > 0 && !s.queueRefreshPending &&
			(msg.Status.PlaylistCount != len(s.MPVPlaylist) || queueNeedsMetadataRefresh(s.MPVPlaylist, msg.Status.PlaylistPos)) {
			if pc, ok := s.Deps.Engine.(playlistController); ok {
				s.queueRefreshPending = true
				ctx := s.appCtx
				cmds = append(cmds, func() tea.Msg {
					items, err := pc.Playlist(ctx)
					return QueueLoadedMsg{Items: items, Err: err}
				})
			}
		}
		if cmd := s.syncLyricsWithPlayerStatus(msg.Status, isStaleTitle); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if s.Autoplay && !s.ShowStillWatching && msg.Status.IsRunning && !msg.Status.Paused {
			if s.AutoplayTracksSinceInput >= stillWatchingTrackLimit ||
				(s.AutoplayTracksSinceInput >= 1 && time.Since(s.LastInteractionAt) >= stillWatchingIdleLimit) {
				s.ShowStillWatching = true
				s.StillWatchingIdx = 0
				if s.Deps.Engine != nil {
					if p, ok := s.Deps.Engine.(pauser); ok {
						cmds = append(cmds, s.engineCmd(p.Pause, ""))
					} else {
						cmds = append(cmds, s.engineCmd(s.Deps.Engine.TogglePause, ""))
					}
				}
			}
		}
		if s.HasPlayerBar() != prevHasBar || len(s.MPVPlaylist) != prevPlaylistLen || s.ShowStillWatching || (s.ShowLyrics && s.LyricsFullscreen) {
			s.syncMouseSnapshot()
		}
		return s, tea.Batch(cmds...)

	case TickMsg:
		return s, nil

	case AnimTickMsg:
		if !s.IsAnimating() {
			s.animActive = false
			return s, nil
		}
		s.AnimFrame++
		return s, s.animTickCmd()

	case ToastExpiredMsg:
		if msg.ID == s.ToastID {
			s.Toast = ""
			s.syncMouseSnapshot()
		}
		return s, nil

	case tea.MouseMsg:
		if s.ShowStillWatching {
			if msg.Action == tea.MouseActionMotion {
				if btn, _ := s.stillWatchingButtonAt(msg.X, msg.Y); btn >= 0 && btn != s.StillWatchingIdx {
					s.StillWatchingIdx = btn
					s.syncMouseSnapshot()
				}
				return s, nil
			}
			if msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
				btn, inside := s.stillWatchingButtonAt(msg.X, msg.Y)
				if btn == 1 {
					next, cmd := s.keepPausedStillWatching()
					next.syncMouseSnapshot()
					return next, cmd
				}
				if btn == 0 || !inside {
					next, cmd := s.resumeStillWatching()
					next.syncMouseSnapshot()
					return next, cmd
				}
			}
			return s, nil
		}
		if msg.Action == tea.MouseActionPress || msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown {
			s.RegisterUserActivity()
		}
		next, cmd := s.handleMouse(msg)
		next.syncMouseSnapshot()
		return next, cmd

	case tea.KeyMsg:
		if !s.programFilterAttached.Load() {
			filtered, keep := s.escapeGuard.FilterKey(msg)
			if !keep {
				return s, nil
			}
			msg = filtered
		}
		if s.ShowStillWatching {
			next, cmd := s.handleStillWatchingKey(msg.String())
			next.syncMouseSnapshot()
			return next, cmd
		}
		if k := msg.String(); k != "ctrl+c" && k != "Q" {
			s.RegisterUserActivity()
		}
		next, cmd := s.handleKey(msg)
		next.syncMouseSnapshot()
		return next, cmd
	}

	return s, nil
}
