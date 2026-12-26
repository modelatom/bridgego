package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
)

func TestSigVector2(t *testing.T) {
	env := map[string]any{
		"msg_id": "m2", "timestamp": float64(1795338865.9502552),
		"payload": map[string]any{"n": int64(274), "flag": true, "path": `C:\temp\x`},
	}
	norm, _ := normalizeWireJSON(env["payload"])
	payload, _ := canonicalJSON(norm)
	base := fmt.Sprintf("%s|%s|%s", asString(env["msg_id"]), formatTimestamp(env["timestamp"].(float64)), payload)
	mac := hmac.New(sha256.New, []byte("k"))
	mac.Write([]byte(base))
	fmt.Println("GO_BASE=[" + base + "]")
	fmt.Println("GO_MAC=" + hex.EncodeToString(mac.Sum(nil)))
}
