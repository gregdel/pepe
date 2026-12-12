package app

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/odwrtw/polochon/lib/papi"
)

type PlayerMode string

const (
	PlayerModeGUI PlayerMode = "gui"
	PlayerModeKMS PlayerMode = "kms"
)

type playerCommand struct {
	mediaKey   string
	title      string
	sockPath   string
	runtimeDir string
	args       []string
	mode       PlayerMode
	fromWeb    bool
	scripted   bool // pepe.lua handles remote actions
	// before and after are queued around the launched file over IPC.
	before, after []playlistEntry
}

// playlistEntry is a queued episode. Command-line options apply to every
// playlist entry, so each entry sets its own start, title and subtitles.
type playlistEntry struct {
	mediaKey     string
	title        string
	url          string
	subtitleURLs []string
	start        float64
}

func (a *App) buildPlayerCommand(source playbackSource) (playerCommand, error) {
	var videoURL, token string
	var subtitleURLs []string
	var startPos float64
	if source.url != "" {
		if source.mediaKey != "" || source.video != nil || len(source.subtitles) != 0 || len(source.before) != 0 || len(source.after) != 0 {
			return playerCommand{}, fmt.Errorf("web playback cannot include catalog media")
		}
		var err error
		videoURL, err = validatePlaybackURL(source.url)
		if err != nil {
			return playerCommand{}, err
		}
	} else {
		if source.mediaKey == "" || source.video == nil {
			return playerCommand{}, fmt.Errorf("playback source is incomplete")
		}
		var err error
		videoURL, err = a.client.getDownloadURL(source.video)
		if err != nil {
			return playerCommand{}, fmt.Errorf("%w: %w", errVideoURL, err)
		}
		token = a.client.getToken()
		subtitleURLs = a.externalSubtitleURLs(source.subtitles)
		startPos = a.progress.position(source.mediaKey)
	}
	before, after := a.playlistEntries(source.before), a.playlistEntries(source.after)

	runtimeDir, configPath, sockPath, err := createPlayerRuntime(token)
	if err != nil {
		return playerCommand{}, err
	}
	command := playerCommand{
		mediaKey:   source.mediaKey,
		title:      source.title,
		sockPath:   sockPath,
		runtimeDir: runtimeDir,
		mode:       detectPlayerMode(),
		fromWeb:    source.url != "",
		before:     before,
		after:      after,
	}
	mpvTitle := source.title
	if command.fromWeb {
		// Let the yt-dlp hook supply its resolved title instead of forcing our placeholder.
		mpvTitle = ""
	}
	command.args = buildMPVArgs(
		resolveMPVPath(a.mpvPath, runtime.GOOS, exec.LookPath, isExecutableFile),
		mpvTitle,
		videoURL,
		subtitleURLs,
		command.mode,
		startPos,
		command.sockPath,
		a.playerFullscreen,
		configPath,
	)
	interfaceArgs, err := a.playerInterfaceArgs(runtimeDir, command.fromWeb)
	if err != nil {
		_ = os.RemoveAll(runtimeDir)
		return playerCommand{}, err
	}
	command.scripted = len(interfaceArgs) > 0
	// Keep the media URL last for wrappers that add platform options before it.
	last := len(command.args) - 1
	command.args = append(append(command.args[:last:last], interfaceArgs...), command.args[last])
	if a.playerPolicy.managedLauncher {
		command.args = append([]string{command.args[0], "--managed-runtime=" + runtimeDir}, command.args[1:]...)
	}
	return command, nil
}

// playlistEntries resolves queued episodes; one without a video URL is left out.
func (a *App) playlistEntries(sources []playbackSource) []playlistEntry {
	entries := make([]playlistEntry, 0, len(sources))
	for _, source := range sources {
		if source.mediaKey == "" || source.video == nil {
			continue
		}
		videoURL, err := a.client.getDownloadURL(source.video)
		if err != nil {
			a.logger().Warn("episode left out of the playlist", "title", source.title, "error", err)
			continue
		}
		entries = append(entries, playlistEntry{
			mediaKey:     source.mediaKey,
			title:        source.title,
			url:          videoURL,
			subtitleURLs: a.externalSubtitleURLs(source.subtitles),
			start:        a.progress.position(source.mediaKey),
		})
	}
	return entries
}

func (a *App) externalSubtitleURLs(subtitles []*papi.Subtitle) []string {
	urls := make([]string, 0, len(subtitles))
	for _, subtitle := range subtitles {
		if subtitle == nil || subtitle.Embedded {
			continue
		}
		url, err := a.client.getDownloadURL(subtitle)
		if err == nil {
			urls = append(urls, url)
		}
	}
	return urls
}

