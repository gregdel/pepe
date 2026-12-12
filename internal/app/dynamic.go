package app

import (
	"fmt"
	"maps"
	"slices"

	"github.com/odwrtw/polochon/lib/papi"
)

// DynamicNode represents a runtime-created node for seasons/episodes.
type DynamicNode struct {
	Label    string
	Episode  *papi.Episode // Only set for episode nodes
	ShowID   string        // ImdbID of parent show (only set on episode nodes)
	Children []*DynamicNode
}

// createSeasonNodes builds dynamic nodes for all seasons in a show.
func createSeasonNodes(show *papi.Show) []*DynamicNode {
	if len(show.Seasons) == 0 {
		return nil
	}

	nodes := make([]*DynamicNode, 0, len(show.Seasons))
	for _, num := range slices.Sorted(maps.Keys(show.Seasons)) {
		season := show.Seasons[num]
		episodeNodes := createEpisodeNodes(season, show.ImdbID)

		node := &DynamicNode{
			Label:    fmt.Sprintf("Season %d", num),
			Children: episodeNodes,
		}

		nodes = append(nodes, node)
	}

	return nodes
}

// createEpisodeNodes builds dynamic nodes for all episodes in a season.
func createEpisodeNodes(season *papi.Season, showID string) []*DynamicNode {
	if len(season.Episodes) == 0 {
		return nil
	}

	nodes := make([]*DynamicNode, 0, len(season.Episodes))
	for _, num := range slices.Sorted(maps.Keys(season.Episodes)) {
		episode := season.Episodes[num]

		// Format: S01E01 - Episode Title
		label := fmt.Sprintf("S%02dE%02d", episode.Season, episode.Episode)
		if episode.Title != "" {
			label = fmt.Sprintf("%s - %s", label, episode.Title)
		}

		node := &DynamicNode{
			Label:   label,
			Episode: episode,
			ShowID:  showID,
		}

		nodes = append(nodes, node)
	}

	return nodes
}
