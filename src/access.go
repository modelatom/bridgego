package main

// ACCESS-20261225：SSH / ZeroTier(ZT) / EasyTier(ET) / 夸克(QUARK) 四条通道的权限探测与上报。
//
// 权限模型（两层，缺一不可）：
//   1) enabled —— 配置开关 access.ssh/zt/et/quark（默认 true）。关掉后对应标签从
//      announce 的 caps 里去掉（见 accessGate），平台据此不再往本节点派该通道的任务；
//   2) ok —— 实测本机是否真的可用：
//        SSH   ：OpenSSH 客户端存在 或 22 端口在听（sshd 起来了，平台才能连进来）；
//        ZT    ：zerotier-cli/安装目录存在 或 9993 端口在听；
//        ET    ：easytier-core/easytier-cli 存在、easytier 服务在跑、或安装目录存在；
//        QUARK ：本地夸克网盘存在 + 平台节点权限（GET /plat/quark/projects）通过。
//
// 夸克口径与 mid_mcp 完全一致（QUARK-20261225）：
//   GET {quark.base_url}/plat/quark/projects
//   Authorization: Bearer <quark.node_token>      ← 节点身份，用 MCP 的 quark_enroll 获取
//   返回 {ok, projects:[...]}，projects 即本节点被授权的夸克项目（文件夹）。
//
// 探测结果按 access.refresh_s 缓存（默认 600s），announce/doctor 共用一份。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type accessFeature struct {
	Enabled bool           `json:"enabled"`
	Ok      bool           `json:"ok"`
	Detail  string         `json:"detail,omitempty"`
	Extra   map[string]any `json:"extra,omitempty"`
}

type accessCache struct {
	mu   sync.Mutex
	at   time.Time
	data map[string]any
}

var accessMem accessCache

func accessEnabled(p *bool) bool { return p == nil || *p }

// lookPathAny 依次找可执行文件，返回命中的完整路径。
func lookPathAny(names ...string) (string, bool) {
	for _, n := range names {
		if n == "" {
			continue
		}
		if p, err := exec.LookPath(n); err == nil && p != "" {
			return p, true
		}
	}
	return "", false
}

// dirExistsAny 返回第一个存在的目录。
func dirExistsAny(paths ...string) (string, bool) {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if st, err := os.Stat(filepath.Clean(p)); err == nil && st.IsDir() {
			return p, true
		}
	}
	return "", false
}

// portListening 探本机端口是否在听（比拉起命令快，且不受 PATH 影响）。
func portListening(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 400*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// winServiceState 查 Windows 服务状态（RUNNING/STOPPED/...）；非 Windows 或查不到返回 ""。
func winServiceState(name string) string {
	if runtime.GOOS != "windows" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sc", "query", name)
	cmd.SysProcAttr = hiddenProcAttr()
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "STATE") {
			parts := strings.Fields(line)
			if len(parts) >= 4 {
				return parts[len(parts)-1]
			}
		}
	}
	return ""
}

func probeSSH() accessFeature {
	exe, _ := lookPathAny("ssh", "ssh.exe")
	server := portListening(22)
	st := winServiceState("sshd")
	ok := server || st == "RUNNING"
	return accessFeature{Enabled: true, Ok: ok,
		Detail: fmt.Sprintf("client=%s server_listen_22=%v sshd_service=%s",
			firstNonEmpty(exe, "-"), server, firstNonEmpty(st, "-"))}
}

func probeZT() accessFeature {
	exe, _ := lookPathAny("zerotier-cli", "zerotier-cli.bat", "zerotier-cli.exe")
	dir, _ := dirExistsAny(
		`C:\ProgramData\ZeroTier\One`,
		`C:\Program Files (x86)\ZeroTier\One`,
		`C:\Program Files\ZeroTier\One`,
		"/var/lib/zerotier-one",
		"/Library/Application Support/ZeroTier/One",
	)
	listen := portListening(9993)
	st := winServiceState("ZeroTierOneService")
	if st == "" {
		st = winServiceState("ZeroTierOne")
	}
	ok := listen || st == "RUNNING" || (dir != "" && exe != "")
	return accessFeature{Enabled: true, Ok: ok,
		Detail: fmt.Sprintf("cli=%s dir=%s listen_9993=%v service=%s",
			firstNonEmpty(exe, "-"), firstNonEmpty(dir, "-"), listen, firstNonEmpty(st, "-"))}
}

func probeET() accessFeature {
	exe, _ := lookPathAny("easytier-cli", "easytier-cli.exe", "easytier-core", "easytier-core.exe",
		"easytier-gateway", "easytier-gateway.exe")
	// ET-20261225：GUI 版按用户装在 %LOCALAPPDATA%\easytier-gui（实测本机就是这种），
	//   服务版在 C:\easytier（节点的常见装法）。
	etDirs := []string{
		`C:\easytier`,
		`C:\Program Files\EasyTier`,
		`C:\Program Files (x86)\EasyTier`,
		"/opt/easytier",
		"/usr/local/easytier",
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		etDirs = append(etDirs, filepath.Join(la, "easytier-gui"))
	}
	dir, _ := dirExistsAny(etDirs...)
	st := winServiceState("easytier")
	ok := st == "RUNNING" || exe != "" || dir != ""
	return accessFeature{Enabled: true, Ok: ok,
		Detail: fmt.Sprintf("exe=%s dir=%s service=%s",
			firstNonEmpty(exe, "-"), firstNonEmpty(dir, "-"), firstNonEmpty(st, "-"))}
}

