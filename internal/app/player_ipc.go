package app

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"
)

// playbackRecord is where playback of one playlist entry stopped.
type playbackRecord struct {
	mediaKey string
	pos      float64
	duration float64
	eof      bool
}

// playbackTracker stores IPC state for the current playlist entry. Title
// changes and ended entries wake the UI.
type playbackTracker struct {
	mu       sync.RWMutex
	mediaKey string
	entryID  int64   // mpv playlist entry ID; 0 until an event names it
	pos      float64 // resume position: time-pos past minimumResumePosition
	clock    float64 // latest time-pos, for the web remote's progress bar
	paused   bool
	duration float64
	eof      bool
	ended    bool             // the current entry's record is in records
	records  []playbackRecord // ended entries the event loop has not applied
	keys     map[int64]string // playlist entry ID → media key
	title    string
	// playlistPos (1-based) and playlistCount follow mpv's playlist.
	playlistPos, playlistCount int
	notify                     func()
	logger                     *slog.Logger
	// before and after are queued around the launched file once IPC connects.
	before, after []playlistEntry
	done          chan struct{}
	stop          chan struct{}
	stopOnce      sync.Once
}

func newPlaybackTracker(mediaKey string, notify func()) *playbackTracker {
	return &playbackTracker{
		mediaKey: mediaKey,
		keys:     map[int64]string{},
		notify:   notify,
		done:     make(chan struct{}),
		stop:     make(chan struct{}),
	}
}

func (t *playbackTracker) stopIPC() {
	t.stopOnce.Do(func() { close(t.stop) })
}

// finishIPC lets final events drain after process exit before forcing shutdown.
// Only the player worker waits here; results publish a settled tracker.
func (t *playbackTracker) finishIPC() {
	t.wait(playbackTrackerWait)
	t.stopIPC()
	<-t.done
}

func (t *playbackTracker) updatePos(pos float64) {
	t.mu.Lock()
	t.pos = pos
	t.mu.Unlock()
}

func (t *playbackTracker) updateClock(pos float64) {
	t.mu.Lock()
	t.clock = pos
	t.mu.Unlock()
}

func (t *playbackTracker) updatePaused(paused bool) {
	t.mu.Lock()
	t.paused = paused
	t.mu.Unlock()
}

// progress is the playing entry's latest position, its duration (0 when
// unknown) and whether it is paused.
func (t *playbackTracker) progress() (pos, duration float64, paused bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.clock, t.duration, t.paused
}

func (t *playbackTracker) updateDuration(duration float64) {
	t.mu.Lock()
	t.duration = duration
	t.mu.Unlock()
}

func (t *playbackTracker) updateTitle(title string) {
	title = strings.TrimSpace(title)
	t.mu.Lock()
	changed := t.title != title
	t.title = title
	t.mu.Unlock()
	if changed && t.notify != nil {
		t.notify()
	}
}

func (t *playbackTracker) resolvedTitle() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.title
}

// updatePlaylist stores mpv's playlist-pos (0-based) or playlist-count.
func (t *playbackTracker) updatePlaylist(name string, value int) {
	t.mu.Lock()
	old := [2]int{t.playlistPos, t.playlistCount}
	if name == "playlist-pos" {
		t.playlistPos = value + 1
	} else {
		t.playlistCount = value
	}
	changed := old != [2]int{t.playlistPos, t.playlistCount}
	t.mu.Unlock()
	if changed && t.notify != nil {
		t.notify()
	}
}

// playlist is the playing entry's 1-based position and the entry count, or
// zeros until mpv reports them.
func (t *playbackTracker) playlist() (pos, count int) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.playlistPos, t.playlistCount
}

func (t *playbackTracker) markEOF() {
	t.mu.Lock()
	t.eof = true
	t.mu.Unlock()
}

func (t *playbackTracker) snapshot() (mediaKey string, pos float64, eof bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.mediaKey, t.pos, t.eof
}

// bindEntry maps a queued entry's playlist ID, from mpv's loadfile reply.
func (t *playbackTracker) bindEntry(id int64, mediaKey string) {
	t.mu.Lock()
	t.keys[id] = mediaKey
	t.mu.Unlock()
}

// claimEntry names the launched entry: the first playlist ID seen that no
// loadfile reply claimed. The caller holds t.mu.
func (t *playbackTracker) claimEntry(id int64) {
	if t.entryID != 0 || id == 0 {
		return
	}
	if _, queued := t.keys[id]; !queued {
		t.entryID = id
		t.keys[id] = t.mediaKey
	}
}

