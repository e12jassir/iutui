package app

// ModalKind identifies the mutually exclusive centered modal currently active.
type ModalKind int

const (
	ModalNone ModalKind = iota
	ModalHelp
	ModalSettings
	ModalQuality
	ModalStillWatching
	ModalChapters
	ModalSearchFilters
	ModalPlaylist
	ModalPalette
	ModalCast
)

// ActiveModal returns the highest-priority currently open modal overlay.
func (s *State) ActiveModal() ModalKind {
	switch {
	case s.ShowStillWatching:
		return ModalStillWatching
	case s.ShowPalette:
		return ModalPalette
	case s.ShowCastModal:
		return ModalCast
	case s.ShowQualityModal:
		return ModalQuality
	case s.ShowSearchFilters:
		return ModalSearchFilters
	case s.ShowPlaylistModal:
		return ModalPlaylist
	case s.ShowChapters:
		return ModalChapters
	case s.ShowSettings:
		return ModalSettings
	case s.ShowHelp:
		return ModalHelp
	default:
		return ModalNone
	}
}

// CloseAllModals closes every modal overlay flag in one authoritative place so
// no two modal overlays can ever remain open simultaneously.
func (s *State) CloseAllModals() {
	s.ShowHelp = false
	s.ShowSettings = false
	s.ShowQualityModal = false
	s.ShowStillWatching = false
	s.StillWatchingIdx = 0
	s.ShowChapters = false
	s.ShowSearchFilters = false
	s.ShowPlaylistModal = false
	s.PlaylistCreating = false
	s.ShowPalette = false
	s.ShowCastModal = false
}

// OpenExclusiveModal closes all other modals and activates kind.
func (s *State) OpenExclusiveModal(kind ModalKind) *State {
	defer s.syncMouseSnapshot()
	s.CloseAllModals()
	switch kind {
	case ModalHelp:
		s.ShowHelp = true
	case ModalSettings:
		s.ShowSettings = true
	case ModalQuality:
		s.ShowQualityModal = true
		s.QualityIdx = s.currentQualityOptionIndex()
	case ModalStillWatching:
		s.ShowStillWatching = true
		s.StillWatchingIdx = 0
	case ModalChapters:
		s.ShowChapters = true
	case ModalSearchFilters:
		s.ShowSearchFilters = true
	case ModalPlaylist:
		s.ShowPlaylistModal = true
	case ModalPalette:
		s.ShowPalette = true
	case ModalCast:
		s.ShowCastModal = true
		s.CastIdx = 0
	}
	return s
}
