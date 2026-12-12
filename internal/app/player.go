package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/odwrtw/polochon/lib/papi"
)

const (
	minimumResumePosition = 30.0
	playbackTrackerWait   = 100 * time.Millisecond
)

type PlayerStatus string

const (
	PlayerStatusIdle    PlayerStatus = "Idle"
	PlayerStatusRunning PlayerStatus = "Running"
	PlayerStatusError   PlayerStatus = "Error"
)

type playerResult struct {
	err             error
	tracker         *playbackTracker
	retainedRuntime string
}

// Managed launchers confirm worker teardown and recovery before runtime cleanup.
type playerPolicy struct {
	managedLauncher bool
	connectTimeout  time.Duration
	stopTimeout     time.Duration
}

func playerPolicyFromConfig(config *Config) playerPolicy {
	var policy playerPolicy
	if config != nil {
		policy.managedLauncher = config.MPVManagedLauncher
		policy.connectTimeout = config.MPVStartupTimeout
		policy.stopTimeout = config.MPVStopTimeout
	}
	return policy.withDefaults()
}

// withDefaults also supports apps constructed directly without New.
func (p playerPolicy) withDefaults() playerPolicy {
	if p.connectTimeout <= 0 {
		p.connectTimeout = defaultMPVStartupTimeout
	}
	if p.stopTimeout <= 0 {
		p.stopTimeout = defaultMPVStopTimeout
	}
	return p
}

func launcherComplete(runtimeDir string) bool {
	data, err := os.ReadFile(filepath.Join(runtimeDir, "launcher-complete"))
	return err == nil && string(data) == "stopped-and-restored\n"
}

type playbackSource struct {
	mediaKey  string
	title     string
	video     papi.Downloadable
	subtitles []*papi.Subtitle
	url       string // nonempty only for credential-free web playback
	// before and after are the show's other episodes, in order.
	before, after []playbackSource
}

func movieMediaKey(id string) string {
	return "movie:" + id
}

func episodeMediaKey(showID string, season, episode int) string {
	return fmt.Sprintf("episode:%s:%d:%d", showID, season, episode)
}

func (a *App) launchMovie(media *MediaItem) {
	if media == nil {
		a.setPlayerError("", errors.New("movie is not available"))
		return
	}
	movie, ok := a.client.getMovie(media.ID)
	if !ok {
		a.setPlayerError(movieMediaKey(media.ID), errors.New("movie is not available"))
		return
	}
	title, _ := movieTitles(movie)
	a.launchPlayback(playbackSource{
		mediaKey:  movieMediaKey(movie.ImdbID),
		title:     formatTitle(title, movie.Year),
		video:     movie,
		subtitles: movie.Subtitles,
	})
}

func (a *App) launchEpisode(node *DynamicNode) {
	if node == nil || node.Episode == nil {
		a.setPlayerError("", errors.New("episode is not available"))
		return
	}
	show, _ := a.client.getShow(node.ShowID)
	source := episodeSource(show, node)
	// Queue the whole show around the episode so playback continues and
	// mpv's previous/next reach every episode.
	if show != nil {
		var queue []*DynamicNode
		for _, season := range createSeasonNodes(show) {
			queue = append(queue, season.Children...)
		}
		for i, other := range queue {
			if other.Episode != nil && other.Episode.Season == node.Episode.Season && other.Episode.Episode == node.Episode.Episode {
				for _, earlier := range queue[:i] {
					source.before = append(source.before, episodeSource(show, earlier))
				}
				for _, later := range queue[i+1:] {
					source.after = append(source.after, episodeSource(show, later))
				}
				break
			}
		}
	}
	a.launchPlayback(source)
}

func episodeSource(show *papi.Show, node *DynamicNode) playbackSource {
	title := node.Label
	if show != nil && show.Title != "" {
		title = show.Title + " " + title
	}
	ep := node.Episode
	if ep == nil {
		return playbackSource{title: title}
	}
	return playbackSource{
		mediaKey:  episodeMediaKey(node.ShowID, ep.Season, ep.Episode),
		title:     title,
		video:     ep,
		subtitles: ep.Subtitles,
	}
}

const (
	maxPlaybackURLLength = 8192
	webPlaybackTitle     = "Web UI video"
)

// validatePlaybackURL preserves signed URLs and never includes the input in errors.
func validatePlaybackURL(raw string) (string, error) {
	if len(raw) > maxPlaybackURLLength || !utf8.ValidString(raw) {
		return "", fmt.Errorf("URL is too long or is not valid UTF-8")
	}
	for _, char := range raw {
		if char < 0x20 || char == 0x7f {
			return "", fmt.Errorf("URL contains a control character")
		}
	}
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.Opaque != "" {
		return "", fmt.Errorf("an absolute HTTP or HTTPS URL is required")
	}
	return raw, nil
}

func (a *App) launchURL(raw string) error {
	videoURL, err := validatePlaybackURL(raw)
	if err != nil {
		return err
	}
	a.launchPlayback(playbackSource{title: webPlaybackTitle, url: videoURL})
	return nil
}

