package main

// 公共"安装位置自动发现"辅助（桥接换机器/换盘符后仍可工作）。
//
// 设计约束（重要的取舍，改动前先读）：
//  1. 不引入新第三方依赖。当前 go.mod 只有 mqtt/websocket/x-net，没有
//     golang.org/x/sys/windows/registry，因此**不直接读注册表 API**；
//     调用 reg.exe 又会触发部署环境的安全策略拦截（实测）。
//     所以这里用"环境变量 + PATH + 常见安装根"三位一体的搜索，
//     覆盖 npm 全局目录、Programs、Program Files、用户目录等几乎所有实际安装位置。
//  2. 显式配置的路径永远优先；留空才自动发现。
//  3. 只返回真实存在的文件，且按"新安装优先"的顺序（LOCALAPPDATA 通常高于 Program Files）。

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// commonRoots 返回需要搜索的安装根，去重、保持优先级顺序。
func commonRoots() []string {
	keys := []string{
		"LOCALAPPDATA", "APPDATA", "PROGRAMFILES", "PROGRAMFILES(X86)",
		"PROGRAMW6432", "USERPROFILE", "HOME",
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
	for _, k := range keys {
		add(os.Getenv(k))
	}
	// Unix（Linux/macOS）惯例位置：这些不在环境变量里，但 CLI 常装在这里。
	if runtime.GOOS != "windows" {
		home, _ := os.UserHomeDir()
		for _, p := range []string{
			"/usr/local/bin", "/usr/local", "/opt/homebrew/bin", "/opt/homebrew",
			"/usr/bin", "/opt/local/bin", "/snap/bin",
		} {
			add(p)
		}
		if home != "" {
			for _, sub := range []string{
				".local/bin", ".npm-global/bin", ".npm/bin", ".bun/bin",
				".cargo/bin", "bin", ".local",
			} {
				add(filepath.Join(home, sub))
			}
		}
	}
	// PATH 上的每一条也纳入根：npm 全局 bin、自定义安装目录常只在 PATH 里出现。
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		add(p)
		add(filepath.Dir(p)) // bin 的上一级通常是安装根
	}
	return roots
}

// findInstalledFile 在 commonRoots() 下按 relPaths（相对根的路径模板）搜索，
// 返回第一个真实存在的文件。relPaths 里可用文件名本身（落在根直下）。
// explicit 非空时优先校验它，存在即返回。
//
// 典型用法：
//
//	findInstalledFile(cfg.Command,
//	    "Qoder.exe", filepath.Join("Programs", "Qoder", "Qoder.exe"), ...)
func findInstalledFile(explicit string, relPaths ...string) (string, bool) {
	if p := strings.TrimSpace(explicit); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, true
		}
		return "", false
	}
	for _, root := range commonRoots() {
		for _, rel := range relPaths {
			cand := filepath.Join(root, rel)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand, true
			}
		}
	}
	// 最后再试裸名走 PATH（跨越上面列举之外的位置）。
	for _, rel := range relPaths {
		name := filepath.Base(rel)
		if p, err := exec.LookPath(name); err == nil {
			return p, true
		}
	}
	return "", false
}

// discoverCLI 通用 CLI 发现：按给定可执行文件名在常见位置找，找不到再走 PATH。
// names 顺序即优先级（如 codex.exe > codex.cmd）。
func discoverCLI(explicit string, names ...string) (string, bool) {
	if p := strings.TrimSpace(explicit); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, true
		}
		return "", false
	}
	for _, root := range commonRoots() {
		for _, name := range names {
			cand := filepath.Join(root, name)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand, true
			}
		}
		// npm 全局 bin 常见子目录（含 Unix 的 ~/.npm-global、Homebrew 等）
		npmSubs := []string{"AppData", "AppData/Roaming/npm", "npm", "lib/node_modules/.bin"}
		if runtime.GOOS != "windows" {
			npmSubs = append(npmSubs, ".npm-global/bin", ".npm/bin", ".local/share/npm/bin")
		}
		for _, sub := range npmSubs {
			for _, name := range names {
				cand := filepath.Join(root, sub, name)
				if st, err := os.Stat(cand); err == nil && !st.IsDir() {
					return cand, true
				}
			}
		}
		// 已知包容器（npm 缓存/_npx、pnpm、bun 等）做有限深度递归，
		// 覆盖 npx 安装的 CLI（如 codex 藏在 _npx/<hash>/node_modules/.../bin/）。
		containers := []string{
			filepath.Join(root, "npm-cache", "_npx"),
			filepath.Join(root, "npm-cache"),
			filepath.Join(root, "_npx"),
			filepath.Join(root, ".bun"),
			filepath.Join(root, ".local"),
		}
		if runtime.GOOS != "windows" {
			containers = append(containers,
				filepath.Join(root, ".npm", "_npx"), // Unix npm 缓存
				filepath.Join(root, "lib", "node_modules"),
			)
		}
		for _, container := range containers {
			if p, ok := findInTree(container, names, 5); ok {
				return p, true
			}
		}
	}
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p, true
		}
	}
	return "", false
}

// findInTree 在 dir 下递归（最多 maxDepth 层）找名字匹配 names 的文件。
// 只用于已知的小型包容器，不做全盘扫描；跳过 node_modules 里的深层无关依赖以控成本。
func findInTree(dir string, names []string, maxDepth int) (string, bool) {
	if maxDepth < 0 {
		return "", false
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		if e.IsDir() {
			// 只在 node_modules 下多钻一层；其余容器逐层展开。
			if found, ok := findInTree(p, names, maxDepth-1); ok {
				return found, true
			}
			continue
		}
		for _, name := range names {
			if strings.EqualFold(e.Name(), name) {
				return p, true
			}
		}
	}
	return "", false
}
