package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 只从正文识别“显式输入”标记。历史正则把任意 file_id= 都当输入，
// 导致“输出文件名用 file_id=xxx”被误下载；这里不再猜 file_id。
var inlineMIORe = regexp.MustCompile(`(?i)(?:input_file_id\s*[=:]|mio://)\s*([A-Za-z0-9._-]{1,200})`)

type MIOResolved struct {
	Base  string
	Token string
}

func resolveMIO(cfg *Config) MIOResolved {
	base := strings.TrimSpace(cfg.MIO.BaseURL)
	// MIO-TOKEN-20261209：组 token 会轮换（rotate），配置里写死的值迟早 403
	//   bad_token（实测首单产出上传就挂在这）。优先向中间服务取「当前 token」，
	//   取不到（离线/未配 middle_url）再逐级回退到配置值。
	token := fetchMIOToken(cfg)
	// MIO-BASE-20261225：服务端随 token 下发的地址（域名）优先；
	//   配置里的 http://IP:18091 已下线（实测连接被拒），只作兜底。
	if b := mioTokenCacheBase(); b != "" {
		base = b
	}
	if token == "" {
		token = strings.TrimSpace(cfg.MIO.Token)
	}
	if token == "" {
		token = strings.TrimSpace(os.Getenv(cfg.MIO.TokenEnv))
	}
	if token == "" {
		// 回退到历史环境变量名：老机器上只设过旧名，升级后不能把令牌读丢
		token = strings.TrimSpace(os.Getenv("MIO_TOKEN"))
	}
	if base != "" && token != "" {
		return MIOResolved{Base: strings.TrimRight(base, "/"), Token: token}
	}

	cands := []string{}
	if cfg.MIO.AgentConfig != "" {
		cands = append(cands, cfg.MIO.AgentConfig)
	}
	cands = append(cands,
		filepath.Join(cfg.dir, "agent_config.json"),
		filepath.Join(filepath.Dir(cfg.dir), "agent_config.json"),
		filepath.Join(os.Getenv("USERPROFILE"), ".outcomeos", "agent_config.json"),
		filepath.Join(os.Getenv("USERPROFILE"), ".clagent", "agent_config.json"),
	)
	for _, p := range cands {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var obj struct {
			MIO struct {
				BaseURL string `json:"base_url"`
				Base    string `json:"base"`
				Token   string `json:"token"`
			} `json:"mio"`
		}
		if json.Unmarshal(data, &obj) != nil {
			continue
		}
		base = firstNonEmpty(base, obj.MIO.BaseURL, obj.MIO.Base)
		token = firstNonEmpty(token, obj.MIO.Token)
		if base != "" && token != "" {
			break
		}
	}
	return MIOResolved{Base: strings.TrimRight(base, "/"), Token: token}
}

func mioGetURL(base, token, fileID string) string {
	return fmt.Sprintf("%s/get/%s?token=%s", strings.TrimRight(base, "/"),
		url.PathEscape(fileID), url.QueryEscape(token))
}

// MIO-TOKEN-20261209 —— 按组 MIO token 自取（轮换自愈）。
//
// 背景：MIO 改成按组 token 后，token 会随组轮换，写在 config.json 里的值
//
//	轮换一次就失效（实测 403 bad_token，产物上传全失败）。这里用与 MQTT 帧
//	同一把组 HMAC 密钥向中间服务 /api/mio/token 取当前 token，缓存 5 分钟。
//
// 密钥不新增：复用 channel.hmac_secret；签名 = hex(hmac_sha256(secret, agent_id|ts))，
//
//	与中间服务端 handle_mio_token_api 的校验口径一致（fail-closed）。
//
// 传输：中间服务 14410 用的是内网自签证书（与 enroll 的 /api/enroll 同一套），
//
//	因此这里与 bootstrapGroup 保持一致地跳过服务端校验；token 本身只在本组内有效。
var mioTokenCache struct {
	mu   sync.Mutex
	at   time.Time
	key  string
	tok  string
	base string // 服务端下发的 MIO 地址（域名），优先于配置里的过期 IP
}

