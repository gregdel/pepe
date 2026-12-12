package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/odwrtw/polochon/lib/papi"
)

// artworkError carries an app-controlled diagnostic for logging. The original
// error remains available to callers, but its text may contain credentials or
// server-controlled content and must not be logged by the artwork UI.
type artworkError struct {
	reason string
	err    error
}

func (e *artworkError) Error() string { return e.err.Error() }
func (e *artworkError) Unwrap() error { return e.err }

// transientError marks an artwork failure that may succeed later: a network
// error or timeout, a 5xx/408/429 response, or an interrupted download.
type transientError struct{ error }

func (e transientError) Unwrap() error { return e.error }

func isTransientArtworkError(err error) bool {
	var transient transientError
	return errors.As(err, &transient)
}

func artworkLogReason(err error) string {
	var failure *artworkError
	if errors.As(err, &failure) {
		return failure.reason
	}
	return "artwork load failed"
}

func fetchMediaImage[T any](c *APIClient, id string, lookup func(string) (T, bool), pick func(T) *papi.File, kind string) (image.Image, error) {
	entity, ok := lookup(id)
	if !ok {
		return nil, &artworkError{"media not found", fmt.Errorf("%s %s not found", kind, id)}
	}
	f := pick(entity)
	if f == nil {
		return nil, &artworkError{"image file not set", fmt.Errorf("%s %s: image file not set", kind, id)}
	}
	return c.fetchImageFile(f)
}

func (c *APIClient) fetchMovieImage(id string, pick func(*papi.Movie) *papi.File) (image.Image, error) {
	return fetchMediaImage(c, id, c.getMovie, pick, "movie")
}

func (c *APIClient) fetchShowImage(id string, pick func(*papi.Show) *papi.File) (image.Image, error) {
	return fetchMediaImage(c, id, c.getShow, pick, "show")
}

// fetchImageFile is the shared HTTP GET + decode path for any papi image file.
func (c *APIClient) fetchImageFile(f papi.Downloadable) (image.Image, error) {
	body, err := c.downloadFile(f)
	if err != nil {
		return nil, fmt.Errorf("image fetch: %w", err)
	}
	defer func() { _ = body.Close() }()
	img, err := decodeArtwork(body)
	if isTransientArtworkError(err) {
		return nil, err
	}
	if err != nil {
		reason := "artwork decode failed (corrupt image or size limit exceeded)"
		if errors.Is(err, image.ErrFormat) {
			reason = "unsupported image format"
		}
		return nil, &artworkError{reason, err}
	}
	return img, nil
}

func decodeArtwork(body io.Reader) (image.Image, error) {
	payload, err := io.ReadAll(io.LimitReader(body, artworkPayloadLimit+1))
	if err != nil {
		reason := "artwork download interrupted"
		if errors.Is(err, context.DeadlineExceeded) {
			reason = "artwork request timed out"
		}
		return nil, transientError{&artworkError{reason, err}}
	}
	if len(payload) > artworkPayloadLimit {
		return nil, fmt.Errorf("artwork payload exceeds %d bytes", artworkPayloadLimit)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	if config.Width < 1 || config.Height < 1 || config.Width > artworkMaxDimension || config.Height > artworkMaxDimension || int64(config.Width)*int64(config.Height) > artworkMaxPixelCount {
		return nil, fmt.Errorf("artwork dimensions %dx%d exceed the limit", config.Width, config.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(payload))
	return img, err
}

// downloadFile fetches a Polochon download URL with the configured token.
// Callers own and must close the returned body.
func (c *APIClient) downloadFile(file papi.Downloadable) (io.ReadCloser, error) {
	rawURL, err := c.getDownloadURL(file)
	if err != nil {
		return nil, &artworkError{"invalid artwork download URL", fmt.Errorf("download URL: %w", err)}
	}
	return c.fetchAuthenticatedURL(rawURL)
}

func (c *APIClient) fetchAuthenticatedURL(rawURL string) (io.ReadCloser, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, &artworkError{"invalid artwork request URL", err}
	}
	req.Header.Set("X-Auth-Token", c.getToken())

	// Copy configuration without mutating the client shared by artwork workers.
	// The transport and its connection pool remain shared.
	client := http.Client{Timeout: artworkRequestTimeout}
	if c.artworkClient != nil {
		client = *c.artworkClient
	}
	checkRedirect := client.CheckRedirect
	origin := *req.URL
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return &artworkError{"stopped after 10 redirects", fmt.Errorf("stopped after 10 redirects")}
		}
		if checkRedirect != nil {
			if err := checkRedirect(next, via); err != nil {
				return err
			}
		}
		// Custom headers are copied on every hop, including cross-host hops.
		// Check after any existing callback so it cannot relax this boundary.
		if !sameArtworkOrigin(&origin, next.URL) {
			return &artworkError{"artwork redirect changes origin", fmt.Errorf("artwork redirect changes origin")}
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		var failure *artworkError
		if errors.As(err, &failure) {
			return nil, err
		}
		reason := "artwork request failed (check connection, TLS and redirects)"
		if errors.Is(err, context.DeadlineExceeded) {
			reason = "artwork request timed out"
		}
		return nil, transientError{&artworkError{reason, err}}
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		var failure error = &artworkError{
			fmt.Sprintf("download returned %d %s", resp.StatusCode, http.StatusText(resp.StatusCode)),
			fmt.Errorf("download returned %s", resp.Status),
		}
		switch {
		case resp.StatusCode >= 500, resp.StatusCode == http.StatusRequestTimeout, resp.StatusCode == http.StatusTooManyRequests:
			failure = transientError{failure}
		}
		return nil, failure
	}
	return resp.Body, nil
}

func sameArtworkOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		artworkOriginPort(a) == artworkOriginPort(b)
}

func artworkOriginPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}
