package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"cockpit-auto-import/internal/browser"
	"cockpit-auto-import/internal/cockpit"
	"cockpit-auto-import/internal/store"
)

type LogEntry struct {
	Time    string `json:"time"`
	Level   string `json:"level"`
	Email   string `json:"email,omitempty"`
	Message string `json:"message"`
}

type StateSnapshot struct {
	Running      bool                `json:"running"`
	CurrentEmail string              `json:"currentEmail"`
	Mode         string              `json:"mode"`
	Accounts     []store.AccountView `json:"accounts"`
	Logs         []LogEntry          `json:"logs"`
}

type Runner struct {
	store   *store.Store
	bridge  *cockpit.Bridge
	onEvent func(event string, payload any)

	mu           sync.Mutex
	running      bool
	currentEmail string
	mode         string
	cancelRun    context.CancelFunc
	logs         []LogEntry

	autoStop chan struct{}
}

func New(st *store.Store, br *cockpit.Bridge, onEvent func(event string, payload any)) *Runner {
	if onEvent == nil {
		onEvent = func(string, any) {}
	}
	return &Runner{
		store:   st,
		bridge:  br,
		onEvent: onEvent,
	}
}

func (r *Runner) Log(level, email, msg string) {
	entry := LogEntry{
		Time:    time.Now().Format("15:04:05"),
		Level:   level,
		Email:   email,
		Message: msg,
	}
	r.mu.Lock()
	r.logs = append(r.logs, entry)
	if len(r.logs) > 300 {
		r.logs = r.logs[len(r.logs)-300:]
	}
	r.mu.Unlock()
	r.onEvent("log", entry)
}

func (r *Runner) ClearLogs() {
	r.mu.Lock()
	r.logs = nil
	r.mu.Unlock()
	r.emitState()
}

func (r *Runner) Snapshot() StateSnapshot {
	r.mu.Lock()
	logs := make([]LogEntry, len(r.logs))
	copy(logs, r.logs)
	snap := StateSnapshot{
		Running:      r.running,
		CurrentEmail: r.currentEmail,
		Mode:         r.mode,
		Accounts:     r.store.ListViews(),
		Logs:         logs,
	}
	r.mu.Unlock()
	return snap
}

func (r *Runner) emitState() {
	r.onEvent("state", r.Snapshot())
}

func (r *Runner) Stop() {
	r.mu.Lock()
	cancel := r.cancelRun
	r.mu.Unlock()
	if cancel != nil {
		cancel()
		r.Log("warn", "", "已请求停止当前任务")
	}
}

func (r *Runner) StartBatch(onlyEmails []string, forceReimport bool) error {
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return errors.New("已有任务正在运行中")
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.running = true
	r.cancelRun = cancel
	r.mode = "import"
	if forceReimport {
		r.mode = "reimport"
	}
	r.mu.Unlock()
	r.emitState()

	go func() {
		defer func() {
			r.mu.Lock()
			r.running = false
			r.currentEmail = ""
			r.mode = ""
			r.cancelRun = nil
			r.mu.Unlock()
			r.emitState()
		}()
		r.runBatch(ctx, onlyEmails, forceReimport)
	}()
	return nil
}

// CheckAndReimportStale scans Cockpit accounts via CLI, marks stale/revoked ones,
// and immediately re-imports any stale account that exists in the local encrypted vault.
func (r *Runner) CheckAndReimportStale(activeRefresh bool) error {
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return errors.New("已有任务正在运行中")
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.running = true
	r.cancelRun = cancel
	r.mode = "auto_reimport"
	r.mu.Unlock()
	r.emitState()

	go func() {
		defer func() {
			r.mu.Lock()
			r.running = false
			r.currentEmail = ""
			r.mode = ""
			r.cancelRun = nil
			r.mu.Unlock()
			r.emitState()
		}()
		r.runStaleCheckAndReimport(ctx, activeRefresh)
	}()
	return nil
}

