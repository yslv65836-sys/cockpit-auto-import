package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"cockpit-auto-import/internal/crypto"
)

const (
	StatusPending      = "pending"
	StatusRunning      = "running"
	StatusImported     = "imported"
	StatusStale        = "stale"
	StatusBanned       = "banned"
	StatusWaitingHuman = "waiting_human"
	StatusFailed       = "failed"
)

type Account struct {
	Email        string `json:"email"`
	Password     string `json:"password"`
	TOTPSecret   string `json:"totpSecret"`
	Status       string `json:"status"`
	LastError    string `json:"lastError,omitempty"`
	LastImportAt string `json:"lastImportAt,omitempty"`
	UpdatedAt    string `json:"updatedAt,omitempty"`
}

// AccountView is safe to send to the UI without exposing raw passwords or TOTP secrets.
type AccountView struct {
	Email        string `json:"email"`
	HasPassword  bool   `json:"hasPassword"`
	HasTOTP      bool   `json:"hasTotp"`
	Status       string `json:"status"`
	LastError    string `json:"lastError"`
	LastImportAt string `json:"lastImportAt"`
	UpdatedAt    string `json:"updatedAt"`
}

func (a Account) View() AccountView {
	return AccountView{
		Email:        a.Email,
		HasPassword:  strings.TrimSpace(a.Password) != "",
		HasTOTP:      strings.TrimSpace(a.TOTPSecret) != "",
		Status:       a.Status,
		LastError:    a.LastError,
		LastImportAt: a.LastImportAt,
		UpdatedAt:    a.UpdatedAt,
	}
}

type Settings struct {
	CockpitExePath          string `json:"cockpitExePath"`
	CockpitCliPath          string `json:"cockpitCliPath"`
	DebugPort               int    `json:"debugPort"`
	BrowserPath             string `json:"browserPath"`
	Headless                bool   `json:"headless"`
	SkipExisting            bool   `json:"skipExisting"`
	AutoReimport            bool   `json:"autoReimport"`
	AutoReimportIntervalMin int    `json:"autoReimportIntervalMin"`
}

func DefaultSettings() Settings {
	return Settings{
		DebugPort:               9223,
		Headless:                false,
		SkipExisting:            true,
		AutoReimport:            false,
		AutoReimportIntervalMin: 30,
	}
}

type Store struct {
	mu           sync.RWMutex
	dir          string
	vaultPath    string
	settingsPath string
	accounts     []Account
	settings     Settings
}

func New() (*Store, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		cfgDir = "."
	}
	dir := filepath.Join(cfgDir, "cockpit-auto-import")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create config dir: %w", err)
	}
	s := &Store{
		dir:          dir,
		vaultPath:    filepath.Join(dir, "vault.enc"),
		settingsPath: filepath.Join(dir, "settings.json"),
		settings:     DefaultSettings(),
	}
	_ = s.loadSettings()
	_ = s.loadVault()
	return s, nil
}

func (s *Store) DataDir() string {
	return s.dir
}

func (s *Store) loadSettings() error {
	raw, err := os.ReadFile(s.settingsPath)
	if err != nil {
		return err
	}
	cfg := DefaultSettings()
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	if cfg.DebugPort <= 0 {
		cfg.DebugPort = 9223
	}
	if cfg.AutoReimportIntervalMin < 5 {
		cfg.AutoReimportIntervalMin = 5
	}
	s.settings = cfg
	return nil
}

func (s *Store) saveSettingsLocked() error {
	raw, err := json.MarshalIndent(s.settings, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.settingsPath, raw, 0o600)
}

func (s *Store) loadVault() error {
	cipher, err := os.ReadFile(s.vaultPath)
	if err != nil {
		return err
	}
	plain, err := crypto.Unprotect(cipher)
	if err != nil {
		return err
	}
	var accounts []Account
	if err := json.Unmarshal(plain, &accounts); err != nil {
		return err
	}
	for i := range accounts {
		if accounts[i].Status == "" || accounts[i].Status == StatusRunning {
			accounts[i].Status = StatusPending
		}
	}
	s.accounts = accounts
	return nil
}

func (s *Store) saveVaultLocked() error {
	plain, err := json.Marshal(s.accounts)
	if err != nil {
		return err
	}
	cipher, err := crypto.Protect(plain)
	if err != nil {
		return err
	}
	return os.WriteFile(s.vaultPath, cipher, 0o600)
}

func (s *Store) GetSettings() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings
}

func (s *Store) SaveSettings(next Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if next.DebugPort <= 0 {
		next.DebugPort = 9223
	}
	if next.AutoReimportIntervalMin < 5 {
		next.AutoReimportIntervalMin = 5
	}
	s.settings = next
	return s.saveSettingsLocked()
}

func (s *Store) ListViews() []AccountView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AccountView, len(s.accounts))
	for i, acc := range s.accounts {
		out[i] = acc.View()
	}
	return out
}

