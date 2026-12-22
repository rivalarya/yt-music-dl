package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"yt-music-dl/internal/deezer"
	"yt-music-dl/internal/deps"
	"yt-music-dl/internal/downloader"
	"yt-music-dl/internal/logger"
	"yt-music-dl/internal/metadata"
	"yt-music-dl/internal/settings"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const maxParallelJobs = 3

type App struct {
	ctx    context.Context
	jobsMu sync.Mutex
	jobs   map[string]context.CancelFunc
	slots  chan struct{}
}

func NewApp() *App {
	return &App{
		jobs:  make(map[string]context.CancelFunc),
		slots: make(chan struct{}, maxParallelJobs),
	}
}

func (a *App) startup(ctx context.Context) { a.ctx = ctx }

func (a *App) GetVersion() string {
	var cfg struct {
		Info struct {
			ProductVersion string `json:"productVersion"`
		} `json:"info"`
	}
	if err := json.Unmarshal(wailsConfig, &cfg); err != nil {
		return ""
	}
	return cfg.Info.ProductVersion
}

func (a *App) CheckDeps() (deps.DepStatus, error) {
	logger.Log.Info("checking dependencies")
	status, err := deps.Check()
	if err != nil {
		logger.Log.WithError(err).Error("dep check failed")
	}
	return status, err
}

func (a *App) InstallYtDlp() error {
	logger.Log.Info("installing yt-dlp")
	return deps.InstallYtDlp(func(msg string) {
		logger.Log.Info("[yt-dlp install] " + msg)
		runtime.EventsEmit(a.ctx, "deps:log", msg)
	})
}

func (a *App) InstallFfmpeg() error {
	logger.Log.Info("installing ffmpeg")
	return deps.InstallFfmpeg(func(msg string) {
		logger.Log.Info("[ffmpeg install] " + msg)
		runtime.EventsEmit(a.ctx, "deps:log", msg)
	})
}

func (a *App) InstallDeno() error {
	logger.Log.Info("installing deno")
	return deps.InstallDeno(func(msg string) {
		logger.Log.Info("[deno install] " + msg)
		runtime.EventsEmit(a.ctx, "deps:log", msg)
	})
}

func (a *App) GetSettings() (settings.Settings, error) { return settings.Load() }

func (a *App) SaveSettings(s settings.Settings) error {
	logger.Log.WithField("outputDir", s.OutputDir).Info("saving settings")
	return settings.Save(s)
}

func (a *App) SaveCookieFile(content string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cookiePath := filepath.Join(filepath.Dir(exe), "cookies.txt")
	if err := os.WriteFile(cookiePath, []byte(content), 0644); err != nil {
		return err
	}
	logger.Log.WithField("path", cookiePath).Info("cookie file saved")
	s, err := settings.Load()
	if err != nil {
		return err
	}
	s.CookiePath = cookiePath
	return settings.Save(s)
}

func (a *App) OpenFolder(path string) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(path, 0755); err != nil {
		return err
	}
	return exec.Command("explorer", path).Start()
}

func (a *App) SearchDeezer(query string) ([]deezer.Track, error) {
	logger.Log.WithField("query", query).Info("searching deezer")
	tracks, err := deezer.Search(query)
	if err != nil {
		logger.Log.WithError(err).Error("deezer search failed")
	}
	return tracks, err
}

func (a *App) SelectOutputDir() (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select Output Directory",
	})
}

func (a *App) SelectFile() (string, error) {
	return runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select MP3 File",
		Filters: []runtime.FileFilter{
			{DisplayName: "MP3 Files (*.mp3)", Pattern: "*.mp3"},
		},
	})
}

func (a *App) GetMp3Tags(mp3Path string) (metadata.ExistingTags, error) {
	logger.Log.WithField("path", mp3Path).Info("reading mp3 tags")
	return metadata.ReadTags(mp3Path)
}

func (a *App) GetLogDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir := logger.LogDir(filepath.Dir(exe))
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	return dir, nil
}

