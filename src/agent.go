package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

type TaskResult struct {
	OK        bool
	Text      string
	Status    string
	Error     string
	Detail    string
	SessionID string
	ElapsedS  float64
	Extra     map[string]any
}

type Adapter interface {
	Key() string
	Software() []string
	Version() string
	UnavailableReason() string
	Healthy(force bool) bool
	HealthDetail() string
	HealthVersion() string
	AnnounceExtra() map[string]any
	HeartbeatExtra() map[string]any
	StateExtra() map[string]any
	SupportsFiles() bool
	WorkDir(payload map[string]any) (string, string)
	Run(ctx context.Context, prompt string, payload map[string]any, prepared PreparedInputs) TaskResult
}

// bridgeTaskTimeout is a bridge-wide safety cap; tune for the deployment.
const bridgeTaskTimeout = 15 * time.Minute

// BRIDGE-HARDEN-20261119：11-18 MQTT 会话僵死复盘后的桥侧加固。
// 事故形态：进程活着、TCP Established、PUBLISH 等不到 PUBACK——
// paho 的 auto-reconnect 不触发，协议层 ping 也可能照常应答，
// 必须由应用层判定"半死会话"并强制 Disconnect→Connect 重建。
const (
	// publishFailLimit：QoS1 发布连续超时/失败 N 次 → 主动断线重建。
	publishFailLimit = 3
	// publishAckStale：QoS1 PUBACK 断供超过该时长 → 判定会话半死。
	// 健康时每 60s 的 announce(QoS1) 必然产生 PUBACK，90s = 漏一个健康周期的余量。
	publishAckStale = 90 * time.Second
	// rebuildCooldown：两次强制重建的最小间隔，broker 不可达时不反复重建。
	rebuildCooldown = 60 * time.Second
	// dedupTTL：task 幂等窗口。34580 重投风暴持续 >1h 且同一 id 重复数千次，
	// 旧 10min 窗口过期后同一 task 会被再次执行。
	dedupTTL = 6 * time.Hour
	// dedupCap：去重表上限（约 1MB），超限先清过期、再淘汰最旧。
	dedupCap = 8192

	// BRIDGE-INBOUND-20261119：入站通路自检。
	// 事故形态：订阅拿到 SUBACK 授权、publish 有 PUBACK，但 task 一条也到不了桥。
	// paho 对 SUBACK=0x80 不置错误，桥无法自证"我订上了且消息真能投进来"，
	// 只能靠自环探针（发到自己的 task 主题再收回）把这条路验活。
	inboundProbeTimeout = 12 * time.Second // 自检等待窗口
	inboundProbeEvery   = 10 * time.Minute // 通路已断时的重探间隔（不疯狂重连）
)

// FIX9/C3（19913）：duplicate 反馈总量闸（跨键限速，保护终态容量）。
type feedbackGate struct {
	mu     sync.Mutex
	tokens float64
	last   float64
	rate   float64
	burst  float64
}

func newFeedbackGate() *feedbackGate {
	return &feedbackGate{tokens: 20, last: float64(time.Now().UnixNano()) / 1e9, rate: 10, burst: 20}
}

func (g *feedbackGate) allow() bool {
	now := float64(time.Now().UnixNano()) / 1e9
	g.mu.Lock()
	defer g.mu.Unlock()
	if now > g.last {
		g.tokens += (now - g.last) * g.rate
		if g.tokens > g.burst {
			g.tokens = g.burst
		}
		g.last = now
	}
	if g.tokens < 1 {
		return false
	}
	g.tokens--
	return true
}

type Agent struct {
	cfg     *Config
	log     *Logger
	topics  Topics
	adapter Adapter
	client  mqtt.Client
	// ENROLL-CACHE-20261209：证书/鉴权失败时只强制重新 enroll 一次。
	reenrolled bool

	mu       sync.Mutex
	inflight int
	// BRIDGE-DEDUP-20261117：msg_id 去重窗口，挡住 broker 的 QoS1 重投
	rejectN  int64 // SEC：入站验签拒绝计数
	seen     map[string]*seenRec
	seenMu   sync.Mutex
	seenHits int
	fbGate   *feedbackGate // FIX9/C3：duplicate 反馈总量闸（惰性初始化）

	// BRIDGE-HARDEN-20261119：会话僵死检测与强制重建
	pubFails    int32         // atomic：连续 QoS1 发布失败计数
	lastPubOK   int64         // atomic：最近一次 QoS1 PUBACK（unix nano）
	lastRebuild int64         // atomic：最近一次强制重建（unix nano）
	rebuildCh   chan struct{} // 容量 1；Run 主循环消费，publish 侧只做非阻塞投递

	// BRIDGE-INBOUND-20261119：入站通路可观测 + 自检。
	// 之前 type 不匹配就静默 return，导致"零入站"无法区分"没收到"与"收到被丢"。
	inTotal     int64 // atomic：入站消息总数（任何类型）
	inTasks     int64 // atomic：入站 task 数
	inDropped   int64 // atomic：入站后被丢弃数（bad_json / 非 task）
	inMu        sync.Mutex
	inKinds     map[string]int // 丢弃原因 → 次数，用于聚合打印
	inLastTopic string         // 最近一次回环自检命中的主题（判定长/短哪条通）
	lastIn      int64          // atomic：最近一次收到 task（含自检回环）unix nano
	probeAt     int64          // atomic：最近一次自检发起 unix nano
	probeFails  int32          // atomic：连续自检失败次数
	probeSeq    int32          // atomic：自检序号

	stopCh chan struct{}
	// WATCHDOG-20261208：主循环心跳（unix nano）。独立 goroutine 检测"进程活着
	// 但循环卡死"的情况（历史事故：MQTT 连接在、announce/心跳全停十几天）。
	lastTick int64
	stopOnce sync.Once
	ctx      context.Context
	cancel   context.CancelFunc

	capMu     sync.Mutex
	capCaps   []string
	capAt     time.Time
	capCount  int
	capSource string
	capErr    string
}

func newAgent(cfg *Config, log *Logger, adapter Adapter) *Agent {
	ctx, cancel := context.WithCancel(context.Background())
	return &Agent{
		ctx: ctx, cancel: cancel,
		cfg:       cfg,
		log:       log,
		seen:      make(map[string]*seenRec),
		topics:    newTopics(cfg.Group, cfg.Host, cfg.AgentID),
		adapter:   adapter,
		rebuildCh: make(chan struct{}, 1),
		stopCh:    make(chan struct{}),
	}
}

// Tasks, lifecycle announcements and retained deletion use QoS 1.
func (a *Agent) qos() byte { return 1 }

func (a *Agent) publish(topic, mtype string, payload map[string]any, retain bool, msgID string) error {
	return a.publishAs(topic, mtype, "middle_service", payload, retain, msgID)
}

