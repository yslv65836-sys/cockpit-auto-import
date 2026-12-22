package cockpit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

type Health struct {
	OK           bool   `json:"ok"`
	CDPReady     bool   `json:"cdpReady"`
	ExePath      string `json:"exePath"`
	CliPath      string `json:"cliPath"`
	ExeAvailable bool   `json:"exeAvailable"`
	CliAvailable bool   `json:"cliAvailable"`
	AccountCount int    `json:"accountCount"`
	DebugPort    int    `json:"debugPort"`
	Error        string `json:"error,omitempty"`
}

type CodexAccount struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

type OAuthStart struct {
	LoginID string `json:"loginId"`
	AuthURL string `json:"authUrl"`
}

type Bridge struct {
	mu        sync.Mutex
	exePath   string
	cliPath   string
	debugPort int
	logFn     func(level, msg string)
	browser   *rod.Browser
	page      *rod.Page
}

func NewBridge(exePath, cliPath string, debugPort int, logFn func(level, msg string)) *Bridge {
	if debugPort <= 0 {
		debugPort = 9223
	}
	if logFn == nil {
		logFn = func(string, string) {}
	}
	b := &Bridge{
		exePath:   strings.TrimSpace(exePath),
		cliPath:   strings.TrimSpace(cliPath),
		debugPort: debugPort,
		logFn:     logFn,
	}
	b.ResolvePaths()
	return b
}

func (b *Bridge) UpdateConfig(exePath, cliPath string, debugPort int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if debugPort <= 0 {
		debugPort = 9223
	}
	if b.debugPort != debugPort {
		b.disconnectLocked()
	}
	b.exePath = strings.TrimSpace(exePath)
	b.cliPath = strings.TrimSpace(cliPath)
	b.debugPort = debugPort
	b.resolvePathsLocked()
}

func (b *Bridge) ResolvePaths() (string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resolvePathsLocked()
	return b.exePath, b.cliPath
}

func (b *Bridge) resolvePathsLocked() {
	if b.exePath != "" && fileExists(b.exePath) {
		if b.cliPath == "" || !fileExists(b.cliPath) {
			candidate := filepath.Join(filepath.Dir(b.exePath), "cockpit-cli-bundled.exe")
			if fileExists(candidate) {
				b.cliPath = candidate
			}
		}
		return
	}

	// 1. Check running cockpit-tools.exe process
	if running := detectRunningCockpitExe(); running != "" && fileExists(running) {
		b.exePath = running
		candidate := filepath.Join(filepath.Dir(running), "cockpit-cli-bundled.exe")
		if fileExists(candidate) {
			b.cliPath = candidate
		}
		return
	}

	// 2. Probe common install locations
	localAppData := os.Getenv("LOCALAPPDATA")
	programFiles := os.Getenv("ProgramFiles")
	candidates := []string{
		`D:\Cockpit Tools`,
		`C:\Cockpit Tools`,
		filepath.Join(localAppData, "Programs", "Cockpit Tools"),
		filepath.Join(localAppData, "Cockpit Tools"),
		filepath.Join(programFiles, "Cockpit Tools"),
	}
	for _, dir := range candidates {
		if dir == "" {
			continue
		}
		exe := filepath.Join(dir, "cockpit-tools.exe")
		if fileExists(exe) {
			b.exePath = exe
			cli := filepath.Join(dir, "cockpit-cli-bundled.exe")
			if fileExists(cli) {
				b.cliPath = cli
			}
			return
		}
	}
}

func fileExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func hiddenCmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}

func detectRunningCockpitExe() string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := hiddenCmd(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		`Get-CimInstance Win32_Process -Filter "Name='cockpit-tools.exe'" | Select-Object -First 1 -ExpandProperty ExecutablePath`)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (b *Bridge) cdpBaseURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", b.debugPort)
}

type cdpTarget struct {
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

func (b *Bridge) listTargets(ctx context.Context) ([]cdpTarget, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, b.cdpBaseURL()+"/json/list", nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var targets []cdpTarget
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return nil, err
	}
	return targets, nil
}

func (b *Bridge) getBrowserWSURL(ctx context.Context) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, b.cdpBaseURL()+"/json/version", nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var payload struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	if payload.WebSocketDebuggerURL == "" {
		return "", errors.New("missing webSocketDebuggerUrl")
	}
	return payload.WebSocketDebuggerURL, nil
}

func (b *Bridge) findCockpitTarget(ctx context.Context) (*cdpTarget, error) {
	targets, err := b.listTargets(ctx)
	if err != nil {
		return nil, err
	}
	for i := range targets {
		t := &targets[i]
		if t.Type == "page" && (strings.Contains(t.URL, "tauri.localhost") || strings.HasPrefix(t.URL, "http://localhost")) {
			return t, nil
		}
	}
	return nil, nil
}