func (a *App) LogFrontend(level, msg string) {
	entry := logger.Log.WithField("source", "frontend")
	switch level {
	case "error":
		entry.Error(msg)
	case "warn":
		entry.Warn(msg)
	default:
		entry.Info(msg)
	}
}

type DownloadReady struct {
	Path  string `json:"path"`
	Title string `json:"title"`
}

type TrackReady struct {
	JobID string        `json:"jobId"`
	Path  string        `json:"path"`
	Title string        `json:"title"`
	Track *deezer.Track `json:"track"`
	Index int           `json:"index"`
	Total int           `json:"total"`
}

// QueueItem is created by the frontend so it can track a job before the
// first event arrives.
type QueueItem struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

type JobStatus struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

type JobLog struct {
	ID   string `json:"id"`
	Line string `json:"line"`
}

func (a *App) CancelDownload(id string) {
	a.jobsMu.Lock()
	cancel := a.jobs[id]
	a.jobsMu.Unlock()
	if cancel != nil {
		logger.Log.WithField("job", id).Info("cancelling download")
		cancel()
	}
}

func (a *App) CancelAllDownloads() {
	a.jobsMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(a.jobs))
	for _, cancel := range a.jobs {
		cancels = append(cancels, cancel)
	}
	a.jobsMu.Unlock()
	logger.Log.WithField("count", len(cancels)).Info("cancelling all downloads")
	for _, cancel := range cancels {
		cancel()
	}
}

func (a *App) emitStatus(id, status, errMsg string) {
	runtime.EventsEmit(a.ctx, "download:status", JobStatus{ID: id, Status: status, Error: errMsg})
}

// AddToQueue starts every item as its own job. At most maxParallelJobs run at
// once; the rest stay "queued" until a slot frees up.
func (a *App) AddToQueue(items []QueueItem) error {
	s, err := settings.Load()
	if err != nil {
		return err
	}
	binDir, err := deps.BinDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.OutputDir, 0755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}
	depStatus, err := deps.Check()
	if err != nil {
		return err
	}

	for _, item := range items {
		ctx, cancel := context.WithCancel(context.Background())
		a.jobsMu.Lock()
		a.jobs[item.ID] = cancel
		a.jobsMu.Unlock()

		go a.runJob(ctx, item, s, binDir, depStatus.Deno)
	}
	return nil
}

func (a *App) runJob(ctx context.Context, item QueueItem, s settings.Settings, binDir string, useDeno bool) {
	defer func() {
		a.jobsMu.Lock()
		if cancel := a.jobs[item.ID]; cancel != nil {
			cancel()
		}
		delete(a.jobs, item.ID)
		a.jobsMu.Unlock()
	}()

	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	case <-ctx.Done():
		a.emitStatus(item.ID, "cancelled", "")
		return
	}

	isPlaylist := downloader.IsPlaylistURL(item.URL)
	logger.Log.WithFields(map[string]interface{}{
		"job":        item.ID,
		"url":        item.URL,
		"isPlaylist": isPlaylist,
	}).Info("starting download")
	a.emitStatus(item.ID, "downloading", "")

	var tagWg sync.WaitGroup
	var trackMu sync.Mutex
	trackIndex := 0

	mp3Path, err := downloader.Run(downloader.Options{
		URL:        item.URL,
		OutputDir:  s.OutputDir,
		CookiePath: s.CookiePath,
		BinDir:     binDir,
		UseDeno:    useDeno,
		IsPlaylist: isPlaylist,
		Ctx:        ctx,
		OnFile: func(path string) {
			trackMu.Lock()
			trackIndex++
			idx := trackIndex
			trackMu.Unlock()
			tagWg.Add(1)
			go func() {
				defer tagWg.Done()
				a.processTrack(item.ID, path, idx, 0)
			}()
		},
	}, func(line string) {
		runtime.EventsEmit(a.ctx, "download:log", JobLog{ID: item.ID, Line: line})
	})

	tagWg.Wait()

	if err != nil {
		if err == context.Canceled {
			logger.Log.WithField("job", item.ID).Info("download cancelled")
			a.emitStatus(item.ID, "cancelled", "")
			return
		}
		logger.Log.WithError(err).WithField("job", item.ID).Error("download failed")
		a.emitStatus(item.ID, "error", err.Error())
		return
	}

	if !isPlaylist && mp3Path != "" {
		a.processTrack(item.ID, mp3Path, 1, 1)
	}
	a.emitStatus(item.ID, "done", "")
}

