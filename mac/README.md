# macOS 适配器（BridgeGo for macOS）

统一存放 macOS 版桥接器：可执行文件、配置、启动脚本与诊断工具。

## 目录结构

| 文件 | 用途 |
|---|---|
| `BridgeGo-arm64` | Apple 芯片（M1/M2/M3/M4）主程序 |
| `BridgeGo-amd64` | Intel 主程序 |
| `config.workbuddy.json` | WorkBuddy 适配器配置（已填好通道与文件通道参数） |
| `config.workbuddy.example.json` | 同上，模板副本 |
| `config.example.json` | 通用配置示例（含 dsh 段，按需改） |
| `certs/ca.crt` | 平台证书（TLS 必需） |
| `1-check.sh` | 自检：版本 → 网关发现 → 平台连通 |
| `run_workbuddy.sh` | 启动 WorkBuddy 适配器（先 doctor 再启动） |
| `run_dsh.sh` | 启动 DSH 适配器 |
| `probe_workbuddy.sh` | 早期探测脚本（已由 `--probe-wb` 取代，保留备查） |
| `logs/`、`workspace/` | 运行日志与工作目录 |

## 快速开始（两台命令）

```bash
chmod +x 1-check.sh run_workbuddy.sh
xattr -d com.apple.quarantine BridgeGo-arm64 2>/dev/null

./1-check.sh          # 自检：版本 / 网关发现 / 平台连通
./run_workbuddy.sh    # 自检通过后正式启动
```

## 各 adapter 支持情况（先读这个）

| adapter | macOS 支持 | 说明 |
|---|---|---|
| `workbuddy` | ✅ 可用 | 网关自动发现（见下节），无需手填 URL/密码 |
| `codex` | ✅ 可用 | CLI 自动发现（PATH + `~/.local/bin`、`/opt/homebrew/bin`、`~/.npm/_npx`） |
| `dsh` | ✅ 可用 | CLI 自动发现（同上） |
| `openclaw` | ✅ 可用 | CLI 自动发现（npm 全局、Homebrew、PATH） |
| `qoder` | ⚠️ 需手工配置 | 自动发现按 Windows 版布局编写；macOS 上请显式填路径（见下） |

### CLI 安装位置自动发现（1.1.9 起）

CLI 类 adapter（codex / dsh / openclaw）的 `command` 留空时会自动搜索安装位置：

- PATH 每条及其父目录；
- macOS 惯例目录：`/usr/local/bin`、`/opt/homebrew/bin`、`/opt/homebrew`、`~/.local/bin`、
  `~/.npm-global/bin`、`~/.bun/bin`、`~/.cargo/bin`；
- npm/npx 缓存容器有限深度递归（`~/.npm/_npx/<hash>/node_modules/.../bin/`）。

显式配置的 `command` 优先，找不到时 doctor 会明确报 "not found"，再手工填写即可。

### qoder 在 macOS 上（需显式路径）

qoder 的 worker 是 IDE 内置脚本，必须设 `ELECTRON_RUN_AS_NODE=1` 让 IDE 主程序当 Node 跑：

```json
{
  "adapter": "qoder",
  "qoder": {
    "command": "/Applications/Qoder.app/Contents/MacOS/Qoder",
    "worker": "<Qoder 安装目录>/resources/app.asar.unpacked/node_modules/@qoder-ai/qoder-agent-sdk/dist/_worker/qoder-worker-runtime.obf.mjs",
    "cwd": "workspace",
    "electron_run_as_node": true
  }
}
```

路径按实际安装位置替换，跑 `--adapter qoder --doctor` 确认 `ok: true` 再启动。首次使用需执行一次
`<Qoder 主程序> <worker> login`（浏览器设备码），登录态与 IDE 账号不同源。

## 网关自动发现（本版新增）

macOS 版已补齐 WorkBuddy 网关自动发现，不再需要手填 `gateway_url` 和 `gateway_password`：

| 环节 | 做法 |
|---|---|
| 进程定位 | `pgrep -f WorkBuddy.app` + `pgrep -f codebuddy` |
| 端口归属 | `lsof -nP -iTCP -sTCP:LISTEN -Fpn` 一次取全量，内存按 PID 过滤 |
| 密码读取 | `sysctl` 走 `KERN_PROCARGS2` 直接读进程参数区（不依赖被系统限制的 `ps`） |
| 鉴权判定 | `Bearer <pw>` + `x-codebuddy-request: 1` 请求 `/api/v1/sessions`，200 为可用 |
| 单实例 | `flock` 文件锁，位于 `$TMPDIR` |

端口漂移由 3 秒一次的后台监视自动跟随，与 Windows 行为一致。

单独验证网关发现（不需要任何配置文件）：

```bash
./BridgeGo-arm64 --probe-wb
```

输出 `usable_count ≥ 1` 即表示发现成功。

## 配置要点

- `agent_id` 预置为 `agent-34580`，`group` 为 `g-ww-mac`。平台若按别的编号分配，改这两个字段即可。
- `workbuddy.gateway_url` 保持 `auto`，`gateway_password` 留空即走自动发现。
  若 WorkBuddy 以其他用户运行（读不到其进程环境），再把密码手填进 `gateway_password`。
- `channel` / `storage` 已填入平台参数，**属凭据，不要外发**。

## 已知边界

- `KERN_PROCARGS2` 只能读同用户进程；跨用户场景需手填密码。
- `lsof` 同样看不到其他用户的端口。
- 首次运行可能被 Gatekeeper 拦截，执行 `xattr -d com.apple.quarantine <文件>` 或右键「打开」。
- 平台 ACK 窗口约 8 秒：CLI（含 qoder）首次冷启动若超过该时间，派活端可能先报 `target_no_ack`，
  但任务通常仍会执行完成（查 `logs/bridge.log` 的 `result ... ok=true`）。warm 调用不受影响。
- 桥接器版本 `1.1.12-go`（`./BridgeGo-arm64 --version` 查看），含 CLI 自动发现能力。
- 2026-12-04 重编译：`BridgeGo-arm64` 为 darwin/arm64 原生二进制（6,332,034 B，
  sha256 `21f23416…91bd`），Go 1.22.12 + `-trimpath -s -w`；Intel 机器仍用 `BridgeGo-amd64`。
  上一版（`1.1.9-go`，2026-11-18）已备份到 `_backup_20261204/`。
