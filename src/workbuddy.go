package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const workBuddyVersion = "1.0.0-go"

type WorkBuddyAdapter struct {
	cfg *Config
	log *Logger

	mu         sync.Mutex
	gatewayURL string
	lastCheck  time.Time
	ok         bool
	detail     string
}

func NewWorkBuddyAdapter(cfg *Config, log *Logger) *WorkBuddyAdapter {
	w := &WorkBuddyAdapter{cfg: cfg, log: log}
	go w.monitor()
	return w
}

func (w *WorkBuddyAdapter) Key() string               { return "workbuddy" }
func (w *WorkBuddyAdapter) Version() string           { return workBuddyVersion }
func (w *WorkBuddyAdapter) Software() []string        { return []string{"WORKBUDDY"} }
func (w *WorkBuddyAdapter) UnavailableReason() string { return "gateway_unavailable" }
func (w *WorkBuddyAdapter) SupportsFiles() bool       { return true }

func (w *WorkBuddyAdapter) WorkDir(map[string]any) (string, string) {
	d := strings.TrimSpace(w.cfg.WorkBuddy.Cwd)
	if d == "" {
		d = executableDir()
	} else if !filepath.IsAbs(d) {
		d = filepath.Join(executableDir(), d)
	}
	if err := os.MkdirAll(d, 0o755); err != nil {
		return d, "workspace_mkdir_failed: " + err.Error()
	}
	return d, ""
}

// monitor 每 3 秒跟踪一次 WorkBuddy 的本地端口漂移，避免只在任务到达时才更新。
func (w *WorkBuddyAdapter) monitor() {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for range t.C {
		w.refresh(true)
	}
}

func (w *WorkBuddyAdapter) Healthy(force bool) bool {
	return w.refresh(force)
}

func (w *WorkBuddyAdapter) refresh(force bool) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	refresh := time.Duration(w.cfg.WorkBuddy.GatewayRefreshS * float64(time.Second))
	if !force && !w.lastCheck.IsZero() && time.Since(w.lastCheck) < refresh {
		return w.ok
	}
	url, ok, detail := w.resolveGatewayLocked()
	changed := url != w.gatewayURL || ok != w.ok || detail != w.detail
	w.gatewayURL, w.ok, w.detail, w.lastCheck = url, ok, detail, time.Now()
	if changed {
		if ok {
			w.log.Printf("gateway OK url=%s (port drift tracked)", url)
		} else {
			w.log.Printf("gateway DOWN %s", detail)
		}
	}
	return ok
}

func (w *WorkBuddyAdapter) HealthDetail() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.detail
}

func (w *WorkBuddyAdapter) HealthVersion() string { return "" }

func (w *WorkBuddyAdapter) AnnounceExtra() map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	return map[string]any{"gateway_ok": w.ok, "gateway_url": w.gatewayURL}
}

func (w *WorkBuddyAdapter) HeartbeatExtra() map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	return map[string]any{"gateway_url": w.gatewayURL}
}

func (w *WorkBuddyAdapter) StateExtra() map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	return map[string]any{"gateway_url": w.gatewayURL}
}

