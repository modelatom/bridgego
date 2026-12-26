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
	"time"
)

// ClaudeAdapter —— Claude Code CLI 适配器（仿 codex.go）。
//
// 非交互执行：claude -p --output-format json，prompt 经 stdin 传入，
// 从 stdout 的 {"type":"result",...} 中取 result/session_id/is_error。
// 错误统一 claude_* ：claude_cli_missing / claude_timeout / claude_error。

type ClaudeAdapter struct {
	cfg *Config
	log *Logger

	mu        sync.Mutex
	ok        bool
	detail    string
	cmdPath   string
	lastCheck time.Time
}

func NewClaudeAdapter(cfg *Config, log *Logger) *ClaudeAdapter {
	return &ClaudeAdapter{cfg: cfg, log: log}
}

func (c *ClaudeAdapter) Key() string               { return "claude" }
func (c *ClaudeAdapter) Version() string           { return "claude-cli" }
func (c *ClaudeAdapter) Software() []string        { return []string{"CLAUDE", "ANTHROPIC_CLAUDE"} }
func (c *ClaudeAdapter) UnavailableReason() string { return "claude_unavailable" }
func (c *ClaudeAdapter) SupportsFiles() bool       { return true }

func (c *ClaudeAdapter) WorkDir(map[string]any) (string, string) {
	if c.cfg.Claude.Cwd != "" {
		if st, err := os.Stat(c.cfg.Claude.Cwd); err == nil && st.IsDir() {
			return c.cfg.Claude.Cwd, ""
		}
	}
	return executableDir(), ""
}

func (c *ClaudeAdapter) mustWorkDir() string {
	d, _ := c.WorkDir(nil)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return executableDir()
	}
	return d
}

// command —— 解析 claude 可执行文件。
// 优先级：claude.command > PATH(claude.exe/claude.cmd/claude) > npm 全局前缀。
func (c *ClaudeAdapter) command() (string, []string, error) {
	raw := strings.TrimSpace(c.cfg.Claude.Command)
	if raw != "" {
		if st, err := os.Stat(raw); err == nil && !st.IsDir() {
			return resolveExecutable(raw)
		}
		parts := splitCommandLine(raw)
		if len(parts) == 0 {
			return "", nil, fmt.Errorf("claude.command is empty")
		}
		if len(parts) > 1 {
			exe, prefix, err := resolveExecutable(parts[0])
			if err != nil {
				return "", nil, err
			}
			return exe, append(prefix, parts[1:]...), nil
		}
		return resolveExecutable(parts[0])
	}
	for _, name := range []string{"claude.exe", "claude.cmd", "claude"} {
		if p, err := exec.LookPath(name); err == nil {
			return resolveExecutable(p)
		}
	}
	// npm 全局前缀兜底（PATH 未含 %APPDATA%\npm 时）
	if prefix := os.Getenv("APPDATA"); prefix != "" {
		for _, name := range []string{"claude.cmd", "claude.exe"} {
			p := filepath.Join(prefix, "npm", name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return resolveExecutable(p)
			}
		}
	}
	return "", nil, fmt.Errorf("claude CLI not found; install @anthropic-ai/claude-code or set claude.command")
}

func (c *ClaudeAdapter) envList() []string {
	env := make([]string, 0, len(c.cfg.Claude.Env)+1)
	for k, v := range c.cfg.Claude.Env {
		env = append(env, k+"="+v)
	}
	key := strings.TrimSpace(c.cfg.Claude.APIKey)
	if key == "" && c.cfg.Claude.APIKeyEnv != "" {
		key = strings.TrimSpace(os.Getenv(c.cfg.Claude.APIKeyEnv))
	}
	if key != "" {
		env = append(env, "ANTHROPIC_API_KEY="+key)
	}
	return env
}

func (c *ClaudeAdapter) hasAPIKey() bool {
	if strings.TrimSpace(c.cfg.Claude.APIKey) != "" {
		return true
	}
	if c.cfg.Claude.APIKeyEnv != "" && strings.TrimSpace(os.Getenv(c.cfg.Claude.APIKeyEnv)) != "" {
		return true
	}
	return strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")) != "" ||
		strings.TrimSpace(os.Getenv("ANTHROPIC_AUTH_TOKEN")) != ""
}

// hasLogin —— 检查本机 Claude Code 登录凭证（不发起网络请求）。
func hasLogin() bool {
	home := os.Getenv("USERPROFILE")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home != "" {
		if st, err := os.Stat(filepath.Join(home, ".claude", ".credentials.json")); err == nil && st.Size() > 0 {
			return true
		}
		if b, err := os.ReadFile(filepath.Join(home, ".claude.json")); err == nil {
			low := strings.ToLower(string(b))
			if strings.Contains(low, "oauth") || strings.Contains(low, "sk-ant-") {
				return true
			}
		}
	}
	return false
}

func (c *ClaudeAdapter) Healthy(force bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !force && !c.lastCheck.IsZero() && time.Since(c.lastCheck) < 60*time.Second {
		return c.ok
	}
	ok, detail, cmd := c.probeLocked()
	c.ok, c.detail, c.cmdPath, c.lastCheck = ok, detail, cmd, time.Now()
	if ok {
		c.log.Printf("claude OK cmd=%s", cmd)
	} else {
		c.log.Printf("claude DOWN %s", detail)
	}
	return ok
}

