# BridgeGo 源码说明

本目录是 BridgeGo 的 Go 源码。BridgeGo 把本机 CLI 或桌面 Agent 接入平台任务通道，一个进程运行一个适配器。

## 支持的后端

| 适配器 | 后端 | 能力标识 |
|---|---|---|
| `workbuddy` | WorkBuddy 桌面端 | `WORKBUDDY` |
| `dsh` | DeepSeek Harness | `DEEPSEEK_HARNESS`、`DSH` |
| `codex` | Codex CLI | `CODEX`、`OPENAI_CODEX` |
| `qoder` | Qoder CN（内置 qoderclicn） | `QODER`、`QODER_CN` |
| `openclaw` | OpenClaw CLI（经 Gateway） | `OPENCLAW` |

## 源码结构

| 文件 | 作用 |
|---|---|
| `main.go` | 程序入口、参数解析、适配器选择 |
| `agent.go` | 任务接收、串行调度、结果回传 |
| `protocol.go` | 任务与结果的数据结构 |
| `config.go` | 配置模型与默认值 |
| `codex.go` | Codex 适配器 |
| `qoder.go` | Qoder CN 适配器 |
| `openclaw.go` | OpenClaw 适配器 |
| `dsh.go` | DeepSeek Harness 适配器 |
| `workbuddy` 相关文件 | WorkBuddy 适配器 |
| `log.go` | 日志 |
| `proc_windows.go` | Windows 进程与路径处理 |

## 构建

```bat
cd go\src
go build -o ..\windows\BridgeGo-codex.exe .
```

要求 Go 1.20 或更高版本。构建前建议执行：

```bat
gofmt -w .
go vet ./...
```

## 配置

复制 `go/windows/config.codex.example.json` 为 `config.codex.json`，按部署说明填写。配置中的节点标识、平台连接参数和后端路径由部署人员提供；不要提交真实配置。

关键字段：

| 字段 | 说明 |
|---|---|
| `agent_id` | 节点标识，同一台机器多实例必须不同 |
| `adapter` | 后端适配器名称 |
| `host` | 本机标识，留空自动获取 |
| `codex.command` | Codex CLI 可执行文件路径；也可直接填安装目录，桥接会在目录内找 `codex.exe`/`codex.cmd`/`codex` |
| `codex.cwd` | 任务工作目录 |
| `codex.timeout_s` | 单任务超时 |
| `codex.sandbox` | 工作区权限模式 |

## 运行与自检

```bat
BridgeGo-codex.exe --config config.codex.json --adapter codex --doctor
BridgeGo-codex.exe --config config.codex.json --adapter codex
```

`--doctor` 只做一次健康检查，输出 JSON 后退出；常驻运行不要带 `--doctor`。

## 任务行为

- 先返回受理状态，再执行任务。
- 每个任务返回消息帧和结束帧。
- 同一实例串行执行。
- 失败返回明确错误码，不返回空结果；适配器空输出统一归为 `empty_result`。
- **输入文件**：只认 payload 的 `files`、`file_id` 字段，以及正文里的 `input_file_id=` 标记；正文普通 `file_id=` 不再当输入，避免把“输出文件命名”误下载。
- **输出文件**：任务结束后自动扫描工作目录（跳过 `inputs/` 等目录），把本次新增文件上传对象存储，并在结果文本中列出 `file_id`；成功和失败都会回传。
- 常见错误：`codex_cli_missing`、`codex_timeout`、`codex_error`。

## Codex 适配说明

- 支持带引号和含空格路径的命令解析。
- 超时返回 `codex_timeout`。
- 非零退出或空输出返回 `codex_error`。
- 文件读取依赖 Codex 自身的命令执行组件；桥接负责下载远端输入到任务 `inputs/` 并注入本地绝对路径。
- 桥接会把 Codex exe 所在目录加入子进程 `PATH`，确保同目录的 `codex-code-mode-host.exe` 等 helper 可被找到。
- 若目标机 Codex 工具链不可用，优先修复 Codex 本机环境；`codex.command` 建议直接指向完整版本目录，避免 PATH 命中旧版本。

## 测试建议

1. `gofmt` 检查。
2. `go build` 编译。
3. `--doctor` 后端自检。
4. 平台侧发一条最小任务，确认返回预期文本。
5. 记录构建结果、任务结果和日志摘要。

## 注意

- 不要提交真实配置。
- 不要在日志、截图或工单中暴露敏感信息。
- 修改协议或结果结构时，同步更新调用侧和文档。

## Qoder 适配说明

Qoder CN 没有独立 CLI 可执行文件，CLI 本体是 IDE 内置的
`resources/app.asar.unpacked/node_modules/@qoder-ai/qoder-cn-agent-sdk/dist/_worker/qoder-worker-runtime.obf.mjs`，
因此调用形态是：

```bat
set ELECTRON_RUN_AS_NODE=1
"D:\Program Files (x86)\Qoder CN\Qoder CN.exe" <worker.mjs> -p "<prompt>" --output-format stream-json --permission-mode accept_edits --no-session-persistence -w <cwd>
```

要点：

| 项 | 说明 |
|---|---|
| 登录 | 与 IDE 账号**不同源**。首次部署执行一次 `login`（浏览器设备码），否则 `status` 返回 `Account: Not logged in`，节点判为 degraded |
| 输出 | `stream-json` 事件流，等同 Claude Code SDK：`system/init` → `assistant` → `result`；答案取最后一条 `result.result`，缺失回退 `assistant` 文本 |
| 会话 | 默认 `--no-session-persistence`（对齐 codex `--ephemeral`），任务间不串上下文；需要续聊配 `session_id`/`resume`/`continue` |
| 权限 | `permission_mode` 默认 `accept_edits`；无人值守跑命令需 `bypass_permissions`，属高风险，按机器授权 |
| 探活 | `Healthy` 用 `status` 子命令（约 2s，结果缓存 120s），同时验证 worker 可跑 + 账号已登录 |
| 错误码 | `qoder_cli_missing` / `qoder_not_logged_in` / `qoder_timeout` / `qoder_error` |

## OpenClaw 适配说明

调用形态：

```bat
openclaw agent exec --json --cwd <dir> --message-file <prompt.txt> [--model p/m] [--timeout 600]
```

| 项 | 说明 |
|---|---|
| 输出 | 稳定 JSON envelope：`{ok,status,final,payloads[],usage{},sessionId,model,provider}`；答案取 `final` |
| 失败 | `ok=false` + `error{message,kind}` → `openclaw_error` |
| prompt 传递 | 一律 `--message-file`（上限 4 MiB）。Windows 下 openclaw 是 `.cmd`，经 `cmd.exe /c call` 启动，长正文走 argv 会被 32KB 上限和引号解析打坏 |
| 探活 | `openclaw health`（验证 Gateway 在线）；`local=true` 时改用 `--version` |
| 权限 | 继承 OpenClaw 自身的 approvals / exec-policy，桥接层不做二次审批 |
| 错误码 | `openclaw_cli_missing` / `openclaw_timeout` / `openclaw_error` |
