package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestCanapeWatchedPath(t *testing.T) {
	for key, want := range map[string]string{
		"movie:tt0133093":       "/watched/movies/tt0133093",
		"episode:tt0903747:1:3": "/watched/shows/tt0903747/seasons/1/episodes/3",
	} {
		if got, err := canapeWatchedPath(key); err != nil || got != want {
			t.Errorf("canapeWatchedPath(%q) = %q, %v; want %q", key, got, err, want)
		}
	}
	for _, key := range []string{"", "movie:", "episode:tt1:x:3", "show:tt1", "episode:tt1:1"} {
		if _, err := canapeWatchedPath(key); err == nil {
			t.Errorf("canapeWatchedPath(%q) accepted", key)
		}
	}
}

func TestCanapeFetchWatched(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/watched" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer jwt" {
			t.Errorf("Authorization = %q", got)
		}
		_, _ = w.Write([]byte(`{"status":"ok","data":{
			"movies":[{"imdb_id":"tt0133093","watch_count":2}],
			"episodes":[{"show_imdb_id":"tt0903747","season":1,"episode":3}]}}`))
	}))
	defer server.Close()

	got, err := newCanapeClient(server.URL+"/", "jwt").fetchWatched(context.Background())
	if err != nil {
		t.Fatalf("fetchWatched: %v", err)
	}
	want := map[string]bool{"movie:tt0133093": true, "episode:tt0903747:1:3": true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("fetchWatched = %v, want %v", got, want)
	}
}

func TestCanapePushWatched(t *testing.T) {
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
		_, _ = w.Write([]byte(`{"status":"ok","message":"done"}`))
	}))
	defer server.Close()

	client := newCanapeClient(server.URL, "jwt")
	if err := client.pushWatched(context.Background(), "movie:tt0133093", true); err != nil {
		t.Fatal(err)
	}
	if err := client.pushWatched(context.Background(), "episode:tt0903747:1:3", false); err != nil {
		t.Fatal(err)
	}
	want := []string{"POST /watched/movies/tt0133093", "DELETE /watched/shows/tt0903747/seasons/1/episodes/3"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
}

func TestCanapeErrors(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       int
		body         string
		unauthorized bool
		rejected     bool // retrying unchanged cannot help
	}{
		{name: "revoked token", status: http.StatusUnauthorized, body: "Invalid user role", unauthorized: true},
		{name: "server error", status: http.StatusInternalServerError, body: "boom"},
		{name: "error envelope", status: http.StatusOK, body: `{"status":"error","message":"episode not found"}`, rejected: true},
		{name: "not found", status: http.StatusNotFound, rejected: true},
		{name: "rate limited", status: http.StatusTooManyRequests},
		{name: "not json", status: http.StatusOK, body: "<html>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			err := newCanapeClient(server.URL, "jwt").pushWatched(context.Background(), "movie:tt1", true)
			if err == nil {
				t.Fatal("pushWatched succeeded")
			}
			if errors.Is(err, errCanapeUnauthorized) != tc.unauthorized || errors.Is(err, errCanapeRejected) != tc.rejected {
				t.Fatalf("error = %v, want unauthorized %v, rejected %v", err, tc.unauthorized, tc.rejected)
			}
		})
	}
}