func (c *ClaudeAdapter) probeLocked() (bool, string, string) {
	exe, prefix, err := c.command()
	if err != nil {
		return false, err.Error(), ""
	}
	cmdText := exe
	if len(prefix) > 0 {
		cmdText = exe + " " + strings.Join(prefix, " ")
	}
	if c.cfg.Claude.SkipLoginCheck || c.hasAPIKey() || hasLogin() {
		return true, "", cmdText
	}
	return false, "claude not logged in; run `claude` then /login, or set claude.api_key / ANTHROPIC_API_KEY", cmdText
}

func (c *ClaudeAdapter) HealthDetail() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.detail
}

func (c *ClaudeAdapter) HealthVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ok {
		return "claude-cli"
	}
	return ""
}

func (c *ClaudeAdapter) AnnounceExtra() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return map[string]any{"claude_ok": c.ok, "claude_cmd": c.cmdPath}
}

func (c *ClaudeAdapter) HeartbeatExtra() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return map[string]any{"claude_ok": c.ok}
}

func (c *ClaudeAdapter) StateExtra() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return map[string]any{"claude_cmd": c.cmdPath}
}

// claudeResult —— claude -p --output-format json 的单条结果。
type claudeResult struct {
	Type         string `json:"type"`
	Result       string `json:"result"`
	SessionID    string `json:"session_id"`
	IsError      bool   `json:"is_error"`
	Subtype      string `json:"subtype"`
	TerminalRsn  string `json:"terminal_reason"`
	APIErrStatus string `json:"api_error_status"`
}

// parseClaudeJSON —— 从 stdout 中逐个解码 JSON 对象，取最后一个 result。
// 兼容 stdout 非 JSON（直接当纯文本）的情况。
func parseClaudeJSON(stdout string) (text, sid string, isErr bool, detail string) {
	dec := json.NewDecoder(strings.NewReader(stdout))
	var last *claudeResult
	for {
		var r claudeResult
		if err := dec.Decode(&r); err != nil {
			break
		}
		if r.Type == "result" || r.Result != "" {
			last = &r
		}
	}
	if last == nil {
		// 非 JSON 输出：整体当正文
		if s := strings.TrimSpace(stdout); s != "" {
			return s, "", false, ""
		}
		return "", "", false, ""
	}
	d := strings.TrimSpace(last.Result)
	if last.TerminalRsn != "" && last.TerminalRsn != "success" {
		detail = last.TerminalRsn
		if last.APIErrStatus != "" {
			detail += ":" + last.APIErrStatus
		}
	}
	return d, last.SessionID, last.IsError, detail
}

func (c *ClaudeAdapter) Run(ctx context.Context, prompt string, _ map[string]any, _ PreparedInputs) TaskResult {
	started := time.Now()
	exe, prefix, err := c.command()
	if err != nil {
		return TaskResult{OK: false, Status: "failed", Error: "claude_cli_missing",
			Detail: err.Error(), ElapsedS: round2(time.Since(started).Seconds())}
	}
	cwd := c.mustWorkDir()
	args := append(append([]string{}, prefix...), "-p", "--output-format", "json")
	if m := strings.TrimSpace(c.cfg.Claude.Model); m != "" {
		args = append(args, "--model", m)
	}
	if pm := strings.TrimSpace(c.cfg.Claude.PermissionMode); pm != "" {
		args = append(args, "--permission-mode", pm)
	}
	args = append(args, c.cfg.Claude.ExtraArgs...)

	timeout := c.cfg.Claude.TimeoutS
	if timeout <= 0 {
		timeout = 600
	}
	res := runProcess(ctx, exe, args, cwd, c.envList(), prompt, time.Duration(timeout*float64(time.Second)))

	text, sid, isErr, jdetail := parseClaudeJSON(res.Stdout)
	if max := c.cfg.Claude.MaxOutputChars; max > 0 && len(text) > max {
		text = truncate(text, max)
	}

	if res.TimedOut {
		return TaskResult{OK: false, Text: text, Status: "failed", Error: "claude_timeout",
			Detail:   fmt.Sprintf("claude -p exceeded %.0fs", timeout),
			ElapsedS: round2(time.Since(started).Seconds())}
	}
	if isErr {
		detail := jdetail
		if detail == "" {
			detail = text
		}
		if detail == "" {
			detail = strings.TrimSpace(res.Stderr + "\n" + res.Stdout)
		}
		return TaskResult{OK: false, Text: "", Status: "failed", Error: "claude_error",
			Detail: truncate(detail, 500), SessionID: sid,
			ElapsedS: round2(time.Since(started).Seconds())}
	}
	if res.Err != nil || res.ExitCode != 0 {
		blob := strings.TrimSpace(res.Stderr + "\n" + res.Stdout)
		if blob == "" && res.Err != nil {
			blob = res.Err.Error()
		}
		return TaskResult{OK: false, Text: text, Status: "failed", Error: "claude_error",
			Detail: truncate(blob, 500), SessionID: sid,
			ElapsedS: round2(time.Since(started).Seconds())}
	}
	if text == "" {
		blob := strings.TrimSpace(res.Stderr + "\n" + res.Stdout)
		detail := "claude -p returned no result"
		if blob != "" {
			detail += ": " + truncate(blob, 500)
		}
		return TaskResult{OK: false, Text: "", Status: "failed", Error: "claude_error",
			Detail: detail, SessionID: sid, ElapsedS: round2(time.Since(started).Seconds())}
	}
	return TaskResult{OK: true, Text: text, Status: "completed", SessionID: sid,
		ElapsedS: round2(time.Since(started).Seconds())}
}
