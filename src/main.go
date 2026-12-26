package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

var bridgeVersion = "1.2.0-go-20261225"

func main() {
	configPath := flag.String("config", "", "config.json 路径；默认取 exe 同目录")
	adapterName := flag.String("adapter", "", "workbuddy / dsh / codex / claude / qoder；默认读 config.adapter，再退化 workbuddy")
	doctor := flag.Bool("doctor", false, "只做健康检查并打印 JSON，不启动 MQTT")
	showVersion := flag.Bool("version", false, "打印版本")
	probeWB := flag.Bool("probe-wb", false, "只探测 WorkBuddy 网关(进程/端口/密码来源/鉴权)，打印 JSON")
	flag.Parse()

	if *showVersion {
		fmt.Printf("BridgeGo %s (adapter=%s)\n", bridgeVersion, *adapterName)
		return
	}
	// --probe-wb 不依赖配置文件，先于 config 加载执行，
	// 便于在目标机上直接验证 WorkBuddy 网关发现链路。
	if *probeWB {
		out := probeWorkBuddyGateways(nil)
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return
	}

	cfg, err := loadConfig(*configPath)
	if err == nil {
		if berr := bootstrapGroup(cfg); berr != nil {
			fmt.Printf("[BOOTSTRAP] enroll failed: %v\n", berr)
			os.Exit(1)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		os.Exit(2)
	}
	log := NewLogger(cfg.LogFile)
	defer log.Close()
	log.Printf("%s", enrollCacheSummary(cfg))
	log.Printf("BridgeGo %s adapter=%s agent=%s host=%s", bridgeVersion,
		firstNonEmpty(*adapterName, cfg.Adapter, "workbuddy"), cfg.AgentID, cfg.Host)

	adapter, err := buildAdapter(cfg, log, firstNonEmpty(*adapterName, cfg.Adapter, "workbuddy"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "adapter error:", err)
		os.Exit(2)
	}
	if *doctor {
		ok := adapter.Healthy(true)
		caps, count, source, capErr := detectCaps(cfg)
		out := map[string]any{
			"ok": ok, "adapter": adapter.Key(), "version": adapter.Version(),
			"detail": adapter.HealthDetail(), "health_version": adapter.HealthVersion(),
			"config":   cfg.path,
			"software": caps, "caps": caps, "software_count": count,
			"skills": sanitizeSkills(adapter.Software()), "caps_source": source,
			// ACCESS-20261225：四条通道权限（force=true 跳过缓存，现场排障要看实时值）
			"access": AccessSnapshot(cfg, true),
			// DOMAIN-20261225：把生效的域名配置一并打出来，方便核对没有回落到裸 IP
			"middle_url": cfg.MiddleURL, "quark_base": cfg.Quark.BaseURL,
			"mio_base": cfg.MIO.BaseURL, "mqtt_host": cfg.MQTT.Host,
		}
		if capErr != "" {
			out["caps_error"] = capErr
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		if !ok {
			os.Exit(1)
		}
		return
	}

	release, ok := singleInstance("bridge-go-" + adapter.Key() + "-" + cfg.AgentID)
	if !ok {
		log.Printf("another %s bridge is already running for %s; exit", adapter.Key(), cfg.AgentID)
		fmt.Fprintf(os.Stderr, "another %s bridge is already running for %s\n", adapter.Key(), cfg.AgentID)
		return
	}
	defer release()

	mioCACert = cfg.CACert
	mioClientCert = cfg.MQTT.ClientCert
	mioClientKey = cfg.MQTT.ClientKey
	agent := newAgent(cfg, log, adapter)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		s := <-sig
		log.Printf("signal %v", s)
		agent.Stop()
	}()
	if err := agent.Run(); err != nil {
		log.Printf("fatal: %v", err)
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
	log.Printf("stopped")
}

func buildAdapter(cfg *Config, log *Logger, name string) (Adapter, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "workbuddy", "wb":
		return NewWorkBuddyAdapter(cfg, log), nil
	case "dsh", "deepseek", "deepseek_harness":
		return NewDSHAdapter(cfg, log), nil
	case "codex", "openai_codex":
		return NewCodexAdapter(cfg, log), nil
	case "claude", "anthropic", "claude-code":
		return NewClaudeAdapter(cfg, log), nil
	case "qoder", "qoder-cn", "qoderclicn":
		return NewQoderAdapter(cfg, log), nil
	case "openclaw", "oc":
		return NewOpenClawAdapter(cfg, log), nil
	default:
		return nil, fmt.Errorf("unsupported adapter %q (supported: workbuddy, dsh, codex, claude, qoder, openclaw)", name)
	}
}
