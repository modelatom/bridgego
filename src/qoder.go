package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// QoderAdapter 把 Qoder CN 接入任务通道。
//
// 与 codex 的三个关键差异（实测得出，改动前请先看本节）：
//
//  1. Qoder CN 没有独立 CLI 可执行文件。CLI 本体是 IDE 内置的
//     qoder-worker-runtime.obf.mjs（build 里 productName=qoderclicn），
//     必须用 ELECTRON_RUN_AS_NODE=1 让 IDE 主程序当 Node 跑它：
//     `"Qoder CN.exe" <worker.mjs> ...`。所以 exe 是 IDE 主程序，worker 走 prefix。
//  2. 单次非交互调用是 `-p <prompt>`，事件流用 `--output-format stream-json`，
//     结构等同 Claude Code SDK：system/init → assistant → result。
//     最终答案取最后一条 type=result 的 result 字段，缺失时回退最后一条 assistant 文本。
//  3. 登录态与 IDE 账号不同源，`status` 子命令会打印 "Account: Not logged in"，
//     必须单独执行一次 `qoderclicn login`（浏览器设备码）。Health 用 status 判定。
const (
	// 两种已知的 worker 包名：老版 qoder-cn-agent-sdk、新版 qoder-agent-sdk。
	// 任意一个存在即认为该安装完整（执行时按实际存在的那个选用）。
	qoderWorkerRelCN = `resources/app.asar.unpacked/node_modules/@qoder-ai/qoder-cn-agent-sdk/dist/_worker/qoder-worker-runtime.obf.mjs`
	qoderWorkerRel   = `resources/app.asar.unpacked/node_modules/@qoder-ai/qoder-agent-sdk/dist/_worker/qoder-worker-runtime.obf.mjs`
	qoderWorkerName  = "qoder-worker-runtime.obf.mjs"
)

// qoderExeNames 是所有已知的主程序文件名（含中英文版）。
var qoderExeNames = []string{"Qoder CN.exe", "Qoder.exe", "qoder-cn.exe", "qoder.exe"}

// qoderFindWorker 返回 exe 同级目录下实际存在的 worker 路径；两个包名都试。
// 另外兼容配置里显式给的 worker（相对 exe 目录或绝对路径）。
func qoderFindWorker(exeDir, explicit string) (string, bool) {
	if strings.TrimSpace(explicit) != "" {
		w := strings.TrimSpace(explicit)
		if !filepath.IsAbs(w) {
			w = filepath.Join(exeDir, w)
		}
		if st, err := os.Stat(w); err == nil && !st.IsDir() {
			return w, true
		}
		return "", false
	}
	for _, rel := range []string{qoderWorkerRel, qoderWorkerRelCN} {
		w := filepath.Join(exeDir, rel)
		if st, err := os.Stat(w); err == nil && !st.IsDir() {
			return w, true
		}
	}
	return "", false
}

// qoderRoots 返回需要扫描的安装根目录。全部来自环境变量，换机器/换盘符都能跟随。
func qoderRoots() []string {
	envs := []string{
		"LOCALAPPDATA", "PROGRAMFILES", "PROGRAMFILES(X86)", "APPDATA", "USERPROFILE",
	}
	seen := map[string]bool{}
	var roots []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		k := strings.ToLower(filepath.Clean(p))
		if seen[k] {
			return
		}
		seen[k] = true
		roots = append(roots, p)
	}
	for _, k := range envs {
		add(os.Getenv(k))
	}
	if home, err := os.UserHomeDir(); err == nil {
		add(home)
	}
	// 在根目录下找 Qoder 安装文件夹（Qoder / Qoder CN 两种命名）。
	var out []string
	for _, root := range roots {
		out = append(out,
			filepath.Join(root, "Programs", "Qoder"),
			filepath.Join(root, "Programs", "Qoder CN"),
			filepath.Join(root, "Qoder"),
			filepath.Join(root, "Qoder CN"),
		)
	}
	// PATH 上若有 qoder.exe，其所在目录的上一级也纳入（npm/自定义安装）。
	if p, err := exec.LookPath("qoder.exe"); err == nil {
		out = append(out, filepath.Dir(filepath.Dir(p)), filepath.Dir(p))
	}
	return out
}

