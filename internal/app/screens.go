package app

import (
	"time"

	"gioui.org/layout"
)

// ── Detail screens ────────────────────────────────────────────────────────────
//
// The UI has two levels: the browse screen (radix tree navigation) and an
// optional full-screen detail page pushed on top of it. App.detail == nil means
// the browse screen is active. Detail pages never nest deeper than one level.

type detailKind int

const (
	detailMovie detailKind = iota
	detailShow
)

// detailScreen is a pushed full-screen page.
type detailScreen struct {
	kind      detailKind
	enteredAt time.Time // for the fade-in transition

	// movie page
	movieID    string
	movieTitle string

	// show page
	show *showPage
}

// showFocusZone identifies which part of the show page has focus.
type showFocusZone int

const (
	focusEpisodes showFocusZone = iota
	focusTabs
)

// showPage holds the state of the show detail page: season tabs + episode list.
type showPage struct {
	showID  string
	title   string
	seasons []*DynamicNode
	version int // counts reseats, so refreshed lists snap (showMotionKey)

	seasonCursor      int
	epCursor          int
	focus             showFocusZone
	rememberedEpisode map[string]int // season label → episode number

	// persistent scroll state (must survive between frames)
	tabsList   layout.List
	epList     layout.List
	infoList   layout.List
	tabsMotion listMotion
	epMotion   listMotion
}

// currentSeason returns the selected season node, or nil when empty.
func (s *showPage) currentSeason() *DynamicNode {
	if s.seasonCursor < 0 || s.seasonCursor >= len(s.seasons) {
		return nil
	}
	return s.seasons[s.seasonCursor]
}

// currentEpisode returns the focused episode node, or nil when none.
func (s *showPage) currentEpisode() *DynamicNode {
	season := s.currentSeason()
	if season == nil || s.epCursor < 0 || s.epCursor >= len(season.Children) {
		return nil
	}
	return season.Children[s.epCursor]
}

// switchSeason moves the season cursor by delta (clamped), restoring the
// new season's remembered episode or starting at its first episode.
func (s *showPage) switchSeason(delta int) {
	next := min(max(s.seasonCursor+delta, 0), len(s.seasons)-1)
	if next != s.seasonCursor {
		s.rememberEpisode()
		s.seasonCursor = next
		s.restoreEpisode(0)
	}
}

// rememberEpisode saves the highlighted episode number for the current season.
func (s *showPage) rememberEpisode() {
	if episode := s.currentEpisode(); episode != nil && episode.Episode != nil {
		if s.rememberedEpisode == nil {
			s.rememberedEpisode = make(map[string]int)
		}
		s.rememberedEpisode[s.currentSeason().Label] = episode.Episode.Episode
	}
}

// restoreEpisode selects the first number at or above the remembered one, else
// the last lower. If nothing is remembered, it uses fallback as the index.
func (s *showPage) restoreEpisode(fallback int) {
	s.epCursor = 0
	season := s.currentSeason()
	if season == nil {
		return
	}
	number, ok := s.rememberedEpisode[season.Label]
	if !ok {
		s.epCursor = max(0, min(fallback, len(season.Children)-1))
		return
	}
	// Episodes are sorted by number. Choose the first at or above the
	// remembered number, or the last lower one if none is high enough.
	for i, node := range season.Children {
		if node.Episode == nil {
			continue
		}
		s.epCursor = i
		if node.Episode.Episode >= number {
			break
		}
	}
}

// reseat replaces the seasons with refreshed ones, keeping the selected season
// by label (or clamping its old index) and restoring that season's episode.
// A removed episode selects the next higher number, or the closest lower one.
func (s *showPage) reseat(seasons []*DynamicNode) {
	season := s.currentSeason()
	s.rememberEpisode()
	s.seasons = seasons
	s.version++
	s.seasonCursor = max(0, min(s.seasonCursor, len(seasons)-1))
	if season != nil {
		for i, node := range seasons {
			if node.Label == season.Label {
				s.seasonCursor = i
				break
			}
		}
	}
	s.restoreEpisode(s.epCursor)
}

// up moves the focus/cursor up: within the episode list, then to the tabs.
func (s *showPage) up() {
	if s.focus == focusTabs {
		return
	}
	if s.epCursor == 0 {
		s.focus = focusTabs
		return
	}
	s.epCursor--
}

