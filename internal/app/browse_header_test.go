package app

import (
	"strings"
	"testing"
	"time"

	"gioui.org/layout"
	"github.com/gregdel/pepe/internal/driver"
	"github.com/odwrtw/polochon/lib/papi"
)

// headerTree renders only the browse header, so its labels are not confused
// with the rows'. Its driver stays open until the test ends: closing one
// driver breaks the EGL context of the others.
func headerTree(t *testing.T, a *App, width int) []driver.Node {
	t.Helper()
	d, err := driver.New(driver.Config{Width: width, Height: 80, PxPerDp: 1, PxPerSp: 1}, a.layoutHeader)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	if err := d.Frame(); err != nil {
		t.Fatal(err)
	}
	return d.Tree()
}

func assertHeader(t *testing.T, a *App, want ...string) {
	t.Helper()
	tree := headerTree(t, a, 1920)
	for _, label := range want {
		if !headlessHasLabel(tree, label) {
			t.Errorf("header does not contain %q (count %q)", label, a.headerCount())
		}
	}
}

func TestHeadlessHeaderLastAddedPosition(t *testing.T) {
	f := newHeadlessFixture(t)
	assertHeader(t, f.app, "Last added", "Home", "2 movies · 1 show")
	headlessKey(t, f, "RightArrow")
	assertHeader(t, f.app, "Movies", "1 / 2")
	headlessKey(t, f, "DownArrow")
	assertHeader(t, f.app, "2 / 2")
}

func TestHeadlessHeaderSmartListPrefix(t *testing.T) {
	f := newHeadlessFixture(t)
	var movies []*listingItem
	movieMap := make(map[string]*papi.Movie)
	for i, title := range []string{"The Fly", "The Thing", "Them", "Alien"} {
		movie := testMovie(title, title, 1980+i)
		movieMap[title] = movie
		movies = append(movies, newMovieListingItem(movie))
	}
	snapshot := buildLibrarySnapshot(radixListingBuilder{}, movies, nil)
	f.app.client.publishLibrary(movieMap, nil, movies, nil, snapshot)
	f.app.applyRefreshResult(snapshot)
	f.app.applyListingMode(ListingModeTitle)

	headlessKey(t, f, "RightArrow")
	assertHeader(t, f.app, "Smart list", "Movies", "4 movies")

	// "Th" holds The Fly, The Thing, Them and the alias Thing; "The" all but
	// the alias.
	enter := func(row string) {
		t.Helper()
		nav := f.app.browse.nav
		for i, child := range nav.getCurrentNode().Children {
			if nav.getCurrentPath()+child.Label == row {
				nav.cursor = i
				headlessKey(t, f, "RightArrow")
				return
			}
		}
		t.Fatalf("no row %q under %q", row, nav.getCurrentPath())
	}
	enter("Th")
	assertHeader(t, f.app, "Th", "4 titles")
	enter("The")
	assertHeader(t, f.app, "The", "3 titles")
	// The row that adds only a space shows it.
	if !headlessHasLabel(f.driver.Tree(), "_") {
		t.Error("the space step has no visible mark")
	}
	enter("The ")
	assertHeader(t, f.app, "The_", "2 titles")
}

func TestTailLabelKeepsTheEnd(t *testing.T) {
	a := New(NewEmptyAPIClient(nil), nil, nil, nil, nil)
	defer a.Close()
	long := "The Lord of the Rings: The Return of the "
	d, err := driver.New(driver.Config{Width: 200, Height: 80, PxPerDp: 1, PxPerSp: 1}, func(gtx layout.Context) layout.Dimensions {
		return a.tailLabel(gtx, spHero, showSpaces(long), colorFg, 0)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Frame(); err != nil {
		t.Fatal(err)
	}
	var got string
	var walk func([]driver.Node)
	walk = func(nodes []driver.Node) {
		for _, n := range nodes {
			if n.Label != "" {
				got = n.Label
			}
			walk(n.Children)
		}
	}
	walk(d.Tree())
	if !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "of the_") || len(got) >= len(long) {
		t.Fatalf("tailLabel = %q, want the end of %q after an ellipsis", got, long)
	}
}

func TestRecentMediaNewestFirst(t *testing.T) {
	var movies []*listingItem
	for i := range recentCount + 3 {
		item := newMovieListingItem(testMovie(string(rune('a'+i)), string(rune('A'+i)), 2000))
		//nolint:staticcheck // Keep the fixture path aligned with the upstream API graph.
		item.movie.VideoMetadata.DateAdded = time.Date(2020, 1, 1+i, 0, 0, 0, 0, time.UTC)
		movies = append(movies, item)
	}
	for _, builder := range []listingBuilder{radixListingBuilder{}, dateAddedListingBuilder{}} {
		snapshot := buildLibrarySnapshot(builder, movies, nil)
		if len(snapshot.recentMovies) != recentCount || len(snapshot.recentShows) != 0 {
			t.Fatalf("%T: recent = %d movies, %d shows", builder, len(snapshot.recentMovies), len(snapshot.recentShows))
		}
		for i, media := range snapshot.recentMovies {
			if want := movies[len(movies)-1-i].media; media != want {
				t.Fatalf("%T: recent[%d] = %q, want %q", builder, i, media.Title, want.Title)
			}
		}
	}
}

// The Home posters' captions use the listing's titles, which already fall
// back to a localized title Roboto can draw (movieTitles).
func TestRecentMediaTitlesAreDrawable(t *testing.T) {
	movie := testMovie("cjk", "Spirited Away", 2001)
	movie.OriginalTitle = "千と千尋の神隠し"
	snapshot := buildLibrarySnapshot(radixListingBuilder{}, []*listingItem{newMovieListingItem(movie)}, nil)
	if len(snapshot.recentMovies) != 1 {
		t.Fatalf("recent movies = %d", len(snapshot.recentMovies))
	}
	if got := snapshot.recentMovies[0].Title; got != "Spirited Away" || !fontCovers(got) {
		t.Fatalf("recent caption = %q, want the localized title", got)
	}
}
