//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

const (
	processQueryInformation = 0x0400
	processVMRead           = 0x0010
)

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	ntdll                  = syscall.NewLazyDLL("ntdll.dll")
	procOpenProcess        = kernel32.NewProc("OpenProcess")
	procReadProcessMemory  = kernel32.NewProc("ReadProcessMemory")
	procNtQueryInformation = ntdll.NewProc("NtQueryInformationProcess")
	procCreateMutex        = kernel32.NewProc("CreateMutexW")
)

type processBasicInformation struct {
	ExitStatus                   uintptr
	PebBaseAddress               uintptr
	AffinityMask                 uintptr
	BasePriority                 uintptr
	UniqueProcessID              uintptr
	InheritedFromUniqueProcessID uintptr
}

func workBuddyPIDs() []int {
	cmd := exec.Command("tasklist", "/FI", "IMAGENAME eq WorkBuddy.exe", "/FO", "CSV", "/NH")
	cmd.SysProcAttr = hiddenProcAttr()
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if !strings.Contains(strings.ToLower(line), "workbuddy.exe") {
			continue
		}
		parts := strings.Split(line, `","`)
		if len(parts) < 2 {
			continue
		}
		pid, err := strconv.Atoi(strings.Trim(parts[1], `"`))
		if err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func listeningPortsByPID(pids map[int]bool) []int {
	cmd := exec.Command("netstat", "-ano", "-p", "TCP")
	cmd.SysProcAttr = hiddenProcAttr()
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	seen := map[int]bool{}
	var ports []int
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || !strings.EqualFold(f[3], "LISTENING") {
			continue
		}
		pid, err := strconv.Atoi(f[4])
		if err != nil || !pids[pid] {
			continue
		}
		local := f[1]
		i := strings.LastIndex(local, ":")
		if i < 0 {
			continue
		}
		port, err := strconv.Atoi(local[i+1:])
		if err != nil || port <= 0 || seen[port] {
			continue
		}
		seen[port] = true
		ports = append(ports, port)
	}
	return ports
}

func listeningPortOwners(pids map[int]bool) map[int]int {
	cmd := exec.Command("netstat", "-ano", "-p", "TCP")
	cmd.SysProcAttr = hiddenProcAttr()
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	owners := map[int]int{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || !strings.EqualFold(f[3], "LISTENING") {
			continue
		}
		pid, err := strconv.Atoi(f[4])
		if err != nil || !pids[pid] {
			continue
		}
		local := f[1]
		i := strings.LastIndex(local, ":")
		if i < 0 {
			continue
		}
		port, err := strconv.Atoi(local[i+1:])
		if err != nil || port <= 0 {
			continue
		}
		if _, exists := owners[port]; !exists {
			owners[port] = pid
		}
	}
	return owners
}

func processEnv(pid int) map[string]string {
	h, _, _ := procOpenProcess.Call(processQueryInformation|processVMRead, 0, uintptr(pid))
	if h == 0 {
		return nil
	}
	defer syscall.CloseHandle(syscall.Handle(h))

	var pbi processBasicInformation
	var ret uintptr
	status, _, _ := procNtQueryInformation.Call(h, 0, uintptr(unsafe.Pointer(&pbi)), unsafe.Sizeof(pbi), uintptr(unsafe.Pointer(&ret)))
	if status != 0 || pbi.PebBaseAddress == 0 {
		return nil
	}
	params, ok := readPtr(h, pbi.PebBaseAddress+0x20)
	if !ok || params == 0 {
		return nil
	}
	envPtr, ok := readPtr(h, params+0x80)
	if !ok || envPtr == 0 {
		return nil
	}
	sizeBytes, ok := readUint64(h, params+0x3F0)
	if !ok || sizeBytes == 0 || sizeBytes > 4*1024*1024 {
		sizeBytes = 64 * 1024
	}
	buf := make([]byte, int(sizeBytes))
	if !readMemory(h, envPtr, buf) {
		return nil
	}
	u16 := make([]uint16, 0, len(buf)/2)
	for i := 0; i+1 < len(buf); i += 2 {
		u16 = append(u16, binary.LittleEndian.Uint16(buf[i:i+2]))
	}
	text := string(utf16.Decode(u16))
	env := map[string]string{}
	for _, part := range strings.Split(text, "\x00") {
		if part == "" {
			continue
		}
		i := strings.Index(part, "=")
		if i <= 0 {
			continue
		}
		env[part[:i]] = part[i+1:]
	}
	return env
}

func readPtr(h uintptr, addr uintptr) (uintptr, bool) {
	var buf [8]byte
	if !readMemory(h, addr, buf[:]) {
		return 0, false
	}
	return uintptr(binary.LittleEndian.Uint64(buf[:])), true
}

func readUint64(h uintptr, addr uintptr) (int64, bool) {
	var buf [8]byte
	if !readMemory(h, addr, buf[:]) {
		return 0, false
	}
	return int64(binary.LittleEndian.Uint64(buf[:])), true
}

func readMemory(h uintptr, addr uintptr, buf []byte) bool {
	if len(buf) == 0 {
		return true
	}
	var n uintptr
	r, _, _ := procReadProcessMemory.Call(h, addr, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)))
	return r != 0
}

// singleInstance 返回 false 表示已有同名实例在运行。
func singleInstance(name string) (func(), bool) {
	ptr, err := syscall.UTF16PtrFromString("Local\\" + name)
	if err != nil {
		return func() {}, true
	}
	h, _, callErr := procCreateMutex.Call(0, 0, uintptr(unsafe.Pointer(ptr)))
	if h == 0 {
		return func() {}, true
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == 183 { // ERROR_ALREADY_EXISTS
		syscall.CloseHandle(syscall.Handle(h))
		return func() {}, false
	}
	return func() { syscall.CloseHandle(syscall.Handle(h)) }, true
}

func gatewayPasswordFromProcesses(pids []int) string {
	for _, pid := range pids {
		env := processEnv(pid)
		if env == nil {
			continue
		}
		if v := strings.TrimSpace(env["CODEBUDDY_GATEWAY_PASSWORD"]); v != "" {
			return v
		}
	}
	return ""
}

func debugProcessEnvError(pid int) string {
	if processEnv(pid) == nil {
		return fmt.Sprintf("pid %d environment unreadable", pid)
	}
	return ""
}