// qoderCandidateDirs 展开一个安装根：根本身 + .qoder-versions/<ver>/ 各版本子目录。
// 版本目录按名字倒序（新版本优先）。
func qoderCandidateDirs(root string) []string {
	dirs := []string{root}
	verRoot := filepath.Join(root, ".qoder-versions")
	if ents, err := os.ReadDir(verRoot); err == nil {
		var vers []string
		for _, e := range ents {
			if e.IsDir() {
				vers = append(vers, e.Name())
			}
		}
		sort.Sort(sort.Reverse(sort.StringSlice(vers)))
		for _, v := range vers {
			dirs = append(dirs, filepath.Join(verRoot, v))
		}
	}
	return dirs
}

// discoverQoder 自动发现一个"完整可用"的 Qoder 安装：
// 必须同时具备主程序 exe 与同级 worker runtime，避免选到升级后残缺的版本目录。
func discoverQoder(explicitWorker string) (exe, worker string, err error) {
	for _, root := range qoderRoots() {
		for _, dir := range qoderCandidateDirs(root) {
			for _, name := range qoderExeNames {
				cand := filepath.Join(dir, name)
				st, e := os.Stat(cand)
				if e != nil || st.IsDir() {
					continue
				}
				w, ok := qoderFindWorker(dir, explicitWorker)
				if !ok {
					continue // exe 在但 worker 缺失：残缺安装，跳过
				}
				return cand, w, nil
			}
		}
	}
	return "", "", fmt.Errorf("qoder not found: 未在任何常见安装位置找到带 worker 的完整 Qoder（可在 config 里设置 qoder.command / qoder.worker）")
}

type QoderAdapter struct {
	cfg *Config
	log *Logger

	mu        sync.Mutex
	ok        bool
	detail    string
	cmdPath   string
	lastCheck time.Time
}

func NewQoderAdapter(cfg *Config, log *Logger) *QoderAdapter {
	return &QoderAdapter{cfg: cfg, log: log}
}

func (q *QoderAdapter) Key() string               { return "qoder" }
func (q *QoderAdapter) Version() string           { return "qoderclicn" }
func (q *QoderAdapter) Software() []string        { return []string{"QODER", "QODER_CN"} }
func (q *QoderAdapter) UnavailableReason() string { return "qoder_unavailable" }
func (q *QoderAdapter) SupportsFiles() bool       { return true }

func (q *QoderAdapter) WorkDir(map[string]any) (string, string) {
	base := executableDir()
	if strings.TrimSpace(q.cfg.Qoder.Cwd) != "" {
		d := resolveAdapterWorkDir(base, q.cfg.Qoder.Cwd)
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return d, ""
		}
	}
	return base, ""
}

func (q *QoderAdapter) mustWorkDir() string {
	d, _ := q.WorkDir(nil)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return executableDir()
	}
	return d
}

// command 返回 (IDE 主程序, prefix)。prefix = [worker.mjs]，后面由调用方继续追加参数。
// 修复(自动发现)：command 留空时不再用写死路径，而是扫描常见安装位置，
// 且只接受"exe + 同级 worker runtime"都齐全的安装，避免升级后残缺目录导致 ICU/snapshot 错误。
func (q *QoderAdapter) command() (string, []string, error) {
	raw := strings.TrimSpace(q.cfg.Qoder.Command)
	explicitWorker := strings.TrimSpace(q.cfg.Qoder.Worker)

	var exe, worker string
	if raw != "" {
		// 显式配置仍优先（可能是用户特意指定的版本）。
		exe = raw
		if st, err := os.Stat(raw); err == nil && st.IsDir() {
			found := ""
			for _, name := range qoderExeNames {
				cand := filepath.Join(raw, name)
				if cs, err := os.Stat(cand); err == nil && !cs.IsDir() {
					found = cand
					break
				}
			}
			if found == "" {
				return "", nil, fmt.Errorf("qoder.command directory has no Qoder executable: %s", raw)
			}
			exe = found
		}
		resolved, _, err := resolveExecutable(exe)
		if err != nil {
			return "", nil, err
		}
		exe = resolved
		var ok bool
		worker, ok = qoderFindWorker(filepath.Dir(exe), explicitWorker)
		if !ok {
			return "", nil, fmt.Errorf("qoder worker runtime not found near %s（可设置 qoder.worker，或留空自动发现完整安装）", exe)
		}
	} else {
		// 未配置：自动发现完整安装。
		var err error
		exe, worker, err = discoverQoder(explicitWorker)
		if err != nil {
			return "", nil, err
		}
		resolved, _, err := resolveExecutable(exe)
		if err != nil {
			return "", nil, err
		}
		exe = resolved
	}
	return exe, []string{worker}, nil
}