func (a *App) launchPlayback(source playbackSource) {
	if source.mediaKey != "" && source.mediaKey == a.playingMediaKey() {
		return // already playing: restarting would only reload it
	}
	if a.playerStatus == PlayerStatusRunning {
		a.pendingPlayback = &source
		a.requestPlayerStop()
		if a.invalidate != nil {
			a.invalidate()
		}
		return
	}
	command, err := a.buildPlayerCommand(source)
	if err != nil {
		a.setPlayerError(source.mediaKey, err)
		return
	}
	a.startPlayer(command)
}

// playingMediaKey is the media key of the entry mpv is playing, or "" when
// nothing is playing, playback is being stopped, or the entry is not
// catalog media.
func (a *App) playingMediaKey() string {
	if a.playerStatus != PlayerStatusRunning || a.playerStopping || a.pendingPlayback != nil || a.playerTracker == nil {
		return ""
	}
	key, _, _ := a.playerTracker.snapshot()
	return key
}

func (a *App) setPlayerError(mediaKey string, err error) {
	if a.playerStatus == PlayerStatusRunning {
		return
	}
	a.logger().Error("playback failed", "error", err)
	a.recordPlayerError(mediaKey, err)
}

// recordPlayerError keeps the raw error for the log and web status, and a
// short reason shown only on mediaKey's detail page.
func (a *App) recordPlayerError(mediaKey string, err error) {
	a.playerStatus = PlayerStatusError
	a.playerError = err.Error()
	a.playerErrorKey = mediaKey
	a.playerErrorMsg = playbackErrorReason(err)
}

func (a *App) clearPlayerError() {
	a.playerError, a.playerErrorKey, a.playerErrorMsg = "", "", ""
}

// playerErrorFor is the failure reason to show for mediaKey, if its last
// playback attempt failed.
func (a *App) playerErrorFor(mediaKey string) string {
	if a.playerStatus != PlayerStatusError || mediaKey == "" || mediaKey != a.playerErrorKey {
		return ""
	}
	return a.playerErrorMsg
}

var (
	errMPVNotFound        = errors.New("mpv not found: install mpv 0.41+ with Lua, or set mpv_path in the config")
	errVideoURL           = errors.New("video URL")
	errLauncherTeardown   = errors.New("managed launcher teardown is unconfirmed; private runtime retained")
	errLauncherBlocked    = errors.New("previous launcher teardown is unconfirmed; playback is blocked")
	errPlayerCommandEmpty = errors.New("player command is empty")
)

// playbackErrorReason turns a playback error into a short status line. Raw
// errors can carry private URLs and paths, so they stay in the log.
func playbackErrorReason(err error) string {
	var exitErr *exec.ExitError
	switch {
	case errors.Is(err, errMPVNotFound):
		return "mpv isn't installed"
	case errors.Is(err, errLauncherTeardown), errors.Is(err, errLauncherBlocked):
		return "The previous player didn't close · restart pépé"
	case errors.Is(err, errVideoURL):
		return "This file isn't available"
	case errors.As(err, &exitErr) && exitErr.ExitCode() == 2:
		// mpv's exit status when no file could be played.
		return "mpv couldn't open this file"
	}
	return "Playback failed"
}

// requestPlayerStop is event-loop-only and safe to call repeatedly.
func (a *App) requestPlayerStop() {
	if a.playerStatus != PlayerStatusRunning {
		return
	}
	a.playerStopping = true
	a.cancelPlayerControls()
	if a.playerStop != nil {
		close(a.playerStop)
		a.playerStop = nil
	}
}