// startEntry follows mpv's start-file event.
func (t *playbackTracker) startEntry(id int64) {
	t.mu.Lock()
	t.claimEntry(id)
	if id == t.entryID && !t.ended {
		t.mu.Unlock()
		return // the launched file, already current
	}
	// Unknown entries (added by the user) are tracked without a key.
	t.mediaKey, t.entryID = t.keys[id], id
	// The duration is kept: mpv sends no change when the next file has the
	// same length, and a different length arrives as soon as it loads.
	t.pos, t.clock, t.eof, t.ended = 0, 0, false, false
	t.mu.Unlock()
	if t.notify != nil {
		t.notify() // the player title follows the entry
	}
}

// endEntry records where the current entry stopped, for its end-file event.
func (t *playbackTracker) endEntry(id int64, eof bool) {
	t.mu.Lock()
	t.claimEntry(id)
	if t.ended || id != 0 && id != t.entryID {
		t.mu.Unlock()
		return
	}
	t.eof = t.eof || eof
	t.ended = true
	t.records = append(t.records, playbackRecord{mediaKey: t.mediaKey, pos: t.pos, duration: t.duration, eof: t.eof})
	t.mu.Unlock()
	if t.notify != nil {
		t.notify()
	}
}

// takeRecords returns and forgets the entries that ended.
func (t *playbackTracker) takeRecords() []playbackRecord {
	t.mu.Lock()
	defer t.mu.Unlock()
	records := t.records
	t.records = nil
	return records
}

// unfinished is the current entry when no end-file recorded it, as when mpv
// is killed.
func (t *playbackTracker) unfinished() (playbackRecord, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return playbackRecord{mediaKey: t.mediaKey, pos: t.pos, duration: t.duration, eof: t.eof}, !t.ended
}

func (t *playbackTracker) wait(timeout time.Duration) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-t.done:
	case <-timer.C:
	}
}

// startIPC launches ipcLoop in a goroutine.
func startIPC(sockPath string, tracker *playbackTracker, connectTimeout time.Duration) {
	go ipcLoop(sockPath, tracker, connectTimeout)
}

// mpvEvent is the JSON event or reply structure sent by mpv over IPC.
type mpvEvent struct {
	Event           string `json:"event"`
	Name            string `json:"name"`
	Data            any    `json:"data"`
	Reason          string `json:"reason"`
	PlaylistEntryID int64  `json:"playlist_entry_id"`
	RequestID       int64  `json:"request_id"`
	Error           string `json:"error"`
}

