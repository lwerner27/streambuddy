package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// SavedSettings persists lightweight client connection preferences locally.
type SavedSettings struct {
	ServerURL    string `json:"serverUrl"`
	DisplayName  string `json:"displayName"`
	IncludeAudio bool   `json:"includeAudio"`
	Quality      string `json:"quality"`
	Remember     bool   `json:"remember"`
}

// TrayState mirrors live UI status into the Windows notification tray icon & menu.
type TrayState struct {
	Connected     bool   `json:"connected"`
	Streaming     bool   `json:"streaming"`
	SourceType    string `json:"sourceType"`
	StreamTitle   string `json:"streamTitle"`
	HasAudio      bool   `json:"hasAudio"`
	AudioMuted    bool   `json:"audioMuted"`
	PreviewHidden bool   `json:"previewHidden"`
	ViewerCount   int    `json:"viewerCount"`
	Watching      bool   `json:"watching"`
	WatchingName  string `json:"watchingName"`
}

// App exposes minimal native helpers and notification-tray integration to the Wails frontend.
type App struct {
	ctx  context.Context
	tray *trayController

	mu            sync.Mutex
	trayState     TrayState
	windowVisible bool
	quitting      bool
}

func NewApp() *App {
	a := &App{
		windowVisible: true,
	}
	a.tray = newTrayController(a)
	return a
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	a.tray.Start()
}

func (a *App) beforeClose(ctx context.Context) (prevent bool) {
	if !a.tray.Enabled() {
		return false
	}
	a.mu.Lock()
	quitting := a.quitting
	a.mu.Unlock()
	if quitting {
		return false
	}
	// Clicking the window close (X) button minimizes to the notification tray instead of quitting.
	a.HideToTray()
	return true
}

func (a *App) shutdown(_ context.Context) {
	a.tray.Stop()
}

// UpdateTrayState updates the notification tray icon (idle vs LIVE), tooltip, and right-click menu.
func (a *App) UpdateTrayState(state TrayState) {
	a.mu.Lock()
	a.trayState = state
	visible := a.windowVisible
	a.mu.Unlock()

	a.tray.Update(state, visible)
}

// HideToTray hides the main window into the Windows notification tray.
func (a *App) HideToTray() {
	if !a.tray.Enabled() || a.ctx == nil {
		return
	}
	a.mu.Lock()
	a.windowVisible = false
	state := a.trayState
	a.mu.Unlock()

	wailsRuntime.WindowHide(a.ctx)
	a.tray.Update(state, false)
}

// OnWindowMinimized moves the window into the notification tray when the user clicks Minimize.
func (a *App) OnWindowMinimized() {
	if !a.tray.Enabled() || a.ctx == nil {
		return
	}
	if wailsRuntime.WindowIsMinimised(a.ctx) {
		a.HideToTray()
	}
}

// ShowWindow restores and brings StreamBuddy back from the notification tray.
func (a *App) ShowWindow() {
	if a.ctx == nil {
		return
	}
	a.mu.Lock()
	a.windowVisible = true
	state := a.trayState
	a.mu.Unlock()

	wailsRuntime.WindowUnminimise(a.ctx)
	wailsRuntime.WindowShow(a.ctx)
	a.tray.Update(state, true)
}

// QuitApp cleanly shuts down any active streams, removes the tray icon, and exits.
func (a *App) QuitApp() {
	a.mu.Lock()
	if a.quitting {
		a.mu.Unlock()
		return
	}
	a.quitting = true
	a.mu.Unlock()

	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "tray:quitting")
		time.Sleep(100 * time.Millisecond)
	}
	a.tray.Stop()
	if a.ctx != nil {
		wailsRuntime.Quit(a.ctx)
	}
}

func (a *App) emitTrayAction(eventName string) {
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, eventName)
	}
}

func settingsPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "StreamBuddy", "settings.json"), nil
}

// LoadSettings reads previously saved client preferences from the user's config directory.
func (a *App) LoadSettings() SavedSettings {
	defaults := SavedSettings{
		ServerURL:    "localhost:8080",
		DisplayName:  "",
		IncludeAudio: true,
		Quality:      "1080p30",
		Remember:     true,
	}

	path, err := settingsPath()
	if err != nil {
		return defaults
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return defaults
	}

	var s SavedSettings
	if err := json.Unmarshal(data, &s); err != nil {
		return defaults
	}
	if s.Quality == "" {
		s.Quality = defaults.Quality
	}
	return s
}

// SaveSettings writes non-sensitive preferences to the user's config directory.
func (a *App) SaveSettings(s SavedSettings) error {
	path, err := settingsPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
