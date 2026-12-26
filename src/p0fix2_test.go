package main

// P0 回改回归测试（19913 第二轮复评对应：T04 接收方幂等/终态回放）
// 只测记录与状态映射，不触发 MQTT 发布。

import (
	"fmt"
	"testing"
	"time"
)

func newTestAgent() *Agent {
	return &Agent{
		seen: map[string]*seenRec{},
	}
}

// T04a：原子预留——task 键命中即 dup，且不产生孤儿 msgID 键。
func TestReserveSeenAtomic(t *testing.T) {
	a := newTestAgent()
	rec1, dup := a.reserveSeen("m1", "task:s1:t1", time.Hour)
	if dup || rec1 == nil {
		t.Fatal("first reserve must be fresh")
	}
	rec2, dup := a.reserveSeen("m2", "task:s1:t1", time.Hour) // 换 msg_id 重投同一 task
	if !dup || rec2 != rec1 {
		t.Fatal("task-key retry must hit the same record")
	}
	// R7：孤儿键——m2 未被写入
	if _, ok := a.seen["m2"]; ok {
		t.Fatal("duplicate retry must not insert its msg_id (orphan key)")
	}
	// 来源命名空间：不同来源同 task_id 不合并
	if _, dup := a.reserveSeen("m9", "task:s2:t1", time.Hour); dup {
		t.Fatal("same task_id from a different source must not collide")
	}
}

// T04b：busy/拒收回滚后同 id 可重试。
func TestReleaseSeenAllowsRetry(t *testing.T) {
	a := newTestAgent()
	rec, _ := a.reserveSeen("m1", "task:s1:t1", time.Hour)
	a.releaseSeen(rec)
	if _, dup := a.reserveSeen("m1", "task:s1:t1", time.Hour); dup {
		t.Fatal("released reservation must be retryable")
	}
}

// T04c：终态归一 done/failed（completed → done），回放帧保留语义字段。
func TestRecordTerminalNormalization(t *testing.T) {
	a := newTestAgent()
	a.reserveSeen("m1", "task:s1:t1", time.Hour)
	a.recordTerminal("m1", a.seen["m1"], map[string]any{
		"status": "completed", "ok": true, "content": "答案",
		"session_id": "s-1", "ref_msg_id": "m1",
	})
	rec := a.seen["m1"]
	if rec == nil || rec.state != "done" {
		t.Fatalf("completed must normalize to state=done, got %+v", rec)
	}
	if got := asString(rec.term["content"]); got != "答案" {
		t.Fatalf("terminal frame must cache content, got %q", got)
	}
	if _, ok := rec.term["session_id"]; !ok {
		t.Fatal("terminal frame must keep semantic fields")
	}
	// 失败态
	a.reserveSeen("m2", "task:s1:t2", time.Hour)
	a.recordTerminal("m2", a.seen["m2"], map[string]any{"status": "failed", "error": "codex_error", "content": "ERROR[x]"})
	if got := a.seen["m2"].state; got != "failed" {
		t.Fatalf("failed status must stay failed, got %q", got)
	}
}

// T04d：容量驱动的清扫里，执行中(accepted)记录必须保留，空闲过期记录可清。
func TestPurgeSkipsAccepted(t *testing.T) {
	a := newTestAgent()
	rec, _ := a.reserveSeen("m1", "", time.Millisecond)
	a.setAccepted(rec)
	rec.at = time.Now().Add(-time.Hour) // 早已过期
	idle := &seenRec{wireID: "m2", at: time.Now().Add(-time.Hour)}
	a.seen["m2"] = idle
	// 塞到超过容量阈值，触发清扫
	for i := 0; i < dedupCap+20; i++ {
		k := fmt.Sprintf("fill-%d", i)
		a.seen[k] = &seenRec{wireID: k, at: time.Now().Add(-time.Hour)}
	}
	a.purgeSeenLocked(time.Now(), time.Millisecond)
	if _, ok := a.seen["m1"]; !ok {
		t.Fatal("accepted record must survive capacity purge")
	}
	if _, ok := a.seen["m2"]; ok {
		t.Fatal("idle expired record must be purged")
	}
}
