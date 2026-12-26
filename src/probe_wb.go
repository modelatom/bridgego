package main

// 独立的 WorkBuddy 网关探测入口（--probe-wb）。
// 不启动 MQTT、不依赖适配器，用于在目标机上直接验证：
//   进程能否枚举 -> 端口能否归属 -> 密码能否从进程环境取到 -> 带鉴权是否 200
// 密码只输出长度与来源，不输出明文。

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

func probeWorkBuddyGateways(cfg *Config) map[string]any {
	pids := workBuddyPIDs()
	owners := listeningPortOwners(pidSetOf(pids))

	cfgPW := ""
	if cfg != nil {
		cfgPW = strings.TrimSpace(cfg.WorkBuddy.GatewayPassword)
	}
	shellPW := strings.TrimSpace(os.Getenv("CODEBUDDY_GATEWAY_PASSWORD"))

	client := &http.Client{Timeout: 2 * time.Second}
	call := func(url, pw string) int {
		req, err := http.NewRequest(http.MethodGet, strings.TrimRight(url, "/")+"/api/v1/sessions", nil)
		if err != nil {
			return -1
		}
		if pw != "" {
			req.Header.Set("Authorization", "Bearer "+pw)
			req.Header.Set("x-codebuddy-request", "1")
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}

	ports := make([]map[string]any, 0, len(owners))
	usable := 0
	for port, pid := range owners {
		pw, src := "", "none"
		if cfgPW != "" {
			pw, src = cfgPW, "config"
		}
		if pw == "" {
			if env := processEnv(pid); env != nil {
				if v := strings.TrimSpace(env["CODEBUDDY_GATEWAY_PASSWORD"]); v != "" {
					pw, src = v, "procenv"
				}
			}
		}
		if pw == "" && shellPW != "" {
			pw, src = shellPW, "shell"
		}
		url := fmt.Sprintf("http://127.0.0.1:%d", port)
		noAuth := call(url, "")
		withAuth := -1
		if pw != "" {
			withAuth = call(url, pw)
		}
		ok := withAuth == 200
		if ok {
			usable++
		}
		ports = append(ports, map[string]any{
			"port": port, "pid": pid,
			"pw_source": src, "pw_len": len(pw),
			"http_noauth": noAuth, "http_auth": withAuth,
			"usable": ok,
		})
	}

	out := map[string]any{
		"os":                 runtime.GOOS,
		"workbuddy_pids":     pids,
		"pid_count":          len(pids),
		"listen_port_count":  len(owners),
		"gateway_candidates": ports,
		"usable_count":       usable,
	}
	if len(pids) == 0 {
		out["hint"] = "未发现 WorkBuddy 进程：请先启动 App 并登录"
		out["pid_enum_diag"] = diagnosePIDEnum()
	} else if usable == 0 {
		out["hint"] = "发现进程但无可用网关：确认已登录且打开过会话"
	} else {
		out["hint"] = "发现可用网关，可用 gateway_url=auto"
	}
	return out
}

// diagnosePIDEnum 在枚举不到进程时给出底层命令的真实返回，便于定位是权限、路径还是解析问题。
func diagnosePIDEnum() map[string]any {
	diag := map[string]any{}
	switch runtime.GOOS {
	case "windows":
		for _, q := range []struct {
			name string
			args []string
		}{
			{"tasklist_csv", []string{"/FI", "IMAGENAME eq WorkBuddy.exe", "/FO", "CSV", "/NH"}},
			{"tasklist_raw", []string{"/FI", "IMAGENAME eq WorkBuddy.exe"}},
		} {
			out, err := exec.Command("tasklist", q.args...).Output()
			item := map[string]any{"err": "", "len": len(out)}
			if err != nil {
				item["err"] = err.Error()
			}
			n := 200
			if len(out) < n {
				n = len(out)
			}
			item["head"] = string(out[:n])
			diag[q.name] = item
		}
	default:
		for _, pat := range []string{"WorkBuddy.app", "codebuddy"} {
			out, err := exec.Command("pgrep", "-f", pat).Output()
			item := map[string]any{"err": "", "len": len(out)}
			if err != nil {
				item["err"] = err.Error()
			}
			if len(out) > 200 {
				item["head"] = string(out[:200])
			} else {
				item["head"] = string(out)
			}
			diag["pgrep_"+pat] = item
		}
		out, err := exec.Command("lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-Fpn").Output()
		item := map[string]any{"err": "", "len": len(out)}
		if err != nil {
			item["err"] = err.Error()
		}
		diag["lsof"] = item
	}
	return diag
}