func mioTokenEndpoint(cfg *Config) string {
	if u := strings.TrimSpace(cfg.MIO.TokenURL); u != "" {
		return u
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.MiddleURL), "/")
	if base == "" {
		// DOMAIN-20261225：没配 middle_url 也走正式域名（旧实现直接放弃取 token，
		// 导致组 token 轮换后上传一直 403 bad_token）。
		base = defaultMiddleURL
	}
	return base + "/api/mio/token"
}

func fetchMIOToken(cfg *Config) string {
	ep := mioTokenEndpoint(cfg)
	secret := strings.TrimSpace(cfg.MQTT.HMACSecret)
	agentID := strings.TrimSpace(cfg.AgentID)
	if ep == "" || secret == "" || agentID == "" {
		return ""
	}
	group := firstNonEmpty(strings.TrimSpace(cfg.Group), "default")
	cacheKey := ep + "|" + group + "|" + agentID

	mioTokenCache.mu.Lock()
	if mioTokenCache.key == cacheKey && mioTokenCache.tok != "" &&
		time.Since(mioTokenCache.at) < 5*time.Minute {
		tok := mioTokenCache.tok
		mioTokenCache.mu.Unlock()
		return tok
	}
	mioTokenCache.mu.Unlock()

	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(agentID + "|" + ts))
	sig := hex.EncodeToString(mac.Sum(nil))

	q := url.Values{}
	q.Set("agent_id", agentID)
	q.Set("group", group)
	req, err := http.NewRequest(http.MethodGet, ep+"?"+q.Encode(), nil)
	if err != nil {
		return ""
	}
	req.Header.Set("X-Agent-Id", agentID)
	req.Header.Set("X-Ts", ts)
	req.Header.Set("X-Sig", sig)

	tr := &http.Transport{TLSClientConfig: apiTLS(ep)}
	cli := &http.Client{Timeout: 10 * time.Second, Transport: tr}
	resp, err := cli.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		return ""
	}
	var out struct {
		OK      bool   `json:"ok"`
		Token   string `json:"token"`
		BaseURL string `json:"base_url"`
	}
	if json.Unmarshal(raw, &out) != nil || !out.OK || strings.TrimSpace(out.Token) == "" {
		return ""
	}
	tok := strings.TrimSpace(out.Token)
	mioTokenCache.mu.Lock()
	mioTokenCache.at = time.Now()
	mioTokenCache.key = cacheKey
	mioTokenCache.tok = tok
	// MIO-BASE-20261225：服务端顺带下发当前生效的 MIO 地址（域名），
	// 优先于配置里可能过期的 IP:18091（该端口已下线，实测连接被拒）。
	mioTokenCache.base = strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
	mioTokenCache.mu.Unlock()
	return tok
}

// mioTokenCacheBase 取服务端下发的 MIO 地址（10 分钟内有效）；没有则空。
func mioTokenCacheBase() string {
	mioTokenCache.mu.Lock()
	defer mioTokenCache.mu.Unlock()
	if mioTokenCache.base != "" && time.Since(mioTokenCache.at) < 10*time.Minute {
		return mioTokenCache.base
	}
	return ""
}

