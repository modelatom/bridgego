package main

import (
	"bytes"
	"time"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

type Topics struct {
	Task      string
	Legacy    string
	Result    string
	Ready     string
	State     string
	Heartbeat string
	Announce  string
	Registry  string
}

func newTopics(group, host, agentID string) Topics {
	base := fmt.Sprintf("/cl/agent/%s/%s/%s", group, host, agentID)
	return Topics{
		Task:      base + "/task",
		Legacy:    "/cl/agent/" + agentID + "/task",
		Result:    base + "/result",
		Ready:     base + "/ready",
		State:     base + "/state",
		Heartbeat: base + "/heartbeat",
		Announce:  base + "/announce",
		Registry:  "/cl/registry/announce",
	}
}

func randHex(n int) string {
	b := make([]byte, (n+1)/2)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", n)
	}
	return hex.EncodeToString(b)[:n]
}

func makeEnvelope(agentID, mtype string, payload map[string]any, msgID string) map[string]any {
	if msgID == "" {
		msgID = agentID + "-" + randHex(12)
	}
	hop := 1
	switch mtype {
	case "heartbeat", "announce", "ready", "state":
		hop = 0
	}
	return map[string]any{
		"msg_id":    msgID,
		"trace_id":  "",
		"sender":    agentID,
		"receiver":  "middle_service",
		"type":      mtype,
		"agent_id":  agentID,
		"timestamp": float64(nowUnix()),
		"hop_count": hop,
		"origin":    "agent",
		"payload":   payload,
	}
}

func nowUnix() float64 {
	return float64(timeNowUnixNano()) / 1e9
}

// canonicalJSON 复刻 Python json.dumps(obj, sort_keys=True, ensure_ascii=False)
// 默认分隔符：", " 和 ": "。不能直接用 encoding/json，后者是紧凑格式且会转义 <>&。
func canonicalJSON(v any) (string, error) {
	var sb strings.Builder
	if err := writeCanonical(&sb, v); err != nil {
		return "", err
	}
	return sb.String(), nil
}

func writeCanonical(sb *strings.Builder, v any) error {
	switch x := v.(type) {
	case nil:
		sb.WriteString("null")
	case bool:
		if x {
			sb.WriteString("true")
		} else {
			sb.WriteString("false")
		}
	case string:
		writePyString(sb, x)
	case json.Number:
		// FIX12（19913 v5）：与 daemon PyNumber 对齐——
		// 整数原样（-0→0）；含 .eE 的按 Python str(float) 口径重排（0.00001→1e-05）
		sb.WriteString(pyNumberText(x.String()))
	case int:
		sb.WriteString(strconv.FormatInt(int64(x), 10))
	case int8:
		sb.WriteString(strconv.FormatInt(int64(x), 10))
	case int16:
		sb.WriteString(strconv.FormatInt(int64(x), 10))
	case int32:
		sb.WriteString(strconv.FormatInt(int64(x), 10))
	case int64:
		sb.WriteString(strconv.FormatInt(x, 10))
	case uint:
		sb.WriteString(strconv.FormatUint(uint64(x), 10))
	case uint8:
		sb.WriteString(strconv.FormatUint(uint64(x), 10))
	case uint16:
		sb.WriteString(strconv.FormatUint(uint64(x), 10))
	case uint32:
		sb.WriteString(strconv.FormatUint(uint64(x), 10))
	case uint64:
		sb.WriteString(strconv.FormatUint(x, 10))
	case float32:
		sb.WriteString(pyFloat(float64(x)))
	case float64:
		sb.WriteString(pyFloat(x))
	case []any:
		if len(x) == 0 {
			sb.WriteString("[]")
			return nil
		}
		sb.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				sb.WriteString(", ")
			}
			if err := writeCanonical(sb, item); err != nil {
				return err
			}
		}
		sb.WriteByte(']')
	case []string:
		sb.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				sb.WriteString(", ")
			}
			writePyString(sb, item)
		}
		sb.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if len(keys) == 0 {
			sb.WriteString("{}")
			return nil
		}
		sb.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				sb.WriteString(", ")
			}
			writePyString(sb, k)
			sb.WriteString(": ")
			if err := writeCanonical(sb, x[k]); err != nil {
				return err
			}
		}
		sb.WriteByte('}')
	case json.RawMessage:
		var obj any
		dec := json.NewDecoder(strings.NewReader(string(x)))
		dec.UseNumber()
		if err := dec.Decode(&obj); err != nil {
			return err
		}
		return writeCanonical(sb, obj)
	default:
		return fmt.Errorf("canonicalJSON: unsupported type %T", v)
	}
	return nil
}

