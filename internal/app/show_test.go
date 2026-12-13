package app

import (
	"fmt"
	"image"
	"testing"
	"time"

	"gioui.org/layout"
	"github.com/gregdel/pepe/internal/driver"
	polochon "github.com/odwrtw/polochon/lib"
	"github.com/odwrtw/polochon/lib/papi"
)

func TestHeadlessShowListVisibility(t *testing.T) {
	f := newHeadlessFixture(t)
	show := f.app.client.shows["show-one"]
	show.Seasons = make(map[int]*papi.Season)
	for season := 1; season <= 20; season++ {
		episodes := make(map[int]*papi.Episode)
		if season < 20 {
			for ep := 1; ep <= 30; ep++ {
				episodes[ep] = headlessEpisode(season, ep, fmt.Sprintf("Episode %02d", ep))
			}
		}
		show.Seasons[season] = &papi.Season{Episodes: episodes}
	}
	f.app.pushShowDetail(&MediaItem{ID: "show-one", Title: "Fixture Show", Type: mediaKindShow})
	f.app.detail.enteredAt = time.Now().Add(-detailFadeDuration)
	if err := f.driver.Resize(1280, 720); err != nil {
		t.Fatal(err)
	}
	s := f.app.detail.show
	frame := func(t *testing.T) {
		t.Helper()
		if err := f.driver.Frame(); err != nil {
			t.Fatal(err)
		}
		if err := f.driver.Settle(); err != nil {
			t.Fatal(err)
		}
	}
	visible := func(t *testing.T, name string, list *layout.List, cursor int) {
		t.Helper()
		pos := list.Position
		last := pos.First + pos.Count - 1
		if pos.Count == 0 || cursor < pos.First || cursor > last ||
			(cursor == pos.First && pos.Offset > 0) || (cursor == last && pos.OffsetLast < 0) {
			t.Fatalf("%s cursor %d not fully visible: %+v", name, cursor, pos)
		}
	}
	for range 12 {
		headlessKey(t, f, "RightArrow")
	}
	headlessKey(t, f, "DownArrow")
	for range 18 {
		headlessKey(t, f, "DownArrow")
	}
	for _, size := range []image.Point{image.Pt(900, 600), image.Pt(1280, 720)} {
		if err := f.driver.Resize(size.X, size.Y); err != nil {
			t.Fatal(err)
		}
		visible(t, "tabs after resize", &s.tabsList, s.seasonCursor)
		visible(t, "episodes after resize", &s.epList, s.epCursor)
	}

	for _, tc := range []struct {
		name   string
		list   *layout.List
		cursor *int
	}{
		{"tabs", &s.tabsList, &s.seasonCursor},
		{"episodes", &s.epList, &s.epCursor},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Put a non-selected row partly beyond the leading edge, then select it.
			tc.list.Position.First, tc.list.Position.Offset = 4, 5
			*tc.cursor = 5
			frame(t)
			pos := tc.list.Position
			if pos.First != 4 || pos.Offset <= 0 || pos.OffsetLast >= 0 || pos.Count < 3 {
				t.Fatalf("fixture needs clipped first and last rows: %+v", pos)
			}
			*tc.cursor = pos.First
			frame(t)
			visible(t, tc.name+" first", tc.list, *tc.cursor)

			// Recreate a trailing partial row and select it without resizing.
			tc.list.Position.First, tc.list.Position.Offset = 4, 5
			*tc.cursor = 5
			frame(t)
			pos = tc.list.Position
			if pos.OffsetLast >= 0 {
				t.Fatalf("fixture needs a clipped last row: %+v", pos)
			}
			*tc.cursor = pos.First + pos.Count - 1
			frame(t)
			visible(t, tc.name+" last", tc.list, *tc.cursor)
		})
	}

	// Switching from a scrolled episode list to an empty season and back must
	// restore the highlighted episode without scrolling the empty list.
	s.focus = focusTabs
	s.seasonCursor = 18
	frame(t)
	wantEpisode := s.epCursor
	headlessKey(t, f, "RightArrow")
	if s.seasonCursor != 19 || s.epCursor != 0 || !headlessHasLabel(f.driver.Tree(), "No episodes") {
		t.Fatal("empty season did not render with the episode cursor reset")
	}
	headlessKey(t, f, "DownArrow")
	headlessKey(t, f, "DownArrow")
	if s.epCursor != 0 || s.currentEpisode() != nil {
		t.Fatal("navigation moved the cursor in an empty season")
	}
	s.focus = focusTabs
	headlessKey(t, f, "LeftArrow")
	if s.epCursor != wantEpisode {
		t.Fatalf("episode cursor after empty season = %d, want %d", s.epCursor, wantEpisode)
	}
	visible(t, "episodes after empty season", &s.epList, s.epCursor)
}