func (r *Runner) runStaleCheckAndReimport(ctx context.Context, activeRefresh bool) {
	r.Log("info", "", "正在检测 Cockpit 账号授权状态...")
	cockpitAccounts, err := r.bridge.ListCodexAccounts(ctx)
	if err != nil {
		r.Log("error", "", "读取 Cockpit 账号列表失败: "+err.Error())
		return
	}

	cockpitMap := make(map[string]cockpit.CodexAccount, len(cockpitAccounts))
	for _, ca := range cockpitAccounts {
		cockpitMap[strings.ToLower(strings.TrimSpace(ca.Email))] = ca
	}

	vaultAccounts := r.store.ListAccounts()
	var targets []string

	for _, acc := range vaultAccounts {
		if ctx.Err() != nil {
			return
		}
		if acc.Status == store.StatusBanned {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(acc.Email))
		ca, exists := cockpitMap[key]
		if !exists {
			// If it was previously imported or marked stale, queue for re-import
			if acc.Status == store.StatusImported || acc.Status == store.StatusStale {
				_ = r.store.UpdateStatus(acc.Email, store.StatusStale, "Cockpit 中未找到该账号，准备重新导入", false)
				targets = append(targets, acc.Email)
			}
			continue
		}
		needsReimport, reason := r.bridge.CheckAccountNeedsReimport(ctx, ca.ID, activeRefresh)
		if needsReimport {
			r.Log("warn", acc.Email, reason)
			_ = r.store.UpdateStatus(acc.Email, store.StatusStale, reason, false)
			targets = append(targets, acc.Email)
		}
	}

	r.emitState()
	if len(targets) == 0 {
		r.Log("success", "", "检测完成，暂未发现授权异常账号")
		return
	}
	r.Log("info", "", fmt.Sprintf("发现 %d 个授权异常账号，开始自动重新导入...", len(targets)))
	r.runBatch(ctx, targets, true)
}

func (r *Runner) runBatch(ctx context.Context, onlyEmails []string, forceReimport bool) {
	settings := r.store.GetSettings()
	r.bridge.UpdateConfig(settings.CockpitExePath, settings.CockpitCliPath, settings.DebugPort)

	if err := r.bridge.EnsureDebug(ctx); err != nil {
		r.Log("error", "", "无法连接 Cockpit Tools: "+err.Error())
		return
	}

	existing := make(map[string]bool)
	if settings.SkipExisting && !forceReimport {
		if list, err := r.bridge.ListCodexAccounts(ctx); err == nil {
			for _, a := range list {
				existing[strings.ToLower(strings.TrimSpace(a.Email))] = true
			}
		}
	}

	filter := make(map[string]bool, len(onlyEmails))
	for _, e := range onlyEmails {
		filter[strings.ToLower(strings.TrimSpace(e))] = true
	}

	var queue []store.Account
	for _, acc := range r.store.ListAccounts() {
		key := strings.ToLower(strings.TrimSpace(acc.Email))
		if len(filter) > 0 {
			if filter[key] {
				queue = append(queue, acc)
			}
			continue
		}
		if acc.Status == store.StatusBanned {
			continue
		}
		if !forceReimport && acc.Status == store.StatusImported {
			continue
		}
		queue = append(queue, acc)
	}

	if len(queue) == 0 {
		r.Log("info", "", "没有需要导入的待处理账号")
		return
	}

	r.Log("info", "", fmt.Sprintf("开始处理 %d 个账号...", len(queue)))
	okCount, failCount, skipCount := 0, 0, 0

	for _, acc := range queue {
		if ctx.Err() != nil {
			r.Log("warn", "", "任务已停止")
			break
		}

		key := strings.ToLower(strings.TrimSpace(acc.Email))
		if settings.SkipExisting && !forceReimport && existing[key] {
			_ = r.store.UpdateStatus(acc.Email, store.StatusImported, "Cockpit 已存在，自动跳过", false)
			r.Log("info", acc.Email, "Cockpit 中已存在，跳过导入")
			skipCount++
			r.emitState()
			continue
		}

		r.mu.Lock()
		r.currentEmail = acc.Email
		r.mu.Unlock()
		_ = r.store.UpdateStatus(acc.Email, store.StatusRunning, "", false)
		r.emitState()

		err := r.importOne(ctx, acc, settings)
		if err == nil {
			_ = r.store.UpdateStatus(acc.Email, store.StatusImported, "", true)
			r.Log("success", acc.Email, "导入 Cockpit 成功")
			okCount++
		} else {
			var flowErr *browser.FlowError
			if errors.As(err, &flowErr) {
				switch flowErr.Code {
				case "cancelled":
					_ = r.store.UpdateStatus(acc.Email, store.StatusPending, "已手动停止", false)
					r.emitState()
					return
				case "account_banned":
					_ = r.store.UpdateStatus(acc.Email, store.StatusBanned, flowErr.Message, false)
					r.Log("error", acc.Email, flowErr.Message)
				case "waiting_human":
					_ = r.store.UpdateStatus(acc.Email, store.StatusWaitingHuman, flowErr.Message, false)
					r.Log("warn", acc.Email, flowErr.Message)
				default:
					_ = r.store.UpdateStatus(acc.Email, store.StatusFailed, flowErr.Message, false)
					r.Log("error", acc.Email, flowErr.Message)
				}
			} else {
				_ = r.store.UpdateStatus(acc.Email, store.StatusFailed, err.Error(), false)
				r.Log("error", acc.Email, err.Error())
			}
			failCount++
		}
		r.emitState()
	}

	r.Log("info", "", fmt.Sprintf("批次完成：成功 %d，失败 %d，跳过 %d", okCount, failCount, skipCount))
}

