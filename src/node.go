package main

// node.go —— NODE-PICK-20261124：主动挑选满足最低版本的 node，过滤低版本。
//
// 背景（真实事故）：
//
//	agent-19914（codex bridge）在有 Amesim/Simcenter 的机器上起不来，报
//	  codex.js:4  import { spawn } from "node:child_process";
//	             ^^^^^^  SyntaxError: Cannot use import statement outside a module
//	根因是 PATH 里第一个 node.exe 是
//	  D:\Program Files\Simcenter\2020.1\Amesim\win64\node.exe  → v12.13.1
//	而 @openai/codex 的 engines 要求 node>=16，v12 不支持 ESM。
//
// 设计原则：
//  1. **不信任 PATH 顺序**：工控软件（Amesim/Ansys/NXP…）会把自己目录塞进 PATH 前面，
//     它们的 node 往往停在 v12，对现代 Node CLI 不可用。
//  2. **主动探测版本**：候选目录里的 node.exe 实跑 `node --version`，按主版本号过滤，
//     在合格者里取最高的。
//  3. **结果缓存**：探测要起进程（每台机器几个，几十毫秒级），缓存 10 分钟，
//     失败也缓存，避免每个任务都重扫。
//  4. **只前置目录，不改全局**：选中的 node 目录只加进子进程 PATH 的最前面，
//     不动系统环境变量，也不影响 bridge 自身。
//  5. **显式配置优先**：config 的 codex.node_dir / 环境变量 CODEX_NODE_DIR 命中且版本合格时直接用它。

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// defaultNodeMinMajor —— codex 要求 node>=16；低于此版本的 node 一律跳过。
const defaultNodeMinMajor = 16

type nodePick struct {
	Dir     string
	Version string
	Major   int
	Checked time.Time
}

var (
	nodePickMu    sync.Mutex
	nodePickCache = map[string]nodePick{} // key: "<minMajor>|<explicitDir>"
	nodePickTTL   = 10 * time.Minute
)

// nodeMinMajor 解析最低主版本：显式配置 > 环境变量 > 默认 16。
func nodeMinMajor(cfgMajor int) int {
	if cfgMajor > 0 {
		return cfgMajor
	}
	if v := strings.TrimSpace(os.Getenv("CODEX_NODE_MIN_MAJOR")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return defaultNodeMinMajor
}

// parseNodeVersion 把 "v24.15.0" / "24.15.0\n" 解析成 (24, "24.15.0")。
func parseNodeVersion(s string) (int, string) {
	s = strings.TrimSpace(s)
	// 有些包装层会带前缀说明，取最后一行里形如 vX.Y.Z 的片段。
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "v")
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ".", 2)
		if maj, err := strconv.Atoi(parts[0]); err == nil {
			return maj, line
		}
	}
	return 0, ""
}

// nodeVersion 实跑 `node --version`，返回主版本与完整版本串。
func nodeVersion(exe string) (int, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	res := runProcess(ctx, exe, []string{"--version"}, filepath.Dir(exe), nil, "", 6*time.Second)
	if res.Err != nil || res.ExitCode != 0 {
		return 0, ""
	}
	return parseNodeVersion(res.Stdout + "\n" + res.Stderr)
}

