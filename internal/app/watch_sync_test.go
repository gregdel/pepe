package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// canapeStub records watch-history requests and answers with status.
type canapeStub struct {
	mu       sync.Mutex
	requests []string
	status   atomic.Int32
	block    chan struct{} // when set, each push waits for a receive
	watched  string        // GET /watched data
}

func newCanapeStub(t *testing.T) (*canapeStub, *httptest.Server) {
	stub := &canapeStub{watched: `{"movies":[],"episodes":[]}`}
	stub.status.Store(http.StatusOK)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/watched" && r.Method == http.MethodGet {
			stub.mu.Lock()
			data := stub.watched
			stub.mu.Unlock()
			_, _ = w.Write([]byte(`{"status":"ok","data":` + data + `}`))
			return
		}
		if stub.block != nil {
			<-stub.block
		}
		status := int(stub.status.Load())
		w.WriteHeader(status)
		if status == http.StatusOK {
			stub.mu.Lock()
			stub.requests = append(stub.requests, r.Method+" "+r.URL.Path)
			stub.mu.Unlock()
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}
	}))
	t.Cleanup(server.Close)
	return stub, server
}

func (s *canapeStub) accepted() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

func startTestSync(t *testing.T, url string) *watchSync {
	t.Helper()
	s := newWatchSync(newCanapeClient(url, "jwt"), testLogger)
	s.start()
	t.Cleanup(s.close)
	return s
}

