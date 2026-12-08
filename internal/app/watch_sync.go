package app

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// watchSyncQueue bounds queued pushes; a change that does not fit stays
	// unsynced and is sent again after the next pull.
	watchSyncQueue = 64
	// watchSyncFlushTimeout bounds how long shutdown waits for queued pushes.
	watchSyncFlushTimeout = 2 * time.Second
)

type watchChange struct {
	key     string
	watched bool
}

// watchSync pushes watched changes to canapé, which owns the watched state.
// Pushes run one at a time, in order, on a single worker goroutine. The
// progress entries' Unsynced flag is the durable record of pending changes;
// unsynced mirrors it for the worker, and accepted carries the changes canapé
// accepted back to the event loop.
type watchSync struct {
	client  *canapeClient
	logger  func() *slog.Logger
	notify  func() // called after canapé accepted a change, may be nil
	changes chan watchChange

	mu       sync.Mutex
	unsynced map[string]bool // latest wanted value per key not yet accepted
	// touched holds the keys unsynced when the running pull started or
	// changed since: canapé may have accepted them after the pull read its
	// state.
	touched map[string]bool
	// rejected holds unsynced values canapé refused, such as a title it does
	// not know: retry skips them until the next start or local change. They
	// stay unsynced in the progress entries, so pulls keep the local mark.
	rejected map[string]bool
	accepted []watchChange // for the event loop, see takeAccepted

	disabled     atomic.Bool // canapé refused the token
	flushTimeout time.Duration
	cancel       context.CancelFunc
	quit         chan struct{}
	done         chan struct{}
	closeOnce    sync.Once
}

func newWatchSync(client *canapeClient, logger func() *slog.Logger) *watchSync {
	return &watchSync{
		client:       client,
		logger:       logger,
		changes:      make(chan watchChange, watchSyncQueue),
		unsynced:     make(map[string]bool),
		touched:      make(map[string]bool),
		rejected:     make(map[string]bool),
		flushTimeout: watchSyncFlushTimeout,
	}
}

// start runs the push worker until close.
func (s *watchSync) start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.quit = make(chan struct{})
	s.done = make(chan struct{})
	go s.worker(ctx)
}

// close sends the queued changes, waiting at most flushTimeout, then stops
// the worker. Changes left unsent stay unsynced in the progress entries.
func (s *watchSync) close() {
	if s == nil || s.cancel == nil {
		return
	}
	s.closeOnce.Do(func() {
		close(s.quit)
		select {
		case <-s.done:
		case <-time.After(s.flushTimeout):
			s.logger().Warn("canapé watch sync did not finish before exit; unsent changes are sent at the next start")
		}
		s.cancel()
		<-s.done
	})
}

// seed loads the unsynced changes kept in the progress entries and queues
// them.
func (s *watchSync) seed(changes map[string]bool) {
	s.mu.Lock()
	maps.Copy(s.unsynced, changes)
	s.mu.Unlock()
	for key, watched := range changes {
		s.enqueue(watchChange{key: key, watched: watched})
	}
}

// changed records a local watched change and queues it without blocking.
func (s *watchSync) changed(key string, watched bool) {
	if s == nil || key == "" {
		return
	}
	s.mu.Lock()
	s.unsynced[key] = watched
	s.touched[key] = true
	delete(s.rejected, key) // a new local change is worth another try
	s.mu.Unlock()
	s.enqueue(watchChange{key: key, watched: watched})
}

func (s *watchSync) enqueue(change watchChange) {
	if s.disabled.Load() {
		return
	}
	select {
	case s.changes <- change:
	default:
	}
}

// retry queues every unsynced change again; the worker skips rejected ones.
func (s *watchSync) retry() {
	if s == nil {
		return
	}
	for key, watched := range s.snapshot() {
		s.enqueue(watchChange{key: key, watched: watched})
	}
}

// snapshot returns a copy of the unsynced changes.
func (s *watchSync) snapshot() map[string]bool {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.unsynced)
}

// beginPull starts tracking the keys changed while a pull runs. Keys still
// unsynced count as changed: canapé may accept their push after the pull read
// its state.
func (s *watchSync) beginPull() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.touched)
	for key := range s.unsynced {
		s.touched[key] = true
	}
}

// localKeys returns the keys changed since the pull started, whose state the
// pull may predate, so it must not override them even once they are synced.
func (s *watchSync) localKeys() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.touched)
}

// pending reports whether change is still the latest unsynced value and
// canapé has not rejected it.
func (s *watchSync) pending(change watchChange) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	watched, ok := s.unsynced[change.key]
	rejected, wasRejected := s.rejected[change.key]
	return ok && watched == change.watched && (!wasRejected || rejected != watched)
}

