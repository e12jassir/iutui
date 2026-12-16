package i18n

// ViewStrings holds user-facing strings for internal/tui/views and internal/quick.
type ViewStrings struct {
	// Quick selector
	QuickNoMatches string
	QuickBadgeLive string

	// Player bar
	PlayerTitle           string
	PlayerOpening         string
	PlayerNothingPlaying  string
	PlayerOpeningInMPV    string
	PlayerSelected        string
	PlayerQueueBadge      string
	PlayerQueueCountBadge string
	PlayerSubBadge        string
	PlayerSubActiveBadge  string

	// Cards & grids
	LoadingVideos      string
	LoadingLive        string
	EmptyView          string
	EmptyLive          string
	BadgeLive          string
	BadgePlaying       string
	BadgeSaved         string
	LoadingChannel     string
	EmptyChannel       string
	SearchingQuery     string
	YouTubeResults     string
	NoResultsFor       string
	PressSlashToSearch string
	RelToday           string
	RelHoursAgo        string
	RelYesterday       string
	RelDaysAgo         string
	RelWeeksAgo        string
	RelMonthsAgo       string
	RelYearsAgo        string
	DownloadQueued     string
	ViewsSuffix        string
	WatchingSuffix     string

	// Sidebar & mini-guide tabs
	TabHome           string
	TabMusic          string
	TabSubscriptions  string
	TabHistory        string
	TabWatchLater     string
	TabPlaylists      string
	TabLiked          string
	TabDownloads      string
	TabUnknown        string
	ShortTabSubs      string
	ShortTabDownloads string
	ShortTabHistory   string

	// Render & navigation
	SuggestionsTitle     string
	TooSmallTitle        string
	TooSmallCurrent      string
	TooSmallHint         string
	SearchPlaceholder    string
	ChipChannel          string
	SidebarMain          string
	SidebarLibrary       string
	SidebarSubscriptions string
	SidebarNoChannels    string
	SidebarMoreSubs      string
	HeaderSearch         string
	HeaderChannel        string

	// Overlays: Quality
	QualityTitle  string
	QualityFooter string

	// Overlays: Settings
	SettingsHeader     string
	SettingsEnabled    string
	SettingsDisabled   string
	SettingsFooter     string
	SettingsPanelTitle string

	// Overlays: Still Watching
	StillWatchingPanelTitle  string
	StillWatchingTitle       string
	StillWatchingBadgeTracks string
	StillWatchingBadgeIdle   string
	StillWatchingLine1       string
	StillWatchingLine2       string
	StillWatchingPaused      string
	StillWatchingPausedBadge string
	StillWatchingIdleSub     string
	StillWatchingBtnContinue string
	StillWatchingBtnPause    string
	StillWatchingFooter      string
	StillWatchingContinue    string
	StillWatchingKeepPaused  string

	// Overlays: Help
	HelpSecNav       string
	HelpNavMove      string
	HelpNavSide      string
	HelpNavTabs      string
	HelpNavSearch    string
	HelpNavReload    string
	HelpSecLib       string
	HelpLibSave      string
	HelpLibSub       string
	HelpLibQueue     string
	HelpSecPlay      string
	HelpPlayStart    string
	HelpPlayPause    string
	HelpPlaySeek     string
	HelpPlaySpeed    string
	HelpPlayAudio    string
	HelpPlayChapters string
	HelpPlaySync     string
	HelpPlaySubsPiP  string
	HelpSecSys       string
	HelpSysAutoplay  string
	HelpSysTheme     string
	HelpSysSettings  string
	HelpSysQuit      string
	HelpHeader       string
	HelpFooter       string
	HelpPanelTitle   string

	// Overlays: Queue
	QueueTitle         string
	QueueEmpty         string
	QueueEmptyHint     string
	QueueTrackN        string
	QueueFooter        string
	QueueSideTitle     string
	QueueSideEmpty     string
	QueueSideMix       string
	QueueSideQueued    string
	QueueSidePlaying   string
	QueueSidePaused    string
	QueueSideNextUp    string
	QueueSidePlayed    string
	QueueSideUpNextHdr string
	QueueSideFooter    string
	QueueSidePanel     string

	// Overlays: Chapters
	ChaptersTitle  string
	ChaptersFooter string

	// Overlays: Lyrics
	LyricsSearching        string
	LyricsCloseHint        string
	LyricsTryAltHint       string
	LyricsUnavailable      string
	LyricsPanelTitle       string
	LyricsInstrumental     string
	LyricsFullscreenFooter string
	LyricsManualScrollTag  string
	LyricsUpNextPrefix     string

	// Video Details & Comments
	DetailsPanelTitle     string
	DetailsTabInfo        string
	DetailsTabComments    string
	DetailsTabRelated     string
	DetailsLoading        string
	DetailsNoDesc         string
	DetailsTimestampsHdr  string
	DetailsCommentsEmpty  string
	DetailsCommentsLoad   string
	DetailsRelatedEmpty   string
	DetailsSortTop        string
	DetailsSortNewest     string
	DetailsLoadMoreHint   string
	DetailsLoadingMore    string
	DetailsPinned         string
	DetailsCreator        string
	DetailsFooterInfo     string
	DetailsFooterComments string
	DetailsFooterRelated  string

	// Search Filters & Pagination
	FilterModalTitle  string
	FilterModalApply  string
	FilterModalReset  string
	FilterModalFooter string
	SearchFilterBadge string // {summary}

	// Channel Tabs & Playlists
	ChannelTabVideos    string
	ChannelTabPopular   string
	ChannelTabLive      string
	ChannelTabPlaylists string
	HeaderPlaylist      string // {title}
	LoadingPlaylist     string
	EmptyPlaylist       string
	PlaylistLocalTag    string
	PlaylistModalTitle  string
	PlaylistModalCreate string
	PlaylistModalPrompt string
	PlaylistModalFooter string
	PlaylistCountFmt    string // {n}
	HelpPlayExtras      string
	HelpDetailsSearch   string

	// Command Palette
	PaletteTitle       string
	PalettePlaceholder string
	PaletteEmpty       string
	PaletteFooter      string
}

