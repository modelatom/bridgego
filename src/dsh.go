package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const dshAdapterVersion = "0.2.2-rc.3"

var versionRe = regexp.MustCompile(`version=([0-9A-Za-z._-]+)`)

type DSHAdapter struct {
	cfg *Config
	log *Logger

	mu        sync.Mutex
	ok        bool
	detail    string
	version   string
	cmdPath   string
	cmdArgs   []string
	lastCheck time.Time
}

func NewDSHAdapter(cfg *Config, log *Logger) *DSHAdapter {
	return &DSHAdapter{cfg: cfg, log: log}
}

func (d *DSHAdapter) Key() string               { return "dsh" }
func (d *DSHAdapter) Version() string           { return dshAdapterVersion }
func (d *DSHAdapter) Software() []string        { return []string{"DEEPSEEK_HARNESS", "DSH"} }
func (d *DSHAdapter) UnavailableReason() string { return "dsh_unavailable" }
func (d *DSHAdapter) SupportsFiles() bool       { return true }

func (d *DSHAdapter) WorkDir(map[string]any) (string, string) {
	if d.cfg.DSH.Cwd != "" {
		if st, err := os.Stat(d.cfg.DSH.Cwd); err == nil && st.IsDir() {
			return d.cfg.DSH.Cwd, ""
		}
	}
	return executableDir(), ""
}

func (d *DSHAdapter) Healthy(force bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !force && !d.lastCheck.IsZero() && time.Since(d.lastCheck) < 60*time.Second {
		return d.ok
	}
	ok, detail, ver, cmd, args := d.probeLocked()
	d.ok, d.detail, d.version, d.cmdPath, d.cmdArgs, d.lastCheck = ok, detail, ver, cmd, args, time.Now()
	if ok {
		d.log.Printf("dsh OK version=%s cmd=%s", firstNonEmpty(ver, "-"), cmd)
	} else {
		d.log.Printf("dsh DOWN %s", detail)
	}
	return ok
}

func (d *DSHAdapter) HealthDetail() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.detail
}

func (d *DSHAdapter) HealthVersion() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.version
}

func (d *DSHAdapter) AnnounceExtra() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return map[string]any{"dsh_version": d.version, "dsh_ok": d.ok, "dsh_cmd": d.cmdPath}
}

func (d *DSHAdapter) HeartbeatExtra() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return map[string]any{"dsh_version": d.version}
}

func (d *DSHAdapter) StateExtra() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return map[string]any{"dsh_cmd": d.cmdPath}
}

func (d *DSHAdapter) env() []string {
	out := []string{}
	if d.cfg.DSH.Home != "" {
		out = append(out, "DSH_HOME="+d.cfg.DSH.Home)
	}
	out = append(out, d.cfg.DSH.Env...)
	return out
}

func (d *DSHAdapter) candidates() []string {
	list := []string{}
	if strings.TrimSpace(d.cfg.DSH.Command) != "" {
		list = append(list, strings.TrimSpace(d.cfg.DSH.Command))
	}
	list = append(list, "dsh", "dsh.cmd", "dsh.exe")
	roots := []string{}
	// 用公共根集合（环境变量 + PATH 派生 + 用户目录），换机器/换位置更稳。
	for _, v := range commonRoots() {
		roots = append(roots, v, filepath.Join(v, "Programs"))
	}
	for _, root := range roots {
		list = append(list,
			filepath.Join(root, "DSH", "resources", "runtime", "cli", "bin", "dsh.cmd"),
			filepath.Join(root, "DSH", "resources", "runtime", "cli", "bin", "dsh.exe"),
		)
	}
	if strings.TrimSpace(d.cfg.DSH.InstallDir) != "" {
		list = append(list,
			filepath.Join(d.cfg.DSH.InstallDir, "resources", "runtime", "cli", "bin", "dsh.cmd"),
			filepath.Join(d.cfg.DSH.InstallDir, "resources", "runtime", "cli", "bin", "dsh.exe"),
		)
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		list = append(list,
			filepath.Join(home, ".local", "bin", "dsh.exe"),
			filepath.Join(home, ".local", "bin", "dsh.cmd"),
			filepath.Join(home, "AppData", "Roaming", "npm", "dsh.cmd"),
			filepath.Join(home, ".npm-global", "dsh.cmd"),
		)
	}
	return dedupeStrings(list)
}

