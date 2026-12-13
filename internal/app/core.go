package app

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	polochon "github.com/odwrtw/polochon/lib"
	"github.com/odwrtw/polochon/lib/papi"
)

// MediaItem represents a unified movie or show for search
type MediaItem struct {
	ID    string
	Title string
	// AltTitle is a movie's localized title when it differs from Title, the
	// original title shown by default.
	AltTitle string
	Year     int
	Type     MediaKind
}

// MediaKind identifies the catalog collection that owns a media item.
type MediaKind string

const (
	mediaKindMovie MediaKind = "movie"
	mediaKindShow  MediaKind = "show"
)

// APIClient wraps the papi client with caching
type APIClient struct {
	client        *papi.Client
	token         string
	server        string // polochon_url without credentials or query, for display
	endpoint      string // polochon_url as given to papi, which prefixes download URLs
	artworkClient *http.Client

	mu         sync.RWMutex
	movies     map[string]*papi.Movie
	shows      map[string]*papi.Show
	movieItems []*listingItem
	showItems  []*listingItem
	snapshot   LibrarySnapshot
	// generation versions web artwork URLs: seeded from the clock so it never
	// repeats across restarts, then incremented by each published library.
	generation uint64

	log *slog.Logger
}

const (
	apiRequestTimeout     = 15 * time.Second
	artworkRequestTimeout = 15 * time.Second
	artworkPayloadLimit   = 16 << 20
	artworkMaxDimension   = 8192
	artworkMaxPixelCount  = 16_777_216
)

type LibrarySnapshot struct {
	movieRadix   *RadixTree
	showRadix    *RadixTree
	titleToMedia map[string]*MediaItem
	movieCount   int
	showCount    int
	// recentMovies and recentShows are the newest titles of each section
	// (recentCount at most), whatever the listing, for the Home preview.
	recentMovies []*MediaItem
	recentShows  []*MediaItem
}

func NewAPIClient(endpoint, token string, log *slog.Logger) (*APIClient, error) {
	papiClient, err := papi.New(endpoint)
	if err != nil {
		return nil, fmt.Errorf("failed to create papi client: %w", err)
	}

	papiClient.SetToken(token)
	papiClient.SetTimeout(apiRequestTimeout)

	c := NewEmptyAPIClient(log)
	c.client, c.token, c.endpoint = papiClient, token, endpoint
	c.server = displayServer(endpoint)
	if endpointURL, err := url.Parse(endpoint); err == nil && strings.EqualFold(endpointURL.Scheme, "http") {
		c.log.Warn("polochon_url uses unencrypted HTTP; use the canonical HTTPS URL if available: HTTP-to-HTTPS artwork redirects are blocked")
	}
	return c, nil
}

func emptyLibrarySnapshot() LibrarySnapshot {
	return LibrarySnapshot{
		movieRadix:   NewRadixTree(nil),
		showRadix:    NewRadixTree(nil),
		titleToMedia: make(map[string]*MediaItem),
	}
}

// NewEmptyAPIClient creates an empty, non-networked client for headless UI
// development and tests. A configured client can be supplied when catalog data
// is needed.
func NewEmptyAPIClient(log *slog.Logger) *APIClient {
	if log == nil {
		log = slog.Default()
	}
	return &APIClient{
		artworkClient: &http.Client{Timeout: artworkRequestTimeout},
		movies:        make(map[string]*papi.Movie),
		shows:         make(map[string]*papi.Show),
		snapshot:      emptyLibrarySnapshot(),
		generation:    uint64(time.Now().UnixMilli()), // exact as a JS number (< 2^53)
		log:           log,
	}
}

func formatTitle(title string, year int) string {
	if year > 0 {
		return fmt.Sprintf("%s (%d)", title, year)
	}
	return title
}

// movieTitles returns the title the TV shows and the second title shown
// under it. The original title comes first unless Roboto cannot draw it.
func movieTitles(movie *papi.Movie) (title, alt string) {
	title, alt = movieTitlesRaw(movie)
	if !fontCovers(title) && alt != "" {
		return alt, ""
	}
	if !fontCovers(alt) {
		alt = ""
	}
	return title, alt
}

// movieTitlesRaw returns the original title (or the localized one when it is
// missing) and the localized title when it differs. The web UI, drawn with
// the phone's fonts, uses these.
func movieTitlesRaw(movie *papi.Movie) (title, alt string) {
	if movie == nil || movie.Movie == nil {
		return "", ""
	}
	title = strings.TrimSpace(movie.OriginalTitle)
	alt = strings.TrimSpace(movie.Title)
	if title == "" {
		return alt, ""
	}
	if strings.EqualFold(title, alt) {
		alt = ""
	}
	return title, alt
}