// publishAs 指定 envelope 的 receiver 字段。平台据 receiver 判定投递归属，
// 自环自检必须把 receiver 置成本节点，否则自检本身就会被路由判据筛掉（假失败）。
func (a *Agent) publishAs(topic, mtype, receiver string, payload map[string]any, retain bool, msgID string) (err error) {
	defer func() {
		if err != nil {
			a.log.Printf("publish %s ref=%s: %v", mtype, msgID, err)
		}
	}()
	env := makeEnvelope(a.cfg.AgentID, mtype, payload, msgID)
	if receiver != "" {
		env["receiver"] = receiver
	}
	if a.cfg.MQTT.HMACKid != "" {
		env["kid"] = a.cfg.MQTT.HMACKid
	}
	signEnvelope(env, a.cfg.MQTT.HMACSecret)
	data, err := envelopeBytes(env)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	qos, wait := byte(1), 8*time.Second
	if (mtype == "heartbeat" || mtype == "state") && asString(payload["status"]) != "offline" {
		qos, wait = 0, time.Second
	}
	c := a.client
	if c == nil || !c.IsConnectionOpen() {
		return fmt.Errorf("mqtt connection not open")
	}
	// MQTT-RELIABLE-20261208：QoS1 瞬时失败（VPN/链路抖动、PUBACK 丢失）时
	// 先做有限重试；只有重试仍失败才计入连续失败并触发重建。
	// 之前一次超时就丢弃 announce/result，平台侧表现为"节点时有时无、任务回执丢失"。
	attempts := 1
	if qos == 1 {
		attempts = 3
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			time.Sleep(time.Duration(i) * 400 * time.Millisecond)
			if cur := a.client; cur == nil || !cur.IsConnectionOpen() {
				lastErr = fmt.Errorf("mqtt connection not open")
				break
			}
		}
		token := c.Publish(topic, qos, retain, data)
		if !token.WaitTimeout(wait) {
			lastErr = fmt.Errorf("delivery unknown after %s", wait)
		} else if e := token.Error(); e != nil {
			lastErr = e
		} else {
			lastErr = nil
			break
		}
		if i+1 < attempts {
			a.log.Printf("publish retry %d/%d %s ref=%s: %v", i+1, attempts, mtype, msgID, lastErr)
		}
	}
	if lastErr != nil {
		if qos == 1 {
			a.notePubFail(fmt.Sprintf("%s ref=%s: %v", mtype, msgID, lastErr))
		}
		return lastErr
	}
	if qos == 1 {
		// 收到 PUBACK：会话存活的硬证据，刷新看门狗并复位连败计数。
		atomic.StoreInt64(&a.lastPubOK, time.Now().UnixNano())
		if atomic.SwapInt32(&a.pubFails, 0) > 0 {
			a.log.Printf("publish recovered: qos1 ack ok (mtype=%s ref=%s)", mtype, msgID)
		}
	}
	return nil
}

// notePubFail 记录一次 QoS1 发布失败；连续达阈值时向主循环请求强制重建。
// 只统计"连接声称正常但拿不到 PUBACK"的失败——连接已断的情况由 paho 自己重连。
func (a *Agent) notePubFail(why string) {
	n := atomic.AddInt32(&a.pubFails, 1)
	a.log.Printf("publish fail streak=%d/%d: %s", n, publishFailLimit, why)
	if n < publishFailLimit {
		return
	}
	select {
	case a.rebuildCh <- struct{}{}:
	default: // 已有重建请求在排队
	}
}

// forceRebuild 主动断线重建（只在 Run 主循环调用，天然串行）。
// paho 的 keepalive(30s)/ping timeout(10s) 只能发现"连不上、ping 不回"，
// 发现不了 11-18 这种"连接在、PUBACK 不回"的半死会话，这里用应用层判定兜底。
// Disconnecting() 可从任意状态进入并终止 auto-reconnect，随后 Connect() 重建；
// 重建窗口内状态机可能还在收敛（disconnecting），所以带退避重试直到接管成功。
func (a *Agent) forceRebuild(reason string) {
	now := time.Now()
	if last := atomic.LoadInt64(&a.lastRebuild); last > 0 && now.Sub(time.Unix(0, last)) < rebuildCooldown {
		return
	}
	atomic.StoreInt64(&a.lastRebuild, now.UnixNano())
	streak := atomic.SwapInt32(&a.pubFails, 0)
	a.log.Printf("mqtt force rebuild (%s): streak=%d, disconnect+connect", reason, streak)
	if a.client == nil {
		return
	}
	// 有界：quiesce 兜底，内部把状态从任意状态收敛到 disconnected。
	a.client.Disconnect(500)
	deadline := time.Now().Add(45 * time.Second)
	for {
		token := a.client.Connect()
		if token.WaitTimeout(10*time.Second) && token.Error() == nil {
			break
		}
		if time.Now().After(deadline) {
			a.log.Printf("mqtt rebuild connect not taken over yet; paho keeps retrying in background")
			break
		}
		time.Sleep(2 * time.Second)
	}
	// 垫一次时间戳：连接失败期间看门狗以 IsConnectionOpen() 为门槛不会误判；
	// 连接成功后 OnConnect 的 announce 会立刻刷新。
	atomic.StoreInt64(&a.lastPubOK, time.Now().UnixNano())
}

// offlinePayload 是正常退出/崩溃前广播的离线帧。
func (a *Agent) offlinePayload(reason string) map[string]any {
	return map[string]any{
		"agent_id": a.cfg.AgentID,
		"host":     a.cfg.Host,
		"group":    a.cfg.Group,
		"status":   "offline",
		"online":   false,
		"adapter":  a.adapter.Key(),
		"reason":   reason,
	}
}

// publishOffline 让 registry 立刻知道节点下线。
func (a *Agent) publishOffline(reason string) {
	if a.client == nil || !a.client.IsConnected() {
		return
	}
	p := a.offlinePayload(reason)
	a.publish(a.topics.Registry, "announce", p, false, "")
	a.publish(a.topics.State, "state", p, false, "")
	a.publish(a.topics.Heartbeat, "heartbeat", p, false, "")
}

// clearRetained 用零长度 retained 消息删除残留 announce。
func (a *Agent) clearRetained(topic string) {
	if a.client == nil || !a.client.IsConnected() {
		return
	}
	token := a.client.Publish(topic, a.qos(), true, []byte{})
	if !token.WaitTimeout(3 * time.Second) {
		a.log.Printf("clear retained %s timeout", topic)
	} else if err := token.Error(); err != nil {
		a.log.Printf("clear retained %s failed: %v", topic, err)
	}
}

func (a *Agent) nodeStatus() string {
	a.mu.Lock()
	busy := a.inflight > 0
	a.mu.Unlock()
	if busy {
		return "busy"
	}
	if a.adapter.Healthy(false) {
		return "ready"
	}
	return "degraded"
}

// hostCaps 返回宿主软件能力，按 capabilities.refresh_s 缓存。
// 适配器名（CODEX/WORKBUDDY/DSH）永远不进入这里。
func (a *Agent) hostCaps(force bool) ([]string, int, string, string, time.Time) {
	ttl := time.Duration(a.cfg.Capabilities.RefreshS * float64(time.Second))
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	a.capMu.Lock()
	defer a.capMu.Unlock()
	if !force && !a.capAt.IsZero() && time.Since(a.capAt) < ttl {
		return append([]string(nil), a.capCaps...), a.capCount, a.capSource, a.capErr, a.capAt
	}
	caps, count, source, capErr := detectCaps(a.cfg)
	changed := !sameCaps(a.capCaps, caps)
	a.capCaps, a.capCount, a.capSource, a.capErr = caps, count, source, capErr
	a.capAt = time.Now()
	if changed {
		a.log.Printf("host caps refreshed: source=%s software_count=%d caps=%v", source, count, caps)
	}
	if capErr != "" {
		a.log.Printf("host caps warning: %s", capErr)
	}
	return append([]string(nil), caps...), count, source, capErr, a.capAt
}