func (d *DSHAdapter) probeLocked() (bool, string, string, string, []string) {
	var tried []string
	for _, cand := range d.candidates() {
		resolved, argsPrefix, err := resolveExecutable(cand)
		if err != nil {
			tried = append(tried, cand+": "+err.Error())
			continue
		}
		args := append(append([]string{}, argsPrefix...), "--version")
		res := runProcess(context.Background(), resolved, args, d.mustWorkDir(),
			d.env(), "", 30*time.Second)
		txt := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
		if res.Err == nil {
			ver := ""
			if m := versionRe.FindStringSubmatch(txt); len(m) > 1 {
				ver = m[1]
			} else {
				ver = strings.TrimSpace(firstLine(txt))
			}
			return true, "", ver, resolved, argsPrefix
		}
		tried = append(tried, fmt.Sprintf("%s: %s", cand, firstNonEmpty(oneLine(txt, 120), "no output")))
	}
	return false, "dsh --doctor failed; tried " + strings.Join(tried, " | "), "", "", nil
}

func (d *DSHAdapter) Run(ctx context.Context, prompt string, _ map[string]any, _ PreparedInputs) TaskResult {
	started := time.Now()
	if !d.Healthy(true) {
		return TaskResult{OK: false, Status: "failed", Error: "dsh_unavailable",
			Detail: d.HealthDetail(), ElapsedS: round2(time.Since(started).Seconds())}
	}
	d.mu.Lock()
	cmd, prefix := d.cmdPath, d.cmdArgs
	d.mu.Unlock()
	if cmd == "" {
		return TaskResult{OK: false, Status: "failed", Error: "dsh_unavailable",
			Detail: "dsh command not resolved"}
	}

	args := append([]string{}, prefix...)
	profile := strings.TrimSpace(d.cfg.DSH.Profile)
	if profile == "" {
		profile = "headless"
	}
	if !containsArg(d.cfg.DSH.Args, "--profile") {
		args = append(args, "--profile", profile)
	}
	args = append(args, d.cfg.DSH.Args...)
	args = append(args, d.cfg.DSH.ExtraArgs...)
	args = append(args, prompt)
	timeout := d.cfg.DSH.TimeoutS
	res := runProcess(ctx, cmd, args, d.mustWorkDir(), d.env(), "", time.Duration(timeout*float64(time.Second)))

	text := strings.TrimSpace(res.Stdout)
	stderr := strings.TrimSpace(res.Stderr)
	if text == "" {
		text = stderr
	}
	status, errText, detail := "success", "", ""
	if res.TimedOut {
		status, errText, detail = "failed", "dsh_timeout", fmt.Sprintf("timeout after %.0fs", timeout)
	} else if res.Err != nil {
		status, errText = "failed", "dsh_failed"
		detail = strings.TrimSpace(firstNonEmpty(stderr, fmt.Sprintf("exit %d", res.ExitCode)))
	} else if text == "" {
		status, errText = "failed", "empty_result"
	}
	extra := map[string]any{
		"exit_code": res.ExitCode, "cwd": d.mustWorkDir(),
		"truncated": len(text) >= 200000,
	}
	if stderr != "" && errText != "" {
		extra["stderr_tail"] = truncate(stderr, 4000)
	}
	return TaskResult{
		OK: errText == "", Text: text, Status: status, Error: errText,
		Detail: detail, Extra: extra, ElapsedS: round2(time.Since(started).Seconds()),
	}
}

func (d *DSHAdapter) mustWorkDir() string {
	p, _ := d.WorkDir(nil)
	return p
}

func resolveExecutable(cand string) (string, []string, error) {
	if strings.ContainsAny(cand, `/\`) {
		if _, err := os.Stat(cand); err != nil {
			return "", nil, err
		}
		if strings.EqualFold(filepath.Ext(cand), ".cmd") || strings.EqualFold(filepath.Ext(cand), ".bat") {
			return "cmd.exe", []string{"/c", "call", cand}, nil
		}
		return cand, nil, nil
	}
	p, err := exec.LookPath(cand)
	if err != nil {
		return "", nil, err
	}
	if strings.EqualFold(filepath.Ext(p), ".cmd") || strings.EqualFold(filepath.Ext(p), ".bat") {
		return "cmd.exe", []string{"/c", "call", p}, nil
	}
	return p, nil, nil
}

func containsArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[strings.ToLower(s)] {
			continue
		}
		seen[strings.ToLower(s)] = true
		out = append(out, s)
	}
	return out
}
