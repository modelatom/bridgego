package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// OpenClawAdapter 把 OpenClaw CLI 接入任务通道。
//
// 调用形态（2026.11.3 实测，见 oc_agent_exec_help.txt）：
//
//	openclaw agent exec --json --cwd <dir> --message-file <prompt.txt> [--model ...] [--timeout N]
//
// 三个关键点：
//  1. openclaw 在 Windows 上是 npm 的 .cmd，resolveExecutable 会转成
//     `cmd.exe /c call openclaw.cmd`，因此 PATH 必须前置其所在目录（withExecutableDir 已处理）。
//  2. prompt 一律走 --message-file（上限 4 MiB），不用位置参数：
//     cmd.exe 会二次解析引号，长正文走 argv 既撞 32KB 上限也容易被转义打坏。
//     临时文件放系统临时目录，任务结束即删，不污染 cwd（cwd 会被产物扫描上传）。
//  3. `agent exec` 默认经 Gateway 执行，所以 Healthy 用 `openclaw health` 而不是
//     `--version`：版本能跑通不代表 Gateway 在线，exec 仍会失败。配置 local=true
//     走嵌入模式时才退化为版本探测。
type OpenClawAdapter struct {
	cfg *Config
	log *Logger

	mu        sync.Mutex
	ok        bool
	detail    string
	cmdPath   string
	lastCheck time.Time
}

func NewOpenClawAdapter(cfg *Config, log *Logger) *OpenClawAdapter {
	return &OpenClawAdapter{cfg: cfg, log: log}
}

func (o *OpenClawAdapter) Key() string               { return "openclaw" }
func (o *OpenClawAdapter) Version() string           { return "openclaw" }
func (o *OpenClawAdapter) Software() []string        { return []string{"OPENCLAW"} }
func (o *OpenClawAdapter) UnavailableReason() string { return "openclaw_unavailable" }
func (o *OpenClawAdapter) SupportsFiles() bool       { return true }

func (o *OpenClawAdapter) WorkDir(map[string]any) (string, string) {
	base := executableDir()
	// 配了 cwd 就建出来用。以前"不存在就回退 exe 目录"，会让产物扫描范围变成整个
	// 安装目录，把 state 里的 sqlite 之类也当产出上传（实测发生过）。
	if cwd := strings.TrimSpace(o.cfg.OpenClaw.Cwd); cwd != "" {
		d := resolveAdapterWorkDir(base, cwd)
		if err := os.MkdirAll(d, 0o755); err == nil {
			return d, ""
		}
		o.log.Printf("openclaw cwd unusable: %s", d)
	}
	return base, ""
}

func (o *OpenClawAdapter) mustWorkDir() string {
	d, _ := o.WorkDir(nil)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return executableDir()
	}
	return d
}

// command 返回 (真实可执行, prefix)。裸名交给 PATH 解析，目录则找 openclaw(.cmd/.exe)。
func (o *OpenClawAdapter) command() (string, []string, error) {
	raw := strings.TrimSpace(o.cfg.OpenClaw.Command)
	if raw == "" {
		// 自动发现：不再写死 <用户目录>\...（换机即失效），从环境变量/常见根/PATH 找。
		if p, ok := discoverCLI("", "openclaw.cmd", "openclaw.exe", "openclaw", "openclaw.bat"); ok {
			raw = p
		} else {
			return "", nil, fmt.Errorf("openclaw 未找到：请安装 openclaw 或在 config 设置 openclaw.command")
		}
	}
	cand := raw
	if st, err := os.Stat(raw); err == nil && st.IsDir() {
		found := ""
		for _, name := range []string{"openclaw.cmd", "openclaw.exe", "openclaw.bat", "openclaw"} {
			p := filepath.Join(raw, name)
			if cs, err := os.Stat(p); err == nil && !cs.IsDir() {
				found = p
				break
			}
		}
		if found == "" {
			return "", nil, fmt.Errorf("openclaw.command directory has no openclaw executable: %s", raw)
		}
		cand = found
	}
	resolved, prefix, err := resolveExecutable(cand)
	if err != nil {
		return "", nil, err
	}
	return resolved, prefix, nil
}

