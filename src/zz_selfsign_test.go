package main

// 临时自测工具：生成一条带 832KB 附件的已签名 task 帧（FIX-BIGATTACH 自测用）。
// 用法: TEST_FID=... TEST_MSG=... TEST_OUT=... go test -run TestSelfSignBig -v
// 用完即删（zz_selfsign_test.go 仅测试期存在，不参与 go build）。

import (
	"encoding/json"
	"os"
	"testing"
)

func TestSelfSignBig(t *testing.T) {
	fid := os.Getenv("TEST_FID")
	msg := os.Getenv("TEST_MSG")
	out := os.Getenv("TEST_OUT")
	if fid == "" || msg == "" || out == "" {
		t.Skip("TEST_FID/TEST_MSG/TEST_OUT not set")
	}
	payload := map[string]any{
		"msg":     msg,
		"task_id": os.Getenv("TEST_TASKID"),
		"files":   []any{map[string]any{"file_id": fid, "name": "big_attach_test.md"}},
	}
	env := makeEnvelope("agent-19914", "task", payload, os.Getenv("TEST_MSGID"))
	env = signEnvelope(env, "test-secret")
	b, err := json.MarshalIndent(env, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, b, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s (%d bytes)", out, len(b))
}