// nodeCandidateDirs 返回按优先级排列的 node 安装目录候选。
func nodeCandidateDirs(explicitDir string) []string {
	seen := map[string]bool{}
	var dirs []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		// 去掉尾部引号/分隔符，避免 "C:\x\" 这种写法把 join 弄坏
		p = strings.Trim(p, "\"'")
		k := strings.ToLower(filepath.Clean(p))
		if seen[k] {
			return
		}
		seen[k] = true
		dirs = append(dirs, p)
	}

	// ① 显式指定（config / 环境变量），永远最先
	add(explicitDir)
	add(os.Getenv("CODEX_NODE_DIR"))

	if runtime.GOOS == "windows" {
		// ② 标准安装位置：官方 Node 安装器、nvm-windows、fnm、volta、nvs、scoop
		for _, env := range []string{"PROGRAMFILES", "PROGRAMW6432", "PROGRAMFILES(X86)"} {
			if root := strings.TrimSpace(os.Getenv(env)); root != "" {
				add(filepath.Join(root, "nodejs"))
			}
		}
		if la := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); la != "" {
			add(filepath.Join(la, "nvs"))
			add(filepath.Join(la, "Volta", "bin"))
			add(filepath.Join(la, "fnm_multishells"))
			add(filepath.Join(la, "Programs", "nodejs"))
		}
		if ad := strings.TrimSpace(os.Getenv("APPDATA")); ad != "" {
			add(filepath.Join(ad, "npm"))
			add(filepath.Join(ad, "nvm"))
		}
		if up := strings.TrimSpace(os.Getenv("USERPROFILE")); up != "" {
			add(filepath.Join(up, "scoop", "shims"))
			add(filepath.Join(up, "scoop", "apps", "nodejs", "current"))
		}
	} else {
		for _, p := range []string{
			"/usr/local/bin", "/usr/bin", "/opt/homebrew/bin",
			"/opt/local/bin", "/snap/bin",
		} {
			add(p)
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			add(filepath.Join(home, ".nvm", "current", "bin"))
			add(filepath.Join(home, ".local", "bin"))
			add(filepath.Join(home, ".volta", "bin"))
		}
	}

	// ③ PATH 上的每一层（低版本通常就在这里靠前，会被版本过滤掉）
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		add(p)
	}
	return dirs
}

// pickModernNode 挑选满足 minMajor 的最高版本 node，返回其所在目录。
// ok=false 表示没找到合格 node（调用方应退回原 PATH，不要吞掉这个事实）。
func pickModernNode(minMajor int, explicitDir string) (dir, version string, ok bool) {
	if minMajor <= 0 {
		minMajor = defaultNodeMinMajor
	}
	key := strconv.Itoa(minMajor) + "|" + strings.ToLower(strings.TrimSpace(explicitDir))

	nodePickMu.Lock()
	if c, hit := nodePickCache[key]; hit && time.Since(c.Checked) < nodePickTTL {
		nodePickMu.Unlock()
		if c.Dir == "" {
			return "", "", false
		}
		return c.Dir, c.Version, true
	}
	nodePickMu.Unlock()

	name := "node.exe"
	if runtime.GOOS != "windows" {
		name = "node"
	}

	bestDir, bestVer, bestMaj := "", "", 0
	for _, d := range nodeCandidateDirs(explicitDir) {
		exe := filepath.Join(d, name)
		if st, err := os.Stat(exe); err != nil || st.IsDir() {
			continue
		}
		maj, ver := nodeVersion(exe)
		if maj == 0 || maj < minMajor {
			continue // 低版本（Amesim v12 等）直接过滤
		}
		if maj > bestMaj {
			bestMaj, bestDir, bestVer = maj, d, ver
		}
	}

	nodePickMu.Lock()
	nodePickCache[key] = nodePick{Dir: bestDir, Version: bestVer, Major: bestMaj, Checked: time.Now()}
	nodePickMu.Unlock()

	if bestDir == "" {
		return "", "", false
	}
	return bestDir, bestVer, true
}

// pathWithPrefix 重建 PATH：dirs 依次前置，其余环境变量原样保留。
// env 里已有的 PATH 会被丢弃（否则 mergeEnv 之后仍可能命中旧值）。
func pathWithPrefix(env []string, dirs ...string) []string {
	sep := string(os.PathListSeparator)
	base := os.Getenv("PATH")
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if j := strings.IndexByte(kv, '='); j > 0 && strings.EqualFold(kv[:j], "PATH") {
			base = kv[j+1:]
			continue
		}
		out = append(out, kv)
	}
	var parts []string
	seen := map[string]bool{}
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		k := strings.ToLower(filepath.Clean(d))
		if seen[k] {
			continue
		}
		seen[k] = true
		parts = append(parts, d)
	}
	if base != "" {
		parts = append(parts, base)
	}
	if len(parts) == 0 {
		return out
	}
	return append(out, "PATH="+strings.Join(parts, sep))
}
