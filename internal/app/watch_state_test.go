package app

import (
	"testing"

	"github.com/odwrtw/polochon/lib/papi"
)

func newWatchStateApp() (*App, *papi.Show) {
	show := testShow("tt-show", "Show", 2020)
	show.Seasons = map[int]*papi.Season{}
	for season := 1; season <= 2; season++ {
		episodes := map[int]*papi.Episode{}
		for episode := 1; episode <= 2; episode++ {
			episodes[episode] = headlessEpisode(season, episode, "E")
		}
		show.Seasons[season] = &papi.Season{Season: season, Episodes: episodes}
	}
	client := &APIClient{
		movies: map[string]*papi.Movie{"tt-movie": testMovie("tt-movie", "Movie", 2020)},
		shows:  map[string]*papi.Show{"tt-show": show},
	}
	return &App{client: client, progress: newProgressStore()}, show
}

func TestMovieWatchState(t *testing.T) {
	a, _ := newWatchStateApp()
	key := movieMediaKey("tt-movie")
	if state, _ := a.movieWatchState("tt-movie"); state != watchStateNone {
		t.Fatalf("fresh movie = %v, want none", state)
	}
	a.progress.recordPlayback(key, 600, 0, false)
	if state, pos := a.movieWatchState("tt-movie"); state != watchStateInProgress || pos != 600 {
		t.Fatalf("started movie = %v at %v, want in progress at 600", state, pos)
	}
	a.progress.toggleWatched(key)
	if state, _ := a.movieWatchState("tt-movie"); state != watchStateWatched {
		t.Fatalf("marked movie = %v, want watched", state)
	}
	// A partial rewatch keeps the movie watched, like its detail page.
	a.progress.recordPlayback(key, 900, 0, false)
	if state, _ := a.movieWatchState("tt-movie"); state != watchStateWatched {
		t.Fatalf("rewatched movie = %v, want watched", state)
	}
	if state, _ := a.movieWatchState("missing"); state != watchStateNone {
		t.Fatalf("unknown movie = %v, want none", state)
	}
}

func TestShowWatchState(t *testing.T) {
	a, show := newWatchStateApp()
	check := func(t *testing.T, want watchState, wantWatched int) {
		t.Helper()
		state, watched, total := a.showWatchState("tt-show")
		if state != want || watched != wantWatched || total != 4 {
			t.Fatalf("show = %v %d/%d, want %v %d/4", state, watched, total, want, wantWatched)
		}
	}
	check(t, watchStateNone, 0)

	// A resume position alone starts the show; the cache follows progress.
	a.progress.recordPlayback(episodeMediaKey("tt-show", 1, 1), 300, 0, false)
	check(t, watchStateInProgress, 0)
	a.progress.toggleWatched(episodeMediaKey("tt-show", 1, 1))
	check(t, watchStateInProgress, 1)

	// A canapé pull counts too.
	a.progress.applyRemoteWatched(map[string]bool{
		episodeMediaKey("tt-show", 1, 2): true,
		episodeMediaKey("tt-show", 2, 1): true,
		episodeMediaKey("tt-show", 2, 2): true,
	}, nil)
	check(t, watchStateWatched, 4)

	// A refresh that adds an episode replaces the show, so the cache misses.
	refreshed := *show
	refreshed.Seasons = map[int]*papi.Season{1: show.Seasons[1], 2: show.Seasons[2], 3: {Season: 3,
		Episodes: map[int]*papi.Episode{1: headlessEpisode(3, 1, "New")}}}
	a.client.shows["tt-show"] = &refreshed
	if state, watched, total := a.showWatchState("tt-show"); state != watchStateInProgress || watched != 4 || total != 5 {
		t.Fatalf("refreshed show = %v %d/%d, want in progress 4/5", state, watched, total)
	}

	empty := testShow("tt-empty", "Empty", 2020)
	a.client.shows["tt-empty"] = empty
	if state, _, _ := a.showWatchState("tt-empty"); state != watchStateNone {
		t.Fatalf("show without episodes = %v, want none", state)
	}
}

func TestWatchStatusText(t *testing.T) {
	for _, tc := range []struct{ got, want string }{
		{movieWatchStatus(watchStateNone, 0), ""},
		{movieWatchStatus(watchStateWatched, 0), "Watched"},
		{movieWatchStatus(watchStateInProgress, 3723), "In progress · resume from 1:02:03"},
		{movieWatchStatus(watchStatePlaying, 0), "Now playing"},
		{showWatchStatus(watchStateNone, 0, 4), ""},
		{showWatchStatus(watchStateInProgress, 1, 4), "In progress · 1 of 4 episodes watched"},
		{showWatchStatus(watchStateInProgress, 1000, 1200), "In progress · 1,000 of 1,200 episodes watched"},
		{showWatchStatus(watchStateWatched, 1, 1), "Watched · 1 episode"},
		{showWatchStatus(watchStatePlaying, 0, 4), "Now playing"},
	} {
		if tc.got != tc.want {
			t.Errorf("status = %q, want %q", tc.got, tc.want)
		}
	}
}