// mpvPathList escapes a -set value of an mpv path list option such as
// sub-files, whose separator is ':' on Unix.
func mpvPathList(paths []string) string {
	escaped := make([]string, len(paths))
	escaper := strings.NewReplacer(`\`, `\\`, `:`, `\:`)
	for i, path := range paths {
		escaped[i] = escaper.Replace(path)
	}
	return strings.Join(escaped, ":")
}

// loadfileCommand queues an entry with file-local options, which mpv
// restores when the entry ends (mpv 0.38+ argument order).
func loadfileCommand(entry playlistEntry, flags string, index int, requestID int64) ([]byte, error) {
	start := "none"
	if entry.start > minimumResumePosition {
		start = fmt.Sprintf("%d", int(entry.start))
	}
	return json.Marshal(map[string]any{
		"command": map[string]any{
			"name":  "loadfile",
			"url":   entry.url,
			"flags": flags,
			"index": index,
			"options": map[string]string{
				"start":             start,
				"title":             entry.title,
				"force-media-title": entry.title,
				"sub-files":         mpvPathList(entry.subtitleURLs),
			},
		},
		"request_id": requestID,
	})
}

// queuePlaylist inserts the earlier entries before the launched file and
// appends the later ones. It returns the pending request IDs.
func (t *playbackTracker) queuePlaylist(conn net.Conn) map[int64]string {
	pending := map[int64]string{}
	var requestID int64
	send := func(entry playlistEntry, flags string, index int) {
		requestID++
		line, err := loadfileCommand(entry, flags, index, requestID)
		if err != nil {
			return
		}
		pending[requestID] = entry.mediaKey
		_, _ = conn.Write(append(line, '\n'))
	}
	for i, entry := range t.before {
		send(entry, "insert-at", i)
	}
	for _, entry := range t.after {
		send(entry, "append", -1)
	}
	return pending
}

// ipcLoop connects to the mpv IPC socket and processes events.
func ipcLoop(sockPath string, tracker *playbackTracker, connectTimeout time.Duration) {
	defer close(tracker.done)

	deadline := time.Now().Add(connectTimeout)
	dialer := net.Dialer{Deadline: deadline, Timeout: 100 * time.Millisecond}
	var conn net.Conn
	for time.Now().Before(deadline) {
		select {
		case <-tracker.stop:
			return
		default:
		}
		c, err := dialer.Dial("unix", sockPath)
		if err == nil {
			conn = c
			break
		}
		timer := time.NewTimer(min(100*time.Millisecond, time.Until(deadline)))
		select {
		case <-tracker.stop:
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-timer.C:
		}
	}
	if conn == nil {
		return
	}
	defer func() { _ = conn.Close() }()
	stopped := make(chan struct{})
	defer close(stopped)
	go func() {
		select {
		case <-tracker.stop:
			_ = conn.Close()
		case <-stopped:
		}
	}()

	// Send observe_property commands.
	_, _ = fmt.Fprintf(conn, "{\"command\": [\"observe_property\", 1, \"time-pos\"]}\n")
	_, _ = fmt.Fprintf(conn, "{\"command\": [\"observe_property\", 2, \"eof-reached\"]}\n")
	// Observe the title sources directly to avoid exposing media-title's
	// URL/filename fallback. Current yt-dlp hooks set the stream metadata;
	// older ones (and user configs) set force-media-title, which wins.
	_, _ = fmt.Fprintf(conn, "{\"command\": [\"observe_property\", 3, \"force-media-title\"]}\n")
	_, _ = fmt.Fprintf(conn, "{\"command\": [\"observe_property\", 4, \"metadata/by-key/title\"]}\n")
	_, _ = fmt.Fprintf(conn, "{\"command\": [\"observe_property\", 5, \"duration\"]}\n")
	_, _ = fmt.Fprintf(conn, "{\"command\": [\"observe_property\", 6, \"playlist-pos\"]}\n")
	_, _ = fmt.Fprintf(conn, "{\"command\": [\"observe_property\", 7, \"playlist-count\"]}\n")
	_, _ = fmt.Fprintf(conn, "{\"command\": [\"observe_property\", 8, \"pause\"]}\n")
	// mpv runs IPC commands while it waits for scripts to load, before it
	// picks the entry to play: entries inserted then would start first. So
	// queue only once the launched file is current: its start-file, or a
	// playlist position when mpv was already playing as IPC connected.
	pending := map[int64]string{}
	queued := false
	queue := func() {
		if !queued {
			queued = true
			pending = tracker.queuePlaylist(conn)
		}
	}
	titles := map[string]string{}

	scanner := bufio.NewScanner(conn)
	for scanner.Scan() {
		line := scanner.Bytes()
		var ev mpvEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		switch ev.Event {
		case "":
			mediaKey, ok := pending[ev.RequestID]
			if !ok {
				continue
			}
			delete(pending, ev.RequestID)
			data, _ := ev.Data.(map[string]any)
			id, _ := data["playlist_entry_id"].(float64)
			if ev.Error != "success" || id <= 0 {
				if tracker.logger != nil {
					tracker.logger.Warn("mpv did not queue an episode", "media", mediaKey, "error", ev.Error)
				}
				continue
			}
			tracker.bindEntry(int64(id), mediaKey)
			continue
		case "start-file":
			tracker.startEntry(ev.PlaylistEntryID)
			queue()
			continue
		case "end-file":
			// A redirect replaces the entry with its expansion (playlists).
			if ev.Reason != "redirect" {
				tracker.endEntry(ev.PlaylistEntryID, ev.Reason == "eof")
			}
			continue
		case "property-change":
		default:
			continue
		}
		switch ev.Name {
		case "force-media-title", "metadata/by-key/title":
			if title, ok := ev.Data.(string); ok {
				titles[ev.Name] = strings.TrimSpace(title)
			} else if ev.Data == nil {
				titles[ev.Name] = ""
			} else {
				continue
			}
			title := titles["force-media-title"]
			if title == "" {
				title = titles["metadata/by-key/title"]
			}
			tracker.updateTitle(title)
		case "time-pos":
			if pos, ok := ev.Data.(float64); ok && pos >= 0 {
				tracker.updateClock(pos)
				if pos > minimumResumePosition {
					tracker.updatePos(pos)
				}
			}
		case "pause":
			if paused, ok := ev.Data.(bool); ok {
				tracker.updatePaused(paused)
			}
		case "duration":
			if duration, ok := ev.Data.(float64); ok && duration > 0 {
				tracker.updateDuration(duration)
			}
		case "playlist-pos", "playlist-count":
			if value, ok := ev.Data.(float64); ok {
				tracker.updatePlaylist(ev.Name, int(value))
				if ev.Name == "playlist-pos" && value >= 0 {
					queue()
				}
			}
		case "eof-reached":
			// With keep-open, mpv stays on the ended last entry.
			// A late true after start-file must not mark the next entry:
			// its position is 0 until time-pos passes minimumResumePosition.
			if reached, ok := ev.Data.(bool); ok && reached {
				if _, pos, _ := tracker.snapshot(); pos > 0 {
					tracker.markEOF()
				}
			}
		}
	}
}
