package app

import (
	"image"
	"log/slog"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/odwrtw/polochon/lib/papi"
)

func newRestoreTestApp(movies, shows []*listingItem) *App {
	a := newModeTestApp(movies, shows)
	a.images = newAsyncCache[paint.ImageOp](1, 0)
	a.thumbs = newAsyncCache[paint.ImageOp](1, 0)
	a.backdrops = newAsyncCache[backdrop](1, 0)
	publishRefresh(a, movies, shows, false)
	return a
}

// publishRefresh publishes a new library and, when apply is set, applies it as
// a successful refresh does.
func publishRefresh(a *App, movies, shows []*listingItem, apply bool) {
	movieMap := make(map[string]*papi.Movie, len(movies))
	for _, item := range movies {
		movieMap[item.media.ID] = item.movie
	}
	showMap := make(map[string]*papi.Show, len(shows))
	for _, item := range shows {
		showMap[item.media.ID] = item.show
	}
	snapshot := buildLibrarySnapshot(radixListingBuilder{}, movies, shows)
	a.client.publishLibrary(movieMap, showMap, movies, shows, snapshot)
	if apply {
		a.applyRefreshResult(snapshot)
	}
}

func restoreMovies(titles ...string) []*listingItem {
	items := make([]*listingItem, 0, len(titles))
	for _, title := range titles {
		items = append(items, newMovieListingItem(testMovie("id:"+title, title, 0)))
	}
	return items
}

// selectRow moves to the row spelling target in the current node.
func selectRow(t *testing.T, a *App, target string) {
	t.Helper()
	nav := a.browse.nav
	for i, child := range nav.getCurrentNode().Children {
		if nav.getCurrentPath()+child.Label == target {
			nav.cursor = i
			return
		}
	}
	t.Fatalf("no row %q under %q", target, nav.getCurrentPath())
}

func selectedRow(a *App) string {
	nav := a.browse.nav
	child := nav.getSelectedChild()
	if child == nil {
		return ""
	}
	return nav.getCurrentPath() + child.Label
}

func TestRefreshKeepsBrowsePosition(t *testing.T) {
	for _, tc := range []struct {
		name       string
		open       []string // rows entered after the Movies section root
		selected   string
		refreshed  []string
		wantPath   string
		wantSelect string
	}{
		{"prefix group", nil, "Star ", []string{"Avatar", "Star Trek", "Star Wars", "Star Gate"}, "", "Star "},
		{"title in group", []string{"Star "}, "Star Wars", []string{"Avatar", "Star Gate", "Star Trek", "Star Wars"}, "Star ", "Star Wars"},
		// Only the title is gone: its neighbour in the same group is selected.
		{"removed title", []string{"Star "}, "Star Wars", []string{"Avatar", "Star Gate", "Star Trek"}, "Star ", "Star Trek"},
		// The group is gone: the row closest to the title is selected.
		{"collapsed group", []string{"Star "}, "Star Wars", []string{"Avatar", "Star Trek"}, "", "Star Trek"},
		// The selected group became a title, with rows added above it.
		{"group to title", nil, "Star ", []string{"Alien", "Avatar", "Brazil", "Star Trek"}, "", "Star Trek"},
		// A sibling split the selected group, and a larger group now sorts above it.
		{"split group", nil, "Star ", []string{"Alien", "Aliens", "Amelie", "Avatar", "Stamp", "Star Trek", "Star Wars"}, "", "Sta"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newRestoreTestApp(restoreMovies("Avatar", "Star Trek", "Star Wars"), nil)
			a.browse.nav.resetToSection(SectionMovies, a.sectionRoot(SectionMovies))
			for _, row := range tc.open {
				selectRow(t, a, row)
				a.browse.nav.goForward(a.browse.nav.getSelectedChild())
			}
			selectRow(t, a, tc.selected)

			publishRefresh(a, restoreMovies(tc.refreshed...), nil, true)

			nav := a.browse.nav
			if nav.isAtRoot() || nav.section != SectionMovies || nav.getCurrentPath() != tc.wantPath || selectedRow(a) != tc.wantSelect {
				t.Fatalf("after refresh: path %q, selected %q, want %q, %q", nav.getCurrentPath(), selectedRow(a), tc.wantPath, tc.wantSelect)
			}
		})
	}
}

