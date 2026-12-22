package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"cockpit-auto-import/internal/totp"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

type FlowError struct {
	Code    string
	Message string
}

func (e *FlowError) Error() string {
	return e.Message
}

type Credentials struct {
	Email      string
	Password   string
	TOTPSecret string
}

type Options struct {
	BrowserPath string
	Headless    bool
	Timeout     time.Duration
	IdleTimeout time.Duration
	Log         func(level, msg string)
}

type inputEl struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	Name         string `json:"name"`
	IDAttr       string `json:"idAttr"`
	Placeholder  string `json:"placeholder"`
	Autocomplete string `json:"autocomplete"`
	InputMode    string `json:"inputMode"`
	MaxLength    int    `json:"maxLength"`
	AriaLabel    string `json:"ariaLabel"`
}

type buttonEl struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Text     string `json:"text"`
	Disabled bool   `json:"disabled"`
}

type pageSnapshot struct {
	URL            string     `json:"url"`
	Path           string     `json:"path"`
	BodyText       string     `json:"bodyText"`
	Inputs         []inputEl  `json:"inputs"`
	Buttons        []buttonEl `json:"buttons"`
	Alerts         []string   `json:"alerts"`
	HumanChallenge bool       `json:"humanChallenge"`
	NetworkBlocked bool       `json:"networkBlocked"`
}

