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
	"unicode"
)

type CodexAdapter struct {
	cfg *Config
	log *Logger

	mu        sync.Mutex
	ok        bool
	detail    string
	cmdPath   string
	cmdPrefix []string
	lastCheck time.Time
}

func NewCodexAdapter(cfg *Config, log *Logger) *CodexAdapter {
	return &CodexAdapter{cfg: cfg, log: log}
}

func (c *CodexAdapter) Key() string               { return "codex" }
func (c *CodexAdapter) Version() string           { return "codex-cli" }
func (c *CodexAdapter) Software() []string        { return []string{"CODEX", "OPENAI_CODEX"} }
func (c *CodexAdapter) UnavailableReason() string { return "codex_unavailable" }
func (c *CodexAdapter) SupportsFiles() bool       { return true }

func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

func resolveAdapterWorkDir(base, cwd string) string {
	if strings.TrimSpace(cwd) == "" {
		return base
	}
	if !filepath.IsAbs(cwd) {
		// 相对 cwd 必须相对 exe 目录，不能相对桥接进程的启动 cwd。
		// 否则进程从 C:\ 启动时会扫 C:\workspace，漏掉 exe\workspace 的产物。
		return filepath.Join(base, cwd)
	}
	return cwd
}

func (c *CodexAdapter) WorkDir(map[string]any) (string, string) {
	base := executableDir()
	if c.cfg.Codex.Cwd != "" {
		d := resolveAdapterWorkDir(base, c.cfg.Codex.Cwd)
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return d, ""
		}
	}
	return base, ""
}

func (c *CodexAdapter) mustWorkDir() string {
	d, _ := c.WorkDir(nil)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return executableDir()
	}
	return d
}

func splitCommandLine(s string) []string {
	var out []string
	var b strings.Builder
	var quote rune
	flush := func() {
		if b.Len() > 0 {
			out = append(out, b.String())
			b.Reset()
		}
	}
	for _, r := range s {
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				b.WriteRune(r)
			}
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			continue
		}
		if unicode.IsSpace(r) {
			flush()
			continue
		}
		b.WriteRune(r)
	}
	flush()
	return out
}

