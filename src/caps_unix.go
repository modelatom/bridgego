//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

var unixCapDirs = []struct {
	Tag  string
	Path string
}{
	{"MATLAB", "/usr/local/MATLAB"},
	{"ANSYS", "/usr/ansys_inc"},
	{"ABAQUS", "/opt/SIMULIA"},
	{"STARCCM", "/opt/Siemens"},
	{"CATIA", "/opt/DassaultSystemes"},
	{"AMESIM", "/opt/Siemens/Amesim"},
	// ACCESS-20261225：通道客户端目录（名字要能被 cap_rules 的关键词命中）。
	{"ZeroTier", "/var/lib/zerotier-one"},
	{"EasyTier", "/opt/easytier"},
	{"EasyTier", "/usr/local/easytier"},
}

var unixCapTools = []struct {
	Tag  string
	Exes []string
}{
	{"PYTHON", []string{"python3", "python"}},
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
	{"ZeroTier", []string{"zerotier-cli"}},
	{"EasyTier", []string{"easytier-cli", "easytier-core", "easytier-gateway"}},
}

func detectSoftwareNames() ([]string, error) {
	names := map[string]bool{}
	if runtime.GOOS == "darwin" {
		if entries, err := os.ReadDir("/Applications"); err == nil {
			for _, e := range entries {
				names[strings.TrimSuffix(e.Name(), ".app")] = true
			}
		}
	} else {
		for _, cmdline := range [][]string{
			{"dpkg-query", "-W", "-f=${Package}\n"},
			{"rpm", "-qa"},
		} {
			if _, err := exec.LookPath(cmdline[0]); err != nil {
				continue
			}
			out, err := exec.Command(cmdline[0], cmdline[1:]...).Output()
			if err != nil {
				continue
			}
			for _, line := range strings.Split(string(out), "\n") {
				if line = strings.TrimSpace(line); line != "" {
					names[line] = true
				}
			}
		}
	}
	for _, h := range unixCapDirs {
		if st, err := os.Stat(filepath.Clean(h.Path)); err == nil && st.IsDir() {
			names[h.Tag] = true
		}
	}
	for _, t := range unixCapTools {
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
