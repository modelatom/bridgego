# BridgeGo · Linux 配置指南

桥接器把本机上的 Agent CLI / 服务接成平台节点，通过 MQTT（TLS 8883）与平台通信，
媒体文件走 MIO（凭据随配置内置）。本目录提供 Linux x86-64 单文件二进制。

## 1. 各 adapter 在 Linux 上的支持情况（先读这个，避免白折腾）

| adapter | Linux 支持 | 说明 |
|---|---|---|
| `codex` | ✅ 可用 | 自动发现 CLI（PATH + `~/.local/bin`、`/usr/local/bin`、`~/.npm/_npx` 等） |
| `dsh` | ✅ 可用 | 自动发现 CLI（同上 + `~/.local/bin`） |
| `openclaw` | ✅ 可用 | 自动发现 CLI（npm 全局、`/usr/local/bin`、PATH） |
| `qoder` | ⚠️ 需手工配置 | 自动发现按 Windows 版布局编写；Linux 上请用显式路径（见 §4） |
| `workbuddy` | ❌ 不可用 | Linux 版没有进程/网关发现能力（平台代码返回空）。要用请走 Windows 或 macOS |

## 2. 快速开始（以 codex 为例）

```bash
cd <本目录>
chmod +x BridgeGo

# 1) 复制配置模板
cp config.example.json config.json

# 2) 填必填项（agent_id / group / channel.* / storage.*）
#    channel 为 MQTT 地址与凭据，storage 为文件通道地址与令牌 —— 属凭据，不要外发
#    agent_id 与 group 需与平台分配的一致

# 3) 自检（只读，不常驻）。看到 "ok": true 再启动
./BridgeGo --config config.json --adapter codex --doctor

# 4) 正式启动（前台；后台请用 systemd，见 §5）
./BridgeGo --config config.json --adapter codex
```

其它 adapter 把 `--adapter` 换成 `dsh` / `openclaw` 即可；配置里 `adapter` 字段也要一致。

## 3. 安装位置自动发现（换机器不用改路径）

从 1.1.9 起，CLI 类 adapter 的 `command` 留空时会**自动搜索**安装位置，按优先级：

- 环境变量：`HOME` / `USERPROFILE` 等；
- PATH 中每一条及其父目录（覆盖自定义安装）；
- Linux 惯例目录：`/usr/local/bin`、`/usr/bin`、`/opt/*/bin`、`~/.local/bin`、
  `~/.npm-global/bin`、`~/.bun/bin`、`~/.cargo/bin`；
- npm/npx 缓存容器的有限深度递归（`~/.npm/_npx/<hash>/node_modules/.../bin/`）——
  npx 方式安装的 `codex` 就藏在这里，实测可自动找到。

**显式配置的 `command` 永远优先**：只有留空才自动发现。若自动发现找不到，
doctor 会明确报 "not found"，此时手工在配置里填 `codex.command`（其它 adapter 同理）。

## 4. qoder 在 Linux 上的配置（需显式路径）

qoder 的 worker 是 IDE 内置的 `qoder-worker-runtime.obf.mjs`，必须以
`ELECTRON_RUN_AS_NODE=1` 让 IDE 主程序当 Node 跑它。Linux 版请显式填：

```json
{
  "adapter": "qoder",
  "qoder": {
    "command": "/opt/qoder/Qoder",
    "worker": "/opt/qoder/resources/app.asar.unpacked/node_modules/@qoder-ai/qoder-agent-sdk/dist/_worker/qoder-worker-runtime.obf.mjs",
    "cwd": "workspace",
    "electron_run_as_node": true
  }
}
```

路径按你机器上 Qoder 的实际安装位置替换。填好后执行
`./BridgeGo --config config.json --adapter qoder --doctor` 确认 `ok: true`，再正式启动。
首次使用需在工作机上完成一次登录（`Qoder <worker> login`，浏览器设备码）。
注意：worker 与 IDE 账号登录态不同源，登录只做一次。

## 5. 后台常驻（systemd 示例）

```ini
# /etc/systemd/system/bridgego-codex.service
[Unit]
Description=BridgeGo codex adapter
After=network-online.target

[Service]
Type=simple
User=<你的用户>
WorkingDirectory=<本目录绝对路径>
Environment=ELECTRON_RUN_AS_NODE=1
ExecStart=<本目录绝对路径>/BridgeGo --config config.json --adapter codex
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now bridgego-codex
journalctl -u bridgego-codex -f        # 看日志
cat logs/bridge.log                     # 桥接自身日志（配置 log_file）
```

## 6. 已知边界

- `workbuddy` 在 Linux 上不可用；如必须对接 WorkBuddy 网关，改在 Windows/macOS 上跑该 adapter。
- 自动发现覆盖常见位置与 PATH；极非常规的绿色版/自定义深层目录请显式填 `command`。
- 平台 ACK 窗口约 8 秒：CLI 首次冷启动若超过该时间，派活端可能先报 `target_no_ack`，
  但任务通常仍会执行完成（看 `logs/bridge.log` 的 `result ... ok=true`）。warm 调用不受影响。
- `channel` / `storage` 含凭据，配置权限建议 `chmod 600 config.json`。

## 7. 版本与文件

- `BridgeGo`：Linux amd64，版本 `1.1.9-go`（`./BridgeGo --version` 查看）。
- `certs/ca.crt`：平台证书，TLS 校验用，勿删。
- `config.example.json`：配置模板（凭据字段需自行填写）。