func sameCaps(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (a *Agent) announce() {
	snap := a.announceSnapshot()
	a.publish(a.topics.Announce, "announce", snap, true, "")
	a.publish(a.topics.Registry, "announce", snap, false, "")
}

func (a *Agent) announceSnapshot() map[string]any {
	caps, count, source, capErr, capAt := a.hostCaps(false)
	skills := sanitizeSkills(a.adapter.Software())
	snap := map[string]any{
		"agent_id": a.cfg.AgentID,
		"host":     a.cfg.Host,
		"group":    a.cfg.Group,
		"status":   a.nodeStatus(),
		// 适配器身份与宿主能力分开：software/caps 只放宿主软件能力。
		"adapter":        a.adapter.Key(),
		"software":       caps,
		"caps":           caps,
		"software_count": count,
		"skills":         skills,
		"caps_source":    source,
		"caps_at":        capAt.Unix(),
		"bridge_version": bridgeVersion,
		"caps_io": map[string]any{
			"mcp": false, "mio": true, "chunk": false,
			"local_path": true, "workdir": executableDir(),
		},
		"os":      a.cfg.osName(),
		"version": a.adapter.Version(),
		// ACCESS-20261225：SSH/ZT/ET/夸克 四条通道的权限快照（enabled=配置开关，ok=实测可用）。
		"access": AccessSnapshot(a.cfg, false),
		// BRIDGE-INBOUND-20261119：桥能否真正收到 task（自环自检结论）
		"inbound_ok":          atomic.LoadInt32(&a.probeFails) == 0,
		"inbound_probe_fails": atomic.LoadInt32(&a.probeFails),
		"inbound_tasks":       atomic.LoadInt64(&a.inTasks),
	}
	if capErr != "" {
		snap["caps_error"] = capErr
	}
	for k, v := range a.adapter.AnnounceExtra() {
		snap[k] = v
	}
	return snap
}

func (a *Agent) heartbeat() {
	a.mu.Lock()
	inflight := a.inflight
	a.mu.Unlock()
	healthy := a.adapter.Healthy(false)
	status := "online"
	if !healthy {
		status = "degraded"
	}
	p := map[string]any{
		"status": status, "healthy": healthy,
		"inflight": inflight, "queue_size": 0, "agent_id": a.cfg.AgentID,
		// ADAPTER-KEEP-20261116：心跳也带身份，避免 announce 过期后
		// 黄页把 WorkBuddy/Codex/DSH 退化成「通用节点」。
		"adapter": a.adapter.Key(),
		"skills":  sanitizeSkills(a.adapter.Software()),
		// ACCESS-20261225：心跳带通道权限摘要（ssh/zt/et/quark 的 ok 布尔）。
		"access": AccessSummary(AccessSnapshot(a.cfg, false)),
	}
	for k, v := range a.adapter.HeartbeatExtra() {
		p[k] = v
	}
	a.publish(a.topics.Heartbeat, "heartbeat", p, false, "")
}

func (a *Agent) state() {
	a.mu.Lock()
	inflight := a.inflight
	a.mu.Unlock()
	healthy := a.adapter.Healthy(false)
	p := map[string]any{
		"status": a.nodeStatus(), "healthy": healthy,
		"inflight": inflight, "queue_size": 0, "agent_id": a.cfg.AgentID,
		"adapter": a.adapter.Key(),
		"skills":  sanitizeSkills(a.adapter.Software()),
		// BRIDGE-INBOUND-20261119：入站通路自检结果，供平台侧判"桥能不能收到任务"。
		"inbound_ok":    atomic.LoadInt32(&a.probeFails) == 0,
		"inbound_total": atomic.LoadInt64(&a.inTotal),
		"inbound_tasks": atomic.LoadInt64(&a.inTasks),
	}
	for k, v := range a.adapter.StateExtra() {
		p[k] = v
	}
	a.publish(a.topics.State, "state", p, false, "")
}

func (a *Agent) OnConnect(client mqtt.Client) {
	a.log.Printf("mqtt connected (client_id=%s-%s)", a.cfg.AgentID, a.cfg.Host)
	// BRIDGE-HARDEN-20261119：连上即垫活看门狗，announce(QoS1) 随后会再刷新。
	atomic.StoreInt64(&a.lastPubOK, time.Now().UnixNano())
	granted := 0
	for _, topic := range []string{a.topics.Task, a.topics.Legacy} {
		if ok, _ := a.subscribeChecked(client, topic); ok {
			granted++
		}
	}
	if granted == 0 {
		a.log.Printf("WARN no task topic granted by broker (task=%s legacy=%s): 任务无法投递到本桥",
			a.topics.Task, a.topics.Legacy)
	}
	// MQTT-CB-20261208：paho 的 OnConnect 在报文路由协程里执行，
	// 在这里同步 Publish+WaitTimeout 会等一个只能由同一协程处理的 PUBACK（自锁），
	// 轻则每次重连卡 20~30s，重则整条入站停摆。全部挪到独立 goroutine。
	go func() {
		a.adapter.Healthy(true)
		a.announce()
		a.heartbeat()
		a.state()
		a.selfProbe(granted)
	}()
}

// subscribeChecked 订阅并检查 SUBACK 返回码。
// paho v1.4.3 在 SUBACK=0x80 时不置 token.Error()，只看 err 会把"被拒"当成功打印，
// 这是 1.1.10 那批"日志显示 subscribed 但收不到任务"的直接原因。
func (a *Agent) subscribeChecked(client mqtt.Client, topic string) (bool, byte) {
	token := client.Subscribe(topic, a.qos(), nil)
	if !token.WaitTimeout(8 * time.Second) {
		a.log.Printf("subscribe %s timeout", topic)
		return false, 0
	}
	if err := token.Error(); err != nil {
		a.log.Printf("subscribe %s failed: %v", topic, err)
		return false, 0
	}
	code := byte(0x01)
	if st, ok := token.(*mqtt.SubscribeToken); ok {
		if res := st.Result(); res != nil {
			if c, hit := res[topic]; hit {
				code = c
			}
		}
	}
	switch code {
	case 0x80:
		a.log.Printf("subscribe %s REJECTED (SUBACK=0x80): broker 不授权该主题，任务无法到达本桥", topic)
		return false, code
	case 0x00, 0x01, 0x02:
		a.log.Printf("subscribed %s (SUBACK=0x%02x)", topic, code)
		return true, code
	default:
		a.log.Printf("subscribe %s unknown SUBACK=0x%02x", topic, code)
		return false, code
	}
}

// selfProbe 自环投递自检：向自己的 task 主题发一条 SELF-PROBE 消息，
// 收到回环即证明 "broker 收下 → 路由 → 投给本桥订阅" 全链路通。
// 收不到说明通路断在 broker 侧（或订阅未真正生效），桥侧重连无法修复，只上报不折腾。
func (a *Agent) selfProbe(granted int) {
	time.Sleep(2 * time.Second)
	seq := atomic.AddInt32(&a.probeSeq, 1)
	id := fmt.Sprintf("SELF-PROBE-%d-%d", time.Now().Unix(), seq)
	start := time.Now()
	atomic.StoreInt64(&a.probeAt, start.UnixNano())
	// 长/短两个 task 主题各发一条：哪条回环就说明该路由通，两条都不回说明两条路都断。
	// receiver 必须置成本节点——envelope 默认 receiver=middle_service，平台若按 receiver
	// 判投递归属，用默认值会让自检本身被筛掉（假失败）。
	for _, pair := range []struct{ name, topic string }{
		{"long", a.topics.Task},
		{"short", a.topics.Legacy},
	} {
		go func(name, topic string) {
			if err := a.publishAs(topic, "task", a.cfg.AgentID, map[string]any{
				"msg":        "bridge inbound self-probe " + name,
				"self_probe": true,
			}, false, id+"-"+name); err != nil {
				a.log.Printf("inbound self-probe %s/%s publish failed: %v", id, name, err)
			}
		}(pair.name, pair.topic)
	}
	deadline := start.Add(inboundProbeTimeout)
	for time.Now().Before(deadline) {
		if atomic.LoadInt64(&a.lastIn) >= start.UnixNano() {
			atomic.StoreInt32(&a.probeFails, 0)
			a.log.Printf("inbound path OK (self-probe %s came back via %s, granted_topics=%d)",
				id, a.lastInTopic(), granted)
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	n := atomic.AddInt32(&a.probeFails, 1)
	a.log.Printf("INBOUND PATH BROKEN: self-probe %s not delivered in %s (consecutive=%d granted_topics=%d) —— 桥发得出去收不回来：broker 收下并回 PUBACK，却未把消息路由给本桥订阅（task=%s legacy=%s）",
		id, inboundProbeTimeout, n, granted, a.topics.Task, a.topics.Legacy)
}

// lastInTopic 返回最近一条回环自检命中的主题，用于判断长/短哪条路由通。
func (a *Agent) lastInTopic() string {
	a.inMu.Lock()
	defer a.inMu.Unlock()
	if a.inLastTopic == "" {
		return "unknown"
	}
	return a.inLastTopic
}

// noteInbound 记录入站流量（任何类型），让"零入站"不再是无解的盲区。
func (a *Agent) noteInbound(msg mqtt.Message) {
	n := atomic.AddInt64(&a.inTotal, 1)
	if n == 1 || n%500 == 0 {
		a.log.Printf("inbound traffic: total=%d topic=%s", n, msg.Topic())
	}
}

// noteInboundDrop 记录入站后被丢弃的消息（带原因），聚合后定时汇总打印。
func (a *Agent) noteInboundDrop(kind string) {
	atomic.AddInt64(&a.inDropped, 1)
	a.inMu.Lock()
	if a.inKinds == nil {
		a.inKinds = make(map[string]int, 8)
	}
	a.inKinds[kind]++
	a.inMu.Unlock()
}

// inboundStats 汇总入站/丢弃计数，供健康周期打印。
func (a *Agent) inboundStats() (total, tasks, dropped int64, top string) {
	total = atomic.LoadInt64(&a.inTotal)
	tasks = atomic.LoadInt64(&a.inTasks)
	dropped = atomic.LoadInt64(&a.inDropped)
	a.inMu.Lock()
	if len(a.inKinds) > 0 {
		best, bestN := "", 0
		for k, v := range a.inKinds {
			if v > bestN {
				best, bestN = k, v
			}
		}
		if best != "" {
			top = fmt.Sprintf("%s x%d", oneLine(best, 80), bestN)
		}
		// 汇总后清零，避免日志无限膨胀
		a.inKinds = make(map[string]int, 8)
	}
	a.inMu.Unlock()
	return
}

func (a *Agent) OnMessage(_ mqtt.Client, msg mqtt.Message) {
	// BRIDGE-INBOUND-20261119：任何入站先计数，避免"收到但被丢"被误判成"没收到"。
	a.noteInbound(msg)
	var env map[string]any
	// FIX11（19913 v4 P0）：入站必须 UseNumber——否则所有数字变 float64，
	// canonical 会把整数补成 2.0，与线上/发送端签名（2）不一致 → 合法 task 被判 bad_hmac。
	dec := json.NewDecoder(bytes.NewReader(msg.Payload()))
	dec.UseNumber()
	if err := dec.Decode(&env); err != nil {
		a.noteInboundDrop("bad_json@" + msg.Topic())
		return
	}
	mtype := asString(env["type"])
	if mtype != "task" {
		// 兼容兜底：部分发送方不带 type（或带 message），但 payload 里有 msg/inputs。
		// 1.1.10 之前这里直接 return 且不留日志，导致任务被静默吞掉无从定位。
		if p, ok := env["payload"].(map[string]any); ok && (mtype == "" || mtype == "message" || mtype == "task.request") {
			if asString(p["msg"]) != "" || len(collectInputEntries(p)) > 0 {
				a.log.Printf("inbound message on %s has type=%q; treating as task (compat fallback)", msg.Topic(), mtype)
				mtype = "task"
			}
		}
	}
	if mtype != "task" {
		a.noteInboundDrop(fmt.Sprintf("type=%s@%s", mtype, msg.Topic()))
		return
	}
	msgID := asString(env["msg_id"])
	// 自检回环：证明 broker→桥 这条投递通路是活的，不执行任何任务。
	if strings.HasPrefix(msgID, "SELF-PROBE-") {
		atomic.AddInt64(&a.inTasks, 1)
		atomic.StoreInt64(&a.lastIn, time.Now().UnixNano())
		a.inMu.Lock()
		a.inLastTopic = msg.Topic()
		a.inMu.Unlock()
		a.log.Printf("inbound ok: self-probe %s echoed back via %s", msgID, msg.Topic())
		return
	}
	atomic.AddInt64(&a.inTasks, 1)
	atomic.StoreInt64(&a.lastIn, time.Now().UnixNano())
	payload, _ := env["payload"].(map[string]any)
	if payload == nil {
		payload = map[string]any{}
	}
	// SEC（19913）：同一 wire 帧重投（QoS1 重复/攻击重放）静默丢弃——
	// 零额外 Publish；不同 msg_id 的合法重投才走 duplicate 回执/有界回放。
	a.seenMu.Lock()
	_, seenSame := a.seen[msgID]
	a.seenMu.Unlock()
	if seenSame {
		return
	}
	// SEC（安全 P0）：入站执行帧必须验签——伪造/过期/重放帧直接丢弃，零执行。
	if a.cfg.MQTT.HMACSecret != "" {
		if ok, why := verifyEnvelope(env, a.cfg.MQTT.HMACSecret); !ok {
			a.rejectInbound(why)
			return
		}
	} else {
		a.rejectInbound("hmac secret not configured")
		return
	}
	// BRIDGE-HARDEN-20261119：按 task id 幂等去重——除 msg_id 外再取显式任务 id，
	// 挡住"换 msg_id 重投同一任务"的回灌；窗口 6h，覆盖 34580 式小时级重投风暴
	//（旧 10min 窗口过期后同一 task 会被再次执行）。
	// P0-C/B5+R7：原子任务记录（19913 评审）
	//   ① 两键（msg_id / task:<id>）都不存在才写入——修“新 msgID 先落表、
	//      task 命中后不回滚”的孤儿键；
	//   ② 命中不再静默丢弃，回 duplicate ack（附原关联与任务状态）——静默
	//      丢弃会把“发送方等不到反馈 → 无限重投”变成黑洞；
	//   ③ 终态有限回放（见 replyDuplicate）。
	taskKey := ""
	if tid := firstNonEmpty(asString(payload["task_id"]), asString(payload["job_id"])); tid != "" {
		// P0-C/C1（19913）：task 键带来源命名空间——不同调用方同 task_id 不得串用，
		// 否则 duplicate 回放会吐出别人的缓存结果。
		src := firstNonEmpty(asString(payload["from"]), asString(payload["sender"]))
		if src == "" {
			src = "unknown"
		}
		taskKey = "task:" + src + ":" + tid
	}
	text := strings.TrimSpace(asString(payload["msg"]))
	files := collectInputEntries(payload)
	a.log.Printf("task %s: %s (files=%d topic=%s)", msgID, oneLine(text, 100), len(files), msg.Topic())

	reject := func(reason, detail string) {
		// 异步发，别在回调里阻塞等 PUBACK 超时
		go a.publish(a.topics.Result, "ack", map[string]any{
			"status": "rejected", "reason": reason, "detail": detail, "ref_msg_id": msgID,
		}, false, a.ackEnvID())
	}
	// P0-C/C1：轻量准入（空消息/忙）先于幂等预留——被拒的任务不留记录，
	// 并发重投也就不会收到"已受理、不重执行"的错误承诺。
	if text == "" && len(files) == 0 {
		reject("empty_msg", "")
		return
	}
	a.mu.Lock()
	busyPeek := a.inflight > 0
	a.mu.Unlock()
	if busyPeek {
		go a.publish(a.topics.Result, "ack", map[string]any{
			"status": "busy", "detail": "agent busy", "ref_msg_id": msgID,
		}, false, a.ackEnvID())
		return
	}
	rec, dup := a.reserveSeen(msgID, taskKey, dedupTTL)
	if dup {
		a.seenMu.Lock()
		a.seenHits++
		n := a.seenHits
		a.seenMu.Unlock()
		if n%100 == 1 {
			a.log.Printf("dup task %s -> duplicate ack (hits=%d)", oneLine(msgID, 80), n)
		}
		a.replyDuplicate(msgID, rec)
		return
	}
	// 任务被拒绝（未真正执行）时撤销标记：允许发送方修复后用同一 id 重试，
	// 不被幂等窗口吞掉；只有走到 execute 的才保持标记。
	releaseKeys := func() { a.releaseSeen(rec) }

	// ACK-FIRST-20261126：**ack 必须在健康探测之前发**。
	// 派发方的 ack 期限只有 8s，而 `Healthy(true)` 会跑 codex login status
	// （超时上限 20s）——排在 ack 之前就会让派发方误判 delivery_unknown。
	// 顺序：忙判定（纯内存）→ 占 slot → 发 ack → 健康探测 → 执行。
	a.mu.Lock()
	busy := a.inflight > 0
	if !busy {
		a.inflight = 1
	}
	a.mu.Unlock()
	if busy {
		// P0-C/C1：预留之后发现忙——回滚预留（未接单保持可重试语义）
		releaseKeys()
		go a.publish(a.topics.Result, "ack", map[string]any{
			"status": "busy", "detail": "agent busy", "ref_msg_id": msgID,
		}, false, a.ackEnvID())
		return
	}
	a.state()
	a.setAccepted(rec) // P0-C：进入执行态（淘汰保护 + duplicate 状态依据）
	go a.publish(a.topics.Result, "ack", map[string]any{
		"status": "accepted", "detail": "accepted", "ref_msg_id": msgID,
	}, false, a.ackEnvID())

	if !a.adapter.Healthy(true) {
		detail := a.adapter.HealthDetail()
		if detail == "" {
			detail = a.adapter.Key() + " not available"
		}
		a.log.Printf("reject %s (after ack): %s", msgID, oneLine(detail, 200))
		releaseKeys()
		// 已经 ack 过，绝不能再发第二个 ack（会造成双 ack）；
		// 用一个**终态 result** 让派发方确定收尾，而不是等到超时。
		a.mu.Lock()
		a.inflight = 0
		a.mu.Unlock()
		a.state()
		go a.publish(a.topics.Result, "result", map[string]any{
			"status": "failed", "content": detail, "task_id": msgID, "ref_msg_id": msgID,
		}, false, msgID)
		return
	}

	go a.execute(msgID, rec, text, payload)
}

// needsClarify 识别结构化澄清标记：单独一行 NEEDS_CLARIFY（大小写/空白不敏感）。
func needsClarify(s string) bool {
	for _, line := range strings.Split(s, "\n") {
		if strings.EqualFold(strings.TrimSpace(line), "NEEDS_CLARIFY") {
			return true
		}
	}
	return false
}

// markSeen 记录幂等键；返回 true 表示首次出现（BRIDGE-DEDUP-20261117 /
// BRIDGE-HARDEN-20261119：超限先清过期、再按写入时间淘汰最旧，防止换 msg_id
// 的风暴把表撑爆后失去去重能力）。
// seenRec —— 任务幂等记录（P0-C：B5+R7，19913 评审）。
// msg_id 与 task:<id> 两个键指向同一记录；状态：""(预留) → accepted(执行中) → done/failed(终态)。
type seenRec struct {
	wireID string // 首次受理的 msg_id
	state  string // "" | accepted | done | failed
	at     time.Time
	term   map[string]any // 终态语义帧缓存（content 已按 rune 截断）
	// P0-FIX2/C3：同键回执节流（2s 内只回一次，防无界重复发布堆积）
	lastReply time.Time
	// C2（19913）：终态正文超限截断——回放不得伪装成完整成功
	truncated bool
}

// reserveSeen —— 原子预留：两个键都不存在才写入（R7：修“新 msgID 先落表、
// task 命中后不回滚”的孤儿键）；任一命中返回已有记录与 dup=true。
func (a *Agent) reserveSeen(msgID, taskKey string, ttl time.Duration) (*seenRec, bool) {
	a.seenMu.Lock()
	defer a.seenMu.Unlock()
	now := time.Now()
	if msgID != "" {
		if rec, ok := a.seen[msgID]; ok && now.Sub(rec.at) < ttl {
			return rec, true
		}
	}
	if taskKey != "" {
		if rec, ok := a.seen[taskKey]; ok && now.Sub(rec.at) < ttl {
			return rec, true
		}
	}
	rec := &seenRec{wireID: msgID, at: now}
	if msgID != "" {
		a.seen[msgID] = rec
	}
	if taskKey != "" {
		a.seen[taskKey] = rec
	}
	a.purgeSeenLocked(now, ttl)
	return rec, false
}

// purgeSeenLocked —— 过期清理 + 高水位淘汰。R7：执行中(accepted)的记录不被淘汰；
// 压到 3/4 水位再排序，避免每次超限都整表排序（原实现高水位下每次插入都排序）。
func (a *Agent) purgeSeenLocked(now time.Time, ttl time.Duration) {
	if len(a.seen) <= dedupCap {
		return
	}
	for k, rec := range a.seen {
		if rec.state == "accepted" {
			continue // P0-C/C1：执行中记录不被过期清理（否则 finish 找不到原记录）
		}
		if now.Sub(rec.at) >= ttl {
			delete(a.seen, k)
		}
	}
	if len(a.seen) <= dedupCap {
		return
	}
	type ent struct {
		k  string
		at time.Time
	}
	ents := make([]ent, 0, len(a.seen))
	for k, rec := range a.seen {
		if rec.state == "accepted" {
			continue // 执行中：不淘汰
		}
		ents = append(ents, ent{k, rec.at})
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].at.Before(ents[j].at) })
	target := len(a.seen) - dedupCap*3/4
	n := 0
	for _, e := range ents {
		if n >= target {
			break
		}
		delete(a.seen, e.k)
		n++
	}
}

// releaseSeen —— 回滚预留（busy/拒绝/空消息：任务未执行，允许修复后同 id 重试）。
func (a *Agent) releaseSeen(rec *seenRec) {
	if rec == nil {
		return
	}
	a.seenMu.Lock()
	defer a.seenMu.Unlock()
	for k, r := range a.seen {
		if r == rec {
			delete(a.seen, k)
		}
	}
}

// setAccepted —— 进入执行态（淘汰保护 + duplicate ack 的状态依据）。
func (a *Agent) setAccepted(rec *seenRec) {
	if rec == nil {
		return
	}
	a.seenMu.Lock()
	rec.state = "accepted"
	a.seenMu.Unlock()
}

// recordTerminal —— 提交终态语义帧（finish 在释放槽之前调用）。
// C2（19913）：状态归一 done/failed（finish 的 status 是 completed/failed）；
// 缓存完整帧（content 按 rune 截断，不拆 UTF-8），供 duplicate 有限回放。
func (a *Agent) recordTerminal(msgID string, rec *seenRec, term map[string]any) {
	if msgID == "" || term == nil {
		return
	}
	st := "done"
	if s := asString(term["status"]); s == "failed" {
		st = "failed"
	}
	cached := cloneMap(term)
	truncated := false
	if c, ok := cached["content"].(string); ok {
		if len([]rune(c)) > 4000 {
			truncated = true
		}
		cached["content"] = truncateRunes(c, 4000)
	}
	a.seenMu.Lock()
	defer a.seenMu.Unlock()
	if rec != nil {
		rec.state = st
		rec.term = cached
		rec.truncated = truncated
		return
	}
	if r := a.seen[msgID]; r != nil { // 兜底：仅当记录指针缺失时按 wire 回查
		r.state = st
		r.term = cached
		r.truncated = truncated
	}
}

// truncateRunes —— 按 rune 截断，避免拆开 UTF-8（C2：原字节切片可切出半个汉字）。
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// replyDuplicate —— B5：有界反馈，替代静默丢弃。
// 回 duplicate ack（原关联 + 任务状态）；已终态的直接补发缓存结果（有限回放），
// 发送方立刻拿到答案、停止盲重投。ACK/补发信封用独立 msg_id，关联走 ref_msg_id。
// rejectInbound —— SEC：入站拒绝计数 + 限速日志（防刷屏/CPU DoS）。
func (a *Agent) rejectInbound(reason string) {
	n := atomic.AddInt64(&a.rejectN, 1)
	if n <= 5 || n%100 == 0 {
		a.log.Printf("[SEC] inbound rejected (%d): %s", n, reason)
	}
}

// feedbackAllow —— FIX9/C3：惰性初始化 + 全局限速。
func (a *Agent) feedbackAllow() bool {
	if a.fbGate == nil {
		a.fbGate = newFeedbackGate()
	}
	return a.fbGate.allow()
}

func (a *Agent) replyDuplicate(incomingID string, rec *seenRec) {
	if rec == nil {
		return
	}
	if !a.feedbackAllow() {
		return // FIX9/C3：全局反馈额度耗尽——静默聚合，保护终态容量
	}
	a.seenMu.Lock()
	// P0-FIX4/C3（19913）：同键 2s 内只回一次——重复风暴不再每次起两个 goroutine
	if !rec.lastReply.IsZero() && time.Since(rec.lastReply) < 2*time.Second {
		a.seenMu.Unlock()
		return
	}
	rec.lastReply = time.Now()
	// FIX6/C2（19913）：状态/缓存/原 wire/截断标志必须在同一把锁内一次取齐，
	// 否则并发 recordTerminal 与 replyDuplicate 会竞态。
	state, cached, orig, truncated := rec.state, cloneMap(rec.term), rec.wireID, rec.truncated
	a.seenMu.Unlock()
	stateStr := state
	if stateStr == "" {
		stateStr = "queued"
	}
	ack := map[string]any{
		"status":          "duplicate",
		"ref_msg_id":      incomingID,
		"original_msg_id": orig,
		"task_state":      stateStr,
		"detail":          "task already known; no re-execution",
	}
	if truncated {
		// C2（19913）：超限终态只能给明确“不可完整恢复”信号，禁止伪装成功
		ack["truncated"] = true
		ack["replay_available"] = false
	}
	go a.publish(a.topics.Result, "ack", ack, false, a.ackEnvID())
	// C2（19913）：完成与失败统一回放——原帧语义字段全部保留，
	// 只把关联改到本次重投的 wire ID（ref_msg_id），并标记 replay。
	if (state == "done" || state == "failed") && cached != nil && !truncated {
		replay := cloneMap(cached)
		replay["ref_msg_id"] = incomingID
		replay["type"] = "End message"
		replay["replay"] = true
		go a.publish(a.topics.Result, "result", replay, false, a.ackEnvID())
	}
}

// ackEnvID —— ACK/补发信封的独立 msg_id（19913：与任务帧 id 解耦）。
func (a *Agent) ackEnvID() string {
	return fmt.Sprintf("%s-ack-%s", a.cfg.AgentID, randHex(8))
}

func (a *Agent) execute(msgID string, rec *seenRec, text string, payload map[string]any) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(a.ctx, bridgeTaskTimeout)
	defer cancel()
	result := TaskResult{}
	prepared := PreparedInputs{}
	defer func() {
		if r := recover(); r != nil {
			result = TaskResult{OK: false, Status: "failed", Error: "bridge_exception",
				Detail: fmt.Sprintf("%v", r)}
		}
		if result.ElapsedS == 0 {
			result.ElapsedS = round2(time.Since(started).Seconds())
		}
		a.finish(msgID, rec, result, prepared)
	}()

	if a.adapter.SupportsFiles() && len(collectInputEntries(payload)) > 0 {
		workdir, werr := a.adapter.WorkDir(payload)
		if werr != "" {
			result = TaskResult{OK: false, Status: "failed", Error: werr, Detail: workdir}
			return
		}
		prepared = prepareInputs(a.cfg, collectInputEntries(payload), workdir, msgID)
		if len(prepared.Errors) > 0 {
			result = TaskResult{OK: false, Status: "failed", Error: "file_download_failed",
				Detail: strings.Join(prepared.Errors, "; ")}
			return
		}
		text = composePrompt(text, prepared)
	}
	if err := ctx.Err(); err != nil {
		result = TaskResult{Status: "failed", Error: "bridge_cancelled", Detail: err.Error()}
		if err == context.DeadlineExceeded {
			result.Error = "bridge_timeout"
		}
		return
	}
	result = a.adapter.Run(ctx, text, payload, prepared)
	if err := ctx.Err(); err != nil {
		result.OK, result.Status = false, "failed"
		result.Error, result.Detail = "bridge_cancelled", err.Error()
		if err == context.DeadlineExceeded {
			result.Error = "bridge_timeout"
		}
		return // Do not start artifact uploads after cancellation.
	}
	// 成功/失败都回传本次新增产物：Codex 等 CLI 失败时也可能已经写出结果文件，
	// 不能因为 status=failed 就把本地产物丢掉。
	if workdir, werr := a.adapter.WorkDir(payload); werr == "" && workdir != "" {
		outs, uerrs := uploadOutputs(a.cfg, workdir, started, msgID)
		if len(outs) > 0 || len(uerrs) > 0 {
			var b strings.Builder
			b.WriteString(strings.TrimSpace(result.Text))
			if len(outs) > 0 {
				if result.OK {
					b.WriteString("\n\n## 产出文件（已上传 MIO）")
				} else {
					b.WriteString("\n\n## 失败前已生成的文件（已上传 MIO）")
				}
				for _, o := range outs {
					b.WriteString(fmt.Sprintf("\n- %s -> file_id=%s (%v B)", asString(o["name"]), asString(o["file_id"]), o["bytes"]))
				}
			}
			if len(uerrs) > 0 {
				b.WriteString("\n\n## 产出上传失败")
				for _, e := range uerrs {
					b.WriteString("\n- " + e)
				}
			}
			result.Text = strings.TrimSpace(b.String())
		}
	}
	if result.ElapsedS == 0 {
		result.ElapsedS = round2(time.Since(started).Seconds())
	}
}