func (q *QoderAdapter) envList() []string {
	env := make([]string, 0, len(q.cfg.Qoder.Env)+1)
	if boolOr(q.cfg.Qoder.RunAsNode, true) {
		// 关键：不加这个变量，Electron 会当成 IDE 再起一个实例而不是跑 Node 脚本。
		env = append(env, "ELECTRON_RUN_AS_NODE=1")
	}
	for k, v := range q.cfg.Qoder.Env {
		env = append(env, k+"="+v)
	}
	return env
}

func (q *QoderAdapter) Healthy(force bool) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !force && !q.lastCheck.IsZero() && time.Since(q.lastCheck) < 120*time.Second {
		return q.ok
	}
	ok, detail, cmd := q.probeLocked()
	q.ok, q.detail, q.cmdPath, q.lastCheck = ok, detail, cmd, time.Now()
	if ok {
		q.log.Printf("qoder OK cmd=%s", cmd)
	} else {
		q.log.Printf("qoder DOWN %s", detail)
	}
	return ok
}

// probeLocked 用 `status` 探活：它同时证明 worker 能跑、账号已登录。
// 单次耗时约 2s（Electron 启动开销），因此 Healthy 结果缓存 120s。
func (q *QoderAdapter) probeLocked() (bool, string, string) {
	exe, prefix, err := q.command()
	if err != nil {
		return false, err.Error(), ""
	}
	cmdText := exe + " " + strings.Join(prefix, " ")
	if q.cfg.Qoder.SkipLoginCheck {
		return true, "", cmdText
	}
	timeout := q.cfg.Qoder.LoginCheckTimeoutS
	if timeout <= 0 {
		timeout = 30
	}
	res := runProcess(context.Background(), exe, append(append([]string{}, prefix...), "status"),
		executableDir(), withExecutableDir(q.envList(), exe, prefix), "", time.Duration(timeout*float64(time.Second)))
	blob := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
	if res.TimedOut {
		return false, "qoderclicn status timeout", cmdText
	}
	if res.Err != nil || res.ExitCode != 0 {
		if blob == "" {
			blob = "run `qoderclicn login` on this machine"
		}
		return false, truncate(blob, 400), cmdText
	}
	if strings.Contains(strings.ToLower(blob), "not logged in") {
		return false, "qoderclicn not logged in; run login once on this machine", cmdText
	}
	return true, "", cmdText
}

func (q *QoderAdapter) HealthDetail() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.detail
}

func (q *QoderAdapter) HealthVersion() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.ok {
		return "qoderclicn"
	}
	return ""
}

func (q *QoderAdapter) AnnounceExtra() map[string]any {
	q.mu.Lock()
	defer q.mu.Unlock()
	return map[string]any{"qoder_ok": q.ok, "qoder_cmd": q.cmdPath}
}

func (q *QoderAdapter) HeartbeatExtra() map[string]any {
	q.mu.Lock()
	defer q.mu.Unlock()
	return map[string]any{"qoder_ok": q.ok}
}

func (q *QoderAdapter) StateExtra() map[string]any {
	q.mu.Lock()
	defer q.mu.Unlock()
	return map[string]any{"qoder_cmd": q.cmdPath}
}

// parseQoderStream 解析 stream-json 事件流，返回 (最终文本, session_id, is_error, subtype)。
func parseQoderStream(raw string) (string, string, bool, string) {
	text, assistant, sessionID, subtype := "", "", "", ""
	isError := false
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		if sid := asString(obj["session_id"]); sid != "" {
			sessionID = sid
		}
		switch asString(obj["type"]) {
		case "assistant":
			msg, ok := obj["message"].(map[string]any)
			if !ok {
				continue
			}
			items, ok := msg["content"].([]any)
			if !ok {
				continue
			}
			for _, it := range items {
				im, ok := it.(map[string]any)
				if !ok || asString(im["type"]) != "text" {
					continue
				}
				if t := asString(im["text"]); strings.TrimSpace(t) != "" {
					assistant = t
				}
			}
		case "result":
			subtype = asString(obj["subtype"])
			if b, ok := obj["is_error"].(bool); ok {
				isError = b
			}
			if t := asString(obj["result"]); strings.TrimSpace(t) != "" {
				text = t
			}
		}
	}
	if strings.TrimSpace(text) == "" {
		text = assistant
	}
	return text, sessionID, isError, subtype
}

