package app

import (
	"fmt"

	"gioui.org/widget"
	"github.com/odwrtw/polochon/lib/papi"
)

// watchState is how far a catalog title has been watched, as its row and
// preview show it.
type watchState uint8

const (
	watchStateNone watchState = iota
	watchStateInProgress
	watchStateWatched
	watchStatePlaying
)

// showWatchSummary caches a show's episode counts for one progress revision.
type showWatchSummary struct {
	show    *papi.Show // the library's show it was computed from
	watched int        // available episodes marked watched
	total   int        // available episodes
	started bool       // some unwatched episode has a resume position
}

// movieWatchState returns the state of a catalog movie and its resume position.
// A watched movie stays watched while it is being rewatched.
func (a *App) movieWatchState(id string) (watchState, float64) {
	movie, ok := a.client.getMovie(id)
	if !ok || movie.Movie == nil {
		return watchStateNone, 0
	}
	key := movieMediaKey(movie.ImdbID)
	switch {
	case key == a.playingMediaKey():
		return watchStatePlaying, 0
	case a.progress.watched(key):
		return watchStateWatched, 0
	}
	if pos := a.progress.position(key); pos > 0 {
		return watchStateInProgress, pos
	}
	return watchStateNone, 0
}

// showWatchState returns the state of a catalog show with how many of its
// available episodes are watched. A show is watched once every episode the
// library has is, and in progress once any is watched or started.
func (a *App) showWatchState(id string) (state watchState, watched, total int) {
	show, ok := a.client.getShow(id)
	if !ok || show.Show == nil {
		return watchStateNone, 0, 0
	}
	if playing := a.playingMediaKey(); playing != "" && showHasEpisode(show, playing) {
		state = watchStatePlaying
	}
	sum := a.showWatchSummary(show)
	if state == watchStatePlaying {
		return state, sum.watched, sum.total
	}
	switch {
	case sum.total > 0 && sum.watched == sum.total:
		state = watchStateWatched
	case sum.watched > 0 || sum.started:
		state = watchStateInProgress
	}
	return state, sum.watched, sum.total
}

// showWatchSummary counts a show's watched episodes, cached until progress
// changes or a refresh replaces the show, since rows are drawn every frame.
func (a *App) showWatchSummary(show *papi.Show) showWatchSummary {
	if a.showStates == nil || a.showStatesRev != a.progress.rev {
		a.showStates = make(map[string]showWatchSummary)
		a.showStatesRev = a.progress.rev
	}
	if sum, ok := a.showStates[show.ImdbID]; ok && sum.show == show {
		return sum
	}
	sum := showWatchSummary{show: show}
	for _, season := range show.Seasons {
		if season == nil {
			continue
		}
		for _, ep := range season.Episodes {
			if ep == nil || ep.ShowEpisode == nil {
				continue
			}
			sum.total++
			key := episodeMediaKey(show.ImdbID, ep.Season, ep.Episode)
			if a.progress.watched(key) {
				sum.watched++
			} else if a.progress.position(key) > 0 {
				sum.started = true
			}
		}
	}
	a.showStates[show.ImdbID] = sum
	return sum
}

// showHasEpisode reports whether key is one of show's available episodes.
func showHasEpisode(show *papi.Show, key string) bool {
	for _, season := range show.Seasons {
		if season == nil {
			continue
		}
		for _, ep := range season.Episodes {
			if ep != nil && ep.ShowEpisode != nil && episodeMediaKey(show.ImdbID, ep.Season, ep.Episode) == key {
				return true
			}
		}
	}
	return false
}

// watchStateIcon is the icon that marks state, nil for none.
func watchStateIcon(state watchState) *widget.Icon {
	switch state {
	case watchStatePlaying:
		return playIcon
	case watchStateWatched:
		return watchedIcon
	case watchStateInProgress:
		return inProgressIcon
	}
	return nil
}

// mediaWatchState returns a catalog title's state.
func (a *App) mediaWatchState(media *MediaItem) watchState {
	if media == nil {
		return watchStateNone
	}
	if media.Type == mediaKindShow {
		state, _, _ := a.showWatchState(media.ID)
		return state
	}
	state, _ := a.movieWatchState(media.ID)
	return state
}

// movieWatchStatus is the movie preview's status line, or "" for none.
func movieWatchStatus(state watchState, pos float64) string {
	switch state {
	case watchStatePlaying:
		return "Now playing"
	case watchStateWatched:
		return "Watched"
	case watchStateInProgress:
		return "In progress · resume from " + formatResumePos(pos)
	}
	return ""
}

// showWatchStatus is the show preview's status line, or "" for none.
func showWatchStatus(state watchState, watched, total int) string {
	switch state {
	case watchStatePlaying:
		return "Now playing"
	case watchStateWatched:
		return "Watched · " + plural(total, "episode")
	case watchStateInProgress:
		return fmt.Sprintf("In progress · %d of %s watched", watched, plural(total, "episode"))
	}
	return ""
}