func TestRefreshRestoresInactiveBrowsePosition(t *testing.T) {
	for _, tc := range []struct {
		name       string
		refreshed  []string
		wantPath   string
		wantSelect string
	}{
		{"keeps title after reorder", []string{"Avatar", "Star Gate", "Star Trek", "Star Wars"}, "Star ", "Star Wars"},
		{"removed title", []string{"Avatar", "Star Gate", "Star Trek"}, "Star ", "Star Trek"},
		{"collapsed group", []string{"Avatar", "Star Trek"}, "", "Star Trek"},
		{"empty Movies", nil, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newRestoreTestApp(restoreMovies("Avatar", "Star Trek", "Star Wars"), nil)
			a.navigateForward()
			selectRow(t, a, "Star ")
			a.navigateForward()
			selectRow(t, a, "Star Wars")
			a.toggleSection()
			a.applyListingMode(ListingModeDateAdded)

			publishRefresh(a, restoreMovies(tc.refreshed...), nil, true)

			a.applyListingMode(ListingModeTitle)
			a.toggleSection()
			nav := a.browse.nav
			if nav.isAtRoot() || nav.section != SectionMovies || nav.path[0] != a.sectionRoot(SectionMovies) || nav.getCurrentPath() != tc.wantPath || selectedRow(a) != tc.wantSelect {
				t.Fatalf("restored path %q, selected %q, want %q, %q in the refreshed Movies tree", nav.getCurrentPath(), selectedRow(a), tc.wantPath, tc.wantSelect)
			}
		})
	}
}

func TestRefreshKeepsHomeAndEmptySection(t *testing.T) {
	a := newRestoreTestApp(restoreMovies("Avatar"), nil)
	a.browse.nav.section = SectionShows
	a.browse.nav.returnToHome()
	publishRefresh(a, restoreMovies("Avatar", "Brazil"), nil, true)
	if nav := a.browse.nav; !nav.isAtRoot() || nav.cursor != int(SectionShows) {
		t.Fatalf("home after refresh: path %d, cursor %d, want Shows selected", len(nav.path), nav.cursor)
	}

	a.browse.nav.resetToSection(SectionShows, a.sectionRoot(SectionShows))
	publishRefresh(a, restoreMovies("Avatar"), nil, true)
	if nav := a.browse.nav; !nav.isAtSectionRoot() || nav.section != SectionShows {
		t.Fatal("refresh left the empty Shows section")
	}
}

func restoreShow(seasons map[int][]int) *listingItem {
	show := testShow("tt900", "Show", 2001)
	show.Seasons = make(map[int]*papi.Season, len(seasons))
	for season, episodes := range seasons {
		s := &papi.Season{Episodes: make(map[int]*papi.Episode, len(episodes))}
		for _, episode := range episodes {
			s.Episodes[episode] = headlessEpisode(season, episode, "")
		}
		show.Seasons[season] = s
	}
	return newShowListingItem(show)
}

func TestRefreshKeepsShowDetail(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		refreshed               map[int][]int
		wantSeason, wantEpisode int
	}{
		{"specials added", map[int][]int{0: {1}, 1: {1, 2}, 2: {1, 2, 3}}, 2, 2},
		{"episode added before", map[int][]int{1: {1, 2}, 2: {0, 1, 2, 3}}, 1, 3},
		{"episode removed", map[int][]int{1: {1, 2}, 2: {1, 2}}, 1, 1},
		{"season removed", map[int][]int{1: {1, 2}}, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := restoreShow(map[int][]int{1: {1, 2}, 2: {1, 2, 3}})
			a := newRestoreTestApp(nil, []*listingItem{item})
			a.pushShowDetail(item.media)
			detail := a.detail
			s := detail.show
			s.seasonCursor, s.epCursor, s.focus = 1, 2, focusEpisodes

			publishRefresh(a, nil, []*listingItem{restoreShow(tc.refreshed)}, true)

			if a.detail != detail || s.focus != focusEpisodes || s.seasonCursor != tc.wantSeason || s.epCursor != tc.wantEpisode {
				t.Fatalf("detail after refresh: kept %v, season %d, episode %d, want %d, %d", a.detail == detail, s.seasonCursor, s.epCursor, tc.wantSeason, tc.wantEpisode)
			}
		})
	}
}