func (a *Agent) finish(msgID string, rec *seenRec, result TaskResult, prepared PreparedInputs) {
	errText := result.Error
	detail := result.Detail
	content := result.Text
	if strings.TrimSpace(content) == "" && strings.TrimSpace(errText) == "" {
		// 协议不允许“成功但空正文”：空回执无法区分完成与丢帧。
		result.OK = false
		result.Status = "failed"
		errText = "empty_result"
		detail = "adapter returned empty result"
	}
	if strings.TrimSpace(content) == "" && errText != "" {
		content = fmt.Sprintf("ERROR[%s] %s", errText, truncate(detail, 800))
	}
	// LONGCONTENT-FILE-20261127：正文过长不要硬塞进消息帧。
	//   两个已知问题：
	//   ① `codex.max_output_chars` 是**按字节**截断（还可能切断 UTF-8），
	//      现场实测要 2500 行只回 20000 字节、最后一行被切成 `line-21…`；
	//   ② 大正文会拖到 QoS1 的 8 秒 PUBACK 超时后，连丢 3 次就重建连接、结果帧被丢。
	//   做法：超过 4000 字节就把**完整正文**上传 MIO，正文只发头部摘要 + file_id。
	if len([]byte(content)) > 4000 {
		full := content
		head := truncateRunes(full, 1800)
		fid := safeName(msgID+"-result.md", "result")
		if got, uerr := mioPutBytes(a.cfg, fid, "text/markdown; charset=utf-8", []byte(full)); uerr == nil {
			content = fmt.Sprintf("%s\n\n---\n[完整结果已转为文件] file_id=%s\n"+
				"（原文 %d 字节，此处只发前 %d 字符；取全文请下载该 file_id）",
				head, got, len([]byte(full)), len([]rune(head)))
		} else {
			if a.log != nil {
				a.log.Printf("long-content -> MIO failed: %v (fallback: rune-safe truncate)", uerr)
			}
			content = truncateRunes(full, 4000)
		}
	}
	status := result.Status
	if status == "" {
		if result.OK {
			status = "completed"
		} else {
			status = "failed"
		}
	}
	base := map[string]any{
		"ok": result.OK, "error": errText, "detail": detail,
		"session_id": result.SessionID, "elapsed_s": result.ElapsedS,
		"ref_msg_id": msgID,
	}
	// CLARIFY-STRUCT-20261117：结构化澄清信号，不再靠关键词猜
	if needsClarify(content) {
		base["needs_clarify"] = true
	}
	for k, v := range result.Extra {
		base[k] = v
	}
	// 平台 result 协议是严格 schema；inputs 只用于本地执行，不放进 result。
	msg := cloneMap(base)
	msg["content"] = content
	msg["type"] = "message"
	msg["status"] = status
	// P0-C/C2（19913）：先提交终态（完整语义帧），再释放槽——重投落在两者之间时
	// 能拿到 done/failed + 全部字段的回放，而不是“槽已空、终态未记”的空窗。
	a.recordTerminal(msgID, rec, msg)
	a.mu.Lock()
	a.inflight = 0
	a.mu.Unlock()
	a.log.Printf("result %s ok=%v error=%s elapsed=%.2fs session=%s content_len=%d preview=%q",
		msgID, result.OK, firstNonEmpty(errText, "-"), result.ElapsedS,
		firstNonEmpty(result.SessionID, "-"), len(content), oneLine(content, 120))
	if err := a.publish(a.topics.Result, "result", msg, false, msgID); err == nil {
		end := cloneMap(base)
		end["content"] = ""
		end["type"] = "End message"
		if err := a.publish(a.topics.Result, "result", end, false, msgID); err != nil {
			a.log.Printf("result %s end delivery unresolved: %v", msgID, err)
		}
	} else {
		a.log.Printf("result %s body delivery unresolved; End withheld: %v", msgID, err)
	}
	a.state()
	// 刷新 retained announce：否则任务期间留下的 status=busy 快照
	// 会被新订阅者当成当前状态，心跳 inflight=0 也盖不回来。
	a.announce()
	if a.nodeStatus() == "ready" {
		a.publish(a.topics.Ready, "ready", map[string]any{
			"status": "ready", "slots": 1, "ref_msg_id": msgID,
		}, false, "")
	}
}