func esViewStrings() ViewStrings {
	return ViewStrings{
		QuickNoMatches: "  Sin coincidencias",
		QuickBadgeLive: "🔴 EN VIVO",

		PlayerTitle:           "Reproductor",
		PlayerOpening:         "Abriendo...",
		PlayerNothingPlaying:  "Sin reproducción activa",
		PlayerOpeningInMPV:    "Abriendo en mpv: {title}",
		PlayerSelected:        "Seleccionado: {title}",
		PlayerQueueBadge:      "󰲸 Cola",
		PlayerQueueCountBadge: "󰲸 Cola ({n})",
		PlayerSubBadge:        "󰂚 Sub",
		PlayerSubActiveBadge:  "󰂞 Sub",

		LoadingVideos:      "Cargando videos...",
		LoadingLive:        "Buscando directos en vivo...",
		EmptyView:          "No hay videos en esta vista. Presiona '/' para buscar o 'r' para recargar.",
		EmptyLive:          "Sin directos en vivo ahora mismo. Pulsa '/' para buscar o '[' para volver.",
		BadgeLive:          "● EN VIVO",
		BadgePlaying:       "󰎈 Sonando",
		BadgeSaved:         "󰥔 Guardado",
		LoadingChannel:     "Cargando canal...",
		EmptyChannel:       "No hay videos disponibles para este canal. Pulsa Esc para volver.",
		SearchingQuery:     "Buscando \"{query}\"...",
		YouTubeResults:     "Resultados de YouTube",
		NoResultsFor:       "Sin resultados para \"{query}\".",
		PressSlashToSearch: "Presiona '/' para buscar videos en YouTube.",
		RelToday:           "hoy",
		RelHoursAgo:        "hace {n} h",
		RelYesterday:       "ayer",
		RelDaysAgo:         "hace {n} d",
		RelWeeksAgo:        "hace {n} sem",
		RelMonthsAgo:       "hace {n} m",
		RelYearsAgo:        "hace {n} a",
		DownloadQueued:     "⬇ En cola...",

		SuggestionsTitle:     "Sugerencias",
		TooSmallTitle:        "Terminal demasiado pequeña",
		TooSmallCurrent:      "Actual: {w}x{h} · Mín: {mw}x{mh}",
		TooSmallHint:         "Amplía la ventana",
		SearchPlaceholder:    "Buscar en YouTube...",
		ChipChannel:          "Canal",
		SidebarMain:          " PRINCIPAL",
		SidebarLibrary:       " BIBLIOTECA",
		SidebarSubscriptions: " SUSCRIPCIONES",
		SidebarNoChannels:    "  (sin canales)",
		SidebarMoreSubs:      "  +{n} más",
		HeaderSearch:         "Búsqueda: {query}",
		HeaderChannel:        "Canal: {title}",

		QualityTitle:  "🎬 Calidad, Ahorro y Solo Audio",
		QualityFooter: "  [↑/↓] Mover · [Enter/Click] Aplicar · [1-5] · [Esc]",

		SettingsHeader:     " ⚙ Configuración · iutui",
		SettingsEnabled:    "● ACTIVADO",
		SettingsDisabled:   "○ DESACTIVADO",
		SettingsFooter:     "~/.config/iutui/config  ·  ↑/↓ Mover · ←/→/Enter Cambiar · [?] Atajos · Esc",
		SettingsPanelTitle: "Configuración",

		StillWatchingPanelTitle:  "Autoplay",
		StillWatchingTitle:       " 󰏤 ¿Todavía estás viendo?",
		StillWatchingBadgeTracks: "󰑖 {n} pistas · Autoplay",
		StillWatchingBadgeIdle:   "󰔟 Sin actividad · Autoplay",
		StillWatchingLine1:       "La reproducción automática se pausó tras varias pistas sin actividad.",
		StillWatchingLine2:       "sin actividad reciente y se pausó automáticamente.",
		StillWatchingPaused:      "En pausa: {track}",
		StillWatchingPausedBadge: "⏸ En pausa",
		StillWatchingIdleSub:     "Reproducción en espera",
		StillWatchingBtnContinue: "▶ Continuar",
		StillWatchingBtnPause:    "⏸ Mantener en pausa",
		StillWatchingFooter:      "←/→ Elegir · Enter Confirmar · Esc Pausa · A Autoplay",
		StillWatchingContinue:    "  [Enter / Space] Continuar viendo",
		StillWatchingKeepPaused:  "  [Esc / q]       Mantener en pausa",

		HelpSecNav:       "NAVEGACIÓN & VISTAS",
		HelpNavMove:      "Mover selección (o puntero)",
		HelpNavSide:      "Lateral / Sidebar / Tarjeta",
		HelpNavTabs:      "Pestañas · Cambiar foco",
		HelpNavSearch:    "Buscar · Cambiar filtro",
		HelpNavReload:    "Recargar · Abrir canal",
		HelpSecLib:       "BIBLIOTECA & COLA",
		HelpLibSave:      "Guardar · Me gusta",
		HelpLibSub:       "Suscribir · Añadir a cola",
		HelpLibQueue:     "Ver Cola · Descargar",
		HelpSecPlay:      "REPRODUCCIÓN (MPV)",
		HelpPlayStart:    "Reproducir (auto / audio / video)",
		HelpPlayPause:    "Pausa · Siguiente · Anterior",
		HelpPlaySeek:     "Saltar ±10s · Volumen ±5",
		HelpPlaySpeed:    "Velocidad 0.5..2x · Repetir pista",
		HelpPlayAudio:    "Solo audio · Mix Radio",
		HelpPlayChapters: "Capítulos · Letras · Calidad",
		HelpPlaySync:     "Sync letra ±0.5s · Fuente CC",
		HelpPlaySubsPiP:  "Subtítulos CC · Picture-in-Picture",
		HelpSecSys:       "SISTEMA & AJUSTES",
		HelpSysAutoplay:  "Activar/desactivar Autoplay",
		HelpSysTheme:     "SponsorBlock · Cambiar tema",
		HelpSysSettings:  "Configuración · Esta ayuda",
		HelpSysQuit:      "Volver/Cerrar · Salir",
		HelpHeader:       " ⌨ Atajos de teclado · iutui",
		HelpFooter:       "Pulsa [S] Configuración  ·  Click o [?] / [Esc] para cerrar",
		HelpPanelTitle:   "Atajos de teclado",

		QueueTitle:         " 󰲸 Cola de reproducción ({n})",
		QueueEmpty:         "Cola vacía — añade pistas con 'q'",
		QueueEmptyHint:     "Usa [q] para añadir al final o [U] para reproducir siguiente",
		QueueTrackN:        "Pista {n}",
		QueueFooter:        "↑/↓ Mover · Enter Saltar · J/K Orden · S Mezclar · x Quitar · c Limpiar · Esc",
		QueueSideTitle:     " 󰲸 Cola · Mix ({n})",
		QueueSideEmpty:     "Cola vacía — añade pistas con 'q'",
		QueueSideMix:       "Mix / Cola",
		QueueSideQueued:    "En cola",
		QueueSidePlaying:   "Sonando",
		QueueSidePaused:    "En pausa",
		QueueSideNextUp:    "Siguiente",
		QueueSidePlayed:    "Escuchada",
		QueueSideUpNextHdr: "A continuación",
		QueueSideFooter:    "↑/↓ · Enter · J/K · S · x Quitar · c Limpiar · Esc",
		QueueSidePanel:     "Cola",

		ChaptersTitle:  "📑 Capítulos del video",
		ChaptersFooter: "  [j/k] Navegar · [Enter/Click] Saltar · [Esc/o] Cerrar",

		LyricsSearching:        "Buscando letra...",
		LyricsCloseHint:        "[L] o [Esc] para cerrar",
		LyricsTryAltHint:       "[y] probar otra fuente · [L] cerrar",
		ViewsSuffix:            "vistas",
		WatchingSuffix:         "viendo",
		TabHome:                "Inicio",
		TabMusic:               "Música",
		TabSubscriptions:       "Suscripciones",
		TabHistory:             "Historial",
		TabWatchLater:          "Ver más tarde",
		TabPlaylists:           "Playlists",
		TabLiked:               "Me gusta",
		TabDownloads:           "Descargas",
		TabUnknown:             "Desconocido",
		ShortTabSubs:           "Subs",
		ShortTabDownloads:      "Desc",
		ShortTabHistory:        "Hist",
		LyricsUnavailable:      "Sin letra disponible",
		LyricsPanelTitle:       "♫ Letras",
		LyricsInstrumental:     "♪  ·  ·  ·",
		LyricsFullscreenFooter: "Espacio pausa · j/k+Enter saltar · ,/. ±10s · z/Z sync · y fuente · v vista · F panel · Esc salir",
		LyricsManualScrollTag:  "scroll manual · [0] centrar",
		LyricsUpNextPrefix:     "Siguiente",

		DetailsPanelTitle:     " 󰋼 Detalles del video",
		DetailsTabInfo:        "Info",
		DetailsTabComments:    "Comentarios",
		DetailsTabRelated:     "Relacionados",
		DetailsLoading:        "Cargando detalles...",
		DetailsNoDesc:         "Sin descripción disponible",
		DetailsTimestampsHdr:  "Marcas de tiempo (Enter/Click para saltar)",
		DetailsCommentsEmpty:  "Sin comentarios disponibles",
		DetailsCommentsLoad:   "Cargando comentarios...",
		DetailsRelatedEmpty:   "Sin videos relacionados",
		DetailsSortTop:        "Destacados",
		DetailsSortNewest:     "Recientes",
		DetailsLoadMoreHint:   "[N] Cargar más",
		DetailsLoadingMore:    "Cargando más...",
		DetailsPinned:         "Fijado",
		DetailsCreator:        "Creador",
		DetailsFooterInfo:     "1-3 Pestaña · ↑/↓ Desplazar · Enter Saltar marca · Esc",
		DetailsFooterComments: "1-3 Pestaña · ↑/↓ · s Orden · N Más · Esc",
		DetailsFooterRelated:  "1-3 Pestaña · ↑/↓ · Enter Play · q Cola · g Canal",

		FilterModalTitle:  "🔍 Filtros de búsqueda",
		FilterModalApply:  "Aplicar búsqueda",
		FilterModalReset:  "Restablecer",
		FilterModalFooter: "  [↑/↓] Campo · [←/→/Enter] Cambiar · [r] Reset · [Esc] Cerrar",
		SearchFilterBadge: "Filtro: {summary}",

		ChannelTabVideos:    "Videos",
		ChannelTabPopular:   "Populares",
		ChannelTabLive:      "En vivo",
		ChannelTabPlaylists: "Playlists",
		HeaderPlaylist:      "Playlist: {title}",
		LoadingPlaylist:     "Cargando playlist...",
		EmptyPlaylist:       "No hay videos en esta playlist. Pulsa Esc para volver.",
		PlaylistLocalTag:    "Playlist local",
		PlaylistModalTitle:  "♫ Guardar en playlist",
		PlaylistModalCreate: "+ Crear nueva playlist",
		PlaylistModalPrompt: "Nombre de la nueva playlist:",
		PlaylistModalFooter: "  [↑/↓] Mover · [Enter] Alternar/Crear · [d] Borrar · [Esc]",
		PlaylistCountFmt:    "{n} videos",
		HelpPlayExtras:      "Silenciar · Loop A-B · Temporizador",
		HelpDetailsSearch:   "Detalles · Filtros · Playlists · Más",

		PaletteTitle:       "⌘ Paleta de comandos",
		PalettePlaceholder: "Escribe una acción o atajo...",
		PaletteEmpty:       "  Sin comandos coincidentes",
		PaletteFooter:      "  [↑/↓] Mover · [Enter] Ejecutar · [Esc] Cerrar",
	}
}

