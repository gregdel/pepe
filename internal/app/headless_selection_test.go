package app

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"gioui.org/layout"
	"github.com/gregdel/pepe/internal/driver"
)

func headlessSelection(t *testing.T, f *headlessFixture) driver.Selection {
	t.Helper()
	if err := f.driver.Refresh(); err != nil {
		t.Fatal(err)
	}
	selected := driver.Selected(f.driver.Tree(), image.Rectangle{Max: f.driver.Size()})
	if len(selected) != 1 {
		t.Fatalf("selected nodes = %+v, want exactly one", selected)
	}
	return selected[0]
}

// The D-pad focus is exposed as the only selected semantic node, so headless
// tools can follow it without screenshots.
func TestHeadlessSelectionFollowsFocus(t *testing.T) {
	f := newHeadlessPrefixFixture(t, mediaKindShow)
	steps := []struct {
		key  string
		want string
	}{
		{"", "Movies"},
		{"DownArrow", "Shows"},
		{"LeftArrow", "Smart list"},
		{"RightArrow", "Shows"},
		{"RightArrow", "Up"},
		{"RightArrow", "Up"},
		{"DownArrow", "Up in the Air (2009)"},
	}
	for _, step := range steps {
		if step.key != "" {
			headlessKey(t, f, step.key)
		}
		if got := headlessSelection(t, f); got.Label != step.want {
			t.Fatalf("after %q selection = %+v, want label %q", step.key, got, step.want)
		}
	}

	headlessKey(t, f, "RightArrow")
	if f.app.detail == nil {
		t.Fatal("Right on a show terminal did not open its detail")
	}
	if episode := headlessSelection(t, f); !strings.Contains(episode.Label, "Pilot") {
		t.Fatalf("initial show detail selection = %+v, want the Pilot row", episode)
	}
	headlessKey(t, f, "UpArrow")
	if tab := headlessSelection(t, f); tab.Label != "Season 1" {
		t.Fatalf("selection after Up = %+v, want the season tab", tab)
	}
	if headlessHasLabel(f.driver.Tree(), "seasons") {
		t.Fatal("single-season tab shows the seasons hint")
	}
	headlessKey(t, f, "DownArrow")
	if episode := headlessSelection(t, f); !strings.Contains(episode.Label, "Pilot") {
		t.Fatalf("episode selection = %+v, want the Pilot row", episode)
	}

	// The popup owns the focus; the episode row drawn under it is not selected.
	f.app.subPopup = &SubtitlePopup{
		video: testMovie("movie-new", "New Movie", 2026),
		state: SubtitlePopupReady, entries: subtitleEntries(3),
		list: layout.List{Axis: layout.Vertical},
	}
	if subtitle := headlessSelection(t, f); !strings.Contains(subtitle.Label, "Release 00") {
		t.Fatalf("subtitle popup selection = %+v, want its first row", subtitle)
	}
}

func TestHeadlessBrowseRemembersScrolledSections(t *testing.T) {
	f := newHeadlessFixture(t)
	titles := make([]string, 26)
	for i := range titles {
		titles[i] = fmt.Sprintf("%c Movie", 'A'+i)
	}
	shows := []*listingItem{newShowListingItem(testShow("first", "First Show", 0)), newShowListingItem(testShow("second", "Second Show", 0))}
	publishRefresh(f.app, restoreMovies(titles...), shows, true)
	headlessKey(t, f, "RightArrow")
	for range 17 {
		headlessKey(t, f, "DownArrow")
	}
	original := headlessSelection(t, f)
	if original.Label != "R Movie" || f.app.leftList.Position.First == 0 {
		t.Fatalf("selected %+v at scroll %+v, want R Movie after scrolling", original, f.app.leftList.Position)
	}

	for _, step := range []struct{ key, want string }{
		{"Tab", "First Show"}, {"DownArrow", "Second Show"}, {"Tab", "R Movie"},
		{"Tab", "Second Show"}, {"Tab", "R Movie"},
		{"LeftArrow", "Movies"}, {"RightArrow", "R Movie"},
		{"Escape", "Movies"}, {"RightArrow", "R Movie"},
		{"RightArrow", "Play movie"}, {"LeftArrow", "R Movie"},
		{"RightArrow", "Play movie"}, {"Home", "Movies"}, {"RightArrow", "R Movie"},
	} {
		headlessKey(t, f, step.key)
		got := headlessSelection(t, f)
		if got.Label != step.want {
			t.Fatalf("after %s focus = %q, want %q", step.key, got.Label, step.want)
		}
		if got.Label == original.Label && f.app.leftList.Position.First == 0 {
			t.Fatalf("after %s the selected movie is not in the scrolled list", step.key)
		}
	}
}

func TestHeadlessBrowseRemembersSmartListAlias(t *testing.T) {
	f := newHeadlessFixture(t)
	publishRefresh(f.app, restoreMovies("Avatar", "The Star Track", "The Star Trek", "The Star Wars"), nil, true)
	key := func(name string) { headlessKey(t, f, name) }
	clickMode := func(label string) {
		t.Helper()
		id, ok := headlessButtonID(f.driver.Tree(), label)
		if !ok {
			t.Fatalf("missing mode rail entry %q", label)
		}
		headlessClick(t, f, driver.ClickTarget{ID: &id})
	}
	check := func(mode ListingMode, path, row string) {
		t.Helper()
		if gotMode, gotPath, gotRow := f.app.browse.library.mode, f.app.browse.nav.getCurrentPath(), selectedRow(f.app); gotMode != mode || gotPath != path || gotRow != row {
			t.Fatalf("browse = (%v, %q, %q), want (%v, %q, %q)", gotMode, gotPath, gotRow, mode, path, row)
		}
	}

	key("RightArrow") // Movies in Last added
	key("DownArrow")
	check(ListingModeDateAdded, "", "The Star Track")
	clickMode("Smart list")
	key("RightArrow") // back to the Movies list, at its own position
	check(ListingModeTitle, "", "Star ")
	key("DownArrow") // the other spelling, "The Star "
	key("RightArrow")
	key("RightArrow")
	key("DownArrow")
	check(ListingModeTitle, "The Star Tr", "The Star Trek")

	clickMode("Last added")
	check(ListingModeDateAdded, "", "The Star Track")
	key("DownArrow") // Smart list on the rail
	key("RightArrow")
	check(ListingModeTitle, "The Star Tr", "The Star Trek")
	key("Tab") // empty Shows section
	if nav := f.app.browse.nav; !nav.isAtSectionRoot() || nav.section != SectionShows || nav.getSelectedChild() != nil {
		t.Fatal("Tab did not enter the empty Shows section")
	}
	key("Tab")
	check(ListingModeTitle, "The Star Tr", "The Star Trek")
	key("Home")
	if got := headlessSelection(t, f).Label; got != "Movies" {
		t.Fatalf("Home selected %q, want Movies", got)
	}
	key("LeftArrow") // focus the rail from Home
	key("UpArrow")
	if got := headlessSelection(t, f).Label; got != "Last added" {
		t.Fatalf("rail selected %q, want Last added", got)
	}
	key("DownArrow")  // back to Smart list
	key("RightArrow") // return focus to Home
	if got := headlessSelection(t, f).Label; got != "Movies" {
		t.Fatalf("after switching modes from Home, selection = %q, want Movies", got)
	}
	key("RightArrow")
	check(ListingModeTitle, "The Star Tr", "The Star Trek")
	key("LeftArrow")
	check(ListingModeTitle, "The Star ", "The Star Tr")
	key("Escape")
	check(ListingModeTitle, "", "The Star ")
}
