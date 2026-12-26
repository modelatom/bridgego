//go:build darwin

package main

// macOS 版 WorkBuddy 网关发现。
// 依据实测报告（macOS 15.3 / Apple M4 / WorkBuddy 5.11.3）：
//   · ps 受系统限制，改用 pgrep 定位进程
//   · lsof 必须 -a 精确按进程过滤，否则混入全系统端口
//   · 网关密码在进程环境变量 CODEBUDDY_GATEWAY_PASSWORD，经 kern.procargs2 读取
//   · 有效端口特征：无鉴权 /api/v1/sessions 返回 401，带密码返回 200
// 实测命中：56927(PID 98714 codebuddy --serve)、60896(PID 5656)

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const (
	ctlKern       = 1  // CTL_KERN
	kernProcargs2 = 49 // KERN_PROCARGS2
)

func hiddenProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

// singleInstance 用文件锁保证同一 (adapter, agent_id) 只有一个实例。
func singleInstance(name string) (func(), bool) {
	path := filepath.Join(os.TempDir(), "bridgego-"+sanitizeLockName(name)+".lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return func() {}, true
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return func() {}, false
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, true
}

func sanitizeLockName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

// workBuddyPIDs 列出 WorkBuddy 相关进程：App 本体 + 它拉起的 codebuddy 服务。
func workBuddyPIDs() []int {
	seen := map[int]bool{}
	var out []int
	for _, pat := range []string{"WorkBuddy.app", "codebuddy"} {
		b, err := exec.Command("pgrep", "-f", pat).Output()
		if err != nil {
			continue
		}
		for _, f := range strings.Fields(string(b)) {
			pid, err := strconv.Atoi(f)
			if err != nil || pid <= 0 || seen[pid] {
				continue
			}
			seen[pid] = true
			out = append(out, pid)
		}
	}
	return out
}

// listeningPortOwners 返回 端口 -> 所属 PID。
// 一次 lsof 取全量再内存过滤，避免每 3 秒对十几个进程各起一次 lsof。
func listeningPortOwners(pids map[int]bool) map[int]int {
	owners := map[int]int{}
	if len(pids) == 0 {
		return owners
	}
	b, err := exec.Command("lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-Fpn").Output()
	if err != nil && len(b) == 0 {
		return owners
	}
	curPID := 0
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			if v, err := strconv.Atoi(line[1:]); err == nil {
				curPID = v
			}
		case 'n':
			if curPID == 0 || !pids[curPID] {
				continue
			}
			addr := line[1:]
			idx := strings.LastIndex(addr, ":")
			if idx < 0 {
				continue
			}
			port, err := strconv.Atoi(addr[idx+1:])
			if err != nil || port <= 0 {
				continue
			}
			if _, ok := owners[port]; !ok {
				owners[port] = curPID
			}
		}
	}
	return owners
}

func listeningPortsByPID(pids map[int]bool) []int {
	owners := listeningPortOwners(pids)
	out := make([]int, 0, len(owners))
	for port := range owners {
		out = append(out, port)
	}
	return out
}

// sysctlKernProcargs2 直接走 __sysctl 系统调用取进程参数区。
// Go 1.27 的 syscall 包在 darwin 上不再提供 SysctlRaw，故自行封装。
func sysctlKernProcargs2(pid int) ([]byte, error) {
	mib := []int32{ctlKern, kernProcargs2, int32(pid)}
	var n int
	_, _, errno := syscall.Syscall6(syscall.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)),
		0, uintptr(unsafe.Pointer(&n)), 0, 0)
	if errno != 0 && errno != syscall.ENOMEM {
		return nil, errno
	}
	if n <= 0 {
		return nil, syscall.ENOENT
	}
	for i := 0; i < 3; i++ {
		buf := make([]byte, n)
		_, _, errno = syscall.Syscall6(syscall.SYS___SYSCTL,
			uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)), 0, 0)
		if errno == 0 {
			if n > len(buf) {
				n = len(buf)
			}
			return buf[:n], nil
		}
		if errno != syscall.ENOMEM {
			return nil, errno
		}
	}
	return nil, syscall.ENOMEM
}

// processEnv 读取进程环境变量。
// 布局：int32 argc | exec_path\0 | 若干 \0 填充 | argc 个 argv | 其余全为 env。
func processEnv(pid int) map[string]string {
	if pid <= 0 {
		return nil
	}
	raw, err := sysctlKernProcargs2(pid)
	if err != nil || len(raw) < 8 {
		return nil
	}
	argc := int(int32(binary.LittleEndian.Uint32(raw[0:4])))
	if argc < 0 || argc > 4096 {
		return nil
	}
	i := 4
	for i < len(raw) && raw[i] != 0 {
		i++
	}
	i++
	for i < len(raw) && raw[i] == 0 {
		i++
	}
	for n := 0; n < argc && i < len(raw); n++ {
		for i < len(raw) && raw[i] != 0 {
			i++
		}
		i++
	}
	env := map[string]string{}
	for i < len(raw) {
		start := i
		for i < len(raw) && raw[i] != 0 {
			i++
		}
		s := string(raw[start:i])
		i++
		if s == "" {
			continue
		}
		if k, v, ok := strings.Cut(s, "="); ok && k != "" {
			env[k] = v
		}
	}
	if len(env) == 0 {
		return nil
	}
	return env
}

func gatewayPasswordFromProcesses(pids []int) string {
	for _, pid := range pids {
		if env := processEnv(pid); env != nil {
			if v := strings.TrimSpace(env["CODEBUDDY_GATEWAY_PASSWORD"]); v != "" {
				return v
			}
		}
	}
	return ""
}