// macOSMPVFallbacks are tried when the default "mpv" is not on PATH, as for apps
// opened from Finder (PATH=/usr/bin:/bin:/usr/sbin:/sbin): Homebrew on Apple
// Silicon and Intel, MacPorts, then the mpv.app bundle.
var macOSMPVFallbacks = []string{
	"/opt/homebrew/bin/mpv",
	"/usr/local/bin/mpv",
	"/opt/local/bin/mpv",
	"/Applications/mpv.app/Contents/MacOS/mpv",
}

// resolveMPVPath returns the player to execute. Configured paths and other
// platforms are left to exec; only the default name gets macOS fallbacks.
func resolveMPVPath(path, goos string, lookPath func(string) (string, error), isExecutable func(string) bool) string {
	if path != "mpv" || goos != "darwin" {
		return path
	}
	if _, err := lookPath(path); err == nil {
		return path
	}
	for _, candidate := range macOSMPVFallbacks {
		if isExecutable(candidate) {
			return candidate
		}
	}
	return path
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func detectPlayerMode() PlayerMode {
	return detectPlayerModeFor(runtime.GOOS, os.Getenv)
}

func detectPlayerModeFor(goos string, getenv func(string) string) PlayerMode {
	if goos != "linux" {
		return PlayerModeGUI
	}
	for _, name := range []string{"WAYLAND_DISPLAY", "DISPLAY"} {
		if getenv(name) != "" {
			return PlayerModeGUI
		}
	}
	sessionType := strings.ToLower(strings.TrimSpace(getenv("XDG_SESSION_TYPE")))
	if sessionType == "wayland" || sessionType == "x11" {
		return PlayerModeGUI
	}
	return PlayerModeKMS
}

func createPlayerRuntime(token string) (runtimeDir, configPath, sockPath string, err error) {
	if !utf8.ValidString(token) || strings.ContainsAny(token, "\r\n") {
		return "", "", "", fmt.Errorf("authentication token is invalid for mpv configuration")
	}
	for _, char := range token {
		if char < 0x20 || char == 0x7f {
			return "", "", "", fmt.Errorf("authentication token contains a control character")
		}
	}

	runtimeDir, err = os.MkdirTemp("", "pepe-mpv-")
	if err != nil {
		return "", "", "", fmt.Errorf("create private mpv runtime directory: %w", err)
	}
	if err := os.Chmod(runtimeDir, 0o700); err != nil {
		_ = os.RemoveAll(runtimeDir)
		return "", "", "", fmt.Errorf("secure private mpv runtime directory: %w", err)
	}
	configPath = filepath.Join(runtimeDir, "auth.conf")
	file, err := os.OpenFile(configPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = os.RemoveAll(runtimeDir)
		return "", "", "", fmt.Errorf("create private mpv configuration: %w", err)
	}
	content := ""
	if token != "" {
		content = "http-header-fields=" + mpvConfigQuote("X-Auth-Token: "+token) + "\n"
	}
	_, writeErr := file.WriteString(content)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.RemoveAll(runtimeDir)
		if writeErr != nil {
			return "", "", "", fmt.Errorf("write private mpv configuration: %w", writeErr)
		}
		return "", "", "", fmt.Errorf("close private mpv configuration: %w", closeErr)
	}
	return runtimeDir, configPath, filepath.Join(runtimeDir, "mpv.sock"), nil
}

func mpvEnvironment(environment []string) []string {
	filtered := make([]string, 0, len(environment))
	for _, variable := range environment {
		if !strings.HasPrefix(variable, "POLOCHON_TOKEN=") {
			filtered = append(filtered, variable)
		}
	}
	return filtered
}

func mpvConfigQuote(value string) string {
	value = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `,`, `\,`).Replace(value)
	return `"` + value + `"`
}

func buildMPVArgs(mpvPath, title, videoURL string, subtitleURLs []string, mode PlayerMode, startPos float64, sockPath string, fullscreen bool, configPath string) []string {
	if strings.TrimSpace(mpvPath) == "" {
		mpvPath = "mpv"
	}
	args := []string{mpvPath, "--include=" + configPath, "--msg-level=all=warn"}
	if startPos > minimumResumePosition {
		args = append(args, fmt.Sprintf("--start=%d", int(startPos)))
	}
	if mode == PlayerModeKMS {
		args = append(args, "--vo=gpu", "--gpu-context=drm", "--opengl-es=yes", "--fs", "--no-border", "--ontop")
	} else if fullscreen {
		args = append(args, "--fs", "--no-border")
	}
	if title != "" {
		// Make the playback title available to scripts and IPC, not just the window.
		args = append(args, "--title="+title, "--force-media-title="+title)
	}
	for _, subtitleURL := range subtitleURLs {
		if subtitleURL != "" {
			args = append(args, "--sub-file="+subtitleURL)
		}
	}
	args = append(args, "--input-ipc-server="+sockPath, videoURL)
	return args
}