func (a *App) startPlayer(command playerCommand) bool {
	if a.playerCleanupDir != "" {
		if !launcherComplete(a.playerCleanupDir) {
			_ = os.RemoveAll(command.runtimeDir)
			a.setPlayerError(command.mediaKey, errLauncherBlocked)
			return false
		}
		_ = os.RemoveAll(a.playerCleanupDir)
		a.playerCleanupDir = ""
	}
	if a.playerStatus == PlayerStatusRunning {
		_ = os.RemoveAll(command.runtimeDir)
		return false
	}
	if len(command.args) == 0 {
		_ = os.RemoveAll(command.runtimeDir)
		a.setPlayerError(command.mediaKey, errPlayerCommandEmpty)
		return false
	}

	cmd := exec.Command(command.args[0], command.args[1:]...) //nolint:gosec
	cmd.Env = mpvEnvironment(os.Environ())
	output, err := capturePlayerOutput(a.logger().With("source", "mpv"))
	if err != nil {
		a.logger().Warn("player output is not captured", "error", err)
	} else {
		cmd.Stdout, cmd.Stderr = output, output
	}
	err = cmd.Start()
	if output != nil {
		_ = output.Close() // the child holds its own copy
	}
	if err != nil {
		_ = os.RemoveAll(command.runtimeDir)
		if errors.Is(err, exec.ErrNotFound) {
			a.setPlayerError(command.mediaKey, errMPVNotFound)
			return false
		}
		a.setPlayerError(command.mediaKey, err)
		return false
	}

	started := time.Now()
	a.logger().Info("player started", "player", command.args[0], "mode", command.mode, "script", command.scripted,
		"title", command.title, "media", command.args[len(command.args)-1], "playlist", 1+len(command.before)+len(command.after))
	done := make(chan playerResult, 1)
	stop := make(chan struct{})
	policy := a.playerPolicy.withDefaults()
	tracker := a.commandTracker(command)
	startIPC(command.sockPath, tracker, policy.connectTimeout)
	a.playerTracker = tracker
	a.playerDone = done
	a.playerStop = stop
	a.playerStatus = PlayerStatusRunning
	a.playerTitle = command.title
	a.playerSocket = command.sockPath
	a.playerSession++
	a.playerFromWeb = command.fromWeb
	a.playerScripted = command.scripted
	a.playerStopping = false
	a.clearPlayerError()
	if a.invalidate != nil {
		a.invalidate()
	}

	go func() {
		waited := make(chan error, 1)
		go func() { waited <- cmd.Wait() }()
		var err error
		stopped := false
		select {
		case err = <-waited:
		case <-stop:
			stopped = true
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case err = <-waited:
			case <-time.After(policy.stopTimeout):
				_ = cmd.Process.Kill()
				err = <-waited
			}
		}
		// An ordinary mpv terminated by our Stop request is not a playback failure:
		// mpv handles SIGTERM and exits with status 4 ("quit due to a signal").
		// Managed launcher failures and forced termination must remain visible.
		var exitErr *exec.ExitError
		if stopped && !policy.managedLauncher && errors.As(err, &exitErr) {
			if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && (status.Signal() == syscall.SIGTERM || status.Exited() && status.ExitStatus() == 4) {
				err = nil
			}
		}
		tracker.finishIPC()
		result := playerResult{err: err, tracker: tracker}
		if policy.managedLauncher && !launcherComplete(command.runtimeDir) {
			result.retainedRuntime = command.runtimeDir
			result.err = errors.Join(err, errLauncherTeardown)
		} else {
			_ = os.RemoveAll(command.runtimeDir)
		}
		duration := time.Since(started).Round(time.Second)
		if result.err != nil {
			a.logger().Error("player failed", "error", result.err, "duration", duration)
		} else {
			a.logger().Info("player exited", "duration", duration)
		}
		done <- result
		if a.invalidate != nil {
			a.invalidate()
		}
	}()
	return true
}

// applyPlaybackRecords stores entries that ended during playback, so a long
// playlist does not lose them if the player is later killed.
func (a *App) applyPlaybackRecords(tracker *playbackTracker) {
	if tracker == nil {
		return
	}
	for _, record := range tracker.takeRecords() {
		a.progress.recordPlayback(record.mediaKey, record.pos, record.duration, record.eof)
	}
}

// applyPlaybackSnapshot stores the remaining progress once the player exited.
func (a *App) applyPlaybackSnapshot(tracker *playbackTracker) {
	if tracker == nil {
		return
	}
	a.applyPlaybackRecords(tracker)
	if record, ok := tracker.unfinished(); ok {
		a.progress.recordPlayback(record.mediaKey, record.pos, record.duration, record.eof)
	}
}

// commandTracker tracks command's playback, including its queued episodes.
func (a *App) commandTracker(command playerCommand) *playbackTracker {
	tracker := newPlaybackTracker(command.mediaKey, a.invalidate)
	tracker.before, tracker.after = command.before, command.after
	tracker.logger = a.logger()
	return tracker
}

// updatePlayerTitle follows mpv's title for the playing entry: the
// force-media-title pépé sets on the launched and each queued file, or the
// yt-dlp title for web playback.
func (a *App) updatePlayerTitle() {
	if a.playerStatus != PlayerStatusRunning || a.playerTracker == nil || a.playerStopping {
		return
	}
	title := a.playerTracker.resolvedTitle()
	if !a.playerFromWeb {
		if title != "" {
			a.playerTitle = title
		}
		return
	}
	a.playerTitle = title
	if a.playerTitle == "" {
		a.playerTitle = webPlaybackTitle
	}
}

// formatResumePos formats seconds as "H:MM:SS" (>= 3600s) or "MM:SS" (< 3600s).
func formatResumePos(secs float64) string {
	total := int(secs)
	s := total % 60
	m := (total / 60) % 60
	h := total / 3600
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

// capturePlayerOutput logs each line mpv or its wrapper writes. The caller
// passes the returned pipe to the child and closes its own copy. A separate
// pipe, unlike an io.Writer, keeps cmd.Wait from also waiting for background
// children that inherit it.
func capturePlayerOutput(logger *slog.Logger) (*os.File, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	go func() {
		defer func() { _ = reader.Close() }()
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 4096), 64<<10)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			level := slog.LevelWarn // mpv runs with --msg-level=all=warn
			if strings.Contains(strings.ToLower(line), "error") {
				level = slog.LevelError
			}
			logger.Log(context.Background(), level, line)
		}
		// Keep draining after an overlong line so the player never blocks.
		_, _ = io.Copy(io.Discard, reader)
	}()
	return writer, nil
}