// down moves the focus/cursor down: from the tabs into the episode list, then
// within the episode list (clamped at the last episode).
func (s *showPage) down() {
	if s.focus == focusTabs {
		s.focus = focusEpisodes
		return
	}
	season := s.currentSeason()
	if season == nil {
		return
	}
	if s.epCursor < len(season.Children)-1 {
		s.epCursor++
	}
}

// revealEpisode focuses the episode with key on the open show page, so
// Enter resumes where a playlist stopped.
func (a *App) revealEpisode(key string) {
	if a.detail == nil || a.detail.kind != detailShow || a.detail.show == nil {
		return
	}
	s := a.detail.show
	for si, season := range s.seasons {
		for ei, node := range season.Children {
			if node.Episode != nil && episodeMediaKey(node.ShowID, node.Episode.Season, node.Episode.Episode) == key {
				if si != s.seasonCursor {
					s.rememberEpisode()
				}
				s.seasonCursor, s.epCursor, s.focus = si, ei, focusEpisodes
				return
			}
		}
	}
}

// resumeEpisode returns the season and episode cursors a show page opens on:
// the furthest episode, in show order, that is watched or started: the next
// one if watched, itself if only started. It is the first episode when nothing
// is, or when the last episode is watched, so a finished show reopens at its
// start. Order rather than time decides, since canapé pulls carry no time.
func (a *App) resumeEpisode(seasons []*DynamicNode) (season, episode int) {
	if a.progress == nil {
		return 0, 0
	}
	type cursor struct{ season, episode int }
	var order []cursor
	last, after := -1, false // furthest touched episode; resume after it
	for si, s := range seasons {
		for ei, node := range s.Children {
			order = append(order, cursor{si, ei})
			if node.Episode == nil {
				continue
			}
			key := episodeMediaKey(node.ShowID, node.Episode.Season, node.Episode.Episode)
			switch {
			case a.progress.watched(key):
				last, after = len(order)-1, true
			case a.progress.position(key) > 0:
				last, after = len(order)-1, false
			}
		}
	}
	if after {
		last++
	}
	if last < 0 || last >= len(order) {
		return 0, 0
	}
	return order[last].season, order[last].episode
}

// left switches to the previous season.
func (s *showPage) left() { s.switchSeason(-1) }

// right switches to the next season (both focus zones).
func (s *showPage) right() { s.switchSeason(1) }

// ── Transitions on App ────────────────────────────────────────────────────────

// pushMovieDetail opens the full-screen detail page for a movie.
func (a *App) pushMovieDetail(media *MediaItem) {
	a.detail = &detailScreen{
		kind:       detailMovie,
		enteredAt:  time.Now(),
		movieID:    media.ID,
		movieTitle: media.Title,
	}
	a.detailList.Position = layout.Position{}
	a.detailScrolls = false
}

// pushShowDetail opens the full-screen detail page for a show. Does nothing
// when the show has no seasons/episodes.
func (a *App) pushShowDetail(media *MediaItem) {
	show, ok := a.client.getShow(media.ID)
	if !ok {
		return
	}
	seasonNodes := createSeasonNodes(show)
	if len(seasonNodes) == 0 {
		return
	}
	seasonCursor, epCursor := a.resumeEpisode(seasonNodes)
	focus := focusTabs
	if len(seasonNodes) == 1 {
		focus = focusEpisodes
	}
	a.detail = &detailScreen{
		kind:      detailShow,
		enteredAt: time.Now(),
		show: &showPage{
			showID:       show.ImdbID,
			title:        media.Title,
			seasons:      seasonNodes,
			seasonCursor: seasonCursor,
			epCursor:     epCursor,
			focus:        focus,
			tabsList:     layout.List{Axis: layout.Horizontal},
			epList:       layout.List{Axis: layout.Vertical},
			infoList:     layout.List{Axis: layout.Vertical},
		},
	}
}

// refreshDetail moves the open detail page to the refreshed library: a show
// page rebuilds its seasons and keeps its focus (reseat). It closes when the
// title, or every episode of a show, is gone.
func (a *App) refreshDetail() {
	d := a.detail
	if d == nil {
		return
	}
	switch d.kind {
	case detailMovie:
		if _, ok := a.client.getMovie(d.movieID); !ok {
			a.detail = nil
		}
	case detailShow:
		var seasons []*DynamicNode
		if show, ok := a.client.getShow(d.show.showID); ok {
			seasons = createSeasonNodes(show)
		}
		if len(seasons) == 0 {
			a.detail = nil
			return
		}
		d.show.reseat(seasons)
	}
}

// popDetail returns to the browse screen.
func (a *App) popDetail() {
	a.detail = nil
}
