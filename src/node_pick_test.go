package main

// node_pick_test.go —— NODE-PICK-20261124 的回归测试。
//
// 重点验证：PATH 里混有低版本 node（如 Amesim 的 v12）时，
// pickModernNode 必须跳过它、选中 >=16 的版本。

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestPickModernNode 在真实机器上跑：找到合格 node 时，主版本必须 >= 16，
// 且不能是 Simcenter/Amesim 这类工控目录。
func TestPickModernNode(t *testing.T) {
	dir, ver, ok := pickModernNode(defaultNodeMinMajor, "")
	if !ok {
		t.Skip("本机没有 >=16 的 node，跳过（环境不满足，不算失败）")
	}
	if dir == "" {
		t.Fatalf("ok=true 但 dir 为空")
	}
	maj, _ := parseNodeVersion(ver)
	if maj < defaultNodeMinMajor {
		t.Fatalf("选中的 node 版本不合格: %q (major=%d)", ver, maj)
	}
	low := stringsLower(dir)
	for _, bad := range []string{"simcenter", "amesim", "ansys", "nx", "hypermesh"} {
		if contains(low, bad) {
			t.Fatalf("误选了工控软件自带的 node: %s (%s)", dir, ver)
		}
	}
	t.Logf("选中 node: dir=%s version=%s", dir, ver)
}

// TestParseNodeVersion 覆盖各种 --version 输出形态。
func TestParseNodeVersion(t *testing.T) {
	cases := []struct {
		in   string
		maj  int
		want string
	}{
		{"v24.15.0\n", 24, "24.15.0"},
		{"v12.13.1", 12, "12.13.1"},
		{"", 0, ""},
		{"noise\nv18.2.0\nextra", 18, "18.2.0"},
	}
	for _, c := range cases {
		gotMaj, gotVer := parseNodeVersion(c.in)
		if gotMaj != c.maj {
			t.Fatalf("parseNodeVersion(%q) major=%d, want %d", c.in, gotMaj, c.maj)
		}
		if c.want != "" && gotVer != c.want {
			t.Fatalf("parseNodeVersion(%q) ver=%q, want %q", c.in, gotVer, c.want)
		}
	}
}

// TestPathWithPrefixDedup 验证 PATH 重建：前置目录去重、原 PATH 只保留一份。
func TestPathWithPrefixDedup(t *testing.T) {
	env := []string{"FOO=1", "PATH=c:\\old", "Bar=2"}
	out := pathWithPrefix(env, "C:\\nodejs", "c:\\nodejs", "C:\\codex")
	var pathCount int
	var last string
	for _, kv := range out {
		if len(kv) > 5 && (kv[:5] == "PATH=" || kv[:5] == "path=") {
			pathCount++
			last = kv
		}
	}
	if pathCount != 1 {
		t.Fatalf("PATH 数量=%d，应为 1；env=%v", pathCount, out)
	}
	sep := string(os.PathListSeparator)
	// 期望：nodejs 在前、codex 次之、原 PATH 兜底；重复的 c:\nodejs 被去重。
	wantPrefix := "PATH=" + `C:\nodejs` + sep + `C:\codex` + sep + `c:\old`
	if last != wantPrefix {
		t.Fatalf("PATH 内容不对:\n  got  %q\n  want %q", last, wantPrefix)
	}
}

// TestNodeCandidateDirsExplicitFirst 显式目录必须排第一。
func TestNodeCandidateDirsExplicitFirst(t *testing.T) {
	explicit := filepath.Join(os.TempDir(), "some-node")
	dirs := nodeCandidateDirs(explicit)
	if len(dirs) == 0 {
		t.Fatalf("候选为空")
	}
	if filepath.Clean(dirs[0]) != filepath.Clean(explicit) {
		t.Fatalf("显式目录未排第一: %v", dirs[:3])
	}
}

func stringsLower(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 32
		}
	}
	return string(b)
}

func contains(hay, needle string) bool {
	if len(needle) == 0 {
		return false
	}
	for i := 0; i+len(needle) <= len(hay); i++ {
		if hay[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

var _ = runtime.GOOS