func (c *CodexAdapter) command() (string, []string, error) {
	raw := strings.TrimSpace(c.cfg.Codex.Command)
	if raw != "" {
		// A raw path may itself contain spaces and be unquoted.
		if st, err := os.Stat(raw); err == nil && !st.IsDir() {
			return resolveExecutable(raw)
		}
		// 允许直接指向安装目录：目录内找 codex 可执行文件。
		if st, err := os.Stat(raw); err == nil && st.IsDir() {
			for _, name := range []string{"codex.exe", "codex.cmd", "codex"} {
				cand := filepath.Join(raw, name)
				if cs, err := os.Stat(cand); err == nil && !cs.IsDir() {
					return resolveExecutable(cand)
				}
			}
			return "", nil, fmt.Errorf("codex.command directory has no codex executable: %s", raw)
		}
		parts := splitCommandLine(raw)
		if len(parts) == 0 {
			return "", nil, fmt.Errorf("codex.command is empty")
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
	// 自动发现：常见安装根 + PATH（换机器/换位置后仍能找到）。
	if p, ok := discoverCLI("", "codex.exe", "codex.cmd", "codex"); ok {
		return resolveExecutable(p)
	}
	// 原 PATH 遍历保留作兜底（discoverCLI 内部已含，但保留以防命名差异）。
	for _, name := range []string{"codex.exe", "codex.cmd", "codex"} {
		if p, err := exec.LookPath(name); err == nil {
			return resolveExecutable(p)
		}
	}
	for _, name := range []string{"npx.cmd", "npx"} {
		if p, err := exec.LookPath(name); err == nil {
			exe, prefix, err := resolveExecutable(p)
			if err != nil {
				return "", nil, err
			}
			return exe, append(prefix, "--yes", "@openai/codex"), nil
		}
	}
	return "", nil, fmt.Errorf("codex CLI not found; install @openai/codex or set codex.command")
}

func (c *CodexAdapter) envList() []string {
	env := make([]string, 0, len(c.cfg.Codex.Env)+1)
	for k, v := range c.cfg.Codex.Env {
		env = append(env, k+"="+v)
	}
	key := strings.TrimSpace(c.cfg.Codex.APIKey)
	if key == "" && c.cfg.Codex.APIKeyEnv != "" {
		key = strings.TrimSpace(os.Getenv(c.cfg.Codex.APIKeyEnv))
	}
	if key != "" {
		env = append(env, "OPENAI_API_KEY="+key)
	}
	return env
}

// withExecutableDir —— 把 codex 所在目录前置到 PATH。
// codex 会从同目录/ PATH 找 codex-code-mode-host.exe；只配 exe 绝对路径不够。
func withExecutableDir(env []string, exe string, prefix []string) []string {
	dir := filepath.Dir(exe)
	// .cmd/.bat 会经 cmd.exe /c call 启动，真正目录在 prefix 里。
	for _, a := range prefix {
		if strings.EqualFold(filepath.Ext(a), ".cmd") || strings.EqualFold(filepath.Ext(a), ".bat") {
			dir = filepath.Dir(a)
			break
		}
	}
	if dir == "" || dir == "." {
		return env
	}
	basePath := os.Getenv("PATH")
	for _, kv := range env {
		if j := strings.IndexByte(kv, '='); j > 0 && strings.EqualFold(kv[:j], "PATH") {
			basePath = kv[j+1:]
			break
		}
	}
	sep := string(os.PathListSeparator)
	return append(env, "PATH="+dir+sep+basePath)
}

// codexEnv —— codex 子进程的环境变量。
//
// NODE-PICK-20261124：不再只手把 codex 目录前置，而是**先挑一个版本合格的 node**
// （见 node.go），把它的目录排在 PATH 最前面，再接 codex 目录与原 PATH。
// 这样即便机器 PATH 里 Amesim/Simcenter 的 node v12 靠前，codex 也会命中合格版本，
// 不会出现 "SyntaxError: Cannot use import statement outside a module"。
// 挑不到合格 node 时退回原行为（只前置 codex 目录），并在 detail 里保留可观察性。
func (c *CodexAdapter) codexEnv(exe string, prefix []string) []string {
	env := c.envList()
	nodeDir, _, ok := pickModernNode(nodeMinMajor(c.cfg.Codex.NodeMinMajor), c.cfg.Codex.NodeDir)
	if !ok {
		return withExecutableDir(env, exe, prefix)
	}
	codexDir := filepath.Dir(exe)
	// .cmd/.bat 经 cmd.exe /c call 启动，真正目录在 prefix 里。
	for _, a := range prefix {
		ext := strings.ToLower(filepath.Ext(a))
		if ext == ".cmd" || ext == ".bat" {
			codexDir = filepath.Dir(a)
			break
		}
	}
	return pathWithPrefix(env, nodeDir, codexDir)
}

func (c *CodexAdapter) hasAPIKey() bool {
	if strings.TrimSpace(c.cfg.Codex.APIKey) != "" {
		return true
	}
	if c.cfg.Codex.APIKeyEnv != "" && strings.TrimSpace(os.Getenv(c.cfg.Codex.APIKeyEnv)) != "" {
		return true
	}
	return strings.TrimSpace(os.Getenv("OPENAI_API_KEY")) != "" || strings.TrimSpace(os.Getenv("CODEX_API_KEY")) != ""
}

func (c *CodexAdapter) Healthy(force bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !force && !c.lastCheck.IsZero() && time.Since(c.lastCheck) < 60*time.Second {
		return c.ok
	}
	ok, detail, cmd := c.probeLocked()
	c.ok, c.detail, c.cmdPath, c.lastCheck = ok, detail, cmd, time.Now()
	if ok {
		c.log.Printf("codex OK cmd=%s", cmd)
	} else {
		c.log.Printf("codex DOWN %s", detail)
	}
	return ok
}

func (c *CodexAdapter) probeLocked() (bool, string, string) {
	exe, prefix, err := c.command()
	if err != nil {
		return false, err.Error(), ""
	}
	cmdText := exe
	if len(prefix) > 0 {
		cmdText = exe + " " + strings.Join(prefix, " ")
	}
	if c.cfg.Codex.SkipLoginCheck || c.hasAPIKey() {
		return true, "", cmdText
	}
	timeout := c.cfg.Codex.LoginCheckTimeoutS
	if timeout <= 0 {
		timeout = 20
	}
	res := runProcess(context.Background(), exe, append(append([]string{}, prefix...), "login", "status"),
		executableDir(), c.codexEnv(exe, prefix), "", time.Duration(timeout*float64(time.Second)))
	blob := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
	if res.TimedOut {
		return false, "codex login status timeout", cmdText
	}
	if res.Err != nil || strings.Contains(strings.ToLower(blob), "not logged in") {
		if blob == "" {
			blob = "run `codex login` on this machine"
		}
		return false, truncate(blob, 400), cmdText
	}
	return true, "", cmdText
}

func (c *CodexAdapter) HealthDetail() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.detail
}

func (c *CodexAdapter) HealthVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ok {
		return "codex-cli"
	}
	return ""
}

