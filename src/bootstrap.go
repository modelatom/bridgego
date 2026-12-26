package main

// GROUP-BOOTSTRAP-20261209：Adapter 启动时按组 enroll，拉取 MQTT/MIO 凭据与证书。
// 本地只保留：middle_url + enrollment_token（+ 可选 group）。
// 成功后覆盖 cfg.Channel / cfg.MIO / cfg.Group，并把证书写到 <config dir>/certs。
//
// ENROLL-CACHE-20261209（用户决策「做 24h 缓存」）：
//   原实现每次启动都打一次 /api/enroll。后果有两个：
//     1) 每次重启在 ssh_access 的 nodes 表里新增一行（同一台机堆了十几行）；
//     2) 组 CA 轮换后旧凭证必然被 broker 拒绝，只能靠人工重启等下一次 enroll。
//   现在：enroll 结果（凭据 + PEM）落 <certs>/enroll_cache.json（0600），24h 内
//   直接复用，不再发请求；启动时若 MQTT 连接因证书/鉴权失败，则**立即**作废
//   缓存强制重新 enroll 一次（轮换自愈），成功后写回新缓存。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// enrollCacheTTL：缓存有效期（用户确认的 24h）。
const enrollCacheTTL = 24 * time.Hour

type enrollResp struct {
	OK     bool   `json:"ok"`
	Group  string `json:"group"`
	NodeID string `json:"node_id"`
	Token  string `json:"node_token"`
	CAPEM  string `json:"ca_pem"`
	// RootCAPEM：平台根 CA（2026-12-09 CA 体系换签后，服务端证书由它签发）。
	//   缺这个字段时只会信任组 CA，verify 必然报 unable to get local issuer certificate。
	RootCAPEM string `json:"root_ca_pem"`
	CertPEM   string `json:"cert_pem"`
	KeyPEM    string `json:"key_pem"`
	MQTT      struct {
		Host       string `json:"host"`
		Port       int    `json:"port"`
		Username   string `json:"username"`
		Password   string `json:"password"`
		HMACSecret string `json:"hmac_secret"`
		// HMACKid：broker 密钥环的 kid（default→k1，组→k-<组名>）。
		//   HMAC-KID-20261209：旧实现 enroll 后把 kid 清空，g-acme 等组签名不带 kid，
		//   密钥环按组过滤后仍能兜住；但轮换期多 key 并存时会误判，故按服务端下发保留。
		HMACKid string `json:"hmac_kid"`
		TLS     bool   `json:"tls"`
	} `json:"mqtt"`
	MIO struct {
		BaseURL string `json:"base_url"`
		Token   string `json:"token"`
	} `json:"mio"`
}

type enrollCache struct {
	At     int64      `json:"at"`
	Group  string     `json:"group"`
	NodeID string     `json:"node_id"`
	Resp   enrollResp `json:"resp"`
}

func enrollCachePath(cfg *Config) string {
	dir := cfg.dir
	if dir == "" {
		dir = "."
	}
	return filepath.Join(dir, "certs", "enroll_cache.json")
}

func readEnrollCache(cfg *Config) (*enrollCache, bool) {
	b, err := os.ReadFile(enrollCachePath(cfg))
	if err != nil || len(b) == 0 {
		return nil, false
	}
	var c enrollCache
	if json.Unmarshal(b, &c) != nil {
		return nil, false
	}
	if c.Resp.MQTT.Port <= 0 && c.Resp.MQTT.Host == "" {
		return nil, false
	}
	fresh := time.Since(time.Unix(c.At, 0)) < enrollCacheTTL
	return &c, fresh
}

func writeEnrollCache(cfg *Config, er *enrollResp) {
	c := enrollCache{At: time.Now().Unix(), Group: er.Group, NodeID: er.NodeID, Resp: *er}
	b, err := json.Marshal(c)
	if err != nil {
		return
	}
	p := enrollCachePath(cfg)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, p)
}

func dropEnrollCache(cfg *Config) {
	_ = os.Remove(enrollCachePath(cfg))
}