func (a *Agent) Run() error {
	broker := fmt.Sprintf("tcp://%s:%d", a.cfg.MQTT.Host, a.cfg.MQTT.Port)
	if a.cfg.MQTT.TLS {
		broker = fmt.Sprintf("ssl://%s:%d", a.cfg.MQTT.Host, a.cfg.MQTT.TLSPort)
	}
	opts := mqtt.NewClientOptions().
		AddBroker(broker).
		SetClientID(a.cfg.AgentID + "-" + a.cfg.Host).
		SetUsername(a.cfg.MQTT.Username).
		SetPassword(a.cfg.MQTT.Password).
		SetCleanSession(true).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(5 * time.Second).
		SetMaxReconnectInterval(60 * time.Second).
		SetKeepAlive(30 * time.Second).
		SetPingTimeout(10 * time.Second).
		SetWriteTimeout(time.Second).
		SetOrderMatters(false).
		SetDefaultPublishHandler(a.OnMessage).
		SetOnConnectHandler(a.OnConnect).
		SetConnectionLostHandler(func(_ mqtt.Client, err error) {
			a.log.Printf("mqtt disconnected: %v", err)
		})
	// 异常退出/断网时由 broker 代发 LWT：清掉 retained announce，
	// 避免死节点在黄页里长期以 ready 状态出现。
	opts.SetWill(a.topics.Announce, "", a.qos(), true)

	if a.cfg.MQTT.TLS {
		pool := x509.NewCertPool()
		ca, err := os.ReadFile(a.cfg.CACert)
		if err != nil {
			return fmt.Errorf("read CA %s: %w", a.cfg.CACert, err)
		}
		if !pool.AppendCertsFromPEM(ca) {
			return fmt.Errorf("invalid CA pem: %s", a.cfg.CACert)
		}
		tlsCfg := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
		if a.cfg.MQTT.ClientCert != "" && a.cfg.MQTT.ClientKey != "" {
			if c, err := tls.LoadX509KeyPair(a.cfg.MQTT.ClientCert, a.cfg.MQTT.ClientKey); err == nil {
				tlsCfg.Certificates = []tls.Certificate{c}
			} else {
				a.log.Printf("[tls] 客户端证书加载失败: %v", err)
			}
		}
		opts.SetTLSConfig(tlsCfg)
	}

	a.client = mqtt.NewClient(opts)
	token := a.client.Connect()
	if !token.WaitTimeout(30 * time.Second) {
		// ROTATE-HEAL-20261209：broker 在证书/口令不匹配时可能直接不回 CONNACK
		//   （表现为 30s 超时而非明确错误）。同样按「凭证可能已轮换」处理：
		//   作废 24h 缓存、重新 enroll 一次再连。
		if !a.reenrolled {
			a.reenrolled = true
			if reenrollNow(a.cfg, a.log.Printf) {
				a.log.Printf("mqtt connect timeout; 已重新 enroll，重试连接")
				return a.Run()
			}
		}
		return fmt.Errorf("mqtt connect timeout")
	}
	if err := token.Error(); err != nil {
		// ROTATE-HEAL-20261209：组 CA/口令轮换后，缓存里的旧证书会被 broker 拒绝
		//   （tls: bad certificate / not authorized）。此时作废 24h 缓存、立即重新
		//   enroll 一次并用新证书重建连接；只做一次，避免服务端持续拒绝时死循环。
		if !a.reenrolled {
			a.reenrolled = true
			if reenrollNow(a.cfg, a.log.Printf) {
				a.log.Printf("mqtt connect failed (%v); 已重新 enroll，重试连接", err)
				return a.Run()
			}
		}
		return fmt.Errorf("mqtt connect: %w", err)
	}
	a.log.Printf("%s v%s agent=%s host=%s tls=%v", a.adapter.Key(), a.adapter.Version(),
		a.cfg.AgentID, a.cfg.Host, a.cfg.MQTT.TLS)

	lastHB, lastAnn := time.Now(), time.Now()
	lastHealth := time.Now()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	atomic.StoreInt64(&a.lastTick, time.Now().UnixNano())
	go a.watchMainLoop()
	for {
		select {
		case <-a.stopCh:
			a.log.Printf("stop requested; publishing offline")
			a.publishOffline("shutdown")
			a.clearRetained(a.topics.Announce)
			a.client.Disconnect(300)
			return nil
		case <-a.rebuildCh:
			a.forceRebuild("consecutive qos1 publish failures")
		case now := <-ticker.C:
			atomic.StoreInt64(&a.lastTick, now.UnixNano())
			// 应用层 keepalive 看门狗：连接看似正常但 QoS1 PUBACK 断供超阈值
			// → 半死会话（11-18 事故形态），强制断线重建。
			if a.client != nil && a.client.IsConnectionOpen() {
				if lastOK := atomic.LoadInt64(&a.lastPubOK); lastOK > 0 {
					if age := now.Sub(time.Unix(0, lastOK)); age > publishAckStale {
						a.forceRebuild(fmt.Sprintf("qos1 ack stale %s", age.Round(time.Second)))
					}
				}
			}
			if now.Sub(lastHealth) >= 60*time.Second {
				a.adapter.Healthy(true)
				// BRIDGE-INBOUND-20261119：入站/丢弃计数定期汇总，替代"零日志"盲区。
				if total, tasks, dropped, top := a.inboundStats(); total > 0 || dropped > 0 {
					extra := ""
					if top != "" {
						extra = " top_drop=" + top
					}
					a.log.Printf("inbound stats: total=%d tasks=%d dropped=%d probes_failed=%d%s",
						total, tasks, dropped, atomic.LoadInt32(&a.probeFails), extra)
				}
				// 通路已断：低频重探，broker 侧恢复后自动回到健康（不疯狂重连）。
				if atomic.LoadInt32(&a.probeFails) > 0 {
					if last := atomic.LoadInt64(&a.probeAt); last > 0 && now.Sub(time.Unix(0, last)) >= inboundProbeEvery {
						go a.selfProbe(0)
					}
				}
				a.announce()
				a.state()
				lastHealth = now
			}
			if now.Sub(lastHB) >= 20*time.Second {
				a.heartbeat()
				lastHB = now
			}
			if now.Sub(lastAnn) >= 120*time.Second {
				a.announce()
				lastAnn = now
			}
		}
	}
}

// watchMainLoop 是"循环卡死"的兜底：进程与 TCP 都活着、但主循环不再推进时，
// 平台看到的是节点在线却收不到心跳/announce/结果。超过 120s 没有 tick 就
// 主动退出（退出码 3），由 guard.ps1 / 自启脚本在 30s 内拉起新进程。
func (a *Agent) watchMainLoop() {
	time.Sleep(30 * time.Second)
	for {
		time.Sleep(15 * time.Second)
		last := atomic.LoadInt64(&a.lastTick)
		if last == 0 {
			continue
		}
		stalled := time.Since(time.Unix(0, last))
		if stalled > 120*time.Second {
			a.log.Printf("WATCHDOG main loop stalled %s; exiting for restart", stalled.Round(time.Second))
			os.Exit(3)
		}
	}
}

func (a *Agent) Stop() {
	a.stopOnce.Do(func() {
		a.cancel()
		close(a.stopCh)
	})
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func round2(v float64) float64 {
	return float64(int(v*100+0.5)) / 100
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func oneLine(s string, n int) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > n {
		s = s[:n]
	}
	return s
}
