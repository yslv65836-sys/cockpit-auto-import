package main

import (
	"context"
	"fmt"

	"cockpit-auto-import/internal/browser"
	"cockpit-auto-import/internal/cockpit"
	"cockpit-auto-import/internal/runner"
	"cockpit-auto-import/internal/store"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type App struct {
	ctx    context.Context
	store  *store.Store
	bridge *cockpit.Bridge
	runner *runner.Runner
}

type ImportTextResult struct {
	Added   int `json:"added"`
	Updated int `json:"updated"`
	Skipped int `json:"skipped"`
}

type EnvInfo struct {
	Cockpit     cockpit.Health `json:"cockpit"`
	BrowserPath string         `json:"browserPath"`
	DataDir     string         `json:"dataDir"`
}

func NewApp() *App {
	return &App{}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx

	st, err := store.New()
	if err != nil {
		panic(fmt.Errorf("init store: %w", err))
	}
	a.store = st
	cfg := st.GetSettings()

	a.bridge = cockpit.NewBridge(cfg.CockpitExePath, cfg.CockpitCliPath, cfg.DebugPort, func(level, msg string) {
		if a.runner != nil {
			a.runner.Log(level, "", msg)
		}
	})

	// Persist auto-detected paths if settings were empty
	exe, cli := a.bridge.ResolvePaths()
	if cfg.CockpitExePath == "" && exe != "" {
		cfg.CockpitExePath = exe
		if cfg.CockpitCliPath == "" && cli != "" {
			cfg.CockpitCliPath = cli
		}
		_ = a.store.SaveSettings(cfg)
	}

	a.runner = runner.New(a.store, a.bridge, func(event string, payload any) {
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, event, payload)
		}
	})
	a.runner.StartAutoReimportLoop()
}

func (a *App) shutdown(ctx context.Context) {
	if a.runner != nil {
		a.runner.Shutdown()
	}
}

func (a *App) GetState() runner.StateSnapshot {
	return a.runner.Snapshot()
}

func (a *App) GetSettings() store.Settings {
	return a.store.GetSettings()
}

func (a *App) SaveSettings(next store.Settings) error {
	if err := a.store.SaveSettings(next); err != nil {
		return err
	}
	a.bridge.UpdateConfig(next.CockpitExePath, next.CockpitCliPath, next.DebugPort)
	a.runner.StartAutoReimportLoop()
	return nil
}

func (a *App) GetEnvInfo() EnvInfo {
	cfg := a.store.GetSettings()
	a.bridge.UpdateConfig(cfg.CockpitExePath, cfg.CockpitCliPath, cfg.DebugPort)
	return EnvInfo{
		Cockpit:     a.bridge.CheckHealth(a.ctx),
		BrowserPath: browser.DetectBrowser(cfg.BrowserPath),
		DataDir:     a.store.DataDir(),
	}
}

func (a *App) AddAccounts(raw string) (ImportTextResult, error) {
	added, updated, skipped, err := a.store.UpsertParsed(raw)
	if err != nil {
		return ImportTextResult{}, err
	}
	a.runner.Log("info", "", fmt.Sprintf("已入库凭据：新增 %d，更新 %d，未变化 %d", added, updated, skipped))
	runtime.EventsEmit(a.ctx, "state", a.runner.Snapshot())
	return ImportTextResult{Added: added, Updated: updated, Skipped: skipped}, nil
}

func (a *App) DeleteAccount(email string) error {
	if err := a.store.DeleteAccount(email); err != nil {
		return err
	}
	runtime.EventsEmit(a.ctx, "state", a.runner.Snapshot())
	return nil
}

func (a *App) ClearBannedAccounts() (int, error) {
	n, err := a.store.DeleteByStatus(store.StatusBanned)
	if err != nil {
		return 0, err
	}
	runtime.EventsEmit(a.ctx, "state", a.runner.Snapshot())
	return n, nil
}

func (a *App) StartImport() error {
	return a.runner.StartBatch(nil, false)
}

func (a *App) ReimportAccount(email string) error {
	return a.runner.StartBatch([]string{email}, true)
}

func (a *App) CheckAndReimportStale(activeRefresh bool) error {
	return a.runner.CheckAndReimportStale(activeRefresh)
}

func (a *App) StopTask() {
	a.runner.Stop()
}

func (a *App) ClearLogs() {
	a.runner.ClearLogs()
}

func (a *App) PickExeFile(title string) (string, error) {
	return runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: title,
		Filters: []runtime.FileFilter{
			{DisplayName: "Executable (*.exe)", Pattern: "*.exe"},
		},
	})
}