func TestWatchSyncPushesInOrderAndClearsUnsynced(t *testing.T) {
	stub, server := newCanapeStub(t)
	s := startTestSync(t, server.URL)

	s.changed("movie:tt1", true)
	s.changed("episode:tt2:1:3", true)
	s.changed("movie:tt1", false)

	want := []string{"POST /watched/shows/tt2/seasons/1/episodes/3", "DELETE /watched/movies/tt1"}
	waitFor(t, func() bool { return len(s.snapshot()) == 0 })
	// The first movie:tt1 change was replaced before the worker reached it.
	if got := stub.accepted(); !reflect.DeepEqual(got, want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
}

func TestWatchSyncKeepsFailedChangesUntilRetry(t *testing.T) {
	stub, server := newCanapeStub(t)
	stub.status.Store(http.StatusBadGateway)
	s := startTestSync(t, server.URL)

	s.changed("movie:tt1", true)
	time.Sleep(50 * time.Millisecond)
	if got := s.snapshot(); !reflect.DeepEqual(got, map[string]bool{"movie:tt1": true}) {
		t.Fatalf("unsynced = %v", got)
	}

	stub.status.Store(http.StatusOK)
	s.retry()
	waitFor(t, func() bool { return len(s.snapshot()) == 0 })
	if got := stub.accepted(); !reflect.DeepEqual(got, []string{"POST /watched/movies/tt1"}) {
		t.Fatalf("requests = %v", got)
	}
}

func TestWatchSyncChangeDuringPushIsNotLost(t *testing.T) {
	stub, server := newCanapeStub(t)
	stub.block = make(chan struct{})
	s := startTestSync(t, server.URL)

	s.changed("movie:tt1", true)
	time.Sleep(20 * time.Millisecond) // let the worker send the POST
	s.changed("movie:tt1", false)
	stub.block <- struct{}{} // POST accepted
	stub.block <- struct{}{} // DELETE accepted

	waitFor(t, func() bool { return len(s.snapshot()) == 0 })
	want := []string{"POST /watched/movies/tt1", "DELETE /watched/movies/tt1"}
	if got := stub.accepted(); !reflect.DeepEqual(got, want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
}

func TestWatchSyncStopsWhenTokenIsRefused(t *testing.T) {
	stub, server := newCanapeStub(t)
	stub.status.Store(http.StatusUnauthorized)
	s := startTestSync(t, server.URL)

	s.changed("movie:tt1", true)
	waitFor(t, s.disabled.Load)
	stub.status.Store(http.StatusOK)
	s.changed("movie:tt2", true)
	s.retry()
	time.Sleep(50 * time.Millisecond)

	if got := stub.accepted(); len(got) != 0 {
		t.Fatalf("requests after refusal = %v", got)
	}
	if got := s.snapshot(); len(got) != 2 {
		t.Fatalf("unsynced = %v", got)
	}
}

func TestWatchSyncChangedNeverBlocks(t *testing.T) {
	s := newWatchSync(newCanapeClient("http://127.0.0.1", "jwt"), testLogger) // no worker
	for i := range 3 * watchSyncQueue {
		s.changed(movieMediaKey(string(rune('a'+i%26))+"x"), i%2 == 0)
	}
	if got := len(s.snapshot()); got != 26 {
		t.Fatalf("unsynced keys = %d, want 26", got)
	}
}

func TestNilWatchSyncIsNoop(t *testing.T) {
	var s *watchSync
	s.changed("movie:tt1", true)
	s.retry()
	s.close()
	if s.snapshot() != nil {
		t.Fatal("nil sync has unsynced changes")
	}
}

func TestWatchedPullAppliesCanapeStateAndResendsUnsynced(t *testing.T) {
	stub, server := newCanapeStub(t)
	stub.watched = `{"movies":[{"imdb_id":"tt1"},{"imdb_id":"tt6"}],"episodes":[{"show_imdb_id":"tt9","season":1,"episode":2}]}`
	stub.block = make(chan struct{})

	a := New(NewEmptyAPIClient(testLogger()), nil, nil, nil, nil)
	defer a.Close()
	a.progress.entries = map[string]progressEntry{
		"movie:tt1": {Pos: 300},                             // watched in canapé
		"movie:tt2": {Watched: true, Pos: 120},              // unwatched in canapé, keeps its position
		"movie:tt3": {Watched: true},                        // unwatched in canapé
		"movie:tt4": {Watched: true, Unsynced: true, At: 1}, // local change canapé has not accepted
		"movie:tt6": {Unsynced: true, At: 1},                // local unmark canapé has not accepted
		"movie:tt5": {Pos: 50, At: 1},                       // untouched
	}
	a.watchSync = startTestSync(t, server.URL)
	a.progress.onWatchedChange = a.watchSync.changed
	a.watchSync.seed(a.progress.unsyncedChanges()) // blocked in the stub until released

	a.startWatchedPull()
	waitFor(t, func() bool { return len(a.watchedPullDone) == 1 })
	a.drainWatchedPull()

	want := map[string]bool{"movie:tt1": true, "movie:tt2": false, "movie:tt4": true, "movie:tt6": false, "episode:tt9:1:2": true}
	for key, watched := range want {
		if got := a.progress.watched(key); got != watched {
			t.Errorf("watched(%s) = %v, want %v", key, got, watched)
		}
	}
	if _, ok := a.progress.entries["movie:tt3"]; ok {
		t.Error("movie:tt3 should be dropped once unwatched with no position")
	}
	if a.progress.entries["movie:tt2"].Pos != 120 || a.progress.entries["movie:tt5"].Pos != 50 {
		t.Errorf("positions changed: %+v", a.progress.entries)
	}

	close(stub.block)
	waitFor(t, func() bool { return len(a.watchSync.snapshot()) == 0 })
	got := stub.accepted()
	slices.Sort(got)
	if want := []string{"DELETE /watched/movies/tt6", "POST /watched/movies/tt4"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("requests = %v, want %v (a retry must not push twice)", got, want)
	}
	a.drainWatchSync()
	if got := a.progress.unsyncedChanges(); len(got) != 0 {
		t.Fatalf("unsynced after canapé accepted = %v", got)
	}
	if _, ok := a.progress.entries["movie:tt6"]; ok {
		t.Error("a synced unmark with no position should be dropped")
	}
}

func TestWatchedPullKeepsChangesMadeWhileItRan(t *testing.T) {
	_, server := newCanapeStub(t) // canapé has nothing watched

	a := New(NewEmptyAPIClient(testLogger()), nil, nil, nil, nil)
	defer a.Close()
	a.watchSync = startTestSync(t, server.URL)
	a.progress.onWatchedChange = a.watchSync.changed

	a.startWatchedPull()
	// Marked and accepted by canapé after the pull may have read its state.
	a.progress.toggleWatched("movie:tt1")
	waitFor(t, func() bool { return len(a.watchSync.snapshot()) == 0 })
	waitFor(t, func() bool { return len(a.watchedPullDone) == 1 })
	a.drainWatchedPull()

	if !a.progress.watched("movie:tt1") {
		t.Fatal("a pull that predates the change undid it")
	}
	a.drainWatchSync() // canapé accepted the mark

	// The next pull sees canapé's current state again.
	a.startWatchedPull()
	waitFor(t, func() bool { return len(a.watchedPullDone) == 1 })
	a.drainWatchedPull()
	if a.progress.watched("movie:tt1") {
		t.Fatal("a later pull must apply canapé's state")
	}
}

func TestWatchedPullKeepsPushesInFlightWhenItStarted(t *testing.T) {
	stub, server := newCanapeStub(t) // canapé has nothing watched
	stub.block = make(chan struct{})

	a := New(NewEmptyAPIClient(testLogger()), nil, nil, nil, nil)
	defer a.Close()
	a.watchSync = startTestSync(t, server.URL)
	a.progress.onWatchedChange = a.watchSync.changed

	// The push is in flight when the pull starts, as at startup.
	a.progress.toggleWatched("movie:tt1")
	a.startWatchedPull()
	waitFor(t, func() bool { return len(a.watchedPullDone) == 1 })
	// canapé accepts the push after the pull read its state, and the event
	// loop applies the acceptance before the pull.
	close(stub.block)
	waitFor(t, func() bool { return len(a.watchSync.snapshot()) == 0 })
	a.drainWatchSync()
	a.drainWatchedPull()

	if !a.progress.watched("movie:tt1") {
		t.Fatal("a pull that predates an accepted push undid it")
	}
}

func TestToggleAndFinishedPlaybackNotifySync(t *testing.T) {
	p := newProgressStore()
	var got []watchChange
	p.onWatchedChange = func(key string, watched bool) { got = append(got, watchChange{key, watched}) }

	p.toggleWatched("movie:tt1")                    // mark
	p.toggleWatched("movie:tt1")                    // unmark
	p.recordPlayback("movie:tt2", 600, 3000, false) // partial: no change
	p.recordPlayback("movie:tt2", 2900, 3000, false)
	p.recordPlayback("movie:tt2", 0, 0, true) // rewatch counts again

	want := []watchChange{{"movie:tt1", true}, {"movie:tt1", false}, {"movie:tt2", true}, {"movie:tt2", true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("changes = %+v, want %+v", got, want)
	}
}

func TestApplyRemoteWatchedSkipsWriteWhenUnchanged(t *testing.T) {
	p := newProgressStore()
	p.entries = map[string]progressEntry{"movie:tt1": {Watched: true, At: 7}}
	p.path = "unused" // changed() would queue a write
	p.signal = make(chan struct{}, 1)

	p.applyRemoteWatched(map[string]bool{"movie:tt1": true}, nil)

	if len(p.signal) != 0 || p.pending != nil {
		t.Fatal("unchanged pull queued a progress write")
	}
	if p.entries["movie:tt1"].At != 7 {
		t.Fatal("unchanged entry was touched")
	}
}

func TestWatchSyncCloseSendsQueuedChanges(t *testing.T) {
	stub, server := newCanapeStub(t)
	stub.block = make(chan struct{})
	s := startTestSync(t, server.URL)

	s.changed("movie:tt1", true)
	s.changed("movie:tt2", true)
	go func() {
		stub.block <- struct{}{}
		stub.block <- struct{}{}
	}()
	s.close()

	want := []string{"POST /watched/movies/tt1", "POST /watched/movies/tt2"}
	if got := stub.accepted(); !reflect.DeepEqual(got, want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
	if got := s.takeAccepted(); len(got) != 2 {
		t.Fatalf("accepted = %v", got)
	}
}

func TestWatchSyncCloseIsBounded(t *testing.T) {
	stub, server := newCanapeStub(t)
	stub.block = make(chan struct{}) // canapé never answers
	t.Cleanup(func() { close(stub.block) })
	s := newWatchSync(newCanapeClient(server.URL, "jwt"), testLogger)
	s.flushTimeout = 20 * time.Millisecond
	s.start()

	s.changed("movie:tt1", true)
	start := time.Now()
	s.close()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("close took %v", elapsed)
	}
	if got := s.snapshot(); !got["movie:tt1"] {
		t.Fatalf("unsent change was forgotten: %v", got)
	}
}

// TestWatchSyncStorageCombinations checks that watched marks survive restarts
// for each save_progress and canapé setting. A restart is a new App over the
// same progress file.
func TestWatchSyncStorageCombinations(t *testing.T) {
	for _, tc := range []struct {
		name         string
		save, canape bool
	}{
		{"file and canapé", true, true},
		{"file only", true, false},
		{"canapé only", false, true},
		{"neither", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub, server := newCanapeStub(t)
			path := filepath.Join(t.TempDir(), "progress.json")
			open := func() *App {
				a := New(NewEmptyAPIClient(testLogger()), nil, nil, nil, nil)
				if tc.save {
					a.progress.delay = time.Hour
					a.progress.open(path, a.logger)
				}
				if tc.canape {
					a.openWatchSync(&Config{CanapeURL: server.URL, CanapeToken: "jwt"})
					waitFor(t, func() bool { return len(a.watchedPullDone) == 1 })
					a.drainWatchedPull()
				}
				return a
			}

			// canapé is down while the mark is made and at exit.
			stub.status.Store(http.StatusBadGateway)
			a := open()
			a.progress.toggleWatched("movie:tt1")
			a.Close()

			stub.status.Store(http.StatusOK)
			a = open()
			defer a.Close()
			if got, want := a.progress.watched("movie:tt1"), tc.save; got != want {
				t.Fatalf("watched after restart = %v, want %v", got, want)
			}
			if !tc.canape {
				if got := stub.accepted(); len(got) != 0 {
					t.Fatalf("requests without canapé = %v", got)
				}
				return
			}
			if tc.save {
				// The saved unsynced mark is pushed, then recorded as synced.
				waitFor(t, func() bool { return len(stub.accepted()) == 1 })
				waitFor(t, func() bool { a.drainWatchSync(); return len(a.progress.unsyncedChanges()) == 0 })
			}

			// A mark made while canapé is up is pushed at once.
			a.progress.toggleWatched("movie:tt2")
			waitFor(t, func() bool { return slices.Contains(stub.accepted(), "POST /watched/movies/tt2") })
		})
	}
}

func TestCloseSyncsAndSavesTheLastMark(t *testing.T) {
	stub, server := newCanapeStub(t)
	path := filepath.Join(t.TempDir(), "progress.json")
	tracker := newPlaybackTracker("movie:tt1", nil)
	tracker.updatePos(5500)
	tracker.updateDuration(6000)

	a := New(NewEmptyAPIClient(testLogger()), nil, nil, nil, nil)
	a.progress.delay = time.Hour
	a.progress.open(path, a.logger)
	a.openWatchSync(&Config{CanapeURL: server.URL, CanapeToken: "jwt"})
	a.playerTracker = tracker
	a.Close()

	if got := stub.accepted(); !reflect.DeepEqual(got, []string{"POST /watched/movies/tt1"}) {
		t.Fatalf("requests = %v", got)
	}
	if entry := readProgressFile(t, path)["movie:tt1"]; !entry.Watched || entry.Unsynced {
		t.Fatalf("saved = %+v, want watched and synced", entry)
	}
}

func TestWatchSyncRejectedChangeIsKeptButNotRetried(t *testing.T) {
	var pushes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"status":"ok","data":{"movies":[],"episodes":[]}}`))
			return
		}
		pushes.Add(1)
		_, _ = w.Write([]byte(`{"status":"error","message":"movie not found"}`))
	}))
	t.Cleanup(server.Close)

	a := New(NewEmptyAPIClient(testLogger()), nil, nil, nil, nil)
	defer a.Close()
	a.progress.entries = map[string]progressEntry{"movie:tt1": {Watched: true, Unsynced: true, At: 1}}
	a.openWatchSync(&Config{CanapeURL: server.URL, CanapeToken: "jwt"})
	waitFor(t, func() bool { return len(a.watchedPullDone) == 1 })
	a.drainWatchedPull()
	waitFor(t, func() bool { return pushes.Load() == 1 })

	// Later pulls keep the local mark and do not push it again.
	for range 3 {
		a.startWatchedPull()
		waitFor(t, func() bool { return len(a.watchedPullDone) == 1 })
		a.drainWatchedPull()
	}
	time.Sleep(50 * time.Millisecond)
	if got := pushes.Load(); got != 1 {
		t.Fatalf("pushes = %d, want 1", got)
	}
	if !a.progress.watched("movie:tt1") || !a.progress.entries["movie:tt1"].Unsynced {
		t.Fatalf("entry = %+v, want the local mark kept unsynced", a.progress.entries["movie:tt1"])
	}

	// A new local change is tried again.
	a.progress.toggleWatched("movie:tt1")
	waitFor(t, func() bool { return pushes.Load() == 2 })
}