func (b *Bridge) stopRunningCockpit(ctx context.Context) error {
	exeEscaped := strings.ReplaceAll(b.exePath, "'", "''")
	script := fmt.Sprintf(`
$target = '%s'
Get-CimInstance Win32_Process -Filter "Name='cockpit-tools.exe'" |
  Where-Object { -not $target -or $_.ExecutablePath -eq $target } |
  ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
`, exeEscaped)
	cmd := hiddenCmd(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	_ = cmd.Run()

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := b.listTargets(ctx); err != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return errors.New("Cockpit 旧进程退出后调试端口仍被占用")
}

func (b *Bridge) launchCockpitDebug() error {
	if !fileExists(b.exePath) {
		return fmt.Errorf("未找到 Cockpit Tools：%s", b.exePath)
	}
	cmd := exec.Command(b.exePath)
	cmd.Env = append(os.Environ(), fmt.Sprintf("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS=--remote-debugging-port=%d", b.debugPort))
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 Cockpit Tools 失败: %w", err)
	}
	b.logFn("info", fmt.Sprintf("已启动带调试端口的 Cockpit Tools (端口 %d)", b.debugPort))
	return nil
}

func (b *Bridge) EnsureDebug(ctx context.Context) error {
	if t, _ := b.findCockpitTarget(ctx); t != nil {
		return nil
	}
	b.logFn("info", "Cockpit 未开启 WebView2 调试端口，正在重启应用以启用自动导入...")
	if err := b.stopRunningCockpit(ctx); err != nil {
		return err
	}
	if err := b.launchCockpitDebug(); err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if t, _ := b.findCockpitTarget(ctx); t != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(350 * time.Millisecond):
		}
	}
	return errors.New("等待 Cockpit WebView2 调试页面就绪超时")
}

func (b *Bridge) connectLocked(ctx context.Context) error {
	if b.browser != nil && b.page != nil {
		if _, err := b.page.Timeout(2 * time.Second).Eval(`() => true`); err == nil {
			return nil
		}
		b.disconnectLocked()
	}
	if err := b.EnsureDebug(ctx); err != nil {
		return err
	}
	wsURL, err := b.getBrowserWSURL(ctx)
	if err != nil {
		return fmt.Errorf("读取 Cockpit CDP 地址失败: %w", err)
	}
	browser := rod.New().ControlURL(wsURL)
	if err := browser.Connect(); err != nil {
		return fmt.Errorf("连接 Cockpit CDP 失败: %w", err)
	}
	pages, err := browser.Pages()
	if err != nil || len(pages) == 0 {
		_ = browser.Close()
		return errors.New("Cockpit WebView2 页面不存在")
	}

	var chosen *rod.Page
	for _, p := range pages {
		res, evalErr := p.Timeout(3 * time.Second).Eval(`() => typeof window.__TAURI_INTERNALS__?.invoke === 'function'`)
		if evalErr == nil && res.Value.Bool() {
			chosen = p
			break
		}
	}
	if chosen == nil {
		chosen = pages[0]
	}
	b.browser = browser
	b.page = chosen
	return nil
}

func (b *Bridge) disconnectLocked() {
	if b.browser != nil {
		_ = b.browser.Close()
	}
	b.browser = nil
	b.page = nil
}

func (b *Bridge) Disconnect() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.disconnectLocked()
}

func (b *Bridge) Invoke(ctx context.Context, command string, args any) (json.RawMessage, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if args == nil {
		args = map[string]any{}
	}
	argsJSON, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	cmdJSON, _ := json.Marshal(command)
	expr := fmt.Sprintf(`(async () => {
		const res = await window.__TAURI_INTERNALS__.invoke(%s, %s);
		return JSON.stringify(res === undefined ? null : res);
	})()`, string(cmdJSON), string(argsJSON))

	runOnce := func() (json.RawMessage, error) {
		if err := b.connectLocked(ctx); err != nil {
			return nil, err
		}
		res, err := proto.RuntimeEvaluate{
			Expression:    expr,
			AwaitPromise:  true,
			ReturnByValue: true,
		}.Call(b.page.Context(ctx))
		if err != nil {
			return nil, err
		}
		if res.ExceptionDetails != nil {
			msg := res.ExceptionDetails.Text
			if res.ExceptionDetails.Exception != nil && res.ExceptionDetails.Exception.Description != "" {
				msg = res.ExceptionDetails.Exception.Description
			}
			return nil, errors.New(msg)
		}
		str := res.Result.Value.Str()
		if str == "" {
			return json.RawMessage("null"), nil
		}
		return json.RawMessage(str), nil
	}

	out, err := runOnce()
	if err != nil && isDisconnectErr(err) {
		b.disconnectLocked()
		return runOnce()
	}
	return out, err
}

func isDisconnectErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "closed") || strings.Contains(msg, "not connected") || strings.Contains(msg, "eof")
}

