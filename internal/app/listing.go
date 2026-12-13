package app

import (
	"maps"
	"sort"
	"time"

	"github.com/odwrtw/polochon/lib/papi"
)

// listingItem pairs immutable app-owned identity with exactly one raw API source.
type listingItem struct {
	media *MediaItem
	movie *papi.Movie
	show  *papi.Show
}

func newMovieListingItem(movie *papi.Movie) *listingItem {
	title, alt := movieTitles(movie)
	return &listingItem{
		media: &MediaItem{
			ID:       movie.ImdbID,
			Title:    title,
			AltTitle: alt,
			Year:     movie.Year,
			Type:     mediaKindMovie,
		},
		movie: movie,
	}
}

func newShowListingItem(show *papi.Show) *listingItem {
	return &listingItem{
		media: &MediaItem{
			ID:    show.ImdbID,
			Title: show.Title,
			Year:  show.Year,
			Type:  mediaKindShow,
		},
		show: show,
	}
}

func (item *listingItem) dateAdded() time.Time {
	if item == nil || (item.movie == nil && item.show == nil) || (item.movie != nil && item.show != nil) {
		return time.Time{}
	}

	if item.movie != nil {
		if item.movie.Movie == nil {
			return time.Time{}
		}
		return item.movie.DateAdded
	}
	if item.show.Show == nil {
		return time.Time{}
	}

	var newest time.Time
	for _, season := range item.show.Seasons {
		if season == nil {
			continue
		}
		for _, episode := range season.Episodes {
			if episode == nil || episode.ShowEpisode == nil || episode.DateAdded.IsZero() {
				continue
			}
			if newest.IsZero() || episode.DateAdded.After(newest) {
				newest = episode.DateAdded
			}
		}
	}

	return newest
}

type mediaListing struct {
	tree         *RadixTree
	titleToMedia map[string]*MediaItem
}

type listingBuilder interface {
	build([]*listingItem) mediaListing
}

type radixListingBuilder struct{}

func (radixListingBuilder) build(items []*listingItem) mediaListing {
	titles := make([]string, 0, len(items)*2)
	titleToMedia := make(map[string]*MediaItem, len(items)*2)

	for _, item := range items {
		displayTitle := formatTitle(item.media.Title, item.media.Year)
		titles = append(titles, displayTitle)
		titleToMedia[displayTitle] = item.media

		if strippedTitle, hasThe := stripThePrefix(displayTitle); hasThe {
			titles = append(titles, strippedTitle)
			titleToMedia[strippedTitle] = item.media
		}
	}
	// Localized titles are aliases: they never take a key from a shown title.
	for _, item := range items {
		if item.media.AltTitle == "" {
			continue
		}
		altTitle := formatTitle(item.media.AltTitle, item.media.Year)
		aliases := []string{altTitle}
		if strippedTitle, hasThe := stripThePrefix(altTitle); hasThe {
			aliases = append(aliases, strippedTitle)
		}
		for _, alias := range aliases {
			if _, taken := titleToMedia[alias]; !taken {
				titles = append(titles, alias)
				titleToMedia[alias] = item.media
			}
		}
	}

	tree := unsortedRadixTree(titles)
	normalizeListingTree(tree.Root(), titleToMedia)
	orderChildren(tree.Root())

	return mediaListing{tree: tree, titleToMedia: titleToMedia}
}

type dateAddedListingBuilder struct{}

func (dateAddedListingBuilder) build(items []*listingItem) mediaListing {
	type datedItem struct {
		item  *listingItem
		title string
		date  time.Time
	}
	sortedItems := make([]datedItem, 0, len(items))
	titleToMedia := make(map[string]*MediaItem, len(items))
	for _, item := range items {
		title := formatTitle(item.media.Title, item.media.Year)
		// Preserve catalog-order collision winners before sorting for display.
		titleToMedia[title] = item.media
		sortedItems = append(sortedItems, datedItem{
			item: item, title: title, date: item.dateAdded(),
		})
	}
	sort.SliceStable(sortedItems, func(i, j int) bool {
		left, right := sortedItems[i], sortedItems[j]
		if left.date.IsZero() != right.date.IsZero() {
			return !left.date.IsZero()
		}
		if !left.date.Equal(right.date) {
			return left.date.After(right.date)
		}
		if left.title != right.title {
			return left.title < right.title
		}
		if left.item.media.Type != right.item.media.Type {
			return left.item.media.Type < right.item.media.Type
		}
		return left.item.media.ID < right.item.media.ID
	})

	root := &RadixNode{
		Children:     make([]*RadixNode, 0, len(sortedItems)),
		SubtreeCount: len(sortedItems),
	}
	for _, entry := range sortedItems {
		root.Children = append(root.Children, &RadixNode{
			Label:        entry.title,
			IsTerminal:   true,
			FullString:   entry.title,
			Media:        entry.item.media,
			SubtreeCount: 1,
		})
	}

	return mediaListing{
		tree:         &RadixTree{root: root},
		titleToMedia: titleToMedia,
	}
}

// normalizeListingTree attaches identity and makes every playable title a leaf
// so directional navigation can enter a prefix group without opening detail.
// Only call this before publishing the listing tree.
func normalizeListingTree(node *RadixNode, titleToMedia map[string]*MediaItem) {
	if node == nil {
		return
	}
	if node.IsTerminal {
		node.Media = titleToMedia[node.FullString]
	}
	if node.IsTerminal && len(node.Children) > 0 {
		node.Children = append(node.Children, &RadixNode{
			// The empty edge retains the accumulated prefix as this title.
			IsTerminal:   true,
			FullString:   node.FullString,
			Media:        node.Media,
			SubtreeCount: 1,
		})
		node.IsTerminal = false
		node.FullString = ""
		node.Media = nil
		// Moving the terminal to a child leaves all ancestor counts unchanged.
	}
	for _, child := range node.Children {
		normalizeListingTree(child, titleToMedia)
	}
}

func buildLibrarySnapshot(builder listingBuilder, movieItems, showItems []*listingItem) LibrarySnapshot {
	movies := builder.build(movieItems)
	shows := builder.build(showItems)
	titleToMedia := make(map[string]*MediaItem, len(movies.titleToMedia)+len(shows.titleToMedia))

	maps.Copy(titleToMedia, movies.titleToMedia)
	maps.Copy(titleToMedia, shows.titleToMedia)

	return LibrarySnapshot{
		movieRadix:   movies.tree,
		showRadix:    shows.tree,
		titleToMedia: titleToMedia,
		movieCount:   len(movieItems),
		showCount:    len(showItems),
		recentMovies: recentMedia(builder, movies, movieItems),
		recentShows:  recentMedia(builder, shows, showItems),
	}
}

// recentCount is how many newest titles a snapshot keeps per section.
const recentCount = 8

// recentMedia returns the first titles of the Last added listing, reusing
// listing when it is that listing.
func recentMedia(builder listingBuilder, listing mediaListing, items []*listingItem) []*MediaItem {
	if _, ok := builder.(dateAddedListingBuilder); !ok {
		listing = dateAddedListingBuilder{}.build(items)
	}
	children := listing.tree.Root().Children
	recent := make([]*MediaItem, 0, min(len(children), recentCount))
	for _, child := range children[:cap(recent)] {
		recent = append(recent, child.Media)
	}
	return recent
}
