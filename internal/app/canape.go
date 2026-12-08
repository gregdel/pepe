package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	canapeRequestTimeout = 15 * time.Second
	canapePayloadLimit   = 8 << 20
)

// errCanapeUnauthorized means canapé refused the token: it was revoked or is
// not a watch-sync token. Retrying cannot help until the config changes.
var errCanapeUnauthorized = errors.New("canapé refused the token")

// errCanapeRejected means canapé answered but refused a request, for example
// a title it does not know: sending it again unchanged cannot help.
var errCanapeRejected = errors.New("canapé rejected the request")

// canapeClient reads and updates the user's watched state in canapé.
type canapeClient struct {
	base  string
	token string
	http  *http.Client
}

func newCanapeClient(base, token string) *canapeClient {
	return &canapeClient{
		base:  strings.TrimRight(base, "/"),
		token: token,
		http:  &http.Client{Timeout: canapeRequestTimeout},
	}
}

// canapeResponse is canapé's envelope: errors are reported with HTTP 200 and
// status "error".
type canapeResponse struct {
	Status  string          `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (c *canapeClient) do(ctx context.Context, method, path string) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, errCanapeUnauthorized
	}
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("canapé %s %s: HTTP %d", method, path, resp.StatusCode)
		if resp.StatusCode >= 400 && resp.StatusCode < 500 &&
			resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests {
			err = fmt.Errorf("%w: %w", errCanapeRejected, err)
		}
		return nil, err
	}
	var body canapeResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, canapePayloadLimit)).Decode(&body); err != nil {
		return nil, fmt.Errorf("canapé %s %s: %w", method, path, err)
	}
	if body.Status != "ok" {
		return nil, fmt.Errorf("%w: canapé %s %s: %s", errCanapeRejected, method, path, body.Message)
	}
	return body.Data, nil
}

// fetchWatched returns the media keys canapé has as watched.
func (c *canapeClient) fetchWatched(ctx context.Context) (map[string]bool, error) {
	data, err := c.do(ctx, http.MethodGet, "/watched")
	if err != nil {
		return nil, err
	}
	var history struct {
		Movies []struct {
			ImdbID string `json:"imdb_id"`
		} `json:"movies"`
		Episodes []struct {
			ShowImdbID string `json:"show_imdb_id"`
			Season     int    `json:"season"`
			Episode    int    `json:"episode"`
		} `json:"episodes"`
	}
	if err := json.Unmarshal(data, &history); err != nil {
		return nil, fmt.Errorf("canapé watched history: %w", err)
	}
	watched := make(map[string]bool, len(history.Movies)+len(history.Episodes))
	for _, m := range history.Movies {
		watched[movieMediaKey(m.ImdbID)] = true
	}
	for _, e := range history.Episodes {
		watched[episodeMediaKey(e.ShowImdbID, e.Season, e.Episode)] = true
	}
	return watched, nil
}

// pushWatched marks or unmarks the title of a media key in canapé.
func (c *canapeClient) pushWatched(ctx context.Context, key string, watched bool) error {
	path, err := canapeWatchedPath(key)
	if err != nil {
		return err
	}
	method := http.MethodDelete
	if watched {
		method = http.MethodPost
	}
	_, err = c.do(ctx, method, path)
	return err
}

// canapeWatchedPath maps a media key to its canapé watch-history route.
func canapeWatchedPath(key string) (string, error) {
	parts := strings.Split(key, ":")
	switch {
	case len(parts) == 2 && parts[0] == "movie" && parts[1] != "":
		return "/watched/movies/" + url.PathEscape(parts[1]), nil
	case len(parts) == 4 && parts[0] == "episode" && parts[1] != "":
		season, err1 := strconv.Atoi(parts[2])
		episode, err2 := strconv.Atoi(parts[3])
		if err1 == nil && err2 == nil {
			return fmt.Sprintf("/watched/shows/%s/seasons/%d/episodes/%d", url.PathEscape(parts[1]), season, episode), nil
		}
	}
	return "", fmt.Errorf("%w: unsupported media key %q", errCanapeRejected, key)
}
