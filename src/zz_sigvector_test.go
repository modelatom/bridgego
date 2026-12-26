package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
)

func TestSigVector(t *testing.T) {
	env := map[string]any{
		"type": "state", "msg_id": "m1", "timestamp": float64(1763952000),
		"payload": map[string]any{"status": "idle", "n": float64(1)},
	}
	norm, _ := normalizeWireJSON(env["payload"])
	payload, _ := canonicalJSON(norm)
	base := fmt.Sprintf("%s|%s|%s", asString(env["msg_id"]), formatTimestamp(env["timestamp"].(float64)), payload)
	mac := hmac.New(sha256.New, []byte("test-secret"))
	mac.Write([]byte(base))
	fmt.Println("BASE=[" + base + "]")
	fmt.Println("MAC=" + hex.EncodeToString(mac.Sum(nil)))
}