func (q *QoderAdapter) Run(ctx context.Context, prompt string, _ map[string]any, _ PreparedInputs) TaskResult {
	started := time.Now()
	exe, prefix, err := q.command()
	if err != nil {
		return TaskResult{OK: false, Status: "failed", Error: "qoder_cli_missing",
			Detail: err.Error(), ElapsedS: round2(time.Since(started).Seconds())}
	}
	cwd := q.mustWorkDir()

	format := strings.TrimSpace(q.cfg.Qoder.OutputFormat)
	if format == "" {
		format = "stream-json"
	}

	// 选项全部前置，query 永远紧跟在 -p 之后：prompt 里可能含以 "-" 开头的内容，
	// 放在选项中间会被 commander 当成未知选项。
	args := append([]string{}, prefix...)
	args = append(args, "--output-format", format)
	if pm := strings.TrimSpace(q.cfg.Qoder.PermissionMode); pm != "" {
		args = append(args, "--permission-mode", pm)
	}
	if m := strings.TrimSpace(q.cfg.Qoder.Model); m != "" {
		args = append(args, "-m", m)
	}
	if a := strings.TrimSpace(q.cfg.Qoder.Agent); a != "" {
		args = append(args, "--agent", a)
	}
	if s := strings.TrimSpace(q.cfg.Qoder.OutputStyle); s != "" {
		args = append(args, "--output-style", s)
	}
	if sid := strings.TrimSpace(q.cfg.Qoder.SessionID); sid != "" {
		args = append(args, "--session-id", sid)
	}
	if r := strings.TrimSpace(q.cfg.Qoder.Resume); r != "" {
		args = append(args, "-r", r)
	} else if q.cfg.Qoder.Continue {
		args = append(args, "-c")
	}
	for _, d := range q.cfg.Qoder.AddDirs {
		if strings.TrimSpace(d) != "" {
			args = append(args, "--add-dir", d)
		}
	}
	if boolOr(q.cfg.Qoder.NoPersistence, true) {
		// 与 codex --ephemeral 对齐：任务之间不串会话，避免互相污染上下文。
		args = append(args, "--no-session-persistence")
	}
	if cwd != "" {
		args = append(args, "-w", cwd)
	}
	args = append(args, q.cfg.Qoder.ExtraArgs...)
	args = append(args, "-p", prompt)

	timeout := q.cfg.Qoder.TimeoutS
	if timeout <= 0 {
		timeout = 900
	}
	res := runProcess(ctx, exe, args, cwd, withExecutableDir(q.envList(), exe, prefix), "",
		time.Duration(timeout*float64(time.Second)))

	text, sid, isErr, subtype := parseQoderStream(res.Stdout)
	if max := q.cfg.Qoder.MaxOutputChars; max > 0 && len(text) > max {
		text = truncate(text, max)
	}
	elapsed := round2(time.Since(started).Seconds())

	if res.TimedOut {
		return TaskResult{OK: false, Text: text, Status: "failed", Error: "qoder_timeout",
			Detail:    fmt.Sprintf("qoderclicn -p exceeded %.0fs", timeout),
			SessionID: sid, ElapsedS: elapsed}
	}
	blob := strings.TrimSpace(res.Stderr + "\n" + res.Stdout)
	if strings.Contains(strings.ToLower(blob), "not logged in") {
		return TaskResult{OK: false, Text: text, Status: "failed", Error: "qoder_not_logged_in",
			Detail: truncate(blob, 500), SessionID: sid, ElapsedS: elapsed}
	}
	if res.Err != nil || res.ExitCode != 0 {
		return TaskResult{OK: false, Text: text, Status: "failed", Error: "qoder_error",
			Detail: truncate(blob, 500), SessionID: sid, ElapsedS: elapsed}
	}
	if isErr {
		return TaskResult{OK: false, Text: text, Status: "failed", Error: "qoder_error",
			Detail:    "subtype=" + firstNonEmpty(subtype, "error") + ": " + truncate(blob, 400),
			SessionID: sid, ElapsedS: elapsed}
	}
	if strings.TrimSpace(text) == "" {
		detail := "qoderclicn -p returned no assistant message"
		if blob != "" {
			detail += ": " + truncate(blob, 500)
		}
		return TaskResult{OK: false, Text: "", Status: "failed", Error: "qoder_error",
			Detail: detail, SessionID: sid, ElapsedS: elapsed}
	}
	return TaskResult{OK: true, Text: text, Status: "completed",
		SessionID: sid, ElapsedS: elapsed}
}
