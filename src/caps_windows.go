//go:build windows

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var windowsCapKeys = []string{
	`HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`,
	`HKLM\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`,
	`HKCU\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`,
}

var windowsCapDirs = []struct {
	Tag  string
	Path string
}{
	{"MATLAB", `C:/Program Files/MATLAB`},
	{"ANSYS", `C:/Program Files/ANSYS Inc`},
	{"ABAQUS", `C:/SIMULIA`},
	{"HYPERMESH", `C:/Program Files/Altair`},
	{"STARCCM", `C:/Program Files/Siemens/STAR-CCM+`},
	{"STARCCM", `C:/Program Files/CD-adapco`},
	{"CATIA", `C:/Program Files/Dassault Systemes`},
	{"SOLIDWORKS", `C:/Program Files/SOLIDWORKS Corp`},
	{"AMESIM", `C:/Program Files/Siemens/Amesim`},
	{"ADAMS", `C:/MSC.Software`},
	{"ADAMS", `C:/Program Files/MSC.Software`},
	// ACCESS-20261225：四条通道的本机痕迹（名字要能被 cap_rules 的关键词命中）。
	{"OpenSSH", `C:/Windows/System32/OpenSSH`},
	{"ZeroTier", `C:/ProgramData/ZeroTier/One`},
	{"EasyTier", `C:/easytier`},
	{"EasyTier", `C:/Program Files/EasyTier`},
	{"EasyTier", `C:/Program Files (x86)/EasyTier`},
	{"QuarkDrive", `C:/Program Files (x86)/quark-cloud-drive`},
	{"QuarkDrive", `D:/Program Files (x86)/quark-cloud-drive`},
}

var windowsCapTools = []struct {
	Tag  string
	Exes []string
}{
	{"PYTHON", []string{"python", "python3", "py"}},
	{"GIT", []string{"git"}},
	{"NODEJS", []string{"node"}},
	{"JAVA", []string{"java"}},
	{"MATLAB", []string{"matlab"}},
	{"ANSYS", []string{"ansys", "mapdl"}},
	{"ABAQUS", []string{"abaqus"}},
	{"STARCCM", []string{"starccm+", "star-ccm+"}},
	{"AMESIM", []string{"amesim"}},
	{"ADAMS", []string{"adams"}},
	// ACCESS-20261225：通道客户端（LookPath 命中即视为“装了”）。
	{"OpenSSH", []string{"ssh"}},
	{"ZeroTier", []string{"zerotier-cli", "zerotier-one"}},
	{"EasyTier", []string{"easytier-cli", "easytier-core", "easytier-gateway"}},
	{"QuarkDrive", []string{"QuarkCloudDrive"}},
}

func detectSoftwareNames() ([]string, error) {
	names := map[string]bool{}
	for _, key := range windowsCapKeys {
		// CAPS-TIMEOUT-20261208：reg query 无超时会挂住整个 announce 循环
		//（实测：卡死后 MQTT 连接还在、但心跳/announce 全停，平台判离线）。
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, "reg", "query", key, "/s", "/v", "DisplayName")
		cmd.SysProcAttr = hiddenProcAttr()
		out, err := cmd.Output()
		cancel()
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(out), "\n") {
			i := strings.Index(line, "REG_SZ")
			if i < 0 {
				continue
			}
			name := strings.TrimSpace(line[i+len("REG_SZ"):])
			if name == "" || strings.HasPrefix(name, "Update for") ||
				strings.HasPrefix(name, "KB") || strings.HasPrefix(name, "{") {
				continue
			}
			names[name] = true
		}
	}
	for _, h := range windowsCapDirs {
		if st, err := os.Stat(filepath.FromSlash(h.Path)); err == nil && st.IsDir() {
			names[h.Tag] = true
		}
	}
	for _, t := range windowsCapTools {
		for _, exe := range t.Exes {
			if _, err := exec.LookPath(exe); err == nil {
				names[t.Tag] = true
				break
			}
		}
	}
	out := make([]string, 0, len(names))
	for n := range names {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}