func collectInputEntries(payload map[string]any) []any {
	out := []any{}
	if raw, ok := payload["files"]; ok && raw != nil {
		switch x := raw.(type) {
		case string:
			out = append(out, x)
		case []any:
			out = append(out, x...)
		case map[string]any:
			out = append(out, x)
		}
	}
	for _, k := range []string{"file_id", "input_file_id"} {
		if v, ok := payload[k].(string); ok && strings.TrimSpace(v) != "" {
			out = append(out, map[string]any{"file_id": strings.TrimSpace(v)})
		}
	}
	if msg := asString(payload["msg"]); msg != "" {
		for _, m := range inlineMIORe.FindAllStringSubmatch(msg, -1) {
			if len(m) > 1 && strings.TrimSpace(m[1]) != "" {
				out = append(out, map[string]any{"file_id": strings.TrimSpace(m[1])})
			}
		}
	}
	// 同一文件可能同时出现在 files / input_file_id / 正文，去重后再下载。
	seen := map[string]bool{}
	uniq := make([]any, 0, len(out))
	for _, e := range out {
		spec, ok := entrySpec(e)
		if !ok {
			continue
		}
		key := spec.FileID
		if key == "" {
			key = spec.URL
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		uniq = append(uniq, e)
	}
	return uniq
}

type fileSpec struct {
	URL    string
	FileID string
	Name   string
}

func entrySpec(entry any) (fileSpec, bool) {
	switch x := entry.(type) {
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return fileSpec{}, false
		}
		if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
			return fileSpec{URL: s}, true
		}
		if strings.HasPrefix(s, "mio://") {
			return fileSpec{FileID: strings.TrimPrefix(s, "mio://")}, true
		}
		return fileSpec{FileID: s}, true
	case map[string]any:
		if u := firstNonEmpty(asString(x["url"]), asString(x["download_url"]), asString(x["get_url"]), asString(x["href"])); u != "" {
			return fileSpec{URL: u, Name: firstNonEmpty(asString(x["name"]), asString(x["filename"]))}, true
		}
		if fid := firstNonEmpty(asString(x["file_id"]), asString(x["id"]), asString(x["fid"])); fid != "" {
			return fileSpec{FileID: fid, Name: firstNonEmpty(asString(x["name"]), asString(x["filename"]))}, true
		}
	}
	return fileSpec{}, false
}

// MIO-TLS-20261122: MIO 上传/下载显式信任 config.ca_cert（Go 在 Windows 不读 SSL_CERT_FILE）
var mioCACert string
var mioClientCert, mioClientKey string

// mioTrustPool 信任锚：组 CA（cfg.ca_cert）+ 同目录信任包。
//
// TRUST-BUNDLE-20261225（实测缺陷）：MIO 服务端证书（mio-server）由
// OutcomeOS Platform Root CA 签发，而适配器默认 ca.crt 是组 CA（CL Internal CA 2026）。
// 只信任组 CA 时 MIO 上传/下载的 TLS 校验必失败
// （实测 certificate verify failed: self-signed certificate in certificate chain）。
// 这里把同目录的 trust_bundle.crt（root + group）一并加入，与 bootstrap 落盘的信任包同源。
func mioTrustPool() *x509.CertPool {
	pool := x509.NewCertPool()
	add := func(p string) {
		if p == "" {
			return
		}
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			pool.AppendCertsFromPEM(b)
		}
	}
	add(mioCACert)
	if mioCACert != "" {
		dir := filepath.Dir(mioCACert)
		for _, name := range []string{"trust_bundle.crt", "root_ca.crt", "client_trust_bundle.crt"} {
			add(filepath.Join(dir, name))
		}
	}
	return pool
}

func mioHTTPClient(timeout time.Duration) *http.Client {
	tr := &http.Transport{}
	if mioCACert != "" || (mioClientCert != "" && mioClientKey != "") {
		tc := &tls.Config{MinVersion: tls.VersionTLS12}
		if mioCACert != "" {
			if pool := mioTrustPool(); pool != nil {
				tc.RootCAs = pool
			}
		}
		if mioClientCert != "" && mioClientKey != "" {
			if pair, err := tls.LoadX509KeyPair(mioClientCert, mioClientKey); err == nil {
				tc.Certificates = []tls.Certificate{pair}
			}
		}
		tr.TLSClientConfig = tc
	}
	return &http.Client{Transport: tr, Timeout: timeout}
}

