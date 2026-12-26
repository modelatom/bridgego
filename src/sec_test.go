package main

// SEC 回归（Bridge）：入站验签 + 时间窗

import (
	"testing"
	"time"
)

func secEnv(id string, ts float64, payload map[string]any) map[string]any {
	return map[string]any{
		"msg_id":    id,
		"timestamp": ts,
		"payload":   payload,
	}
}

func TestSecBridgeVerify(t *testing.T) {
	secret := "s3cret"
	now := float64(time.Now().UnixNano()) / 1e9

	// 合法
	env := signEnvelope(secEnv("m1", now, map[string]any{"msg": "hi", "sender": "agent-9"}), secret)
	if ok, why := verifyEnvelope(env, secret); !ok {
		t.Fatalf("valid envelope must pass, got %q", why)
	}
	// 篡改
	env2 := signEnvelope(secEnv("m2", now, map[string]any{"msg": "hi"}), secret)
	env2["payload"].(map[string]any)["msg"] = "evil"
	if ok, _ := verifyEnvelope(env2, secret); ok {
		t.Fatal("tampered envelope must be rejected")
	}
	// 无签名
	if ok, _ := verifyEnvelope(secEnv("m3", now, map[string]any{"msg": "x"}), secret); ok {
		t.Fatal("unsigned envelope must be rejected")
	}
	// 超时间窗（>120s）
	env4 := signEnvelope(secEnv("m4", now-600, map[string]any{"msg": "x"}), secret)
	if ok, _ := verifyEnvelope(env4, secret); ok {
		t.Fatal("stale envelope must be rejected")
	}
	// 错密钥
	if ok, _ := verifyEnvelope(env, "wrong"); ok {
		t.Fatal("wrong secret must be rejected")
	}
}