func (s *Store) ListAccounts() []Account {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Account, len(s.accounts))
	copy(out, s.accounts)
	return out
}

func (s *Store) GetAccount(email string) (Account, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	needle := strings.ToLower(strings.TrimSpace(email))
	for _, acc := range s.accounts {
		if strings.ToLower(acc.Email) == needle {
			return acc, true
		}
	}
	return Account{}, false
}

// UpsertParsed parses raw lines and adds/updates accounts in the encrypted vault.
func (s *Store) UpsertParsed(raw string) (added int, updated int, skipped int, err error) {
	parsed := ParseAccountLines(raw)
	if len(parsed) == 0 {
		return 0, 0, 0, errors.New("未解析到有效账号，请使用 邮箱--密码--2FA 或 邮箱---密码---2FA 格式")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().Format(time.RFC3339)
	index := make(map[string]int, len(s.accounts))
	for i, acc := range s.accounts {
		index[strings.ToLower(acc.Email)] = i
	}

	for _, item := range parsed {
		key := strings.ToLower(item.Email)
		if idx, exists := index[key]; exists {
			existing := s.accounts[idx]
			changed := false
			if item.Password != "" && item.Password != existing.Password {
				existing.Password = item.Password
				changed = true
			}
			if item.TOTPSecret != "" && item.TOTPSecret != existing.TOTPSecret {
				existing.TOTPSecret = item.TOTPSecret
				changed = true
			}
			if existing.Status == StatusFailed || existing.Status == StatusWaitingHuman || existing.Status == StatusStale {
				existing.Status = StatusPending
				existing.LastError = ""
				changed = true
			}
			if changed {
				existing.UpdatedAt = now
				s.accounts[idx] = existing
				updated++
			} else {
				skipped++
			}
		} else {
			item.Status = StatusPending
			item.UpdatedAt = now
			s.accounts = append(s.accounts, item)
			index[key] = len(s.accounts) - 1
			added++
		}
	}

	if err := s.saveVaultLocked(); err != nil {
		return added, updated, skipped, err
	}
	return added, updated, skipped, nil
}

func (s *Store) UpdateStatus(email, status, lastError string, markImported bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	needle := strings.ToLower(strings.TrimSpace(email))
	now := time.Now().Format(time.RFC3339)
	for i := range s.accounts {
		if strings.ToLower(s.accounts[i].Email) == needle {
			s.accounts[i].Status = status
			s.accounts[i].LastError = lastError
			s.accounts[i].UpdatedAt = now
			if markImported {
				s.accounts[i].LastImportAt = now
			}
			return s.saveVaultLocked()
		}
	}
	return nil
}

func (s *Store) DeleteAccount(email string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	needle := strings.ToLower(strings.TrimSpace(email))
	next := s.accounts[:0]
	for _, acc := range s.accounts {
		if strings.ToLower(acc.Email) != needle {
			next = append(next, acc)
		}
	}
	s.accounts = next
	return s.saveVaultLocked()
}

func (s *Store) DeleteByStatus(statuses ...string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	drop := make(map[string]bool, len(statuses))
	for _, st := range statuses {
		drop[st] = true
	}
	removed := 0
	next := s.accounts[:0]
	for _, acc := range s.accounts {
		if drop[acc.Status] {
			removed++
			continue
		}
		next = append(next, acc)
	}
	s.accounts = next
	if removed > 0 {
		return removed, s.saveVaultLocked()
	}
	return 0, nil
}

// ParseAccountLines parses lines in `email--password--2fa`, `email---password---2fa`,
// `email----password----2fa`, `email|password|2fa`, or tab/space separated format.
func ParseAccountLines(raw string) []Account {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	seen := make(map[string]int)
	var out []Account

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var parts []string
		switch {
		case strings.Contains(line, "----"):
			parts = strings.Split(line, "----")
		case strings.Contains(line, "---"):
			parts = strings.Split(line, "---")
		case strings.Contains(line, "--"):
			parts = strings.Split(line, "--")
		case strings.Contains(line, "|"):
			parts = strings.Split(line, "|")
		case strings.Contains(line, "\t"):
			parts = strings.Split(line, "\t")
		default:
			parts = strings.Fields(line)
		}
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		if len(parts) < 2 {
			continue
		}
		email := parts[0]
		password := parts[1]
		totp := ""
		if len(parts) >= 3 {
			totp = parts[2]
		}
		if !strings.Contains(email, "@") || password == "" {
			continue
		}
		key := strings.ToLower(email)
		acc := Account{
			Email:      email,
			Password:   password,
			TOTPSecret: totp,
		}
		if idx, ok := seen[key]; ok {
			out[idx] = acc
		} else {
			seen[key] = len(out)
			out = append(out, acc)
		}
	}
	return out
}