func writePyString(sb *strings.Builder, s string) {
	sb.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			sb.WriteString(`\"`)
		case '\\':
			sb.WriteString(`\\`)
		case '\b':
			sb.WriteString(`\b`)
		case '\f':
			sb.WriteString(`\f`)
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case '\t':
			sb.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(sb, `\u%04x`, r)
			} else {
				sb.WriteRune(r)
			}
		}
	}
	sb.WriteByte('"')
}

func pyFloat(f float64) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if math.IsInf(f, 1) {
		return "Infinity"
	}
	if math.IsInf(f, -1) {
		return "-Infinity"
	}
	// Python repr 对 [-1e-4, 1e16) 用定点；其余用指数。
	abs := math.Abs(f)
	if f == 0 {
		return "0.0"
	}
	if abs >= 1e-4 && abs < 1e16 {
		s := strconv.FormatFloat(f, 'f', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0"
		}
		return s
	}
	return strconv.FormatFloat(f, 'e', -1, 64)
}

func formatTimestamp(f float64) string {
	// time.time() 在当前年代是定点小数；用 f 格式避免 Go 的 1.7e+09。
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func signEnvelope(env map[string]any, secret string) map[string]any {
	if secret == "" {
		return env
	}
	// 关键：签名必须基于“实际发出的 JSON 字节语义”——先把 payload 过一遍
	// encoding/json（积分浮点→0、typed nil→null、空数组→[]），再做规范化，
	// 否则发送端按 0.0/[] 签发、接收端按 0/null 重算，正常回包会被验签拒绝。
	norm, nerr := normalizeWireJSON(env["payload"])
	if nerr != nil {
		norm = env["payload"]
	}
	payload, _ := canonicalJSON(norm)
	base := fmt.Sprintf("%s|%s|%s", asString(env["msg_id"]), formatTimestamp(env["timestamp"].(float64)), payload)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(base))
	env["hmac"] = hex.EncodeToString(mac.Sum(nil))
	return env
}

// verifyEnvelope —— SEC（安全 P0）：入站验签（与 signEnvelope 同规范）+ 时间窗。
func verifyEnvelope(env map[string]any, secret string) (bool, string) {
	if secret == "" {
		return false, "hmac secret not configured"
	}
	got := asString(env["hmac"])
	if got == "" {
		return false, "missing hmac"
	}
	payload, err := canonicalJSON(env["payload"])
	if err != nil {
		return false, "canonical payload failed"
	}
	var ts float64
	switch v := env["timestamp"].(type) {
	case float64:
		ts = v
	case int64:
		ts = float64(v)
	case int:
		ts = float64(v)
	case json.Number: // FIX12：UseNumber 后时间戳是 json.Number，必须接收
		f, err := v.Float64()
		if err != nil {
			return false, "bad timestamp"
		}
		ts = f
	default:
		return false, "bad timestamp"
	}
	base := fmt.Sprintf("%s|%s|%s", asString(env["msg_id"]), formatTimestamp(ts), payload)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(base))
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(strings.ToLower(got)), []byte(want)) {
		return false, "HMAC verification failed"
	}
	// FIX10（19913）：与 daemon 一致，用小数秒绝对偏差（不再整秒截断）
	nowF := float64(time.Now().UnixNano()) / 1e9
	if d := nowF - ts; d > 120 || d < -120 {
		return false, "timestamp skew too large"
	}
	return true, ""
}

// normalizeWireJSON —— 把任意 Go 值归一成“线上 JSON 解析后”的形态（json.Number 精确保留）。
func normalizeWireJSON(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// pyNumberText —— Python str(number) 口径（与 daemon pyjson.PyNumber 对齐）。
func pyNumberText(s string) string {
	if !strings.ContainsAny(s, ".eE") {
		if s == "-0" {
			return "0"
		}
		return s // 整数：原样
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return s
	}
	return pyFloatText(f)
}

// pyFloatText —— Python repr(float) 近似：[-4,16) 用定点，其余科学记数，整数值补 .0。
func pyFloatText(f float64) string {
	abs := math.Abs(f)
	var s string
	if f == 0 {
		s = "0.0"
	} else if abs >= 1e-4 && abs < 1e16 {
		s = strconv.FormatFloat(f, 'f', -1, 64)
	} else {
		s = strconv.FormatFloat(f, 'e', -1, 64) // 形如 1e-05 / 1.5e+16
		s = strings.Replace(s, "e+", "e+", 1)
	}
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return s
}

func envelopeBytes(env map[string]any) ([]byte, error) {
	return json.Marshal(env)
}
