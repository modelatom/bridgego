package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// cap_rules.json 与 agent/host_info.py 的 CAP_RULES 保持同一口径。
// 编译时嵌入，部署只需一个 exe；也可用 capabilities.rules_file 覆盖。
//
//go:embed cap_rules.json
var embeddedCapRules []byte

type CapRule struct {
	Tag      string   `json:"tag"`
	Keywords []string `json:"keywords"`
}

// 适配器身份不是宿主软件能力，禁止进入 software/caps。
var forbiddenCapTags = map[string]bool{
	"CODEX": true, "OPENAI_CODEX": true,
	"WORKBUDDY":        true,
	"DEEPSEEK_HARNESS": true, "DSH": true,
	"BRIDGE": true, "MOCK_BODY": true, "CODEX_MOCK_BODY": true,
}

func loadCapRules(path string) ([]CapRule, error) {
	data := embeddedCapRules
	if strings.TrimSpace(path) != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read cap rules %s: %w", path, err)
		}
		data = b
	}
	var rules []CapRule
	if err := json.Unmarshal(data, &rules); err != nil {
		return nil, fmt.Errorf("parse cap rules: %w", err)
	}
	return rules, nil
}

func normalizeCap(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '_' || r == '-' || r == ' ' || r == '/' || r == '.':
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	for strings.Contains(out, "__") {
		out = strings.ReplaceAll(out, "__", "_")
	}
	if len(out) > 40 {
		out = out[:40]
	}
	return out
}

func capTagsFromNames(names []string, rules []CapRule) []string {
	low := make([]string, 0, len(names))
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		if n != "" {
			low = append(low, n)
		}
	}
	tags := map[string]bool{}
	for _, rule := range rules {
		tag := normalizeCap(rule.Tag)
		if tag == "" || forbiddenCapTags[tag] {
			continue
		}
		for _, kw := range rule.Keywords {
			kw = strings.ToLower(strings.TrimSpace(kw))
			if kw == "" {
				continue
			}
			for _, n := range low {
				if !strings.Contains(n, kw) {
					continue
				}
				// “Visual Studio Code” 不能同时命中 VS。
				if tag == "VS" && strings.Contains(n, "visual studio code") {
					continue
				}
				tags[tag] = true
				break
			}
		}
	}
	out := make([]string, 0, len(tags))
	for t := range tags {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

func sanitizeCaps(in []string, exclude map[string]bool) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, x := range in {
		c := normalizeCap(x)
		if c == "" || forbiddenCapTags[c] {
			continue
		}
		if exclude != nil && exclude[c] {
			continue
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	sort.Strings(out)
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func sanitizeSkills(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, x := range in {
		c := normalizeCap(x)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

func excludeSet(in []string) map[string]bool {
	m := map[string]bool{}
	for _, x := range in {
		if c := normalizeCap(x); c != "" {
			m[c] = true
		}
	}
	return m
}

func applyCapabilityConfig(mode string, probed []string, include, exclude []string) []string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "auto"
	}
	base := []string{}
	if mode == "auto" {
		base = append(base, probed...)
	}
	base = append(base, include...)
	return sanitizeCaps(base, excludeSet(exclude))
}

func (c *Config) capRulesPath() string {
	p := strings.TrimSpace(c.Capabilities.RulesFile)
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.dir, p)
}

// detectCaps 返回：能力标签、探测到的软件条目数、来源、错误。
// 来源：probe / mixed / config / off。
func detectCaps(cfg *Config) ([]string, int, string, string) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Capabilities.Mode))
	if mode == "" {
		mode = "auto"
	}
	if mode == "off" {
		return []string{}, 0, "off", ""
	}
	rules, ruleErr := loadCapRules(cfg.capRulesPath())
	names := []string{}
	var probeErr error
	probed := []string{}
	source := "config"
	if mode == "auto" {
		names, probeErr = detectSoftwareNames()
		probed = capTagsFromNames(names, rules)
		source = "probe"
		if len(cfg.Capabilities.Include) > 0 || len(cfg.Capabilities.Exclude) > 0 {
			source = "mixed"
		}
	}
	caps := applyCapabilityConfig(mode, probed, cfg.Capabilities.Include, cfg.Capabilities.Exclude)
	// ACCESS-20261225：access.ssh/zt/et/quark=false 的通道能力不进 caps（平台不派该通道任务）。
	caps = accessGate(cfg, caps)
	errs := []string{}
	if ruleErr != nil {
		errs = append(errs, ruleErr.Error())
	}
	if probeErr != nil {
		errs = append(errs, probeErr.Error())
	}
	return caps, len(names), source, strings.Join(errs, "; ")
}