// applyEnroll 把一次 enroll 结果落到磁盘并覆盖 cfg（缓存与实时两条路径共用）。
func applyEnroll(cfg *Config, er *enrollResp) error {
	dir := cfg.dir
	if dir == "" {
		dir = "."
	}
	certDir := filepath.Join(dir, "certs")
	if err := os.MkdirAll(certDir, 0o755); err != nil {
		return fmt.Errorf("certs dir: %w", err)
	}
	write := func(name, pem string) (string, error) {
		if strings.TrimSpace(pem) == "" {
			return "", nil
		}
		p := filepath.Join(certDir, name)
		if err := os.WriteFile(p, []byte(pem), 0o600); err != nil {
			return "", err
		}
		return p, nil
	}
	caPath, err := write("group_ca.crt", er.CAPEM)
	if err != nil {
		return err
	}
	rootPath, err := write("root_ca.crt", er.RootCAPEM)
	if err != nil {
		return err
	}
	// TRUST-BUNDLE-20261209：服务器证书（mio-server / broker）由平台根 CA 签发，
	// 客户端证书由组 CA 签发。只信任组 CA 时 TLS 校验必失败（实测 mqtt connect
	// timeout）。这里生成 root+group 双证书的信任 bundle，作为 ca_cert 的唯一来源。
	bundle := strings.TrimSpace(er.RootCAPEM) + "\n" + strings.TrimSpace(er.CAPEM) + "\n"
	bundlePath, err := write("trust_bundle.crt", bundle)
	if err != nil {
		return err
	}
	certPath, err := write("agent.crt", er.CertPEM)
	if err != nil {
		return err
	}
	keyPath, err := write("agent.key", er.KeyPEM)
	if err != nil {
		return err
	}
	if er.NodeID != "" {
		_, _ = write("node_id", er.NodeID+"\n")
	}
	if er.Group != "" {
		cfg.Group = er.Group
	}
	cfg.MQTT.Host = er.MQTT.Host
	cfg.MQTT.Port = er.MQTT.Port
	cfg.MQTT.TLSPort = er.MQTT.Port
	cfg.MQTT.TLS = true
	cfg.MQTT.Username = er.MQTT.Username
	cfg.MQTT.Password = er.MQTT.Password
	cfg.MQTT.HMACSecret = er.MQTT.HMACSecret
	// HMAC-KID-20261209：kid 用服务端下发的（default=k1，组=k-<组名>）；为空才退回清空。
	cfg.MQTT.HMACKid = er.MQTT.HMACKid
	cfg.MQTT.ClientCert = certPath
	cfg.MQTT.ClientKey = keyPath
	if bundlePath != "" {
		cfg.CACert = bundlePath
	} else if caPath != "" {
		cfg.CACert = caPath
	}
	if er.MIO.BaseURL != "" {
		cfg.MIO.BaseURL = er.MIO.BaseURL
		cfg.MIO.Token = er.MIO.Token
	}
	_ = rootPath
	syncMIOGlobals(cfg)
	return nil
}

// syncMIOGlobals 让 MIO 下载/上传与 MQTT 用同一套信任锚与客户端证书。
func syncMIOGlobals(cfg *Config) {
	mioCACert = cfg.CACert
	mioClientCert = cfg.MQTT.ClientCert
	mioClientKey = cfg.MQTT.ClientKey
}

// nodeIDHint 取持久化 node_id：缓存 → certs/node_id 文件。
func nodeIDHint(cfg *Config) string {
	if c, _ := readEnrollCache(cfg); c != nil && strings.HasPrefix(c.NodeID, "nd-") {
		return c.NodeID
	}
	dir := cfg.dir
	if dir == "" {
		dir = "."
	}
	b, err := os.ReadFile(filepath.Join(dir, "certs", "node_id"))
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(string(b))
	if strings.HasPrefix(v, "nd-") {
		return v
	}
	return ""
}