func stripThePrefix(title string) (string, bool) {
	if len(title) > 4 && strings.HasPrefix(strings.ToLower(title), "the ") {
		return title[4:], true
	}
	return title, false
}

func (c *APIClient) FetchLibrary() error {
	if c.client == nil {
		return fmt.Errorf("library API client is not configured")
	}
	c.log.Info("fetching library from API")

	movieCollection, err := c.client.GetMovies()
	if err != nil {
		return fmt.Errorf("failed to fetch movies: %w", err)
	}

	showCollection, err := c.client.GetShows()
	if err != nil {
		return fmt.Errorf("failed to fetch shows: %w", err)
	}

	movieList := movieCollection.List()
	showList := showCollection.List()

	movies := make(map[string]*papi.Movie)
	shows := make(map[string]*papi.Show)
	movieItems := make([]*listingItem, 0, len(movieList))
	showItems := make([]*listingItem, 0, len(showList))

	for _, movie := range movieList {
		movies[movie.ImdbID] = movie
		movieItems = append(movieItems, newMovieListingItem(movie))
	}

	for _, show := range showList {
		shows[show.ImdbID] = show
		showItems = append(showItems, newShowListingItem(show))
	}

	snapshot := buildLibrarySnapshot(radixListingBuilder{}, movieItems, showItems)
	c.publishLibrary(movies, shows, movieItems, showItems, snapshot)

	c.log.Info("library fetched", "movies", len(movies), "shows", len(shows))
	return nil
}

func (c *APIClient) publishLibrary(movies map[string]*papi.Movie, shows map[string]*papi.Show, movieItems, showItems []*listingItem, snapshot LibrarySnapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.movies = movies
	c.shows = shows
	c.movieItems = movieItems
	c.showItems = showItems
	c.snapshot = snapshot
	c.generation++
}

func (c *APIClient) getSnapshot() LibrarySnapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()

	snapshot := c.snapshot
	snapshot.titleToMedia = make(map[string]*MediaItem, len(c.snapshot.titleToMedia))
	maps.Copy(snapshot.titleToMedia, c.snapshot.titleToMedia)
	return snapshot
}

func (c *APIClient) snapshotFor(builder listingBuilder) LibrarySnapshot {
	// Copy the immutable catalog slices under lock, then build outside the lock.
	c.mu.RLock()
	movieItems := append([]*listingItem(nil), c.movieItems...)
	showItems := append([]*listingItem(nil), c.showItems...)
	c.mu.RUnlock()

	return buildLibrarySnapshot(builder, movieItems, showItems)
}

func (c *APIClient) getDownloadURL(target papi.Downloadable) (string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	raw, err := c.client.DownloadURL(target)
	if err != nil {
		return "", err
	}
	return escapeDownloadPath(c.endpoint, raw), nil
}

// escapeDownloadPath escapes each path segment after the endpoint: papi
// appends file names verbatim, and release names contain spaces, brackets,
// "#", "?" or "%" that would otherwise break or truncate the URL.
func escapeDownloadPath(endpoint, raw string) string {
	prefix := strings.TrimSuffix(endpoint, "/") + "/"
	rest, ok := strings.CutPrefix(raw, prefix)
	if !ok {
		return raw
	}
	segments := strings.Split(rest, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	return prefix + strings.Join(segments, "/")
}

func (c *APIClient) getToken() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.token
}

func (c *APIClient) getMovie(id string) (*papi.Movie, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	movie, ok := c.movies[id]
	return movie, ok
}

func (c *APIClient) getShow(id string) (*papi.Show, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	show, ok := c.shows[id]
	return show, ok
}

func (c *APIClient) listAvailableSubtitles(video polochon.Video, lang polochon.Language) ([]*polochon.SubtitleEntry, error) {
	return c.client.ListAvailableSubtitles(video, lang)
}

func (c *APIClient) downloadSubtitle(video polochon.Video, lang polochon.Language, entry *polochon.SubtitleEntry) error {
	return c.client.DownloadSubtitle(video, lang, entry)
}

// Events returns a channel that emits a signal whenever the server reports a
// library change via SSE.  The channel is closed when ctx is cancelled.
// Internally the papi client reconnects with exponential backoff.
func (c *APIClient) Events(ctx context.Context) <-chan struct{} {
	return c.client.Events(ctx)
}

// displayServer strips credentials, query and fragment from polochon_url so it
// can be shown on screen.
func displayServer(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return ""
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return u.String()
}