func TestHeadlessShowWithoutSeasons(t *testing.T) {
	f := newHeadlessFixture(t)
	f.app.client.shows["show-one"].Seasons = nil
	f.app.pushShowDetail(&MediaItem{ID: "show-one", Type: mediaKindShow})
	if f.app.detail != nil {
		t.Fatal("opened a show with no seasons")
	}
}

func TestEpisodeDisplayParts(t *testing.T) {
	node := &DynamicNode{
		Label: "S01E03 - Signal Bloom",
		Episode: &papi.Episode{ShowEpisode: &polochon.ShowEpisode{
			Season:  1,
			Episode: 3,
			Title:   "Signal Bloom",
		}},
	}
	code, title := episodeDisplayParts(node)
	if code != "S01E03" || title != "Signal Bloom" {
		t.Fatalf("episodeDisplayParts() = (%q, %q), want (S01E03, Signal Bloom)", code, title)
	}
}

func TestBuildShowSummary(t *testing.T) {
	show := testShow("tt001", "Show", 2001)
	show.Rating = 8.3
	show.Seasons = map[int]*papi.Season{1: {Episodes: map[int]*papi.Episode{1: testEpisode(time.Time{})}}}
	if got, want := buildShowSummary(show), "2001  ·  8.3/10  ·  1 season  ·  1 episode"; got != want {
		t.Fatalf("buildShowSummary() = %q, want %q", got, want)
	}

	show.Year, show.Rating, show.Seasons = 0, 0, nil
	if got, want := buildShowSummary(show), "0 seasons  ·  0 episodes"; got != want {
		t.Fatalf("buildShowSummary() without metadata = %q, want %q", got, want)
	}
}

func TestBuildEpisodeMetaLine(t *testing.T) {
	ep := &papi.Episode{ShowEpisode: &polochon.ShowEpisode{
		Aired:     "2018-02-26",
		Runtime:   45,
		Rating:    8.3,
		BaseVideo: polochon.BaseVideo{VideoMetadata: polochon.VideoMetadata{ReleaseGroup: "TECHNICAL"}},
	}}
	if got, want := buildEpisodeMetaLine(ep), "Aired Feb 26, 2018  ·  45 min  ·  8.3/10"; got != want {
		t.Fatalf("buildEpisodeMetaLine() = %q, want %q", got, want)
	}
}

func TestPushShowDetailInitialFocus(t *testing.T) {
	for _, tc := range []struct {
		name       string
		seasons    map[int][]int
		wantFocus  showFocusZone
		wantSeason int
	}{
		{"single season", map[int][]int{1: {1, 2}}, focusEpisodes, 0},
		{"multiple seasons", map[int][]int{1: {1}, 2: {1, 2}}, focusTabs, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := restoreShow(tc.seasons)
			a := &App{client: &APIClient{shows: map[string]*papi.Show{item.media.ID: item.show}}, progress: newProgressStore()}
			a.progress.recordPlayback(episodeMediaKey(item.media.ID, tc.wantSeason+1, 2), 300, 0, false)
			a.pushShowDetail(item.media)

			if s := a.detail.show; s.focus != tc.wantFocus || s.seasonCursor != tc.wantSeason || s.epCursor != 1 {
				t.Fatalf("opened with focus %v at (%d, %d), want %v at (%d, 1)", s.focus, s.seasonCursor, s.epCursor, tc.wantFocus, tc.wantSeason)
			}
		})
	}
}