func enViewStrings() ViewStrings {
	return ViewStrings{
		QuickNoMatches: "  No matches",
		QuickBadgeLive: "🔴 LIVE",

		PlayerTitle:           "Player",
		PlayerOpening:         "Opening...",
		PlayerNothingPlaying:  "Nothing playing",
		PlayerOpeningInMPV:    "Opening in mpv: {title}",
		PlayerSelected:        "Selected: {title}",
		PlayerQueueBadge:      "󰲸 Queue",
		PlayerQueueCountBadge: "󰲸 Queue ({n})",
		PlayerSubBadge:        "󰂚 Sub",
		PlayerSubActiveBadge:  "󰂞 Sub",

		LoadingVideos:      "Loading videos...",
		LoadingLive:        "Searching live streams...",
		EmptyView:          "No videos in this view. Press '/' to search or 'r' to reload.",
		EmptyLive:          "No live streams right now. Press '/' to search or '[' to go back.",
		BadgeLive:          "● LIVE",
		BadgePlaying:       "󰎈 Playing",
		BadgeSaved:         "󰥔 Saved",
		LoadingChannel:     "Loading channel...",
		EmptyChannel:       "No videos available for this channel. Press Esc to go back.",
		SearchingQuery:     "Searching \"{query}\"...",
		YouTubeResults:     "YouTube Results",
		NoResultsFor:       "No results for \"{query}\".",
		PressSlashToSearch: "Press '/' to search videos on YouTube.",
		RelToday:           "today",
		RelHoursAgo:        "{n}h ago",
		RelYesterday:       "yesterday",
		RelDaysAgo:         "{n}d ago",
		RelWeeksAgo:        "{n}w ago",
		RelMonthsAgo:       "{n}mo ago",
		RelYearsAgo:        "{n}y ago",
		DownloadQueued:     "⬇ Queued...",

		SuggestionsTitle:     "Suggestions",
		TooSmallTitle:        "Terminal too small",
		TooSmallCurrent:      "Current: {w}x{h} · Min: {mw}x{mh}",
		TooSmallHint:         "Resize the window",
		SearchPlaceholder:    "Search YouTube...",
		ChipChannel:          "Channel",
		SidebarMain:          " MAIN",
		SidebarLibrary:       " LIBRARY",
		SidebarSubscriptions: " SUBSCRIPTIONS",
		SidebarNoChannels:    "  (no channels)",
		SidebarMoreSubs:      "  +{n} more",
		HeaderSearch:         "Search: {query}",
		HeaderChannel:        "Channel: {title}",

		QualityTitle:  "🎬 Quality, Data Saver & Audio Only",
		QualityFooter: "  [↑/↓] Move · [Enter/Click] Apply · [1-5] · [Esc]",

		SettingsHeader:     " ⚙ Settings · iutui",
		SettingsEnabled:    "● ENABLED",
		SettingsDisabled:   "○ DISABLED",
		SettingsFooter:     "~/.config/iutui/config  ·  ↑/↓ Move · ←/→/Enter Change · [?] Shortcuts · Esc",
		SettingsPanelTitle: "Settings",

		StillWatchingPanelTitle:  "Autoplay",
		StillWatchingTitle:       " 󰏤 Still watching?",
		StillWatchingBadgeTracks: "󰑖 {n} tracks · Autoplay",
		StillWatchingBadgeIdle:   "󰔟 Idle · Autoplay",
		StillWatchingLine1:       "Autoplay paused after several tracks with no recent activity.",
		StillWatchingLine2:       "without recent activity and paused automatically.",
		StillWatchingPaused:      "Paused: {track}",
		StillWatchingPausedBadge: "⏸ Paused",
		StillWatchingIdleSub:     "Playback on hold",
		StillWatchingBtnContinue: "▶ Continue",
		StillWatchingBtnPause:    "⏸ Keep paused",
		StillWatchingFooter:      "←/→ Select · Enter Confirm · Esc Pause · A Autoplay",
		StillWatchingContinue:    "  [Enter / Space] Continue watching",
		StillWatchingKeepPaused:  "  [Esc / q]       Keep paused",

		HelpSecNav:       "NAVIGATION & VIEWS",
		HelpNavMove:      "Move selection (or pointer)",
		HelpNavSide:      "Side / Sidebar / Card",
		HelpNavTabs:      "Tabs · Switch focus",
		HelpNavSearch:    "Search · Switch filter",
		HelpNavReload:    "Reload · Open channel",
		HelpSecLib:       "LIBRARY & QUEUE",
		HelpLibSave:      "Save · Like",
		HelpLibSub:       "Subscribe · Add to queue",
		HelpLibQueue:     "View Queue · Download",
		HelpSecPlay:      "PLAYBACK (MPV)",
		HelpPlayStart:    "Play (auto / audio / video)",
		HelpPlayPause:    "Pause · Next · Previous",
		HelpPlaySeek:     "Seek ±10s · Volume ±5",
		HelpPlaySpeed:    "Speed 0.5..2x · Loop track",
		HelpPlayAudio:    "Audio only · Mix Radio",
		HelpPlayChapters: "Chapters · Lyrics · Quality",
		HelpPlaySync:     "Lyrics sync ±0.5s · CC source",
		HelpPlaySubsPiP:  "Subtitles CC · Picture-in-Picture",
		HelpSecSys:       "SYSTEM & SETTINGS",
		HelpSysAutoplay:  "Toggle Autoplay",
		HelpSysTheme:     "SponsorBlock · Switch theme",
		HelpSysSettings:  "Settings · This help",
		HelpSysQuit:      "Back/Close · Quit",
		HelpHeader:       " ⌨ Keyboard Shortcuts · iutui",
		HelpFooter:       "Press [S] Settings  ·  Click or [?] / [Esc] to close",
		HelpPanelTitle:   "Keyboard Shortcuts",

		QueueTitle:         " 󰲸 Playback Queue ({n})",
		QueueEmpty:         "Queue empty — add tracks with 'q'",
		QueueEmptyHint:     "Press [q] to append or [U] to play next",
		QueueTrackN:        "Track {n}",
		QueueFooter:        "↑/↓ Move · Enter Jump · J/K Reorder · S Shuffle · x Remove · c Clear · Esc",
		QueueSideTitle:     " 󰲸 Queue · Mix ({n})",
		QueueSideEmpty:     "Queue empty — add tracks with 'q'",
		QueueSideMix:       "Mix / Queue",
		QueueSideQueued:    "Queued",
		QueueSidePlaying:   "Playing",
		QueueSidePaused:    "Paused",
		QueueSideNextUp:    "Up next",
		QueueSidePlayed:    "Played",
		QueueSideUpNextHdr: "Up next",
		QueueSideFooter:    "↑/↓ · Enter · J/K · S · x Remove · c Clear · Esc",
		QueueSidePanel:     "Queue",

		ChaptersTitle:  "📑 Video Chapters",
		ChaptersFooter: "  [j/k] Navigate · [Enter/Click] Jump · [Esc/o] Close",

		LyricsSearching:        "Searching lyrics...",
		LyricsCloseHint:        "[L] or [Esc] to close",
		LyricsTryAltHint:       "[y] try alternate source · [L] close",
		LyricsUnavailable:      "No lyrics available",
		LyricsPanelTitle:       "♫ Lyrics",
		LyricsInstrumental:     "♪  ·  ·  ·",
		LyricsFullscreenFooter: "Space pause · j/k+Enter jump · ,/. ±10s · z/Z sync · y source · v view · F panel · Esc exit",
		LyricsManualScrollTag:  "manual scroll · [0] center",
		LyricsUpNextPrefix:     "Up next",
		ViewsSuffix:            "views",
		WatchingSuffix:         "watching",
		TabHome:                "Home",
		TabMusic:               "Music",
		TabSubscriptions:       "Subscriptions",
		TabHistory:             "History",
		TabWatchLater:          "Watch later",
		TabPlaylists:           "Playlists",
		TabLiked:               "Liked",
		TabDownloads:           "Downloads",
		TabUnknown:             "Unknown",
		ShortTabSubs:           "Subs",
		ShortTabDownloads:      "Dls",
		ShortTabHistory:        "Hist",

		DetailsPanelTitle:     " 󰋼 Video Details",
		DetailsTabInfo:        "Info",
		DetailsTabComments:    "Comments",
		DetailsTabRelated:     "Related",
		DetailsLoading:        "Loading details...",
		DetailsNoDesc:         "No description available",
		DetailsTimestampsHdr:  "Timestamps (Enter/Click to seek)",
		DetailsCommentsEmpty:  "No comments available",
		DetailsCommentsLoad:   "Loading comments...",
		DetailsRelatedEmpty:   "No related videos",
		DetailsSortTop:        "Top",
		DetailsSortNewest:     "Newest",
		DetailsLoadMoreHint:   "[N] Load more",
		DetailsLoadingMore:    "Loading more...",
		DetailsPinned:         "Pinned",
		DetailsCreator:        "Creator",
		DetailsFooterInfo:     "1-3 Tab · ↑/↓ Scroll · Enter Jump timestamp · Esc",
		DetailsFooterComments: "1-3 Tab · ↑/↓ · s Sort · N More · Esc",
		DetailsFooterRelated:  "1-3 Tab · ↑/↓ · Enter Play · q Queue · g Channel",

		FilterModalTitle:  "🔍 Search Filters",
		FilterModalApply:  "Apply search",
		FilterModalReset:  "Reset",
		FilterModalFooter: "  [↑/↓] Field · [←/→/Enter] Cycle · [r] Reset · [Esc] Close",
		SearchFilterBadge: "Filter: {summary}",

		ChannelTabVideos:    "Videos",
		ChannelTabPopular:   "Popular",
		ChannelTabLive:      "Live",
		ChannelTabPlaylists: "Playlists",
		HeaderPlaylist:      "Playlist: {title}",
		LoadingPlaylist:     "Loading playlist...",
		EmptyPlaylist:       "No videos in this playlist. Press Esc to go back.",
		PlaylistLocalTag:    "Local playlist",
		PlaylistModalTitle:  "♫ Save to playlist",
		PlaylistModalCreate: "+ Create new playlist",
		PlaylistModalPrompt: "New playlist name:",
		PlaylistModalFooter: "  [↑/↓] Move · [Enter] Toggle/Create · [d] Delete · [Esc]",
		PlaylistCountFmt:    "{n} videos",
		HelpPlayExtras:      "Mute · A-B Loop · Sleep timer",
		HelpDetailsSearch:   "Details · Filters · Playlists · More",

		PaletteTitle:       "⌘ Command Palette",
		PalettePlaceholder: "Type a command or shortcut...",
		PaletteEmpty:       "  No matching commands",
		PaletteFooter:      "  [↑/↓] Move · [Enter] Run · [Esc] Close",
	}
}