func downloadTo(rawURL, dst string, maxBytes int64, timeoutS float64) (int64, error) {
	if timeoutS <= 0 {
		timeoutS = 120
	}
	client := mioHTTPClient(time.Duration(timeoutS * float64(time.Second)))
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "BridgeGo/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return 0, fmt.Errorf("HTTP %s", resp.Status)
	}
	if resp.ContentLength > maxBytes && maxBytes > 0 {
		return 0, fmt.Errorf("file too large")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return 0, err
	}
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	var total int64
	buf := make([]byte, 1<<20)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			total += int64(n)
			if maxBytes > 0 && total > maxBytes {
				f.Close()
				os.Remove(tmp)
				return 0, fmt.Errorf("file too large")
			}
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				os.Remove(tmp)
				return 0, werr
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			os.Remove(tmp)
			return 0, rerr
		}
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return 0, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return 0, err
	}
	return total, nil
}

type PreparedInputs struct {
	Files  []map[string]any
	Errors []string
	Dir    string
}

func prepareInputs(cfg *Config, entries []any, workdir, msgID string) PreparedInputs {
	res := PreparedInputs{Dir: filepath.Join(workdir, "inputs", safeName(msgID, "task"))}
	if err := os.MkdirAll(res.Dir, 0o755); err != nil {
		res.Errors = append(res.Errors, "mkdir: "+err.Error())
		return res
	}
	if len(entries) > cfg.Files.MaxCount {
		res.Errors = append(res.Errors, fmt.Sprintf("too many files (%d > %d)", len(entries), cfg.Files.MaxCount))
		return res
	}
	mio := resolveMIO(cfg)
	maxFile := int64(cfg.Files.MaxFileMB) * 1024 * 1024
	maxTotal := int64(cfg.Files.MaxTotalMB) * 1024 * 1024
	var total int64
	used := map[string]bool{}

	for i, entry := range entries {
		spec, ok := entrySpec(entry)
		if !ok {
			res.Errors = append(res.Errors, fmt.Sprintf("#%d unrecognized file entry", i+1))
			continue
		}
		name := spec.Name
		if name == "" {
			if spec.URL != "" {
				if u, err := url.Parse(spec.URL); err == nil {
					name = filepath.Base(u.Path)
				}
			}
			if name == "" {
				name = filepath.Base(spec.FileID)
			}
		}
		name = safeName(name, fmt.Sprintf("file-%d", i+1))
		stem, ext := strings.TrimSuffix(name, filepath.Ext(name)), filepath.Ext(name)
		uniq := name
		for n := 2; used[uniq]; n++ {
			uniq = fmt.Sprintf("%s-%d%s", stem, n, ext)
		}
		used[uniq] = true
		dst := filepath.Join(res.Dir, uniq)

		rawURL := spec.URL
		if rawURL == "" {
			if mio.Base == "" || mio.Token == "" {
				res.Errors = append(res.Errors, fmt.Sprintf("#%d MIO base/token 未配置", i+1))
				continue
			}
			rawURL = mioGetURL(mio.Base, mio.Token, spec.FileID)
		}
		n, err := downloadTo(rawURL, dst, maxFile, cfg.MIO.TimeoutS)
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("#%d %s: %v", i+1, name, err))
			continue
		}
		total += n
		if maxTotal > 0 && total > maxTotal {
			res.Errors = append(res.Errors, fmt.Sprintf("total files too large (%d > %d)", total, maxTotal))
			break
		}
		abs, _ := filepath.Abs(dst)
		res.Files = append(res.Files, map[string]any{"name": uniq, "path": abs, "bytes": n})
	}
	return res
}

func composePrompt(text string, prepared PreparedInputs) string {
	parts := []string{}
	if strings.TrimSpace(text) != "" {
		parts = append(parts, strings.TrimSpace(text))
	}
	if len(prepared.Files) > 0 {
		parts = append(parts, "", "## 输入文件（已下载到本机，请直接读取本地路径，不要重新下载）")
		for _, f := range prepared.Files {
			parts = append(parts, fmt.Sprintf("- %s -> %s (%v B)", asString(f["name"]), asString(f["path"]), f["bytes"]))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "请处理任务。")
	}
	return strings.Join(parts, "\n")
}