// CODECAP-20261126：把**实际生效**的超时上报，派发方据此设预算。
// 用 int 而不是 float64：整数值的 float64 在签名侧会被 Python 口径写成 `600.0`
// 而线上 JSON 是 `600`，一旦签名实现没做 wire 归一化就会 HMAC 必不等（今天的事故）。
// 从类型上避开，比依赖下游修更稳。
func codexTimeoutSec(v float64) int {
	if v <= 0 {
		return 600
	}
	return int(v)
}

func codexLoginCheckTimeoutSec(v float64) int {
	if v <= 0 {
		return 20
	}
	return int(v)
}

func (c *CodexAdapter) AnnounceExtra() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]any{"codex_ok": c.ok, "codex_cmd": c.cmdPath}
	// CODECAP-20261126：超时实参上报（int）
	out["codex_timeout_s"] = codexTimeoutSec(c.cfg.Codex.TimeoutS)
	out["codex_login_check_timeout_s"] = codexLoginCheckTimeoutSec(c.cfg.Codex.LoginCheckTimeoutS)
	out["codex_skip_login_check"] = c.cfg.Codex.SkipLoginCheck
	// NODE-PICK-20261124：把最终选中的 node 一并上报，便于现场核对
	// （尤其排查"PATH 里低版本 node 抢先"这类环境问题）。
	if dir, ver, ok := pickModernNode(nodeMinMajor(c.cfg.Codex.NodeMinMajor), c.cfg.Codex.NodeDir); ok {
		out["node_dir"] = dir
		out["node_version"] = ver
	} else {
		out["node_dir"] = ""
		out["node_version"] = "not_found"
	}
	return out
}

func (c *CodexAdapter) HeartbeatExtra() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return map[string]any{
		"codex_ok":                    c.ok,
		"codex_timeout_s":             codexTimeoutSec(c.cfg.Codex.TimeoutS),
		"codex_login_check_timeout_s": codexLoginCheckTimeoutSec(c.cfg.Codex.LoginCheckTimeoutS),
	}
}

func (c *CodexAdapter) StateExtra() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return map[string]any{
		"codex_cmd":              c.cmdPath,
		"codex_timeout_s":        codexTimeoutSec(c.cfg.Codex.TimeoutS),
		"codex_skip_login_check": c.cfg.Codex.SkipLoginCheck,
	}
}

func extractCodexJSONL(text string) (string, string) {
	last, longest, sid := "", "", ""
	track := func(v string) {
		last = v
		if len(v) > len(longest) {
			longest = v
		}
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		for _, k := range []string{"thread_id", "session_id", "conversation_id"} {
			if v, ok := obj[k].(string); ok && v != "" {
				sid = v
				break
			}
		}
		if item, ok := obj["item"].(map[string]any); ok {
			typ, _ := item["type"].(string)
			if typ == "agent_message" || typ == "assistant_message" || typ == "message" {
				for _, k := range []string{"text", "message"} {
					if v, ok := item[k].(string); ok && strings.TrimSpace(v) != "" {
						track(v)
					}
				}
			}
		}
		typ, _ := obj["type"].(string)
		if typ == "agent_message" || typ == "assistant_message" {
			for _, k := range []string{"message", "text"} {
				if v, ok := obj[k].(string); ok && strings.TrimSpace(v) != "" {
					track(v)
				}
			}
		}
	}
	// FIX-BIGATTACH-20261126：超时被杀时 outFile 往往没写出，兜底取「最长」的
	// agent_message（最后一条常是半截话），别把已有结论丢掉。
	if len(longest) > len(last) {
		last = longest
	}
	return last, sid
}

