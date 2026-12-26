package main

import (
	"context"
	"path/filepath"
	"testing"
)

func TestCapTagsFromNames(t *testing.T) {
	rules, err := loadCapRules("")
	if err != nil {
		t.Fatal(err)
	}
	got := capTagsFromNames([]string{
		"Microsoft Visual Studio Code",
		"Microsoft Visual Studio Professional 2017",
		"MATLAB R2023b",
		"Python 3.12.0",
		"Microsoft Office Professional Plus 2019",
	}, rules)
	want := []string{"MATLAB", "OFFICE", "PYTHON", "VS", "VSC"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestSanitizeCapsRejectsAdapterNames(t *testing.T) {
	got := sanitizeCaps([]string{"CODEX", "workbuddy", "DEEPSEEK_HARNESS", "matlab", "git", "MATLAB"}, nil)
	if len(got) != 2 || got[0] != "GIT" || got[1] != "MATLAB" {
		t.Fatalf("unexpected caps: %v", got)
	}
}

func TestApplyCapabilityConfig(t *testing.T) {
	got := applyCapabilityConfig("auto", []string{"MATLAB", "PYTHON", "OFFICE"}, []string{"GIT"}, []string{"OFFICE"})
	want := []string{"GIT", "MATLAB", "PYTHON"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

type fakeAdapter struct {
	key    string
	skills []string
}

func (f *fakeAdapter) Key() string                             { return f.key }
func (f *fakeAdapter) Software() []string                      { return f.skills }
func (f *fakeAdapter) Version() string                         { return "test" }
func (f *fakeAdapter) UnavailableReason() string               { return "" }
func (f *fakeAdapter) Healthy(bool) bool                       { return true }
func (f *fakeAdapter) HealthDetail() string                    { return "" }
func (f *fakeAdapter) HealthVersion() string                   { return "test" }
func (f *fakeAdapter) AnnounceExtra() map[string]any           { return nil }
func (f *fakeAdapter) HeartbeatExtra() map[string]any          { return nil }
func (f *fakeAdapter) StateExtra() map[string]any              { return nil }
func (f *fakeAdapter) SupportsFiles() bool                     { return true }
func (f *fakeAdapter) WorkDir(map[string]any) (string, string) { return "", "" }
func (f *fakeAdapter) Run(context.Context, string, map[string]any, PreparedInputs) TaskResult {
	return TaskResult{OK: true}
}

func TestAnnounceSnapshotSeparatesAdapterFromCaps(t *testing.T) {
	dir := t.TempDir()
	log := NewLogger(filepath.Join(dir, "test.log"))
	defer log.Close()
	cfg := &Config{
		AgentID: "agent-19900", Host: "host-a", Group: "default",
		Capabilities: CapabilitiesConfig{Mode: "config", Include: []string{"MATLAB", "GIT", "CODEX"}},
	}
	cfg.dir = dir
	a := &Agent{cfg: cfg, log: log, adapter: &fakeAdapter{key: "codex", skills: []string{"CODEX", "OPENAI_CODEX"}}}
	snap := a.announceSnapshot()

	for _, field := range []string{"software", "caps"} {
		list, _ := snap[field].([]string)
		for _, x := range list {
			if x == "CODEX" || x == "OPENAI_CODEX" || x == "WORKBUDDY" || x == "DSH" {
				t.Fatalf("%s leaked adapter name: %v", field, list)
			}
		}
	}
	if snap["adapter"] != "codex" {
		t.Fatalf("adapter=%v", snap["adapter"])
	}
	skills, _ := snap["skills"].([]string)
	if len(skills) == 0 || skills[0] != "CODEX" {
		t.Fatalf("skills=%v", skills)
	}
	if snap["caps_source"] != "config" {
		t.Fatalf("caps_source=%v", snap["caps_source"])
	}
}