func (o *OpenClawAdapter) envList() []string {
	env := make([]string, 0, len(o.cfg.OpenClaw.Env)+1)
	for k, v := range o.cfg.OpenClaw.Env {
		env = append(env, k+"="+v)
	}
	// openclaw.cmd 里的 shebang 逻辑会调用 node。宿主机器 PATH 首位常被专业软件
	// 自带的老 node（如 Amesim 的 v12）占据，直接跑 openclaw.mjs 会报 ERR_REQUIRE_ESM。
	// 因此允许配置把正确的 node 目录前置，不依赖外部启动脚本改环境。
	if len(o.cfg.OpenClaw.PathPrepend) > 0 {
		sep := string(os.PathListSeparator)
		parts := make([]string, 0, len(o.cfg.OpenClaw.PathPrepend))
		for _, p := range o.cfg.OpenClaw.PathPrepend {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		if len(parts) > 0 {
			base := os.Getenv("PATH")
			for _, kv := range env {
				if j := strings.IndexByte(kv, '='); j > 0 && strings.EqualFold(kv[:j], "PATH") {
					base = kv[j+1:]
					break
				}
			}
			env = append(env, "PATH="+strings.Join(parts, sep)+sep+base)
		}
	}
	return env
}

func (o *OpenClawAdapter) Healthy(force bool) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !force && !o.lastCheck.IsZero() && time.Since(o.lastCheck) < 120*time.Second {
		return o.ok
	}
	ok, detail, cmd := o.probeLocked()
	o.ok, o.detail, o.cmdPath, o.lastCheck = ok, detail, cmd, time.Now()
	if ok {
		o.log.Printf("openclaw OK cmd=%s", cmd)
	} else {
		o.log.Printf("openclaw DOWN %s", detail)
	}
	return ok
}

func (o *OpenClawAdapter) probeLocked() (bool, string, string) {
	exe, prefix, err := o.command()
	if err != nil {
		return false, err.Error(), ""
	}
	cmdText := exe + " " + strings.Join(prefix, " ")
	if o.cfg.OpenClaw.SkipHealthCheck {
		return true, "", cmdText
	}
	timeout := o.cfg.OpenClaw.HealthTimeoutS
	if timeout <= 0 {
		timeout = 30
	}
	sub := "health"
	if o.cfg.OpenClaw.Local {
		sub = "--version"
	}
	args := append(append([]string{}, prefix...), sub)
	res := runProcess(context.Background(), exe, args, executableDir(),
		withExecutableDir(o.envList(), exe, prefix), "", time.Duration(timeout*float64(time.Second)))
	blob := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
	if res.TimedOut {
		return false, "openclaw " + sub + " timeout", cmdText
	}
	if res.Err != nil || res.ExitCode != 0 {
		if blob == "" {
			blob = "gateway not reachable (start `openclaw gateway` or set openclaw.local=true)"
		}
		return false, truncate(blob, 400), cmdText
	}
	if sub == "health" && strings.TrimSpace(res.Stdout) == "" {
		return false, "openclaw health returned empty output", cmdText
	}
	return true, "", cmdText
}

func (o *OpenClawAdapter) HealthDetail() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.detail
}

func (o *OpenClawAdapter) HealthVersion() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.ok {
		return "openclaw"
	}
	return ""
}

func (o *OpenClawAdapter) AnnounceExtra() map[string]any {
	o.mu.Lock()
	defer o.mu.Unlock()
	return map[string]any{"openclaw_ok": o.ok, "openclaw_cmd": o.cmdPath}
}

func (o *OpenClawAdapter) HeartbeatExtra() map[string]any {
	o.mu.Lock()
	defer o.mu.Unlock()
	return map[string]any{"openclaw_ok": o.ok}
}

func (o *OpenClawAdapter) StateExtra() map[string]any {
	o.mu.Lock()
	defer o.mu.Unlock()
	return map[string]any{"openclaw_cmd": o.cmdPath}
}

