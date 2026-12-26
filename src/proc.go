package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// mergeEnv —— 按 key 覆盖合并环境变量（Windows 大小写不敏感）。
// 直接 append 会留下两个 PATH，子进程可能命中旧值，导致同目录 helper 找不到。
func mergeEnv(base, over []string) []string {
	out := make([]string, len(base))
	copy(out, base)
	idx := make(map[string]int, len(out))
	for i, kv := range out {
		k := kv
		if j := strings.IndexByte(kv, '='); j >= 0 {
			k = kv[:j]
		}
		idx[strings.ToUpper(k)] = i
	}
	for _, kv := range over {
		k := kv
		if j := strings.IndexByte(kv, '='); j >= 0 {
			k = kv[:j]
		}
		up := strings.ToUpper(k)
		if i, ok := idx[up]; ok {
			out[i] = kv
		} else {
			idx[up] = len(out)
			out = append(out, kv)
		}
	}
	return out
}

type ProcResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	TimedOut bool
	Err      error
}

func runProcess(ctx context.Context, exe string, args []string, cwd string, env []string, stdin string, timeout time.Duration) ProcResult {
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.Command(exe, args...)
	cmd.Dir = cwd
	cmd.SysProcAttr = hiddenProcAttr()
	if len(env) > 0 {
		cmd.Env = mergeEnv(os.Environ(), env)
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb

	if err := cmd.Start(); err != nil {
		return ProcResult{Err: err, ExitCode: -1}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var waitErr error
	select {
	case waitErr = <-done:
	case <-runCtx.Done():
		killProcessTree(cmd.Process.Pid)
		select {
		case waitErr = <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			waitErr = errors.New("process did not exit after kill")
		}
		return ProcResult{
			Stdout: out.String(), Stderr: errb.String(), ExitCode: -1,
			TimedOut: errors.Is(runCtx.Err(), context.DeadlineExceeded),
			Err:      fmt.Errorf("process timeout after %s", timeout),
		}
	}

	code := 0
	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	return ProcResult{Stdout: out.String(), Stderr: errb.String(), ExitCode: code, Err: waitErr}
}
