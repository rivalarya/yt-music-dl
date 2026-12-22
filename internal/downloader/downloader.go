package downloader

import (
	"bufio"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"yt-music-dl/internal/logger"
)

// ctrlMu serialises console attach/detach: those calls are process-wide, so
// two jobs being cancelled at once would otherwise step on each other.
var ctrlMu sync.Mutex

type Options struct {
	URL        string
	OutputDir  string
	CookiePath string
	BinDir     string
	UseDeno    bool
	IsPlaylist bool
	Ctx        context.Context
	OnFile     func(path string)
}

func Run(opts Options, onLog func(string)) (string, error) {
	ytDlp := filepath.Join(opts.BinDir, "yt-dlp.exe")

	outputTmpl := filepath.Join(opts.OutputDir, "%(title)s.%(ext)s")
	if opts.IsPlaylist {
		outputTmpl = filepath.Join(opts.OutputDir, "%(playlist_index)s - %(title)s.%(ext)s")
	}

	args := []string{
		opts.URL,
		"-f", "bestaudio",
		"--extract-audio",
		"--audio-format", "mp3",
		"--audio-quality", "0",
		"--output", outputTmpl,
		"--embed-thumbnail",
		"--convert-thumbnails", "jpg",
	}

	if opts.IsPlaylist {
		args = append(args, "--yes-playlist")
	} else {
		args = append(args, "--no-playlist")
	}

	if opts.UseDeno {
		args = append(args, "--js-runtime", "deno", "--remote-components", "ejs:github")
	}

	if opts.CookiePath != "" {
		args = append(args, "--cookies", opts.CookiePath)
	}

	logger.Log.WithField("args", args).Debug("running yt-dlp")

	cmd := exec.Command(ytDlp, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start yt-dlp: %w", err)
	}

	finished := make(chan struct{})
	defer close(finished)

	if opts.Ctx != nil {
		go func() {
			select {
			case <-opts.Ctx.Done():
			case <-finished:
				return
			}
			if cmd.Process == nil {
				return
			}

			ctrlMu.Lock()
			defer ctrlMu.Unlock()

			kernel32 := syscall.NewLazyDLL("kernel32.dll")
			freeConsole := kernel32.NewProc("FreeConsole")
			attachConsole := kernel32.NewProc("AttachConsole")
			setCtrlHandler := kernel32.NewProc("SetConsoleCtrlHandler")
			genCtrlEvent := kernel32.NewProc("GenerateConsoleCtrlEvent")

			pid := uint32(cmd.Process.Pid)
			logger.Log.WithField("pid", pid).Info("sending CTRL_C_EVENT")

			freeConsole.Call()
			attachConsole.Call(uintptr(pid))
			setCtrlHandler.Call(0, 1) // ignore CTRL_C in this process
			genCtrlEvent.Call(0, 0)   // CTRL_C_EVENT to process group 0
			freeConsole.Call()
			setCtrlHandler.Call(0, 0) // restore
		}()
	}

	var destMu sync.Mutex
	var lastDest string
	seen := make(map[string]struct{})

	streamDone := make(chan struct{}, 2)
	stream := func(r interface{ Read([]byte) (int, error) }) {
		scanner := bufio.NewScanner(r)
		scanner.Split(scanCR)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			logger.Log.Info("[yt-dlp] " + line)
			onLog(line)

			dest, ok := extractedFile(line)
			if !ok {
				continue
			}
			if !filepath.IsAbs(dest) {
				dest = filepath.Join(opts.OutputDir, dest)
			}
			destMu.Lock()
			_, dup := seen[dest]
			seen[dest] = struct{}{}
			lastDest = dest
			destMu.Unlock()
			if dup {
				continue
			}
			logger.Log.WithField("path", dest).Info("file ready via ExtractAudio log")
			if opts.IsPlaylist && opts.OnFile != nil {
				opts.OnFile(dest)
			}
		}
		streamDone <- struct{}{}
	}

	go stream(stdout)
	go stream(stderr)

	<-streamDone
	<-streamDone

	waitErr := cmd.Wait()

	if opts.Ctx != nil && opts.Ctx.Err() != nil {
		logger.Log.Info("download cancelled by user")
		return "", context.Canceled
	}

	if waitErr != nil {
		logger.Log.WithError(waitErr).Error("yt-dlp exited with error")
		return "", fmt.Errorf("yt-dlp exited: %w", waitErr)
	}

	// Playlist: OnFile already called per track, return empty.
	// Single track: return the path reported by yt-dlp. A directory diff is not
	// usable here because other jobs may be writing to the same folder.
	if opts.IsPlaylist {
		return "", nil
	}

	destMu.Lock()
	defer destMu.Unlock()
	if lastDest == "" {
		return "", fmt.Errorf("download finished but yt-dlp did not report an mp3 file")
	}
	return lastDest, nil
}

// extractedFile returns the mp3 path from a yt-dlp ExtractAudio log line.
func extractedFile(line string) (string, bool) {
	const dest = "[ExtractAudio] Destination:"
	const skip = "[ExtractAudio] Not converting audio "
	const existing = "[download] "
	const existingSuffix = ".mp3 has already been downloaded"
	switch {
	case strings.HasPrefix(line, existing) && strings.HasSuffix(line, existingSuffix):
		path := strings.TrimPrefix(line, existing)
		return strings.TrimSuffix(path, " has already been downloaded"), true
	case strings.HasPrefix(line, dest):
		return strings.TrimSpace(strings.TrimPrefix(line, dest)), true
	case strings.HasPrefix(line, skip):
		rest := strings.TrimPrefix(line, skip)
		if i := strings.Index(rest, "; file is already in target format"); i != -1 {
			return strings.TrimSpace(rest[:i]), true
		}
	}
	return "", false
}

func scanCR(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	for i, b := range data {
		if b == '\r' || b == '\n' {
			return i + 1, data[:i], nil
		}
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func IsPlaylistURL(url string) bool {
	return strings.Contains(url, "playlist?list=") ||
		(strings.Contains(url, "list=") && !strings.Contains(url, "watch?v="))
}