// parseOpenClawEnvelope 解析 `agent exec --json` 的稳定 envelope。
// 正常形态：{ok,status,final,payloads[],usage{},sessionId,model}
// 失败形态：ok=false + error{message,kind}
// stdout 前面可能混有日志行，因此保留整段与逐行两种候选，从后往前取第一个能解析的。
func parseOpenClawEnvelope(raw string) (final, sessionID string, isError bool, errText string) {
	type ocErr struct {
		Message string `json:"message"`
		Kind    string `json:"kind"`
	}
	type ocEnv struct {
		OK        *bool           `json:"ok"`
		Status    string          `json:"status"`
		Final     string          `json:"final"`
		SessionID string          `json:"sessionId"`
		Error     json.RawMessage `json:"error"`
	}

	cands := make([]string, 0, 8)
	if t := strings.TrimSpace(raw); strings.HasPrefix(t, "{") {
		cands = append(cands, t)
	}
	for _, line := range strings.Split(raw, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "{") {
			cands = append(cands, line)
		}
	}

	var env ocEnv
	found := false
	for i := len(cands) - 1; i >= 0; i-- {
		var probe ocEnv
		if json.Unmarshal([]byte(cands[i]), &probe) != nil {
			continue
		}
		if probe.OK == nil && probe.Status == "" && probe.Final == "" && len(probe.Error) == 0 {
			continue
		}
		env, found = probe, true
		break
	}
	if !found {
		return "", "", true, "unrecognized openclaw output"
	}

	if len(env.Error) > 0 {
		var e ocErr
		if json.Unmarshal(env.Error, &e) == nil && e.Message != "" {
			errText = e.Message
			if e.Kind != "" {
				errText = e.Kind + ": " + errText
			}
		} else {
			var s string
			if json.Unmarshal(env.Error, &s) == nil && s != "" {
				errText = s
			}
		}
	}
	isError = errText != "" || (env.OK != nil && !*env.OK) || (env.Status != "" && !strings.EqualFold(env.Status, "ok"))
	return env.Final, env.SessionID, isError, errText
}

