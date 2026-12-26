//go:build !windows && !darwin

package main

import (
	"os"
	"syscall"
)

func hiddenProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

// WorkBuddy 的网关/密码发现依赖 Windows PEB 与 netstat；非 Windows 用固定 gateway_url。
func workBuddyPIDs() []int                         { return nil }
func listeningPortsByPID(map[int]bool) []int       { return nil }
func listeningPortOwners(map[int]bool) map[int]int { return nil }
func processEnv(int) map[string]string             { return nil }
func gatewayPasswordFromProcesses([]int) string    { return "" }

func singleInstance(name string) (func(), bool) {
	return func() {}, true
}