func (a *App) processTrack(jobID string, mp3Path string, index int, total int) {
	filename := strings.TrimSuffix(filepath.Base(mp3Path), ".mp3")
	if idx := strings.Index(filename, " - "); idx != -1 {
		candidate := filename[idx+3:]
		if candidate != "" {
			filename = candidate
		}
	}
	logger.Log.WithFields(map[string]interface{}{
		"path":  mp3Path,
		"query": filename,
		"index": index,
	}).Info("processing track")

	var matched *deezer.Track
	tracks, err := deezer.Search(filename)
	if err != nil {
		logger.Log.WithError(err).Warn("deezer search failed")
	} else if len(tracks) > 0 {
		matched = &tracks[0]
	}

	if matched != nil {
		ffmpegBin := a.ffmpegBin()
		if err := metadata.Tag(mp3Path, metadata.Tags{
			Title:    matched.Title,
			Artist:   matched.Artist,
			Album:    matched.Album,
			CoverURL: matched.CoverURL,
		}, ffmpegBin); err != nil {
			logger.Log.WithError(err).Warn("tagging failed")
		}
	}

	runtime.EventsEmit(a.ctx, "download:track", TrackReady{
		JobID: jobID,
		Path:  mp3Path,
		Title: filename,
		Track: matched,
		Index: index,
		Total: total,
	})
}

type TagRequest struct {
	Mp3Path string       `json:"mp3Path"`
	Track   deezer.Track `json:"track"`
}

func (a *App) TagFile(req TagRequest) error {
	logger.Log.WithFields(map[string]interface{}{
		"path":   req.Mp3Path,
		"title":  req.Track.Title,
		"artist": req.Track.Artist,
	}).Info("tagging file")

	ffmpegBin := a.ffmpegBin()
	if err := metadata.Tag(req.Mp3Path, metadata.Tags{
		Title:    req.Track.Title,
		Artist:   req.Track.Artist,
		Album:    req.Track.Album,
		CoverURL: req.Track.CoverURL,
	}, ffmpegBin); err != nil {
		logger.Log.WithError(err).Warn("tagging failed")
		return err
	}

	runtime.EventsEmit(a.ctx, "download:done", req.Mp3Path)
	return nil
}

// TagFileManual tags a file with arbitrary fields (used by the metadata fixer page).
type ManualTagRequest struct {
	Mp3Path  string `json:"mp3Path"`
	Title    string `json:"title"`
	Artist   string `json:"artist"`
	Album    string `json:"album"`
	CoverURL string `json:"coverUrl"`
}

func (a *App) TagFileManual(req ManualTagRequest) error {
	logger.Log.WithFields(map[string]interface{}{
		"path":   req.Mp3Path,
		"title":  req.Title,
		"artist": req.Artist,
	}).Info("manual tagging file")

	ffmpegBin := a.ffmpegBin()
	return metadata.Tag(req.Mp3Path, metadata.Tags{
		Title:    req.Title,
		Artist:   req.Artist,
		Album:    req.Album,
		CoverURL: req.CoverURL,
	}, ffmpegBin)
}

// ffmpegBin resolves the ffmpeg binary path (bundled bin dir preferred, fallback to PATH).
func (a *App) ffmpegBin() string {
	binDir, err := deps.BinDir()
	if err == nil {
		candidate := filepath.Join(binDir, "ffmpeg.exe")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	return "ffmpeg"
}