func (o *OpenClawAdapter) Run(ctx context.Context, prompt string, _ map[string]any, _ PreparedInputs) TaskResult {
	started := time.Now()
	exe, prefix, err := o.command()
	if err != nil {
		return TaskResult{OK: false, Status: "failed", Error: "openclaw_cli_missing",
			Detail: err.Error(), ElapsedS: round2(time.Since(started).Seconds())}
	}
	cwd := o.mustWorkDir()

	// prompt 落临时文件：绕开 cmd.exe 的 argv 上限与二次引号解析。
	pf, err := os.CreateTemp("", "bridgeoc-*.txt")
	if err != nil {
		return TaskResult{OK: false, Status: "failed", Error: "openclaw_error",
			Detail: "create prompt file: " + err.Error(), ElapsedS: round2(time.Since(started).Seconds())}
	}
	promptPath := pf.Name()
	defer os.Remove(promptPath)
	if _, err = pf.WriteString(prompt); err != nil {
		pf.Close()
		return TaskResult{OK: false, Status: "failed", Error: "openclaw_error",
			Detail: "write prompt file: " + err.Error(), ElapsedS: round2(time.Since(started).Seconds())}
	}
	pf.Close()

	timeout := o.cfg.OpenClaw.TimeoutS
	if timeout <= 0 {
		timeout = 660
	}
	agentTimeout := o.cfg.OpenClaw.AgentTimeoutS
	if agentTimeout <= 0 {
		agentTimeout = int(timeout) - 30
		if agentTimeout < 60 {
			agentTimeout = 60
		}
	}

	args := append([]string{}, prefix...)
	args = append(args, "agent", "exec", "--json", "--cwd", cwd, "--message-file", promptPath)
	if agentTimeout > 0 {
		args = append(args, "--timeout", fmt.Sprintf("%d", agentTimeout))
	}
	if o.cfg.OpenClaw.Local {
		args = append(args, "--local")
	}
	if m := strings.TrimSpace(o.cfg.OpenClaw.Model); m != "" {
		args = append(args, "--model", m)
		for _, fb := range o.cfg.OpenClaw.Fallback {
			if strings.TrimSpace(fb) != "" {
				args = append(args, "--fallback", fb)
			}
		}
	}
	if t := strings.TrimSpace(o.cfg.OpenClaw.Thinking); t != "" {
		args = append(args, "--thinking", t)
	}
	if cm := strings.TrimSpace(o.cfg.OpenClaw.CodeMode); cm != "" {
		args = append(args, "--code-mode", cm)
	}
	if cf := strings.TrimSpace(o.cfg.OpenClaw.ConfigFile); cf != "" {
		args = append(args, "--config", cf)
	}
	// Windows 上 openclaw 结束时会 unlink 临时 state 的 openclaw.sqlite，
	// 此时句柄常未释放 → EBUSY，整轮被标成 error、final 被清空（模型其实已答完）。
	// 传 --state-dir 让它跳过删除，是最稳的绕法。
	stateDir := strings.TrimSpace(o.cfg.OpenClaw.StateDir)
	if stateDir == "" && boolOr(o.cfg.OpenClaw.StateDirAuto, true) {
		id := sanitizeToken(o.cfg.AgentID)
		if id == "" {
			id = "default"
		}
		// 放系统 temp：既不被产物扫描，也不会因安装目录只读而失败。
		stateDir = filepath.Join(os.TempDir(), "bridgego-oc-state_"+id)
	}
	if stateDir != "" {
		if err := os.MkdirAll(stateDir, 0o755); err == nil {
			args = append(args, "--state-dir", stateDir)
		} else {
			o.log.Printf("openclaw state dir unavailable: %v", err)
		}
	}
	if o.cfg.OpenClaw.Isolated {
		args = append(args, "--isolated")
	}
	if o.cfg.OpenClaw.AuthEnvOnly != nil {
		if *o.cfg.OpenClaw.AuthEnvOnly {
			args = append(args, "--auth-env-only")
		} else {
			args = append(args, "--no-auth-env-only")
		}
	}
	args = append(args, o.cfg.OpenClaw.ExtraArgs...)

	res := runProcess(ctx, exe, args, cwd, withExecutableDir(o.envList(), exe, prefix), "",
		time.Duration(timeout*float64(time.Second)))

	final, sid, isErr, errText := parseOpenClawEnvelope(res.Stdout)
	if max := o.cfg.OpenClaw.MaxOutput; max > 0 && len(final) > max {
		final = truncate(final, max)
	}
	elapsed := round2(time.Since(started).Seconds())
	blob := strings.TrimSpace(res.Stderr + "\n" + res.Stdout)

	if res.TimedOut {
		return TaskResult{OK: false, Text: final, Status: "failed", Error: "openclaw_timeout",
			Detail:    fmt.Sprintf("openclaw agent exec exceeded %.0fs", timeout),
			SessionID: sid, ElapsedS: elapsed}
	}
	if isErr && isCleanupBusy(errText) {
		// 已经踩过两次：模型答完了，只是退出前删临时 state 的 sqlite 失败。
		// 典型诱因是把 state_dir_auto 关掉，让 openclaw 回退到自家临时目录。
		return TaskResult{OK: false, Text: final, Status: "failed", Error: "openclaw_cleanup_ebusy",
			Detail: "openclaw 退出时清理临时 state 的 sqlite 被锁（Windows 句柄未释放），" +
				"模型通常已经答完但 final 被清空。修法：把 openclaw.state_dir_auto 设为 true" +
				"（默认即 true），或显式指定可写且持久的 openclaw.state_dir。",
			SessionID: sid, ElapsedS: elapsed}
	}
	if isErr {
		detail := errText
		if detail == "" {
			detail = "openclaw exec failed"
		}
		if strings.TrimSpace(final) != "" {
			detail = "unrecognized output: " + truncate(blob, 400)
		}
		return TaskResult{OK: false, Text: final, Status: "failed", Error: "openclaw_error",
			Detail: truncate(detail, 500), SessionID: sid, ElapsedS: elapsed}
	}
	if res.Err != nil || res.ExitCode != 0 {
		return TaskResult{OK: false, Text: final, Status: "failed", Error: "openclaw_error",
			Detail: truncate(blob, 500), SessionID: sid, ElapsedS: elapsed}
	}
	if strings.TrimSpace(final) == "" {
		detail := "openclaw exec returned empty final"
		if blob != "" {
			detail += ": " + truncate(blob, 400)
		}
		return TaskResult{OK: false, Status: "failed", Error: "openclaw_error",
			Detail: detail, SessionID: sid, ElapsedS: elapsed}
	}
	return TaskResult{OK: true, Text: final, Status: "completed", SessionID: sid, ElapsedS: elapsed}
}

// sanitizeToken 把 agent id 之类的字符串收敛成可安全拼进目录名的字符集。
func sanitizeToken(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	return b.String()
}

// isCleanupBusy 识别 openclaw 收尾阶段 unlink 临时 state 失败的报错。
func isCleanupBusy(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "cleanup failed") && strings.Contains(l, "ebusy")
}