// DetectBrowser finds an installed Chrome or Edge binary on the system.
func DetectBrowser(preferred string) string {
	if preferred != "" {
		if info, err := os.Stat(preferred); err == nil && !info.IsDir() {
			return preferred
		}
	}
	localAppData := os.Getenv("LOCALAPPDATA")
	programFiles := os.Getenv("ProgramFiles")
	programFilesX86 := os.Getenv("ProgramFiles(x86)")

	candidates := []string{
		filepath.Join(programFiles, "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(programFilesX86, "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(localAppData, "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(programFilesX86, "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(programFiles, "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(localAppData, "Microsoft", "Edge", "Application", "msedge.exe"),
	}
	for _, path := range candidates {
		if path == "" {
			continue
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	if bin, ok := launcher.LookPath(); ok {
		return bin
	}
	return ""
}

func isCallbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return (host == "localhost" || host == "127.0.0.1") && strings.Contains(u.Path, "/auth/callback")
}

var bannedPatterns = []string{
	"deleted or deactivated",
	"account_deactivated",
	"user_deactivated",
	"has been deleted",
	"has been deactivated",
	"account has been disabled",
	"account is deactivated",
	"you do not have an account",
	"已被停用",
	"已被删除",
}

func isBannedText(text string) bool {
	lower := strings.ToLower(text)
	for _, p := range bannedPatterns {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}

func includesAny(text string, patterns []string) bool {
	for _, p := range patterns {
		if strings.Contains(text, p) {
			return true
		}
	}
	return false
}

func isEmailOTPPage(snap *pageSnapshot) bool {
	path := strings.ToLower(snap.Path)
	if strings.Contains(path, "email-verification") || strings.Contains(path, "email-otp") {
		return true
	}
	if includesAny(snap.BodyText, []string{"authenticator app", "one-time code from your authenticator", "验证器应用", "身份验证器"}) {
		return false
	}
	return includesAny(snap.BodyText, []string{
		"check your inbox",
		"check your email",
		"we sent a code to",
		"sent a verification code to",
		"enter the code we just sent",
		"email verification",
		"查看您的收件箱",
		"检查您的邮箱",
		"已向您的邮箱发送",
		"邮箱验证码",
	})
}

func findLoginError(snap *pageSnapshot) string {
	patterns := append([]string{}, bannedPatterns...)
	patterns = append(patterns,
		"couldn't find your account",
		"couldn’t find your account",
		"could not find your account",
		"account not found",
		"account does not exist",
		"incorrect email or password",
		"incorrect password",
		"wrong password",
		"invalid email or password",
		"account is locked",
		"too many attempts",
		"too many failed attempts",
	)
	for _, p := range patterns {
		if strings.Contains(snap.BodyText, p) {
			return p
		}
	}
	for _, alert := range snap.Alerts {
		if len(alert) > 0 && len(alert) < 300 {
			return alert
		}
	}
	return ""
}

var (
	reEmail = regexp.MustCompile(`(?i)email|username|邮箱`)
	rePhone = regexp.MustCompile(`(?i)phone|mobile|手机`)
	reOTP   = regexp.MustCompile(`(?i)code|otp|totp|mfa|验证码`)
	reSkip  = regexp.MustCompile(`(?i)^(try again|back|cancel|log out|sign out|返回|取消|退出|重试)$`)
	reSpace = regexp.MustCompile(`\s+`)
)

func findInput(inputs []inputEl, kind string) *inputEl {
	for i := range inputs {
		el := &inputs[i]
		switch kind {
		case "password":
			if el.Type == "password" {
				return el
			}
		case "email":
			if el.Type == "email" || reEmail.MatchString(el.Name+" "+el.IDAttr+" "+el.Placeholder) {
				return el
			}
		case "phone":
			if el.Type == "tel" || rePhone.MatchString(el.Name+" "+el.IDAttr+" "+el.Placeholder) {
				return el
			}
		case "otp":
			if strings.EqualFold(el.Autocomplete, "one-time-code") ||
				el.InputMode == "numeric" ||
				reOTP.MatchString(el.Name+" "+el.IDAttr+" "+el.Placeholder) {
				return el
			}
		}
	}
	return nil
}

func normSpace(s string) string {
	return strings.TrimSpace(reSpace.ReplaceAllString(strings.ToLower(s), " "))
}

func findSubmitButton(buttons []buttonEl, keywords []string, excludeLinks bool) *buttonEl {
	var avail []buttonEl
	for _, b := range buttons {
		if b.Disabled {
			continue
		}
		if excludeLinks && b.Type == "link" {
			continue
		}
		if excludeLinks && reSkip.MatchString(strings.TrimSpace(b.Text)) {
			continue
		}
		avail = append(avail, b)
	}
	for _, kw := range keywords {
		needle := normSpace(kw)
		for i := range avail {
			if normSpace(avail[i].Text) == needle {
				return &avail[i]
			}
		}
	}
	for _, kw := range keywords {
		needle := normSpace(kw)
		for i := range avail {
			if strings.Contains(normSpace(avail[i].Text), needle) {
				return &avail[i]
			}
		}
	}
	for i := range avail {
		if avail[i].Type == "submit" {
			return &avail[i]
		}
	}
	return nil
}

const snapshotJS = `() => {
  const lower = (v) => String(v || '').trim().toLowerCase();
  const isVisible = (el) => {
    if (!el) return false;
    const style = window.getComputedStyle(el);
    if (style.display === 'none' || style.visibility === 'hidden' || style.opacity === '0') return false;
    const rect = el.getBoundingClientRect();
    return rect.width > 0 && rect.height > 0;
  };
  const idFor = (el) => {
    let id = el.getAttribute('data-cai-id');
    if (!id) {
      id = String(window.__caiNextId || 1);
      window.__caiNextId = Number(id) + 1;
      el.setAttribute('data-cai-id', id);
    }
    return id;
  };
  const inputSel = 'input:not([type="hidden"]):not([type="checkbox"]):not([type="radio"]):not([type="submit"]):not([type="button"]):not([type="file"])';
  const inputs = Array.from(document.querySelectorAll(inputSel))
    .filter((el) => isVisible(el) && !el.disabled)
    .map((el) => ({
      id: idFor(el),
      type: lower(el.type || 'text'),
      name: el.name || '',
      idAttr: el.id || '',
      placeholder: el.placeholder || '',
      autocomplete: el.getAttribute('autocomplete') || '',
      inputMode: el.getAttribute('inputmode') || '',
      maxLength: el.maxLength > 0 ? el.maxLength : 0,
      ariaLabel: el.getAttribute('aria-label') || '',
    }));
  const buttons = Array.from(document.querySelectorAll('button, input[type="submit"], [role="button"], a'))
    .filter((el) => isVisible(el) && !el.disabled)
    .map((el) => ({
      id: idFor(el),
      type: lower(el.getAttribute('type') || el.type || (el.tagName === 'A' ? 'link' : 'button')),
      text: String(el.innerText || el.value || el.getAttribute('aria-label') || el.getAttribute('title') || '').trim().slice(0, 120),
      disabled: Boolean(el.disabled),
    }))
    .filter((item) => item.type !== 'link' || (item.text.length > 0 && item.text.length <= 60));
  const alerts = Array.from(document.querySelectorAll('[role="alert"], [aria-live="assertive"], [class*="error"]'))
    .filter(isVisible)
    .map((el) => String(el.innerText || el.textContent || '').trim())
    .filter(Boolean);
  const challengeSelectors = [
    'iframe[src*="challenges.cloudflare.com"]',
    'iframe[src*="arkoselabs"]',
    'iframe[src*="funcaptcha"]',
    'iframe[src*="recaptcha"]',
    '[id*="turnstile"]',
    '[class*="cf-turnstile"]',
  ];
  const hasChallengeFrame = challengeSelectors.some((sel) => {
    const el = document.querySelector(sel);
    return el && isVisible(el);
  });
  const bodyText = String(document.body?.innerText || '').slice(0, 30000).toLowerCase();
  const humanText = [
    'verify you are human',
    'confirm you are human',
    '确认您是真人',
    '请完成安全验证',
    'just a moment',
    'checking your browser',
    'attention required',
  ].some((p) => bodyText.includes(p));
  const networkBlocked = [
    'unable to load site',
    'access denied',
    'request blocked',
    'sorry, you have been blocked',
    'attention required! | cloudflare',
    'unsupported_country_region_territory',
    'country, region, or territory not supported',
  ].some((p) => bodyText.includes(p));
  return JSON.stringify({
    url: location.href,
    path: location.pathname,
    bodyText,
    inputs,
    buttons,
    alerts,
    humanChallenge: Boolean(hasChallengeFrame || humanText),
    networkBlocked,
  });
}`

// RunOAuthLogin drives a fresh isolated system Chrome/Edge instance to log into OpenAI
// with email, password, and offline TOTP 2FA, returning the captured localhost OAuth callback URL.
func RunOAuthLogin(ctx context.Context, authURL string, creds Credentials, opts Options) (string, error) {
	if opts.Log == nil {
		opts.Log = func(string, string) {}
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 3 * time.Minute
	}
	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = 75 * time.Second
	}

	bin := DetectBrowser(opts.BrowserPath)
	if bin == "" {
		return "", &FlowError{Code: "no_browser", Message: "未检测到本机 Chrome 或 Edge 浏览器，请在设置中手动指定路径"}
	}

	tmpDir, err := os.MkdirTemp("", "cockpit-auto-import-*")
	if err != nil {
		return "", fmt.Errorf("创建临时浏览器目录失败: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	l := launcher.New().
		Bin(bin).
		UserDataDir(tmpDir).
		Headless(opts.Headless).
		Set("no-first-run").
		Set("no-default-browser-check").
		Set("disable-blink-features", "AutomationControlled").
		Set("disable-background-networking")

	if !opts.Headless {
		l = l.Set("window-size", "1100,800").Set("window-position", "-32000,-32000")
	}

	controlURL, err := l.Launch()
	if err != nil {
		return "", fmt.Errorf("启动隔离浏览器失败: %w", err)
	}
	defer l.Cleanup()

	br := rod.New().ControlURL(controlURL)
	if err := br.Connect(); err != nil {
		return "", fmt.Errorf("连接浏览器 CDP 失败: %w", err)
	}
	defer br.Close()

	page, err := br.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		return "", fmt.Errorf("打开浏览器标签页失败: %w", err)
	}
	defer page.Close()

	// Enable Network domain for response inspection and callback capture
	_ = proto.NetworkEnable{}.Call(page)

	var (
		stateMu         sync.Mutex
		callbackURL     string
		bannedReason    string
		emailOTPError   string
		sentinelReadyAt time.Time
	)

	setCallback := func(u string) {
		if !isCallbackURL(u) {
			return
		}
		stateMu.Lock()
		if callbackURL == "" {
			callbackURL = u
		}
		stateMu.Unlock()
	}
	getCallback := func() string {
		stateMu.Lock()
		defer stateMu.Unlock()
		return callbackURL
	}

	// Hijack localhost callback so the browser does not show an error page
	router := page.HijackRequests()
	_ = router.Add("*localhost*/auth/callback*", "", func(h *rod.Hijack) {
		setCallback(h.Request.URL().String())
		h.Response.Fail(proto.NetworkErrorReasonAborted)
	})
	_ = router.Add("*127.0.0.1*/auth/callback*", "", func(h *rod.Hijack) {
		setCallback(h.Request.URL().String())
		h.Response.Fail(proto.NetworkErrorReasonAborted)
	})
	go router.Run()
	defer router.Stop()

	// Watch network events for callback URLs, 4xx banned responses, and Sentinel readiness
	eventCtx, cancelEvents := context.WithCancel(ctx)
	defer cancelEvents()
	go page.Context(eventCtx).EachEvent(
		func(e *proto.NetworkRequestWillBeSent) {
			if e.Request != nil && isCallbackURL(e.Request.URL) {
				setCallback(e.Request.URL)
			}
		},
		func(e *proto.NetworkResponseReceived) {
			if e.Response == nil {
				return
			}
			u := e.Response.URL
			status := e.Response.Status
			if status >= 200 && status < 300 && strings.Contains(u, "sentinel.openai.com/backend-api/sentinel/req") {
				stateMu.Lock()
				sentinelReadyAt = time.Now()
				stateMu.Unlock()
				return
			}
			if status >= 400 && strings.Contains(u, "/api/") && !strings.Contains(u, "/rum") && !strings.Contains(u, "client_auth_session_dump") {
				parsed, _ := url.Parse(u)
				apiPath := u
				if parsed != nil {
					apiPath = parsed.Path
				}
				if strings.Contains(apiPath, "/api/accounts/email-otp/") {
					stateMu.Lock()
					emailOTPError = fmt.Sprintf("HTTP %d (%s)", status, apiPath)
					stateMu.Unlock()
				}
				go func(reqID proto.NetworkRequestID, st int, p string) {
					bodyRes, err := proto.NetworkGetResponseBody{RequestID: reqID}.Call(page)
					if err == nil && isBannedText(bodyRes.Body) {
						stateMu.Lock()
						bannedReason = "账号已被 OpenAI 封禁或停用 (deleted or deactivated)"
						stateMu.Unlock()
						opts.Log("error", fmt.Sprintf("检测到账号已被封禁/停用 (HTTP %d %s)", st, p))
						return
					}
					opts.Log("warn", fmt.Sprintf("授权接口返回 HTTP %d (%s)", st, p))
				}(e.RequestID, status, apiPath)
			}
		},
	)()

	opts.Log("info", "正在隔离浏览器中打开 Cockpit 授权页...")
	_ = page.Context(ctx).Timeout(45 * time.Second).Navigate(authURL)

	startedAt := time.Now()
	lastSig := ""
	lastSigAt := time.Now()
	filledSteps := make(map[string]bool)
	emailAttempts, passwordAttempts, totpAttempts := 0, 0, 0
	var emailSubAt, passwordSubAt, totpSubAt time.Time
	passwordSwitched, emailOTPSwitched := false, false
	tryAgainCount := 0
	transientErrs := 0

	waitHydration := func(targetID string, maxWait time.Duration) {
		dl := time.Now().Add(maxWait)
		reactReady := false
		var firstReact time.Time
		for time.Now().Before(dl) {
			if ctx.Err() != nil {
				return
			}
			res, err := page.Context(ctx).Timeout(3 * time.Second).Eval(`(id) => {
				const el = id ? document.querySelector('[data-cai-id="' + CSS.escape(String(id)) + '"]') : document.querySelector('form, button, input');
				if (!el) return JSON.stringify({ missing: true, hasReact: true, isOpenAi: false });
				const hasReact = Object.keys(el).some((k) => k.startsWith('__react')) ||
					Boolean(el.closest('form') && Object.keys(el.closest('form')).some((k) => k.startsWith('__react')));
				const hasMod = Boolean(document.querySelector('script[type="module"]'));
				return JSON.stringify({ missing: false, hasReact: hasReact || !hasMod, isOpenAi: location.hostname.endsWith('openai.com') });
			}`, targetID)
			if err != nil {
				time.Sleep(120 * time.Millisecond)
				continue
			}
			var st struct {
				Missing  bool `json:"missing"`
				HasReact bool `json:"hasReact"`
				IsOpenAi bool `json:"isOpenAi"`
			}
			if json.Unmarshal([]byte(res.Value.Str()), &st) == nil {
				if st.Missing {
					return
				}
				if st.HasReact {
					if !reactReady {
						reactReady = true
						firstReact = time.Now()
					}
					if !st.IsOpenAi {
						return
					}
					stateMu.Lock()
					sReady := !sentinelReadyAt.IsZero()
					stateMu.Unlock()
					if sReady || time.Since(firstReact) > 1800*time.Millisecond {
						time.Sleep(80 * time.Millisecond)
						return
					}
				}
			}
			time.Sleep(120 * time.Millisecond)
		}
	}

	setField := func(targetID, value string) error {
		sel := fmt.Sprintf(`[data-cai-id="%s"]`, targetID)
		el, err := page.Context(ctx).Timeout(4 * time.Second).Element(sel)
		if err == nil {
			if err := el.SelectAllText(); err == nil {
				_ = el.Input(value)
				return nil
			}
		}
		_, err = page.Context(ctx).Timeout(4 * time.Second).Eval(`(id, nextVal) => {
			const el = document.querySelector('[data-cai-id="' + CSS.escape(String(id)) + '"]');
			if (!el) throw new Error('element missing');
			el.focus();
			const proto = el.tagName === 'TEXTAREA' ? window.HTMLTextAreaElement.prototype : window.HTMLInputElement.prototype;
			const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set;
			if (setter) setter.call(el, nextVal); else el.value = nextVal;
			el.dispatchEvent(new Event('input', { bubbles: true }));
			el.dispatchEvent(new Event('change', { bubbles: true }));
		}`, targetID, value)
		return err
	}

	clickTarget := func(targetID string) {
		sel := fmt.Sprintf(`[data-cai-id="%s"]`, targetID)
		if el, err := page.Context(ctx).Timeout(4 * time.Second).Element(sel); err == nil {
			if el.Click(proto.InputMouseButtonLeft, 1) == nil {
				return
			}
		}
		_, _ = page.Context(ctx).Timeout(3 * time.Second).Eval(`(id) => {
			const el = document.querySelector('[data-cai-id="' + CSS.escape(String(id)) + '"]');
			if (el) el.click();
		}`, targetID)
	}

	readSnapshot := func() (*pageSnapshot, error) {
		res, err := page.Context(ctx).Timeout(6 * time.Second).Eval(snapshotJS)
		if err != nil {
			return nil, err
		}
		var snap pageSnapshot
		if err := json.Unmarshal([]byte(res.Value.Str()), &snap); err != nil {
			return nil, err
		}
		return &snap, nil
	}

	clickSubmit := func(snap *pageSnapshot, keywords []string) {
		if btn := findSubmitButton(snap.Buttons, keywords, false); btn != nil {
			clickTarget(btn.ID)
			return
		}
		_ = page.Keyboard.Press(input.Enter)
	}

	for time.Since(startedAt) < opts.Timeout {
		if err := ctx.Err(); err != nil {
			return "", &FlowError{Code: "cancelled", Message: "任务已取消"}
		}
		if cb := getCallback(); cb != "" {
			opts.Log("info", "已捕获 OAuth 回调地址")
			return cb, nil
		}

		snap, err := readSnapshot()
		if err != nil {
			if cb := getCallback(); cb != "" {
				return cb, nil
			}
			transientErrs++
			lastSigAt = time.Now()
			if transientErrs <= 25 {
				time.Sleep(350 * time.Millisecond)
				continue
			}
			return "", &FlowError{Code: "page_error", Message: fmt.Sprintf("读取页面状态失败: %v", err)}
		}
		transientErrs = 0

		if cb := getCallback(); cb != "" {
			return cb, nil
		}
		if snap.NetworkBlocked {
			return "", &FlowError{Code: "blocked", Message: "授权页被网络或 Cloudflare 拦截"}
		}
		if snap.HumanChallenge {
			return "", &FlowError{Code: "waiting_human", Message: "检测到人机验证，需要人工处理后重试"}
		}

		stateMu.Lock()
		banned := bannedReason
		eOtpErr := emailOTPError
		stateMu.Unlock()
		if banned != "" {
			return "", &FlowError{Code: "account_banned", Message: banned}
		}

		// Compute page signature for idle timeout detection
		var sigParts []string
		sigParts = append(sigParts, snap.Path)
		for _, in := range snap.Inputs {
			sigParts = append(sigParts, in.Type+":"+in.Name)
		}
		for _, b := range snap.Buttons {
			sigParts = append(sigParts, b.Text)
		}
		if len(snap.Alerts) > 0 {
			sigParts = append(sigParts, snap.Alerts[0])
		}
		sig := strings.Join(sigParts, "|")
		if sig != lastSig {
			lastSig = sig
			lastSigAt = time.Now()
		}

		// Temporary "Oops, an error occurred" auto-retry
		if strings.Contains(snap.BodyText, "oops, an error occurred") && tryAgainCount < 2 {
			if tryBtn := findSubmitButton(snap.Buttons, []string{"try again"}, false); tryBtn != nil {
				tryAgainCount++
				opts.Log("warn", "授权页临时报错，自动点击 Try again 重试")
				clickTarget(tryBtn.ID)
				filledSteps = make(map[string]bool)
				time.Sleep(2 * time.Second)
				continue
			}
		}

		phoneIn := findInput(snap.Inputs, "phone")
		passIn := findInput(snap.Inputs, "password")
		emailIn := findInput(snap.Inputs, "email")
		otpIn := findInput(snap.Inputs, "otp")
		consentBtn := findSubmitButton(snap.Buttons, []string{
			"allow", "authorize", "continue to", "continue", "confirm", "允许", "授权", "继续", "确认",
		}, true)

		// OAuth consent page
		if len(snap.Inputs) == 0 && consentBtn != nil && !filledSteps["consent:"+snap.Path] {
			waitHydration(consentBtn.ID, 10*time.Second)
			filledSteps["consent:"+snap.Path] = true
			opts.Log("info", "正在确认 OAuth 授权")
			clickTarget(consentBtn.ID)
			time.Sleep(400 * time.Millisecond)
			continue
		}

		// Phone verification required (not supported in this lightweight edition)
		if phoneIn != nil {
			return "", &FlowError{Code: "waiting_human", Message: "OpenAI 要求手机短信验证，当前精简版不含接码功能，请先完成手机验证"}
		}

		// Check login / banned errors
		loginErr := findLoginError(snap)
		if loginErr != "" && isBannedText(loginErr) {
			return "", &FlowError{Code: "account_banned", Message: "账号已被 OpenAI 封禁或停用 (deleted or deactivated)"}
		}
		canRetryTotp := otpIn != nil && filledSteps["totp"] && totpAttempts < 2 &&
			includesAny(strings.ToLower(loginErr), []string{"invalid", "incorrect", "expired", "code", "验证码"})
		if loginErr != "" && len(filledSteps) > 0 && !canRetryTotp {
			return "", &FlowError{Code: "login_rejected", Message: "授权页返回错误: " + loginErr}
		}

		if time.Since(lastSigAt) > opts.IdleTimeout {
			return "", &FlowError{Code: "stalled", Message: fmt.Sprintf("授权页超过 %d 秒无进展，停留在 %s", int(opts.IdleTimeout.Seconds()), snap.Path)}
		}

		// Password step
		if passIn != nil {
			if filledSteps["password"] {
				if time.Since(passwordSubAt) > 12*time.Second && passwordAttempts < 2 {
					opts.Log("warn", "密码提交后页面尚未跳转，重新提交一次")
					delete(filledSteps, "password")
				} else {
					time.Sleep(350 * time.Millisecond)
					continue
				}
			}
			waitHydration(passIn.ID, 10*time.Second)
			if err := setField(passIn.ID, creds.Password); err != nil {
				opts.Log("warn", "填写密码失败: "+err.Error())
				time.Sleep(400 * time.Millisecond)
				continue
			}
			filledSteps["password"] = true
			passwordAttempts++
			passwordSubAt = time.Now()
			opts.Log("info", "已填写密码，提交登录")
			time.Sleep(120 * time.Millisecond)
			if after, err := readSnapshot(); err == nil {
				clickSubmit(after, []string{"continue", "sign in", "log in", "继续", "登录"})
			}
			time.Sleep(300 * time.Millisecond)
			continue
		}

		// Auto-switch from email OTP to password login if available
		if !filledSteps["password"] && !passwordSwitched && (isEmailOTPPage(snap) || eOtpErr != "" || otpIn != nil) {
			if sw := findSubmitButton(snap.Buttons, []string{
				"continue with password", "log in with password", "sign in with password",
				"use password", "login with password", "使用密码继续", "使用密码登录", "改用密码",
			}, false); sw != nil {
				passwordSwitched = true
				stateMu.Lock()
				emailOTPError = ""
				stateMu.Unlock()
				opts.Log("info", "检测到邮箱验证页，自动切换为密码登录")
				clickTarget(sw.ID)
				time.Sleep(600 * time.Millisecond)
				continue
			}
		}

		// Email OTP page fallback
		if isEmailOTPPage(snap) {
			if creds.TOTPSecret != "" && !emailOTPSwitched {
				if sw := findSubmitButton(snap.Buttons, []string{
					"authenticator", "try another method", "another way", "use another method", "验证器", "其他方式",
				}, false); sw != nil {
					emailOTPSwitched = true
					opts.Log("info", "当前在邮箱验证页，尝试切换为 2FA 验证器")
					clickTarget(sw.ID)
					time.Sleep(600 * time.Millisecond)
					continue
				}
			}
			return "", &FlowError{Code: "waiting_human", Message: "OpenAI 要求邮箱一次性验证码，请手动验证或更换网络节点"}
		}

		// TOTP 2FA step
		if otpIn != nil {
			if filledSteps["totp"] {
				invalidCode := includesAny(snap.BodyText, []string{"invalid code", "incorrect code", "code is invalid", "expired code", "验证码无效", "验证码错误"})
				if (invalidCode || time.Since(totpSubAt) > 15*time.Second) && totpAttempts < 2 {
					opts.Log("warn", "2FA 验证码未通过或临近刷新，等待新周期重试一次")
					delete(filledSteps, "totp")
					time.Sleep(2 * time.Second)
				} else {
					time.Sleep(350 * time.Millisecond)
					continue
				}
			}
			if strings.TrimSpace(creds.TOTPSecret) == "" {
				return "", &FlowError{Code: "missing_totp", Message: "页面要求 2FA 验证码，但该账号未配置 2FA 密钥"}
			}
			waitHydration(otpIn.ID, 10*time.Second)
			code, _, err := totp.Generate(ctx, creds.TOTPSecret, 3)
			if err != nil {
				return "", &FlowError{Code: "invalid_totp", Message: "生成 2FA 验证码失败: " + err.Error()}
			}
			// Support split 6-box OTP inputs as well as single input
			var splitBoxes []inputEl
			for _, in := range snap.Inputs {
				if in.MaxLength == 1 && (in.InputMode == "numeric" || in.Type == "tel" || in.Type == "number" || in.Type == "text") {
					splitBoxes = append(splitBoxes, in)
				}
			}
			if len(splitBoxes) >= 4 && len(splitBoxes) <= 8 && len(code) >= len(splitBoxes) {
				for i, box := range splitBoxes {
					_ = setField(box.ID, string(code[i]))
					time.Sleep(40 * time.Millisecond)
				}
			} else {
				_ = setField(otpIn.ID, code)
			}
			filledSteps["totp"] = true
			totpAttempts++
			totpSubAt = time.Now()
			opts.Log("info", "已生成并填入离线 2FA 验证码")
			time.Sleep(300 * time.Millisecond)
			if getCallback() != "" {
				continue
			}
			if after, err := readSnapshot(); err == nil {
				if btn := findSubmitButton(after.Buttons, []string{"continue", "verify", "submit", "继续", "验证"}, false); btn != nil {
					clickTarget(btn.ID)
				}
			}
			time.Sleep(300 * time.Millisecond)
			continue
		}

		// Email step
		if emailIn != nil {
			if filledSteps["email"] {
				if time.Since(emailSubAt) > 12*time.Second && emailAttempts < 2 {
					opts.Log("warn", "邮箱提交后页面尚未跳转，重试提交")
					delete(filledSteps, "email")
				} else {
					time.Sleep(350 * time.Millisecond)
					continue
				}
			}
			waitHydration(emailIn.ID, 12*time.Second)
			if err := setField(emailIn.ID, creds.Email); err != nil {
				opts.Log("warn", "填写邮箱失败: "+err.Error())
				time.Sleep(400 * time.Millisecond)
				continue
			}
			filledSteps["email"] = true
			emailAttempts++
			emailSubAt = time.Now()
			opts.Log("info", "已填写邮箱，提交登录")
			time.Sleep(120 * time.Millisecond)
			if after, err := readSnapshot(); err == nil {
				clickSubmit(after, []string{"continue", "next", "继续", "下一步"})
			}
			time.Sleep(300 * time.Millisecond)
			continue
		}

		time.Sleep(400 * time.Millisecond)
	}

	if cb := getCallback(); cb != "" {
		return cb, nil
	}
	return "", &FlowError{Code: "timeout", Message: fmt.Sprintf("登录流程在 %d 秒内未完成", int(opts.Timeout.Seconds()))}
}