// uploadOutputs 把任务期间新产生/修改的文件上传到 MIO，返回可直接交付的 file_id 列表。
// 只扫描 workdir 下、修改时间晚于 started 的普通文件，跳过 inputs/.git/node_modules 等目录。
func uploadOutputs(cfg *Config, workdir string, started time.Time, msgID string) ([]map[string]any, []string) {
	mio := resolveMIO(cfg)
	if workdir == "" {
		return nil, []string{"workdir 为空，无法扫描产物"}
	}
	if mio.Base == "" || mio.Token == "" {
		return nil, []string{"MIO 未配置 base_url/token，产物未上传"}
	}
	maxFile := int64(cfg.Files.MaxFileMB) * 1024 * 1024
	var total int64
	out := []map[string]any{}
	errs := []string{}
	cut := started.Add(-2 * time.Second)
	_ = filepath.WalkDir(workdir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch strings.ToLower(d.Name()) {
			case ".git", "node_modules", "inputs", ".cache", "__pycache__", "runs":
				return filepath.SkipDir
			}
			return nil
		}
		// SYMLINK-REJECT-20261127：只收**常规文件**。
		// 符号链接 / Windows 重解析点会把工作区之外的东西（甚至是别的任务目录）
		// 当成产物上传，属于越界收集。按 Codex 评估意见直接跳过。
		if !d.Type().IsRegular() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || info.ModTime().Before(cut) || info.Size() == 0 || info.Size() > maxFile {
			return nil
		}
		if len(out) >= 20 || total+info.Size() > int64(cfg.Files.MaxTotalMB)*1024*1024 {
			return filepath.SkipAll
		}
		rel, _ := filepath.Rel(workdir, path)
		fid := safeName(msgID+"-"+strings.ReplaceAll(rel, "\\", "-"), "out")
		f, oerr := os.Open(path)
		if oerr != nil {
			errs = append(errs, fmt.Sprintf("%s: open: %v", rel, oerr))
			return nil
		}
		defer f.Close()
		u := fmt.Sprintf("%s/put/%s?token=%s", strings.TrimRight(mio.Base, "/"),
			url.PathEscape(fid), url.QueryEscape(mio.Token))
		req, rerr := http.NewRequest(http.MethodPost, u, f)
		if rerr != nil {
			errs = append(errs, fmt.Sprintf("%s: request: %v", rel, rerr))
			return nil
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		// MIO /put 拒绝 chunked；文件 body 必须显式给 ContentLength。
		req.ContentLength = info.Size()
		resp, derr := mioHTTPClient(120 * time.Second).Do(req)
		if derr != nil {
			errs = append(errs, fmt.Sprintf("%s: upload: %v", rel, derr))
			return nil
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			errs = append(errs, fmt.Sprintf("%s: HTTP %d %s", rel, resp.StatusCode, strings.TrimSpace(string(body))))
			return nil
		}
		total += info.Size()
		out = append(out, map[string]any{"name": rel, "file_id": fid, "bytes": info.Size()})
		return nil
	})
	return out, errs
}

// mioPutBytes 把内存里的字节直接上传成 MIO 对象。
// LONGCONTENT-FILE-20261127：用于"正文过长时改走文件"。
func mioPutBytes(cfg *Config, fileID, contentType string, data []byte) (string, error) {
	mio := resolveMIO(cfg)
	if mio.Base == "" || mio.Token == "" {
		return "", fmt.Errorf("MIO 未配置 base_url/token")
	}
	u := fmt.Sprintf("%s/put/%s?token=%s", strings.TrimRight(mio.Base, "/"),
		url.PathEscape(fileID), url.QueryEscape(mio.Token))
	req, err := http.NewRequest(http.MethodPost, u, bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	req.Header.Set("Content-Type", contentType)
	// MIO /put 拒绝 chunked：必须显式给 ContentLength。
	req.ContentLength = int64(len(data))
	resp, err := mioHTTPClient(120 * time.Second).Do(req)
	if err != nil {
		return "", err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return fileID, nil
}