func (w *WorkBuddyAdapter) resolveGatewayLocked() (string, bool, string) {
	timeout := time.Duration(w.cfg.WorkBuddy.GatewayProbeTimeout * float64(time.Second))
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	client := &http.Client{Timeout: timeout}

	// /health 只证明“有 HTTP 服务”，不证明是本机可用的 WorkBuddy 网关：
	// 同一客户端会有多个端口，且每个预热进程的网关密码不同。必须用
	// /api/v1/sessions + 该端口所属进程的密码做一次带鉴权探测。
	authProbe := func(rawURL, pw string) bool {
		if pw == "" {
			return false
		}
		req, err := http.NewRequest(http.MethodGet, strings.TrimRight(rawURL, "/")+"/api/v1/sessions", nil)
		if err != nil {
			return false
		}
		req.Header.Set("Authorization", "Bearer "+pw)
		req.Header.Set("x-codebuddy-request", "1")
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode == 200
	}
	healthProbe := func(rawURL string) bool {
		resp, err := client.Get(strings.TrimRight(rawURL, "/") + "/health")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode == 200 || resp.StatusCode == 401 || resp.StatusCode == 403
	}

	pids := workBuddyPIDs()
	owners := listeningPortOwners(pidSetOf(pids))
	cfgPW := strings.TrimSpace(w.cfg.WorkBuddy.GatewayPassword)
	envPW := strings.TrimSpace(os.Getenv("CODEBUDDY_GATEWAY_PASSWORD"))
	pwForPort := func(port int) string {
		if cfgPW != "" {
			return cfgPW
		}
		if pid := owners[port]; pid > 0 {
			if env := processEnv(pid); env != nil {
				if v := strings.TrimSpace(env["CODEBUDDY_GATEWAY_PASSWORD"]); v != "" {
					return v
				}
			}
		}
		return envPW
	}

	// 已缓存的 URL 必须仍然“带鉴权可用”，否则立刻重扫，避免卡在旧预热网关。
	if w.gatewayURL != "" {
		port := portOfURL(w.gatewayURL)
		pw := cfgPW
		if pw == "" && port > 0 {
			pw = pwForPort(port)
		}
		if pw == "" {
			pw = envPW
		}
		if authProbe(w.gatewayURL, pw) {
			return w.gatewayURL, true, ""
		}
	}

	type cand struct{ url, pw string }
	var candidates []cand
	configured := strings.TrimRight(strings.TrimSpace(w.cfg.WorkBuddy.GatewayURL), "/")
	if configured != "" && !strings.EqualFold(configured, "auto") {
		pw := cfgPW
		if pw == "" {
			pw = pwForPort(portOfURL(configured))
		}
		if pw == "" {
			pw = envPW
		}
		candidates = append(candidates, cand{configured, pw})
	}
	if w.cfg.gatewayAuto() {
		// 只收“进程里真有网关密码”的监听端口，顺序与 Python 版一致。
		for port, pid := range owners {
			pw := pwForPort(port)
			if pw == "" {
				_ = pid
				continue
			}
			candidates = append(candidates, cand{fmt.Sprintf("http://127.0.0.1:%d", port), pw})
		}
	}
	seen := map[string]bool{}
	healthOnly := ""
	for _, c := range candidates {
		if seen[c.url] {
			continue
		}
		seen[c.url] = true
		if authProbe(c.url, c.pw) {
			return c.url, true, ""
		}
		if healthOnly == "" && healthProbe(c.url) {
			healthOnly = c.url
		}
	}
	if healthOnly != "" {
		return healthOnly, false, "gateway found but auth failed; waiting for matching WorkBuddy process password"
	}
	if len(candidates) == 0 {
		return "", false, "no authenticated WorkBuddy gateway; start WorkBuddy and open/sign in a conversation"
	}
	return "", false, fmt.Sprintf("probed %d authenticated gateway candidate(s), none usable", len(candidates))
}

func pidSetOf(pids []int) map[int]bool {
	m := make(map[int]bool, len(pids))
	for _, pid := range pids {
		m[pid] = true
	}
	return m
}

func portOfURL(raw string) int {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return 0
	}
	p, _ := strconv.Atoi(u.Port())
	return p
}

func (w *WorkBuddyAdapter) passwordForURL(raw string) (string, error) {
	if v := strings.TrimSpace(w.cfg.WorkBuddy.GatewayPassword); v != "" {
		return v, nil
	}
	if port := portOfURL(raw); port > 0 {
		owners := listeningPortOwners(pidSetOf(workBuddyPIDs()))
		if pid := owners[port]; pid > 0 {
			if env := processEnv(pid); env != nil {
				if v := strings.TrimSpace(env["CODEBUDDY_GATEWAY_PASSWORD"]); v != "" {
					return v, nil
				}
			}
		}
	}
	if v := strings.TrimSpace(os.Getenv("CODEBUDDY_GATEWAY_PASSWORD")); v != "" {
		return v, nil
	}
	if v := gatewayPasswordFromProcesses(workBuddyPIDs()); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("CODEBUDDY_GATEWAY_PASSWORD not found; start WorkBuddy and log in")
}

func (w *WorkBuddyAdapter) invalidate(reason string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ok = false
	w.detail = reason
	w.gatewayURL = ""
	w.lastCheck = time.Time{}
}