// enrollRemote 真正发一次 /api/enroll（不读写缓存）。
func enrollRemote(cfg *Config) (*enrollResp, error) {
	token := strings.TrimSpace(cfg.EnrollmentToken)
	if token == "" {
		return nil, nil
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.MiddleURL), "/")
	if base == "" {
		// DOMAIN-20261225：默认走正式域名（旧值是裸 IP:14410 自签证书）。
		base = defaultMiddleURL
	}
	payload := map[string]string{
		"enrollment_token": token,
		"group":            strings.TrimSpace(cfg.Group),
		"hostname":         cfg.Host,
	}
	// NODE-REUSE-20261209：带上持久化 node_id，服务端按 node_id upsert，不再新建行。
	if nid := nodeIDHint(cfg); nid != "" {
		payload["node_id"] = nid
	}
	body, _ := json.Marshal(payload)
	// DOMAIN-20261225：*.modelatom.cn 走系统根证书严格校验；IP/自签仍跳过（兼容旧环境）。
	tr := &http.Transport{TLSClientConfig: apiTLS(base)}
	cli := &http.Client{Timeout: 15 * time.Second, Transport: tr}
	resp, err := cli.Post(base+"/api/enroll", "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("enroll request: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("enroll HTTP %d: %s", resp.StatusCode, string(raw)[:min(160, len(raw))])
	}
	var er enrollResp
	if err := json.Unmarshal(raw, &er); err != nil {
		return nil, fmt.Errorf("enroll decode: %w", err)
	}
	return &er, nil
}

// bootstrapGroup 启动路径：24h 缓存优先，过期/缺失才 enroll。
func bootstrapGroup(cfg *Config) error {
	if strings.TrimSpace(cfg.EnrollmentToken) == "" {
		return nil
	}
	if c, fresh := readEnrollCache(cfg); c != nil && fresh {
		if err := applyEnroll(cfg, &c.Resp); err != nil {
			return err
		}
		fmt.Printf("[BOOTSTRAP] cache hit age=%.1fh node=%s group=%s mqtt=%s:%d\n",
			time.Since(time.Unix(c.At, 0)).Hours(), c.NodeID, cfg.Group,
			cfg.MQTT.Host, cfg.MQTT.TLSPort)
		return nil
	}
	er, err := enrollRemote(cfg)
	if err != nil {
		// 陈旧缓存仍可用时不要因网络抖动直接崩：服务端短暂不可达不阻断启动。
		if c, _ := readEnrollCache(cfg); c != nil {
			if aerr := applyEnroll(cfg, &c.Resp); aerr == nil {
				fmt.Printf("[BOOTSTRAP] enroll failed (%v); 使用陈旧缓存（age=%.1fh）继续启动\n",
					err, time.Since(time.Unix(c.At, 0)).Hours())
				return nil
			}
		}
		return err
	}
	if er == nil {
		return nil
	}
	if err := applyEnroll(cfg, er); err != nil {
		return err
	}
	writeEnrollCache(cfg, er)
	fmt.Printf("[BOOTSTRAP] enrolled group=%s node=%s mqtt=%s:%d ca=%s\n",
		cfg.Group, er.NodeID, cfg.MQTT.Host, cfg.MQTT.Port, filepath.Base(cfg.CACert))
	return nil
}

// reenrollNow 轮换自愈：作废缓存、立即重新 enroll 并刷新内存配置。
// 返回 true 表示配置已更新，可以重建 MQTT 连接。
func reenrollNow(cfg *Config, logf func(string, ...any)) bool {
	if strings.TrimSpace(cfg.EnrollmentToken) == "" {
		return false
	}
	dropEnrollCache(cfg)
	er, err := enrollRemote(cfg)
	if err != nil {
		logf("[BOOTSTRAP] 重新 enroll 失败: %v", err)
		return false
	}
	if er == nil {
		return false
	}
	if err := applyEnroll(cfg, er); err != nil {
		logf("[BOOTSTRAP] 重新 enroll 应用失败: %v", err)
		return false
	}
	writeEnrollCache(cfg, er)
	logf("[BOOTSTRAP] 重新 enroll 成功 group=%s node=%s mqtt=%s:%d（已刷新证书/凭据）",
		cfg.Group, er.NodeID, cfg.MQTT.Host, cfg.MQTT.Port)
	return true
}

// enrollCacheSummary —— 启动时把缓存状态写进日志（stdout 在守护进程下不可见）。
func enrollCacheSummary(cfg *Config) string {
	c, fresh := readEnrollCache(cfg)
	if c == nil {
		return "enroll cache: none（本次启动会 enroll 一次并写入 24h 缓存）"
	}
	age := time.Since(time.Unix(c.At, 0)).Hours()
	state := "expired"
	if fresh {
		state = "fresh"
	}
	return fmt.Sprintf("enroll cache: %s age=%.2fh node=%s group=%s ttl=24h", state, age, c.NodeID, c.Group)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