func TestRefreshKeepsSingleSeasonFocus(t *testing.T) {
	for name, focus := range map[string]showFocusZone{"episodes": focusEpisodes, "tabs": focusTabs} {
		t.Run(name, func(t *testing.T) {
			oneSeason := map[int][]int{1: {1, 2}}
			item := restoreShow(oneSeason)
			a := newRestoreTestApp(nil, []*listingItem{item})
			a.pushShowDetail(item.media)
			detail := a.detail
			if focus == focusTabs {
				a.handleDetailAction(actionUp)
			}
			for _, seasons := range []map[int][]int{oneSeason, {1: {1, 2}, 2: {1}}} {
				publishRefresh(a, nil, []*listingItem{restoreShow(seasons)}, true)
				if a.detail != detail || detail.show.focus != focus || len(detail.show.seasons) != len(seasons) {
					t.Fatalf("after refresh to %d seasons: kept page %v, focus %v, want focus %v", len(seasons), a.detail == detail, detail.show.focus, focus)
				}
			}
		})
	}
}

// TestRefreshedShowListsSnap checks that a refresh moving the selected season
// tab or episode row snaps the focused list rather than gliding over new
// contents.
func TestRefreshedShowListsSnap(t *testing.T) {
	for name, focus := range map[string]showFocusZone{"tabs": focusTabs, "episodes": focusEpisodes} {
		t.Run(name, func(t *testing.T) {
			item := restoreShow(map[int][]int{1: {1, 2}, 2: {1, 2, 3}})
			shows := []*listingItem{item}
			client := &APIClient{showItems: shows, snapshot: buildLibrarySnapshot(radixListingBuilder{}, nil, shows), log: slog.Default()}
			a := New(client, nil, &Config{MPVPath: "mpv"}, nil, nil)
			publishRefresh(a, nil, shows, false)
			a.pushShowDetail(item.media)
			s := a.detail.show
			s.seasonCursor, s.epCursor, s.focus = 1, 2, focus

			frame := func(now time.Time) bool {
				var ops op.Ops
				a.inMotion = false
				gtx := C{Ops: &ops, Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(800, 400))}
				a.showTabs(gtx, s)
				a.showEpisodeList(gtx, s)
				return a.inMotion
			}
			now := time.Unix(1_700_000_000, 0)
			for i := 0; frame(now); i++ {
				if i == 100 {
					t.Fatal("show lists never settled")
				}
				now = now.Add(16 * time.Millisecond)
			}

			publishRefresh(a, nil, []*listingItem{restoreShow(map[int][]int{2: {2, 3, 4}, 3: {1, 2}})}, true)
			if s.seasonCursor != 0 || s.epCursor != 1 {
				t.Fatalf("refresh selected season %d, episode %d, want 0, 1", s.seasonCursor, s.epCursor)
			}
			if frame(now) {
				t.Error("refreshed show list animated")
			}
		})
	}
}

func TestRefreshClosesDetailOfRemovedTitle(t *testing.T) {
	movie := newMovieListingItem(testMovie("tt001", "Avatar", 0))
	show := restoreShow(map[int][]int{1: {1}})
	for _, open := range []func(*App){
		func(a *App) { a.pushMovieDetail(movie.media) },
		func(a *App) { a.pushShowDetail(show.media) },
	} {
		a := newRestoreTestApp([]*listingItem{movie}, []*listingItem{show})
		open(a)
		if a.detail == nil {
			t.Fatal("detail did not open")
		}
		publishRefresh(a, nil, nil, true)
		if a.detail != nil {
			t.Fatalf("detail of a removed %v stayed open", a.detail.kind)
		}
	}
}