func (c *CodexAdapter) Run(ctx context.Context, prompt string, _ map[string]any, prep PreparedInputs) TaskResult {
	started := time.Now()
	exe, prefix, err := c.command()
	if err != nil {
		return TaskResult{OK: false, Status: "failed", Error: "codex_cli_missing",
			Detail: err.Error(), ElapsedS: round2(time.Since(started).Seconds())}
	}
	cwd := c.mustWorkDir()
	outFile := filepath.Join(cwd, "codex-last-"+randHex(12)+".txt")
	args := append(append([]string{}, prefix...), "exec")
	if boolOr(c.cfg.Codex.SkipGitRepoCheck, true) {
		args = append(args, "--skip-git-repo-check")
	}
	if boolOr(c.cfg.Codex.Ephemeral, true) {
		args = append(args, "--ephemeral")
	}
	args = append(args, "--json", "-C", cwd, "-o", outFile)
	if c.cfg.Codex.Model != "" {
		args = append(args, "--model", c.cfg.Codex.Model)
	}
	if c.cfg.Codex.Sandbox != "" {
		args = append(args, "--sandbox", c.cfg.Codex.Sandbox)
	}
	args = append(args, c.cfg.Codex.ExtraArgs...)
	args = append(args, "-")

	// FIX-BIGATTACH-20261126：
	//  1) 超时按 prompt 字节动态放大（大附件读得慢），封顶 840s；
	//     默认值已在 config.go 提到 840，bridgeTaskTimeout=900s 仍是总兜底。
	//  2) 超时前 60s 留给"续跑"：主回合按 (timeout-60s) 跑，超时后用
	//     `codex exec resume --last` 注入"直接给最终结论"再要一次答案，
	//     避免整单只拿到半截输出就 codex_timeout。
	timeout := codexTimeoutSec(c.cfg.Codex.TimeoutS)
	// 输入体积 = prompt + 附件字节；每 64KB 给 60s 余量（大附件读得慢），封顶 840s。
	inBytes := len(prompt)
	for _, f := range prep.Files {
		if b, ok := f["bytes"].(float64); ok {
			inBytes += int(b)
		} else if b, ok := f["bytes"].(int); ok {
			inBytes += b
		}
	}
	if inBytes > 4096 {
		dyn := float64(timeout) + float64(inBytes/65536+1)*60
		if dyn > 840 {
			dyn = 840
		}
		if dyn > float64(timeout) {
			timeout = int(dyn)
		}
	}
	if timeout > 840 {
		timeout = 840
	}
	nudgeReserve := 60.0
	phase1 := float64(timeout) - nudgeReserve
	if phase1 < 90 {
		phase1 = float64(timeout)
		nudgeReserve = 0
	}
	res := runProcess(ctx, exe, args, cwd, c.codexEnv(exe, prefix), prompt, time.Duration(phase1*float64(time.Second)))
	text := ""
	if b, err := os.ReadFile(outFile); err == nil {
		text = strings.TrimSpace(string(b))
	}
	if text == "" {
		text, _ = extractCodexJSONL(res.Stdout)
	}
	_ = os.Remove(outFile)
	timedOut := res.TimedOut
	// 超时续跑：注入"直接给最终结论"（不带 --json/-o，stdout 即最终答复；
	// resume 继承会话的 cwd/sandbox/model，prompt 走位置参数，避开 32KB argv 限制）。
	if timedOut && nudgeReserve > 0 && ctx.Err() == nil {
		nudge := "Time is nearly up. Do NOT call any more tools and do NOT keep exploring. " +
			"Immediately give your final answer based on what you have found so far; " +
			"if you already produced files or results, reference them directly. " +
			"现在直接输出最终结论。"
		nargs := append(append([]string{}, prefix...), "exec", "resume", "--last", nudge)
		res2 := runProcess(ctx, exe, nargs, cwd, c.codexEnv(exe, prefix), "",
			time.Duration((nudgeReserve-5)*float64(time.Second)))
		if res2.Err == nil && res2.ExitCode == 0 {
			if final := strings.TrimSpace(res2.Stdout); final != "" {
				text = final
				timedOut = false
			}
		}
	}
	if timedOut {
		return TaskResult{OK: false, Text: text, Status: "failed", Error: "codex_timeout",
			Detail:   fmt.Sprintf("codex exec exceeded %ds (phase1=%.0fs)", timeout, phase1),
			ElapsedS: round2(time.Since(started).Seconds())}
	}
	if res.Err != nil || res.ExitCode != 0 {
		blob := strings.TrimSpace(res.Stderr + "\n" + res.Stdout)
		return TaskResult{OK: false, Text: text, Status: "failed", Error: "codex_error",
			Detail: truncate(blob, 500), ElapsedS: round2(time.Since(started).Seconds())}
	}
	if text == "" {
		blob := strings.TrimSpace(res.Stderr + "\n" + res.Stdout)
		detail := "codex exec returned no assistant message"
		if blob != "" {
			detail += ": " + truncate(blob, 500)
		}
		return TaskResult{OK: false, Text: "", Status: "failed", Error: "codex_error",
			Detail: detail, ElapsedS: round2(time.Since(started).Seconds())}
	}
	return TaskResult{OK: true, Text: text, Status: "completed",
		ElapsedS: round2(time.Since(started).Seconds())}
}
