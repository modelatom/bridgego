package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectInputEntriesIgnoresOutputFileID(t *testing.T) {
	payload := map[string]any{
		"msg": "请把结果写到 file_id=agent19913-task-result，不要当成输入下载",
	}
	if got := collectInputEntries(payload); len(got) != 0 {
		t.Fatalf("output file_id in prompt must not be treated as input: %v", got)
	}
}

func TestCollectInputEntriesExplicitAndDedup(t *testing.T) {
	payload := map[string]any{
		"msg":     "读取 input_file_id=in-1 并处理",
		"files":   []any{"in-1", "in-2"},
		"file_id": "in-2",
	}
	got := collectInputEntries(payload)
	if len(got) != 2 {
		t.Fatalf("want 2 unique inputs, got %d: %v", len(got), got)
	}
}

func TestMergeEnvOverridesPathCaseInsensitive(t *testing.T) {
	base := []string{"PATH=C:\\old", "FOO=1"}
	over := []string{"Path=C:\\new", "BAR=2"}
	got := mergeEnv(base, over)
	m := map[string]string{}
	for _, kv := range got {
		if i := strings.IndexByte(kv, '='); i >= 0 {
			m[strings.ToUpper(kv[:i])] = kv[i+1:]
		}
	}
	if m["PATH"] != "C:\\new" || m["FOO"] != "1" || m["BAR"] != "2" {
		t.Fatalf("merged env=%v", m)
	}
	if len(got) != 3 {
		t.Fatalf("duplicate keys must be collapsed, got %v", got)
	}
}

func TestWithExecutableDirPrependsPath(t *testing.T) {
	env := withExecutableDir([]string{"FOO=1", `PATH=C:\custom`}, `C:\Windows\System32\cmd.exe`, []string{"/c", "call", `C:\codex\bin\codex.cmd`})
	if len(env) != 3 || env[2] != `PATH=C:\codex\bin;C:\custom` {
		t.Fatalf("env=%v", env)
	}
}

func TestResolveAdapterWorkDirRelative(t *testing.T) {
	base := t.TempDir()
	got := resolveAdapterWorkDir(base, "workspace")
	want := filepath.Join(base, "workspace")
	if got != want {
		t.Fatalf("relative cwd = %q, want %q", got, want)
	}
	if abs := filepath.Join(base, "abs"); resolveAdapterWorkDir(base, abs) != abs {
		t.Fatalf("absolute cwd must be preserved")
	}
}