// synced forgets change unless a newer value replaced it meanwhile, and hands
// it to the event loop.
func (s *watchSync) synced(change watchChange) {
	s.mu.Lock()
	watched, ok := s.unsynced[change.key]
	ok = ok && watched == change.watched
	if ok {
		delete(s.unsynced, change.key)
		s.accepted = append(s.accepted, change)
	}
	s.mu.Unlock()
	if ok && s.notify != nil {
		s.notify()
	}
}

// takeAccepted returns and forgets the changes canapé accepted.
func (s *watchSync) takeAccepted() []watchChange {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	accepted := s.accepted
	s.accepted = nil
	return accepted
}

// reject stops retrying change, unless a newer value replaced it meanwhile.
func (s *watchSync) reject(change watchChange, err error) {
	if !s.pending(change) {
		return
	}
	s.mu.Lock()
	s.rejected[change.key] = change.watched
	s.mu.Unlock()
	s.logger().Warn("canapé rejected a watched change; kept locally and sent again at the next start",
		"key", change.key, "watched", change.watched, "error", err)
}

// refused stops pushing once canapé rejects the token; changes stay unsynced.
func (s *watchSync) refused() {
	if !s.disabled.Swap(true) {
		s.logger().Error("canapé refused the token; watch sync stopped until restart")
	}
}

func (s *watchSync) worker(ctx context.Context) {
	defer close(s.done)
	for {
		select {
		case <-ctx.Done():
			return
		case change := <-s.changes:
			s.push(ctx, change)
		case <-s.quit:
			// Send what is already queued; close bounds the wait.
			for {
				select {
				case change := <-s.changes:
					s.push(ctx, change)
				default:
					return
				}
			}
		}
	}
}

// push sends change unless it is stale.
func (s *watchSync) push(ctx context.Context, change watchChange) {
	// Skip duplicates queued by retry and values already replaced.
	if ctx.Err() != nil || s.disabled.Load() || !s.pending(change) {
		return
	}
	err := s.client.pushWatched(ctx, change.key, change.watched)
	switch {
	case err == nil:
		s.synced(change)
	case errors.Is(err, errCanapeUnauthorized):
		s.refused()
	case ctx.Err() != nil:
	case errors.Is(err, errCanapeRejected):
		s.reject(change, err)
	default:
		s.logger().Warn("cannot sync watched state to canapé; retrying after the next refresh",
			"key", change.key, "watched", change.watched, "error", err)
	}
}

// watchedPull carries a canapé pull from its goroutine to the event loop.
type watchedPull struct {
	watched map[string]bool
	err     error
}

// openWatchSync syncs watched state with canapé when the config enables it.
// Only Run calls it, so tests and the driver never reach the network.
func (a *App) openWatchSync(config *Config) {
	if config == nil || config.CanapeURL == "" && config.CanapeToken == "" {
		return
	}
	if err := config.ValidateCanape(); err != nil {
		a.logger().Error("canapé watch sync disabled", "error", err)
		return
	}
	a.watchSync = newWatchSync(newCanapeClient(config.CanapeURL, config.CanapeToken), a.logger)
	a.watchSync.notify = func() {
		if a.invalidate != nil {
			a.invalidate()
		}
	}
	a.watchSync.seed(a.progress.unsyncedChanges())
	a.watchSync.start()
	a.progress.onWatchedChange = a.watchSync.changed
	a.startWatchedPull()
}

// drainWatchSync clears the Unsynced flag of the changes canapé accepted.
func (a *App) drainWatchSync() {
	for _, change := range a.watchSync.takeAccepted() {
		a.progress.markSynced(change.key, change.watched)
	}
}

// startWatchedPull fetches canapé's watched state in the background, unless a
// fetch is already running.
func (a *App) startWatchedPull() {
	s := a.watchSync
	if s == nil || a.watchedPullDone != nil || s.disabled.Load() {
		return
	}
	done := make(chan watchedPull, 1)
	a.watchedPullDone = done
	s.beginPull()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), canapeRequestTimeout)
		defer cancel()
		watched, err := s.client.fetchWatched(ctx)
		done <- watchedPull{watched: watched, err: err}
		if a.invalidate != nil {
			a.invalidate()
		}
	}()
}

// drainWatchedPull applies a finished pull: canapé's state wins except for
// unsynced entries, which are then sent again, and changes made while the pull
// ran.
func (a *App) drainWatchedPull() {
	if a.watchedPullDone == nil {
		return
	}
	select {
	case result := <-a.watchedPullDone:
		a.watchedPullDone = nil
		switch {
		case result.err == nil:
			a.progress.applyRemoteWatched(result.watched, a.watchSync.localKeys())
			a.watchSync.retry()
		case errors.Is(result.err, errCanapeUnauthorized):
			a.watchSync.refused()
		default:
			a.logger().Warn("cannot fetch watched state from canapé", "error", result.err)
		}
	default:
	}
}