func (b *Bridge) StartOAuth(ctx context.Context) (OAuthStart, error) {
	raw, err := b.Invoke(ctx, "codex_oauth_login_start", map[string]any{})
	if err != nil {
		return OAuthStart{}, err
	}
	var out OAuthStart
	if err := json.Unmarshal(raw, &out); err != nil {
		return OAuthStart{}, fmt.Errorf("解析 OAuth 启动结果失败: %w", err)
	}
	if out.LoginID == "" || out.AuthURL == "" {
		return OAuthStart{}, errors.New("Cockpit OAuth 启动返回缺少 loginId 或 authUrl")
	}
	return out, nil
}

func (b *Bridge) SubmitCallbackURL(ctx context.Context, loginID, callbackURL string) error {
	_, err := b.Invoke(ctx, "codex_oauth_submit_callback_url", map[string]any{
		"loginId":     loginID,
		"callbackUrl": callbackURL,
	})
	return err
}

func (b *Bridge) CompleteOAuth(ctx context.Context, loginID string) error {
	_, err := b.Invoke(ctx, "codex_oauth_login_completed", map[string]any{
		"loginId": loginID,
	})
	return err
}

func (b *Bridge) CancelOAuth(ctx context.Context, loginID string) {
	if loginID == "" {
		return
	}
	cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = b.Invoke(cctx, "codex_oauth_login_cancel", map[string]any{
		"loginId": loginID,
	})
}

func (b *Bridge) ListCodexAccounts(ctx context.Context) ([]CodexAccount, error) {
	b.mu.Lock()
	cli := b.cliPath
	b.mu.Unlock()

	if !fileExists(cli) {
		return nil, fmt.Errorf("未找到 Cockpit CLI：%s", cli)
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := hiddenCmd(cmdCtx, cli, "--json", "account", "list", "codex").Output()
	if err != nil {
		return nil, fmt.Errorf("调用 Cockpit CLI 失败: %w", err)
	}
	text := string(out)
	idx := strings.Index(text, "[")
	if idx < 0 {
		return nil, errors.New("Cockpit CLI 返回中缺少账号列表")
	}
	var accounts []CodexAccount
	if err := json.Unmarshal([]byte(text[idx:]), &accounts); err != nil {
		return nil, err
	}
	return accounts, nil
}

// CheckAccountNeedsReimport inspects a Cockpit account via CLI to detect stale or revoked OAuth tokens.
func (b *Bridge) CheckAccountNeedsReimport(ctx context.Context, accountID string, activeRefresh bool) (bool, string) {
	b.mu.Lock()
	cli := b.cliPath
	b.mu.Unlock()
	if !fileExists(cli) || accountID == "" {
		return false, ""
	}
	args := []string{"--json", "account", "quota", "codex", accountID}
	if activeRefresh {
		args = append(args, "--refresh")
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := hiddenCmd(cmdCtx, cli, args...).CombinedOutput()
	text := string(out)
	if err != nil {
		lower := strings.ToLower(text)
		if strings.Contains(lower, "operation_failed") ||
			strings.Contains(lower, "revoked") ||
			strings.Contains(lower, "unauthorized") ||
			strings.Contains(lower, "invalid_grant") ||
			strings.Contains(lower, "401") {
			return true, "授权已失效，需要重新导入"
		}
		return false, ""
	}
	idx := strings.Index(text, "{")
	if idx < 0 {
		return false, ""
	}
	var payload struct {
		Status string `json:"status"`
		Quota  *struct {
			Status string `json:"status"`
		} `json:"quota"`
	}
	if err := json.Unmarshal([]byte(text[idx:]), &payload); err != nil {
		return false, ""
	}
	status := strings.ToLower(payload.Status)
	if payload.Quota != nil && payload.Quota.Status != "" {
		status = strings.ToLower(payload.Quota.Status)
	}
	if status == "stale" || status == "error" || status == "revoked" || status == "unauthorized" {
		return true, "Cockpit 授权状态异常 (" + status + ")"
	}
	return false, ""
}

func (b *Bridge) CheckHealth(ctx context.Context) Health {
	b.ResolvePaths()
	b.mu.Lock()
	exePath := b.exePath
	cliPath := b.cliPath
	port := b.debugPort
	b.mu.Unlock()

	h := Health{
		ExePath:      exePath,
		CliPath:      cliPath,
		ExeAvailable: fileExists(exePath),
		CliAvailable: fileExists(cliPath),
		DebugPort:    port,
		AccountCount: -1,
	}
	if t, _ := b.findCockpitTarget(ctx); t != nil {
		h.CDPReady = true
		h.OK = true
	}
	if h.CliAvailable {
		if list, err := b.ListCodexAccounts(ctx); err == nil {
			h.AccountCount = len(list)
		}
	}
	return h
}