func TestPushShowDetailSelectsResumeEpisode(t *testing.T) {
	show := testShow("tt002", "Show", 2002)
	show.Seasons = map[int]*papi.Season{}
	for season := 1; season <= 2; season++ {
		episodes := map[int]*papi.Episode{}
		for episode := 1; episode <= 3; episode++ {
			episodes[episode] = headlessEpisode(season, episode, "E")
		}
		show.Seasons[season] = &papi.Season{Season: season, Episodes: episodes}
	}
	ep := func(season, episode int) string { return episodeMediaKey(show.ImdbID, season, episode) }

	for _, tc := range []struct {
		name            string
		watched         []string
		started         []string
		season, episode int
	}{
		{name: "nothing watched", season: 0, episode: 0},
		{name: "after the furthest watched", watched: []string{ep(1, 1), ep(1, 3), ep(1, 2)}, season: 1, episode: 0},
		{name: "started episode", watched: []string{ep(1, 1)}, started: []string{ep(1, 2)}, season: 0, episode: 1},
		{name: "watched after a started one", started: []string{ep(1, 2)}, watched: []string{ep(2, 1)}, season: 1, episode: 1},
		{name: "finished show", watched: []string{ep(2, 3)}, season: 0, episode: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{client: &APIClient{shows: map[string]*papi.Show{show.ImdbID: show}}, progress: newProgressStore()}
			for _, key := range tc.started {
				a.progress.recordPlayback(key, 600, 0, false)
			}
			for _, key := range tc.watched {
				a.progress.toggleWatched(key)
			}
			a.pushShowDetail(&MediaItem{ID: show.ImdbID, Title: show.Title, Type: mediaKindShow})
			s := a.detail.show
			if s.focus != focusTabs || s.seasonCursor != tc.season || s.epCursor != tc.episode {
				t.Fatalf("opened on season %d, episode %d, zone %v; want season %d, episode %d on the tabs",
					s.seasonCursor, s.epCursor, s.focus, tc.season, tc.episode)
			}
		})
	}
}

func TestShowSeasonRemembersEpisode(t *testing.T) {
	item := restoreShow(map[int][]int{3: {1, 2, 3}, 4: {2, 4}})
	for name, focus := range map[string]showFocusZone{"tabs": focusTabs, "episodes": focusEpisodes} {
		t.Run(name, func(t *testing.T) {
			s := &showPage{seasons: createSeasonNodes(item.show), epCursor: 2, focus: focus}
			s.right()
			assertShowEpisode(t, s, 4, 2, focus)
			s.left()
			assertShowEpisode(t, s, 3, 3, focus)
		})
	}
}

func TestShowSeasonRestoresEpisodeAfterRefresh(t *testing.T) {
	item := restoreShow(map[int][]int{3: {1, 3, 7}, 4: {1}})
	for _, tc := range []struct {
		name     string
		episodes []int
		want     int
	}{
		{"inserted before", []int{1, 2, 3, 7}, 3},
		{"removed with higher", []int{1, 2, 7}, 7},
		{"removed with only lower", []int{0, 1, 2}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			updated := restoreShow(map[int][]int{2: {1}, 3: tc.episodes, 4: {1}})
			for _, away := range []bool{false, true} {
				s := &showPage{seasons: createSeasonNodes(item.show), epCursor: 1}
				if away {
					s.right()
				}
				s.reseat(createSeasonNodes(updated.show))
				if away {
					assertShowEpisode(t, s, 4, 1, focusEpisodes)
					s.left()
				}
				assertShowEpisode(t, s, 3, tc.want, focusEpisodes)
			}
		})
	}
	t.Run("current season removed", func(t *testing.T) {
		item := restoreShow(map[int][]int{3: {1}, 4: {1, 2}})
		s := &showPage{seasons: createSeasonNodes(item.show)}
		s.right()
		s.down()
		s.left()

		updated := restoreShow(map[int][]int{4: {1, 2}})
		s.reseat(createSeasonNodes(updated.show))
		assertShowEpisode(t, s, 4, 2, focusEpisodes)
	})
}

func TestShowSeasonMemoryStartsFromResumeAndEndsWithPage(t *testing.T) {
	item := restoreShow(map[int][]int{3: {1, 2, 3}, 4: {1}})
	a := &App{client: &APIClient{shows: map[string]*papi.Show{item.media.ID: item.show}}, progress: newProgressStore()}
	a.progress.recordPlayback(episodeMediaKey(item.media.ID, 3, 2), 300, 0, false)
	a.pushShowDetail(item.media)
	s := a.detail.show
	assertShowEpisode(t, s, 3, 2, focusTabs)
	s.right()
	s.left()
	assertShowEpisode(t, s, 3, 2, focusTabs)

	s.down()
	s.down()
	s.right()
	s.left()
	assertShowEpisode(t, s, 3, 3, focusEpisodes)
	a.popDetail()
	a.pushShowDetail(item.media)
	assertShowEpisode(t, a.detail.show, 3, 2, focusTabs)
}

