package main

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// ACCESS-20261225：SSH / ZeroTier / EasyTier / 夸克 四条通道的“权限”。
// enabled 是配置开关（默认 true）：关掉后对应能力标签不再进入 announce 的 caps，
// 平台据此不再把该通道的任务派到本节点；ok 是实测结论（见 access.go）。
type AccessConfig struct {
	SSH      *bool   `json:"ssh"`
	ZT       *bool   `json:"zt"`
	ET       *bool   `json:"et"`
	Quark    *bool   `json:"quark"`
	RefreshS float64 `json:"refresh_s"`
}

// QUARK-20261225：夸克权限沿用 mid_mcp 的节点身份口径——
// GET {base_url}/plat/quark/projects，Authorization: Bearer <node_token>，
// 返回该节点被授权的项目列表（节点身份用 MCP 的 quark_enroll 获取）。
type QuarkConfig struct {
	Enabled   *bool   `json:"enabled"`
	BaseURL   string  `json:"base_url"`
	NodeID    string  `json:"node_id"`
	NodeToken string  `json:"node_token"`
	EnrollKey string  `json:"enroll_key"`
	TimeoutS  float64 `json:"timeout_s"`
}

type MQTTConfig struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	TLS        bool   `json:"tls"`
	TLSPort    int    `json:"tls_port"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	HMACSecret string `json:"hmac_secret"`
	ClientCert string `json:"client_cert"`
	ClientKey  string `json:"client_key"`
	HMACKid    string `json:"hmac_kid"`
	QoS        int    `json:"qos"`
}

type WorkBuddyConfig struct {
	GatewayURL          string  `json:"gateway_url"`
	GatewayAuto         *bool   `json:"gateway_auto"`
	GatewayPassword     string  `json:"gateway_password"`
	GatewayRefreshS     float64 `json:"gateway_refresh_s"`
	GatewayProbeTimeout float64 `json:"gateway_probe_timeout_s"`
	TimeoutS            float64 `json:"timeout_s"`
	Cwd                 string  `json:"cwd"`
}

type DSHConfig struct {
	InstallDir     string   `json:"install_dir"`
	Exe            string   `json:"exe"`
	CLIJS          string   `json:"cli_js"`
	Command        string   `json:"command"`
	Args           []string `json:"args"`
	Env            []string `json:"env"`
	Profile        string   `json:"profile"`
	Cwd            string   `json:"cwd"`
	TimeoutS       float64  `json:"timeout_s"`
	PermissionMode string   `json:"permission_mode"`
	ApprovalPolicy string   `json:"approval_policy"`
	AddDirs        []string `json:"add_dirs"`
	ExtraArgs      []string `json:"extra_args"`
	MaxOutputChars int      `json:"max_output_chars"`
	Home           string   `json:"home"`
}

type CodexConfig struct {
	Command            string            `json:"command"`
	Cwd                string            `json:"cwd"`
	TimeoutS           float64           `json:"timeout_s"`
	Model              string            `json:"model"`
	ApprovalPolicy     string            `json:"approval_policy"`
	Sandbox            string            `json:"sandbox"`
	Ephemeral          *bool             `json:"ephemeral"`
	SkipGitRepoCheck   *bool             `json:"skip_git_repo_check"`
	SkipLoginCheck     bool              `json:"skip_login_check"`
	LoginCheckTimeoutS float64           `json:"login_check_timeout_s"`
	Trust              bool              `json:"trust"`
	ExtraArgs          []string          `json:"extra_args"`
	Env                map[string]string `json:"env"`
	APIKey             string            `json:"api_key"`
	APIKeyEnv          string            `json:"api_key_env"`
	MaxOutputChars     int               `json:"max_output_chars"`
	// NODE-PICK-20261124：codex 依赖 node>=16（ESM）。机器上常同时存在
	// Amesim/Simcenter 等自带的 node v12，若 PATH 里它在前，codex 直接 SyntaxError。
	// adapter 会主动探测并挑合格版本，把目录前置到子进程 PATH。
	NodeDir      string `json:"node_dir"`       // 显式指定 node 目录（留空自动挑）
	NodeMinMajor int    `json:"node_min_major"` // 最低主版本，0=默认 16
}

type QoderConfig struct {
	Command            string            `json:"command"`
	Worker             string            `json:"worker"`
	Cwd                string            `json:"cwd"`
	TimeoutS           float64           `json:"timeout_s"`
	Model              string            `json:"model"`
	PermissionMode     string            `json:"permission_mode"`
	OutputFormat       string            `json:"output_format"`
	OutputStyle        string            `json:"output_style"`
	Agent              string            `json:"agent"`
	AddDirs            []string          `json:"add_dirs"`
	Resume             string            `json:"resume"`
	Continue           bool              `json:"continue"`
	SessionID          string            `json:"session_id"`
	NoPersistence      *bool             `json:"no_session_persistence"`
	RunAsNode          *bool             `json:"electron_run_as_node"`
	SkipLoginCheck     bool              `json:"skip_login_check"`
	LoginCheckTimeoutS float64           `json:"login_check_timeout_s"`
	ExtraArgs          []string          `json:"extra_args"`
	Env                map[string]string `json:"env"`
	MaxOutputChars     int               `json:"max_output_chars"`
}

type OpenClawConfig struct {
	Mode        string   `json:"mode"`
	Command     string   `json:"command"`
	URL         string   `json:"url"`
	Token       string   `json:"token"`
	Cwd         string   `json:"cwd"`
	TimeoutS    float64  `json:"timeout_s"`
	ExtraArgs   []string `json:"extra_args"`
	MaxOutput   int      `json:"max_output_chars"`
	SessionMode string   `json:"session_mode"`

	// openclaw agent exec 相关
	AgentTimeoutS   int               `json:"agent_timeout_s"`
	Model           string            `json:"model"`
	Fallback        []string          `json:"fallback"`
	Thinking        string            `json:"thinking"`
	CodeMode        string            `json:"code_mode"`
	ConfigFile      string            `json:"config_file"`
	StateDir        string            `json:"state_dir"`
	Isolated        bool              `json:"isolated"`
	Local           bool              `json:"local"`
	AuthEnvOnly     *bool             `json:"auth_env_only"`
	Env             map[string]string `json:"env"`
	SkipHealthCheck bool              `json:"skip_health_check"`
	PathPrepend     []string          `json:"path_prepend"`
	StateDirAuto    *bool             `json:"state_dir_auto"`
	HealthTimeoutS  float64           `json:"health_timeout_s"`
}

type ClaudeConfig struct {
	Command        string            `json:"command"`
	Cwd            string            `json:"cwd"`
	TimeoutS       float64           `json:"timeout_s"`
	Model          string            `json:"model"`
	PermissionMode string            `json:"permission_mode"`
	ExtraArgs      []string          `json:"extra_args"`
	Env            map[string]string `json:"env"`
	APIKey         string            `json:"api_key"`
	APIKeyEnv      string            `json:"api_key_env"`
	MaxOutputChars int               `json:"max_output_chars"`
	SkipLoginCheck bool              `json:"skip_login_check"`
}

type MIOConfig struct {
	BaseURL  string `json:"base_url"`
	Token    string `json:"token"`
	TokenEnv string `json:"token_env"`
	// TokenURL：MIO-TOKEN-20261209 —— 按组 token 自取地址。
	//   留空时自动用 middle_url + "/api/mio/token"；两者都没有才回退 token/token_env。
	TokenURL    string  `json:"token_url"`
	AgentConfig string  `json:"agent_config"`
	TimeoutS    float64 `json:"timeout_s"`
}

type FilesConfig struct {
	MaxCount   int `json:"max_count"`
	MaxFileMB  int `json:"max_file_mb"`
	MaxTotalMB int `json:"max_total_mb"`
}

// CapabilitiesConfig 控制宿主软件能力上报。
// auto  ：探测宿主软件并按 cap_rules.json 归一化（默认）
// config：只用 include，不探测
// off   ：不上报 software/caps
type CapabilitiesConfig struct {
	Mode      string   `json:"mode"`
	Include   []string `json:"include"`
	Exclude   []string `json:"exclude"`
	RefreshS  float64  `json:"refresh_s"`
	RulesFile string   `json:"rules_file"`
}

type Config struct {
	AgentID         string             `json:"agent_id"`
	Adapter         string             `json:"adapter"`
	Group           string             `json:"group"`
	MiddleURL       string             `json:"middle_url"`
	EnrollmentToken string             `json:"enrollment_token"`
	Host            string             `json:"host"`
	MQTT            MQTTConfig         `json:"channel"`
	CACert          string             `json:"ca_cert"`
	LogFile         string             `json:"log_file"`
	WorkBuddy       WorkBuddyConfig    `json:"workbuddy"`
	DSH             DSHConfig          `json:"dsh"`
	Codex           CodexConfig        `json:"codex"`
	Claude          ClaudeConfig       `json:"claude"`
	OpenClaw        OpenClawConfig     `json:"openclaw"`
	Qoder           QoderConfig        `json:"qoder"`
	MIO             MIOConfig          `json:"storage"`
	Files           FilesConfig        `json:"files"`
	Capabilities    CapabilitiesConfig `json:"capabilities"`
	Access          AccessConfig       `json:"access"`
	Quark           QuarkConfig        `json:"quark"`

	path string
	dir  string
}

// UnmarshalJSON 兼容旧配置键名：新配置用 channel/storage，
// 老配置（历史机器上未迁移的 config.json）仍写 mqtt/mio，这里做一次回退填充，
// 保证新旧配置都能被同一份程序读取，避免升级时把别的机器配死。
func (c *Config) UnmarshalJSON(data []byte) error {
	type plain Config
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*c = Config(p)

	needChannel := c.MQTT.Host == ""
	needStorage := c.MIO.BaseURL == ""
	if !needChannel && !needStorage {
		return nil
	}

	var legacy struct {
		MQTT *MQTTConfig `json:"mqtt"`
		MIO  *MIOConfig  `json:"mio"`
	}
	if err := json.Unmarshal(data, &legacy); err != nil {
		return nil
	}
	if needChannel && legacy.MQTT != nil {
		c.MQTT = *legacy.MQTT
	}
	if needStorage && legacy.MIO != nil {
		c.MIO = *legacy.MIO
	}
	return nil
}

var agentIDRe = regexp.MustCompile(`^agent-[0-9]+$`)

func executableDir() string {
	exe, err := os.Executable()
	if err != nil {
		wd, _ := os.Getwd()
		return wd
	}
	return filepath.Dir(exe)
}

func loadConfig(path string) (*Config, error) {
	if path == "" {
		path = filepath.Join(executableDir(), "config.json")
	}
	abs, _ := filepath.Abs(path)
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", abs, err)
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", abs, err)
	}
	c.path = abs
	c.dir = filepath.Dir(abs)
	c.applyDefaults()
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) applyDefaults() {
	if c.Group == "" {
		c.Group = "default"
	}
	if c.Host == "" {
		c.Host, _ = os.Hostname()
	}
	c.Host = strings.TrimSpace(c.Host)
	if c.MQTT.Port == 0 {
		c.MQTT.Port = 8883
		c.MQTT.TLS = true
		if c.MQTT.TLSPort == 0 {
			c.MQTT.TLSPort = 8883
		}
	}
	if c.MQTT.TLSPort == 0 {
		c.MQTT.TLSPort = 8883
	}
	if c.MQTT.QoS == 0 {
		c.MQTT.QoS = 1
	}
	if c.CACert == "" {
		c.CACert = "certs/ca.crt"
	}
	if !filepath.IsAbs(c.CACert) {
		c.CACert = filepath.Join(c.dir, c.CACert)
	}
	if c.LogFile == "" {
		c.LogFile = "bridge.log"
	}
	if !filepath.IsAbs(c.LogFile) {
		c.LogFile = filepath.Join(c.dir, c.LogFile)
	}
	if strings.TrimSpace(c.WorkBuddy.GatewayURL) == "" {
		c.WorkBuddy.GatewayURL = "auto"
	}
	for _, dir := range []*string{&c.WorkBuddy.Cwd, &c.DSH.Cwd, &c.Codex.Cwd, &c.Qoder.Cwd, &c.OpenClaw.Cwd} {
		if strings.TrimSpace(*dir) != "" && !filepath.IsAbs(*dir) {
			*dir = filepath.Join(c.dir, *dir)
		}
	}
	if c.WorkBuddy.GatewayRefreshS == 0 {
		c.WorkBuddy.GatewayRefreshS = 60
	}
	if c.WorkBuddy.GatewayProbeTimeout == 0 {
		c.WorkBuddy.GatewayProbeTimeout = 2
	}
	if c.WorkBuddy.TimeoutS == 0 {
		c.WorkBuddy.TimeoutS = 600
	}
	if c.DSH.InstallDir == "" {
		c.DSH.InstallDir = `D:/Program Files (x86)/DSH`
	}
	if strings.TrimSpace(c.DSH.Command) == "" {
		for _, name := range []string{"dsh.cmd", "dsh.exe"} {
			p := filepath.Join(c.DSH.InstallDir, "resources", "runtime", "cli", "bin", name)
			if _, err := os.Stat(p); err == nil {
				c.DSH.Command = p
				break
			}
		}
	}
	if c.DSH.Profile == "" {
		c.DSH.Profile = "headless"
	}
	if c.DSH.TimeoutS == 0 {
		c.DSH.TimeoutS = 900
	}
	if c.DSH.MaxOutputChars == 0 {
		c.DSH.MaxOutputChars = 60000
	}
	if c.Codex.TimeoutS == 0 {
		// FIX-BIGATTACH-20261126：600s 读大附件不够（832KB 超时），默认 840s；
		// codex.Run 里还会按附件字节动态上调，封顶 840（bridgeTaskTimeout=900s 兜底）。
		c.Codex.TimeoutS = 840
	}
	// SANDBOX-20261127：默认 danger-full-access。
	//
	// 现场（12509 在 19914 上做的 A/B 实测，同机/同一条 curl/同一次会话）：
	//   --sandbox workspace-write   → curl 报 schannel SEC_E_NO_CREDENTIALS，CODE=000
	//   --sandbox danger-full-access → CODE=200
	// codex 自报 `sandbox: workspace-write [...](network access enabled)` ——
	// 网络是开的却拿不到凭据，说明该沙箱模式挡的是 schannel 访问凭据/证书存储。
	// 桥节点是专用机、产物已由 uploadOutputs 显式回收，故默认全开；
	// 需要收紧时在 config.json 里显式写 "sandbox": "workspace-write"。
	if c.Codex.Sandbox == "" {
		c.Codex.Sandbox = "danger-full-access"
	}
	if c.Codex.Sandbox == "workspace-write" || c.Codex.Sandbox == "read-only" {
		// 显式配了收紧模式 → 明确告警：codex 子进程里任何 TLS 都会失败。
		// （配置在 logger 建立之前加载，这里只能写 stderr。）
		fmt.Fprintf(os.Stderr, "WARN codex.sandbox=%q: codex 子进程将无法访问凭据/证书存储，"+
			"其 shell 内的 TLS 请求会报 schannel SEC_E_NO_CREDENTIALS；"+
			"需要 codex 自己联网时请改成 danger-full-access\n", c.Codex.Sandbox)
	}
	if c.Qoder.TimeoutS == 0 {
		c.Qoder.TimeoutS = 900
	}
	if c.Qoder.OutputFormat == "" {
		c.Qoder.OutputFormat = "stream-json"
	}
	if c.Qoder.PermissionMode == "" {
		c.Qoder.PermissionMode = "accept_edits"
	}
	if c.Qoder.MaxOutputChars == 0 {
		c.Qoder.MaxOutputChars = 60000
	}
	if c.Qoder.LoginCheckTimeoutS == 0 {
		c.Qoder.LoginCheckTimeoutS = 30
	}
	if c.OpenClaw.HealthTimeoutS == 0 {
		c.OpenClaw.HealthTimeoutS = 30
	}
	if c.OpenClaw.AgentTimeoutS == 0 {
		c.OpenClaw.AgentTimeoutS = int(c.OpenClaw.TimeoutS) - 30
		if c.OpenClaw.AgentTimeoutS < 60 {
			c.OpenClaw.AgentTimeoutS = 60
		}
	}
	if c.OpenClaw.TimeoutS == 0 {
		c.OpenClaw.TimeoutS = 600
	}
	if c.OpenClaw.MaxOutput == 0 {
		c.OpenClaw.MaxOutput = 60000
	}
	if c.MIO.TimeoutS == 0 {
		c.MIO.TimeoutS = 120
	}
	if c.MIO.TokenEnv == "" {
		c.MIO.TokenEnv = "STORAGE_TOKEN"
	}
	if c.Files.MaxCount == 0 {
		c.Files.MaxCount = 50
	}
	if c.Files.MaxFileMB == 0 {
		c.Files.MaxFileMB = 200
	}
	if c.Files.MaxTotalMB == 0 {
		c.Files.MaxTotalMB = 500
	}
	if c.Capabilities.Mode == "" {
		c.Capabilities.Mode = "auto"
	}
	c.Capabilities.Mode = strings.ToLower(strings.TrimSpace(c.Capabilities.Mode))
	if c.Capabilities.RefreshS <= 0 {
		c.Capabilities.RefreshS = 600
	}
	if c.Capabilities.RulesFile != "" && !filepath.IsAbs(c.Capabilities.RulesFile) {
		c.Capabilities.RulesFile = filepath.Join(c.dir, c.Capabilities.RulesFile)
	}
	// DOMAIN-20261225：中间服务地址默认走正式域名（旧值是裸 IP:14410 自签证书）。
	//   配置里写了 middle_url 就用配置的；显式留空也按默认处理（禁用需写 disabled）。
	if strings.TrimSpace(c.MiddleURL) == "" {
		c.MiddleURL = defaultMiddleURL
	}
	c.MiddleURL = strings.TrimRight(strings.TrimSpace(c.MiddleURL), "/")
	// QUARK-20261225：夸克平台地址与探测超时默认值。
	if strings.TrimSpace(c.Quark.BaseURL) == "" {
		c.Quark.BaseURL = defaultQuarkBaseURL
	}
	c.Quark.BaseURL = strings.TrimRight(strings.TrimSpace(c.Quark.BaseURL), "/")
	if c.Quark.TimeoutS <= 0 {
		c.Quark.TimeoutS = 8
	}
	// ACCESS-20261225：权限探测缓存默认 10 分钟（与 capabilities.refresh_s 同量级）。
	if c.Access.RefreshS <= 0 {
		c.Access.RefreshS = 600
	}
}

// 平台正式域名（换环境只改这里；IP/自签地址仍被 apiTLS 兼容）。
const (
	defaultMiddleURL    = "https://ai.modelatom.cn"
	defaultQuarkBaseURL = "https://console.modelatom.cn"
)

// apiTLS 返回调平台/中间服务 API 的 TLS 配置：
//
//	*.modelatom.cn 走系统根证书严格校验（正式证书）；
//	裸 IP / 其它域名保持跳过校验（历史环境是内网自签证书，不能一刀切收紧）。
func apiTLS(base string) *tls.Config {
	host := strings.ToLower(strings.TrimSpace(base))
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	if j := strings.IndexAny(host, "/:"); j >= 0 {
		host = host[:j]
	}
	if host == "modelatom.cn" || strings.HasSuffix(host, ".modelatom.cn") {
		return &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}
}

func (c *Config) validate() error {
	c.AgentID = strings.TrimSpace(c.AgentID)
	if !agentIDRe.MatchString(c.AgentID) {
		return fmt.Errorf("agent_id must look like agent-19820 (digits only), got %q", c.AgentID)
	}
	if c.MQTT.Username == "" || strings.Contains(c.MQTT.Username, "REPLACE_ME") {
		return fmt.Errorf("config.json 未填：mqtt.username 为空或 REPLACE_ME")
	}
	if c.MQTT.Password == "" || strings.Contains(c.MQTT.Password, "REPLACE_ME") {
		return fmt.Errorf("config.json 未填：mqtt.password 为空或 REPLACE_ME")
	}
	switch c.Capabilities.Mode {
	case "auto", "config", "off":
	default:
		return fmt.Errorf("capabilities.mode 必须是 auto/config/off，got %q", c.Capabilities.Mode)
	}
	return nil
}

func (c *Config) gatewayAuto() bool {
	if c.WorkBuddy.GatewayAuto == nil {
		return true
	}
	return *c.WorkBuddy.GatewayAuto
}

func (c *Config) osName() string {
	if runtime.GOOS == "windows" {
		return "nt"
	}
	return runtime.GOOS
}