func (r *Runner) importOne(ctx context.Context, acc store.Account, settings store.Settings) error {
	r.Log("info", acc.Email, "正在向 Cockpit 申请 OAuth 授权链接...")
	oauth, err := r.bridge.StartOAuth(ctx)
	if err != nil {
		return fmt.Errorf("申请 Cockpit OAuth 失败: %w", err)
	}

	callbackURL, err := browser.RunOAuthLogin(ctx, oauth.AuthURL, browser.Credentials{
		Email:      acc.Email,
		Password:   acc.Password,
		TOTPSecret: acc.TOTPSecret,
	}, browser.Options{
		BrowserPath: settings.BrowserPath,
		Headless:    settings.Headless,
		Log: func(level, msg string) {
			r.Log(level, acc.Email, msg)
		},
	})
	if err != nil {
		r.bridge.CancelOAuth(ctx, oauth.LoginID)
		return err
	}

	r.Log("info", acc.Email, "正在将 OAuth 回调提交给 Cockpit...")
	if err := r.bridge.SubmitCallbackURL(ctx, oauth.LoginID, callbackURL); err != nil {
		r.bridge.CancelOAuth(ctx, oauth.LoginID)
		return fmt.Errorf("提交回调失败: %w", err)
	}
	if err := r.bridge.CompleteOAuth(ctx, oauth.LoginID); err != nil {
		return fmt.Errorf("完成 Cockpit 导入失败: %w", err)
	}
	return nil
}

// StartAutoReimportLoop starts or restarts the background periodic auto-reimport scheduler.
func (r *Runner) StartAutoReimportLoop() {
	r.mu.Lock()
	if r.autoStop != nil {
		close(r.autoStop)
		r.autoStop = nil
	}
	settings := r.store.GetSettings()
	if !settings.AutoReimport {
		r.mu.Unlock()
		return
	}
	interval := time.Duration(settings.AutoReimportIntervalMin) * time.Minute
	if interval < 5*time.Minute {
		interval = 5 * time.Minute
	}
	stopCh := make(chan struct{})
	r.autoStop = stopCh
	r.mu.Unlock()

	r.Log("info", "", fmt.Sprintf("已开启后台自动重导巡检，间隔 %d 分钟", settings.AutoReimportIntervalMin))

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				r.mu.Lock()
				busy := r.running
				r.mu.Unlock()
				if !busy {
					_ = r.CheckAndReimportStale(false)
				}
			}
		}
	}()
}

func (r *Runner) Shutdown() {
	r.Stop()
	r.mu.Lock()
	if r.autoStop != nil {
		close(r.autoStop)
		r.autoStop = nil
	}
	r.mu.Unlock()
	r.bridge.Disconnect()
}