// probeQuark 夸克权限：本地网盘 + 平台节点授权（mid_mcp 同口径）。
func probeQuark(cfg *Config) accessFeature {
	if cfg == nil || !accessEnabled(cfg.Quark.Enabled) {
		return accessFeature{Enabled: false, Ok: false, Detail: "disabled_by_config"}
	}
	_, hasDrive := dirExistsAny(
		`C:\Program Files (x86)\quark-cloud-drive`,
		`C:\Program Files\quark-cloud-drive`,
		`D:\Program Files (x86)\quark-cloud-drive`,
		`D:\Program Files\quark-cloud-drive`,
		"/opt/quark-cloud-drive",
	)
	tok := strings.TrimSpace(cfg.Quark.NodeToken)
	if tok == "" {
		return accessFeature{Enabled: true, Ok: false,
			Detail: fmt.Sprintf("本地网盘=%v；缺少 quark.node_token（用 mid_mcp 的 quark_enroll 获取后写入配置）", hasDrive)}
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.Quark.BaseURL), "/")
	if base == "" {
		base = defaultQuarkBaseURL
	}
	timeout := time.Duration(cfg.Quark.TimeoutS * float64(time.Second))
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	req, err := http.NewRequest(http.MethodGet, base+"/plat/quark/projects", nil)
	if err != nil {
		return accessFeature{Enabled: true, Ok: false, Detail: "bad quark base_url: " + err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	cli := &http.Client{Timeout: timeout,
		Transport: &http.Transport{TLSClientConfig: apiTLS(base)}}
	resp, err := cli.Do(req)
	if err != nil {
		return accessFeature{Enabled: true, Ok: false,
			Detail: fmt.Sprintf("本地网盘=%v；平台探测失败: %s", hasDrive, errShort(err))}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		return accessFeature{Enabled: true, Ok: false,
			Detail: fmt.Sprintf("本地网盘=%v；平台 HTTP %d: %s", hasDrive, resp.StatusCode, bytesShort(raw, 160))}
	}
	var out struct {
		OK       bool `json:"ok"`
		Projects []struct {
			ProjectKey string `json:"project_key"`
			FolderPath string `json:"folder_path"`
		} `json:"projects"`
	}
	if json.Unmarshal(raw, &out) != nil || !out.OK {
		return accessFeature{Enabled: true, Ok: false,
			Detail: fmt.Sprintf("本地网盘=%v；平台响应无法解析: %s", hasDrive, bytesShort(raw, 160))}
	}
	return accessFeature{
		Enabled: true, Ok: true,
		Detail: fmt.Sprintf("本地网盘=%v；平台授权项目 %d 个", hasDrive, len(out.Projects)),
		Extra:  map[string]any{"projects": len(out.Projects), "base_url": base},
	}
}

func errShort(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

func bytesShort(b []byte, n int) string {
	s := strings.TrimSpace(string(b))
	if len(s) > n {
		s = s[:n]
	}
	return s
}

// AccessSnapshot 返回四条通道的权限快照（按 access.refresh_s 缓存）。
// force=true 跳过缓存（--doctor 用）。
func AccessSnapshot(cfg *Config, force bool) map[string]any {
	ttl := 600 * time.Second
	if cfg != nil && cfg.Access.RefreshS > 0 {
		ttl = time.Duration(cfg.Access.RefreshS * float64(time.Second))
	}
	accessMem.mu.Lock()
	defer accessMem.mu.Unlock()
	if !force && accessMem.data != nil && !accessMem.at.IsZero() && time.Since(accessMem.at) < ttl {
		return accessMem.data
	}
	var sshF, ztF, etF accessFeature
	if cfg != nil {
		sshF = gateFeature(accessEnabled(cfg.Access.SSH), probeSSH())
		ztF = gateFeature(accessEnabled(cfg.Access.ZT), probeZT())
		etF = gateFeature(accessEnabled(cfg.Access.ET), probeET())
	} else {
		sshF, ztF, etF = probeSSH(), probeZT(), probeET()
	}
	qF := probeQuark(cfg)
	snap := map[string]any{
		"ssh":        sshF,
		"zt":         ztF,
		"et":         etF,
		"quark":      qF,
		"checked_at": time.Now().Unix(),
	}
	accessMem.at = time.Now()
	accessMem.data = snap
	return snap
}

// gateFeature 把配置开关落到探测结果上：关掉 → enabled=false, ok=false。
func gateFeature(enabled bool, f accessFeature) accessFeature {
	f.Enabled = enabled
	if !enabled {
		f.Ok = false
		if !strings.Contains(f.Detail, "disabled_by_config") {
			f.Detail = "disabled_by_config" + firstNonEmpty("; "+f.Detail, "")
		}
	}
	return f
}

// accessGate 按配置开关把被禁用的通道能力标签从 caps 里去掉。
// 只读配置、不做网络探测（announce 的 hostCaps 路径不能被网络拖住）。
func accessGate(cfg *Config, caps []string) []string {
	if cfg == nil {
		return caps
	}
	off := map[string]bool{}
	if !accessEnabled(cfg.Access.SSH) {
		off["SSH"] = true
	}
	if !accessEnabled(cfg.Access.ZT) {
		off["ZT"] = true
	}
	if !accessEnabled(cfg.Access.ET) {
		off["ET"] = true
	}
	if !accessEnabled(cfg.Access.Quark) {
		off["QUARK"] = true
	}
	if len(off) == 0 {
		return caps
	}
	out := make([]string, 0, len(caps))
	for _, c := range caps {
		if off[c] {
			continue
		}
		out = append(out, c)
	}
	return out
}

// AccessSummary 给 heartbeat/state 用的紧凑摘要（只要 ok 布尔）。
func AccessSummary(snap map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"ssh", "zt", "et", "quark"} {
		if f, ok := snap[k].(accessFeature); ok {
			out[k] = f.Ok
		}
	}
	return out
}