func TestShowSeasonMemoryWhenPlaybackRevealsEpisode(t *testing.T) {
	item := restoreShow(map[int][]int{3: {1, 2}, 4: {1, 2, 3}})
	s := &showPage{seasons: createSeasonNodes(item.show), epCursor: 1, focus: focusTabs}
	a := &App{detail: &detailScreen{kind: detailShow, show: s}}
	a.revealEpisode(episodeMediaKey(item.media.ID, 4, 3))
	assertShowEpisode(t, s, 4, 3, focusEpisodes)
	s.left()
	assertShowEpisode(t, s, 3, 2, focusEpisodes)
	s.right()
	assertShowEpisode(t, s, 4, 3, focusEpisodes)
}

func TestHeadlessShowSeasonMemoryAcrossKeyAndTabClick(t *testing.T) {
	f := newHeadlessFixture(t)
	f.app.client.shows["show-one"].Seasons[2].Episodes[2] = headlessEpisode(2, 2, "Second Episode")
	f.app.pushShowDetail(&MediaItem{ID: "show-one", Title: "Fixture Show", Type: mediaKindShow})
	if err := f.driver.Refresh(); err != nil {
		t.Fatal(err)
	}
	s := f.app.detail.show
	headlessKey(t, f, "DownArrow")
	headlessKey(t, f, "DownArrow")
	assertShowEpisode(t, s, 1, 2, focusEpisodes)
	headlessKey(t, f, "RightArrow")
	assertShowEpisode(t, s, 2, 1, focusEpisodes)
	headlessKey(t, f, "DownArrow")
	assertShowEpisode(t, s, 2, 2, focusEpisodes)
	headlessKey(t, f, "LeftArrow")
	assertShowEpisode(t, s, 1, 2, focusEpisodes)
	headlessClick(t, f, driver.ClickTarget{Label: "Season 2", Occurrence: 1})
	assertShowEpisode(t, s, 2, 2, focusTabs)
	headlessClick(t, f, driver.ClickTarget{Label: "Season 1", Occurrence: 1})
	assertShowEpisode(t, s, 1, 2, focusTabs)
}

func assertShowEpisode(t *testing.T, s *showPage, season, episode int, focus showFocusZone) {
	t.Helper()
	node := s.currentEpisode()
	if node == nil || node.Episode == nil {
		t.Fatalf("no episode selected; want S%02dE%02d", season, episode)
	}
	if ep := node.Episode; ep.Season != season || ep.Episode != episode || s.focus != focus {
		t.Fatalf("selected S%02dE%02d with focus %v; want S%02dE%02d with focus %v", ep.Season, ep.Episode, s.focus, season, episode, focus)
	}
}

func TestHandleShowKeysChangeSeasonFromEpisodes(t *testing.T) {
	a := &App{detail: &detailScreen{}}
	s := &showPage{focus: focusEpisodes, seasons: []*DynamicNode{{}, {}}, epCursor: 2}

	a.handleShowAction(actionRight, s)
	if s.seasonCursor != 1 || s.epCursor != 0 || s.focus != focusEpisodes {
		t.Fatalf("right = season %d, episode %d, zone %v; want season 1, episode 0 in episodes", s.seasonCursor, s.epCursor, s.focus)
	}
	a.handleShowAction(actionLeft, s)
	if a.detail == nil || s.seasonCursor != 0 || s.focus != focusEpisodes {
		t.Fatalf("left = season %d, zone %v, detail %v; want season 0 in episodes", s.seasonCursor, s.focus, a.detail)
	}
	a.handleShowAction(actionLeft, s)
	if a.detail != nil {
		t.Fatal("left from the first season's episodes did not exit show details")
	}
}

func TestHandleShowKeysLeftSelectsPreviousSeasonFromTabs(t *testing.T) {
	for _, action := range []inputAction{actionLeft} {
		t.Run("left", func(t *testing.T) {
			a := &App{detail: &detailScreen{}}
			s := &showPage{
				focus:        focusTabs,
				seasonCursor: 1,
				seasons:      []*DynamicNode{{}, {}},
			}

			a.handleShowAction(action, s)

			if a.detail == nil {
				t.Fatal("left exited while season tabs had focus")
			}
			if s.seasonCursor != 0 {
				t.Fatalf("season cursor = %d, want 0", s.seasonCursor)
			}
		})
	}
}

func TestHandleShowKeysLeftExitsFromFirstSeasonTab(t *testing.T) {
	a := &App{detail: &detailScreen{}}
	s := &showPage{focus: focusTabs, seasons: []*DynamicNode{{}}}

	a.handleShowAction(actionLeft, s)

	if a.detail != nil {
		t.Fatal("left from the first season tab did not exit show details")
	}
}