func (w *WorkBuddyAdapter) Run(ctx context.Context, prompt string, _ map[string]any, _ PreparedInputs) TaskResult {
	started := time.Now()
	// WorkBuddy 网关会随客户端窗口/登录状态短暂消失，任务到达时给一段重试窗口。
	for i := 0; i < 8; i++ {
		if w.Healthy(true) {
			break
		}
		select {
		case <-ctx.Done():
			return TaskResult{OK: false, Status: "failed", Error: "gateway_unavailable",
				Detail: w.HealthDetail(), ElapsedS: round2(time.Since(started).Seconds())}
		case <-time.After(1500 * time.Millisecond):
		}
	}
	if !w.Healthy(true) {
		return TaskResult{OK: false, Status: "failed", Error: "gateway_unavailable",
			Detail: w.HealthDetail(), ElapsedS: round2(time.Since(started).Seconds())}
	}
	w.mu.Lock()
	base := w.gatewayURL
	w.mu.Unlock()
	pw, err := w.passwordForURL(base)
	if err != nil {
		return TaskResult{OK: false, Status: "failed", Error: "gateway_auth_required",
			Detail: err.Error(), ElapsedS: round2(time.Since(started).Seconds())}
	}

	runID := "wb-bridge-" + randHex(32)
	body := map[string]any{
		"id": runID, "type": "message", "text": prompt,
		"payload": map[string]any{"text": prompt, "cwd": w.mustWorkDir()},
		"source": map[string]any{
			"platform":     "generic",
			"sender":       map[string]any{"id": "workbuddy-bridge"},
			"conversation": map[string]any{"id": runID, "type": "direct"},
		},
	}
	raw, _ := json.Marshal(body)
	headers := map[string]string{
		"Content-Type": "application/json", "x-codebuddy-request": "1",
		"Authorization": "Bearer " + pw,
	}
	client := &http.Client{Timeout: 30 * time.Second}
	post := func(url string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(url, "/")+"/api/v1/runs", bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		return client.Do(req)
	}
	// WB-429-BACKOFF-20261122：网关限流时按 Retry-After/指数退避重试
	var resp *http.Response
	for attempt := 0; attempt < 4; attempt++ {
		resp, err = post(base)
		if err != nil || resp == nil || resp.StatusCode != 429 {
			break
		}
		wait := time.Duration(2<<uint(attempt)) * time.Second
		if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
			if n, e := strconv.Atoi(ra); e == nil && n > 0 && n <= 120 {
				wait = time.Duration(n) * time.Second
			}
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		w.log.Printf("[wb-429] rate limited, retry %d/4 in %s", attempt+1, wait)
		select {
		case <-ctx.Done():
			return TaskResult{OK: false, Status: "failed", Error: "gateway_rate_limited",
				Detail: "cancelled while waiting rate-limit backoff", ElapsedS: round2(time.Since(started).Seconds())}
		case <-time.After(wait):
		}
	}
	// WB-DEBUG-20261122：记录网关创建任务的请求/响应，便于定位“任务送达但无结果”
	if err != nil {
		w.log.Printf("[wb-debug] POST %s/api/v1/runs err=%v", base, err)
	} else {
		w.log.Printf("[wb-debug] POST %s/api/v1/runs status=%d", base, resp.StatusCode)
	}
	if err != nil {
		// 端口可能已变化，强制重探一次。
		if w.Healthy(true) {
			w.mu.Lock()
			fresh := w.gatewayURL
			w.mu.Unlock()
			if fresh != "" && fresh != base {
				base = fresh
				resp, err = post(base)
			}
		}
		if err != nil {
			return TaskResult{OK: false, Status: "failed", Error: "gateway_unavailable",
				Detail: err.Error(), Extra: map[string]any{"gateway_url": base},
				ElapsedS: round2(time.Since(started).Seconds())}
		}
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		w.invalidate("gateway auth failed; will rediscover before next task")
		return TaskResult{OK: false, Status: "failed", Error: "gateway_auth_required",
			Detail: string(respBody), Extra: map[string]any{"gateway_url": base},
			ElapsedS: round2(time.Since(started).Seconds())}
	}
	if resp.StatusCode >= 300 {
		w.invalidate(fmt.Sprintf("gateway HTTP %d; will rediscover before next task", resp.StatusCode))
		return TaskResult{OK: false, Status: "failed", Error: "gateway_error",
			Detail: fmt.Sprintf("%d %s", resp.StatusCode, truncate(string(respBody), 500)),
			Extra:  map[string]any{"gateway_url": base}, ElapsedS: round2(time.Since(started).Seconds())}
	}
	var created struct {
		Data struct {
			RunID  string `json:"runId"`
			RunID2 string `json:"run_id"`
			ID     string `json:"id"`
		} `json:"data"`
		RunID string `json:"runId"`
	}
	w.log.Printf("[wb-debug] create resp=%s", truncate(string(respBody), 300))
	if json.Unmarshal(respBody, &created) != nil {
		created.Data.RunID = ""
	}
	if created.Data.RunID == "" {
		created.Data.RunID = created.Data.RunID2
	}
	if created.Data.RunID == "" {
		created.Data.RunID = created.Data.ID
	}
	if created.Data.RunID == "" {
		created.Data.RunID = created.RunID
	}
	if created.Data.RunID == "" {
		w.invalidate("gateway bad response; will rediscover before next task")
		return TaskResult{OK: false, Status: "failed", Error: "gateway_bad_response",
			Detail: truncate(string(respBody), 500), Extra: map[string]any{"gateway_url": base},
			ElapsedS: round2(time.Since(started).Seconds())}
	}

	var parts []string
	timeoutS := w.cfg.WorkBuddy.TimeoutS
	if timeoutS <= 0 {
		timeoutS = 3600
	}
	// RUN-ASYNC-2026-11-16: http.Client.Timeout 不能拿来当任务超时。
	// 旧实现 Timeout=workbuddy.timeout_s（默认 600s）会把整段 SSE 读取一起限死，
	// 任务一旦超过 600s 必然报 "context deadline exceeded"。
	// 现在：总时长只由 runCtx 的 deadline 控制，client 不再自带超时；
	// 超时时返回可诊断的 timeout + 已收到的部分文本，而不是笼统的流错误。
	runCtx, cancelRun := context.WithDeadline(ctx, started.Add(time.Duration(timeoutS*float64(time.Second))))
	defer cancelRun()
	streamClient := &http.Client{}
	req, err := http.NewRequestWithContext(runCtx, http.MethodGet,
		strings.TrimRight(base, "/")+"/api/v1/runs/"+created.Data.RunID+"/stream", nil)
	if err != nil {
		return TaskResult{OK: false, Status: "failed", Error: "gateway_stream_error",
			Detail: err.Error(), Extra: map[string]any{"gateway_url": base},
			ElapsedS: round2(time.Since(started).Seconds())}
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept", "text/event-stream")
	stream, err := streamClient.Do(req)
	// WB-DEBUG-20261122：流式接口状态
	if err != nil {
		w.log.Printf("[wb-debug] GET stream err=%v", err)
	} else {
		w.log.Printf("[wb-debug] GET stream status=%d", stream.StatusCode)
	}
	if err != nil {
		errCode := "gateway_stream_error"
		if ne, ok := err.(interface{ Timeout() bool }); ok && ne.Timeout() {
			errCode = "timeout"
		}
		return TaskResult{OK: false, Status: "failed", Text: strings.Join(parts, ""), Error: errCode,
			Detail: err.Error(), Extra: map[string]any{"gateway_url": base, "run_id": created.Data.RunID},
			ElapsedS: round2(time.Since(started).Seconds())}
	}
	defer stream.Body.Close()
	if stream.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(stream.Body, 1<<20))
		return TaskResult{OK: false, Status: "failed", Error: "gateway_stream_error",
			Detail: fmt.Sprintf("%d %s", stream.StatusCode, truncate(string(b), 500)),
			Extra:  map[string]any{"gateway_url": base}, ElapsedS: round2(time.Since(started).Seconds())}
	}

	sessionID := ""
	status := ""
	event := ""
	scanner := bufio.NewScanner(stream.Body)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(line[6:])
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(line[5:])), &obj) != nil {
			continue
		}
		if content, ok := obj["content"].(map[string]any); ok {
			if md, ok := content["markdown"].(string); ok && md != "" {
				parts = append(parts, md)
			}
		}
		if agent, ok := obj["agent"].(map[string]any); ok {
			if sid, ok := agent["sessionId"].(string); ok && sid != "" {
				sessionID = sid
			}
		}
		if s, ok := obj["status"].(string); ok && s != "" {
			status = s
		}
		if event == "done" {
			break
		}
	}
	if err := scanner.Err(); err != nil {
		w.log.Printf("sse scanner error: %v", err)
	}
	// RUN-ASYNC-2026-11-16: 区分「任务超时」与「流错误」，并带上已收到的文本。
	if runCtx.Err() != nil && ctx.Err() == nil {
		return TaskResult{OK: false, Status: "failed", Text: strings.Join(parts, ""),
			Error:  "timeout",
			Detail: fmt.Sprintf("run %s exceeded workbuddy.timeout_s=%.0fs (stream still open)", created.Data.RunID, timeoutS),
			Extra:  map[string]any{"gateway_url": base, "run_id": created.Data.RunID, "partial_chars": len(strings.Join(parts, ""))},
			ElapsedS: round2(time.Since(started).Seconds())}
	}
	text := strings.Join(parts, "")
	ok := text != "" && (status == "" || status == "completed")
	errText := ""
	if !ok {
		errText = "empty_result"
	}
	if status != "" && status != "completed" {
		errText = "gateway_" + status
	}
	if !ok {
		w.invalidate("task ended without usable answer; will rediscover before next task")
	}
	return TaskResult{
		OK: ok, Text: text, Status: status, Error: errText, SessionID: sessionID,
		Extra: map[string]any{"gateway_url": base}, ElapsedS: round2(time.Since(started).Seconds()),
	}
}

func (w *WorkBuddyAdapter) mustWorkDir() string {
	d, _ := w.WorkDir(nil)
	return d
}
