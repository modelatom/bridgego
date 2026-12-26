# BridgeGo 桥接器 —— 目录总索引

把各类 AI 编码工具接入本平台的中转层。**一个工具一个目录，互不影响。**

当前版本：**1.1.7**

## 文档导航

| 文档 | 什么时候看 |
|---|---|
| 本文（README） | 先看，搞清楚目录结构和五个工具在哪 |
| [USAGE.md](USAGE.md) | 第一次部署，或想知道任务是怎么跑的 |
| [CONSTRAINTS.md](CONSTRAINTS.md) | 部署前逐条对照，避免踩硬约束 |
| `adapters/<工具>/README.md` | 那个工具特有的前置条件和坑 |

## 一、先找你要的那个工具

| 工具 | adapter 名 | 默认 agent_id | 说明 | 目录 |
|---|---|---|---|---|
| **Codex** | `codex` | `agent-19913` | OpenAI Codex CLI | [adapters/codex/](adapters/codex/) |
| **WorkBuddy** | `workbuddy` | `agent-19911` | OpenBuddy / WorkBuddy 桌面端 | [adapters/workbuddy/](adapters/workbuddy/) |
| **DeepSeek Harness** | `dsh` | `agent-19912` | DSH / DeepSeek Harness | [adapters/dsh/](adapters/dsh/) |
| **OpenClaw** | `openclaw` | `agent-19923` | 小龙虾 / OpenClaw | [adapters/openclaw/](adapters/openclaw/) |
| **Qoder** | `qoder` | `agent-19921` | Code / Qoder CN IDE | [adapters/qoder/](adapters/qoder/) |

不确定用哪个？先看你要接入的软件装没装：

| 你机器上装的 | 用这个目录 |
|---|---|
| Codex CLI（`codex --version` 有输出） | `adapters/codex/` |
| WorkBuddy 桌面端（要登录并打开对话） | `adapters/workbuddy/` |
| DeepSeek Harness（DSH） | `adapters/dsh/` |
| OpenClaw / 小龙虾（`npm i -g openclaw`） | `adapters/openclaw/` |
| Qoder CN（`Code`，IDE 自带 worker） | `adapters/qoder/` |

## 二、三步跑起来（每个目录都一样）

```bat
cd adapters\<你的工具>
copy config.example.json config.json    :: 已有 config.json 可跳过
notepad config.json                     :: 填 REPLACE_ME
1-check.bat                             :: 必须看到 "ok": true
2-run.bat                               :: 前台跑，看日志
```

长期部署：`4-install-autostart.bat`（管理员，注册隐藏计划任务，不弹窗口）。

每个目录里还有一份 `README.md`，写了该工具特有的前置条件和坑，**先读那个**。

## 三、整个仓库怎么组织的

```
go/
├── README.md               <- 你正在看的这份（索引 + 速查）
├── USAGE.md                <- 使用手册：部署流程、任务生命周期、排障顺序
├── CONSTRAINTS.md          <- 约束清单：部署/运行/各工具专属/安全，逐条对照
├── VERSION                 <- 当前版本号
├── adapters/               <- 按工具分，每个目录自包含（exe + 配置 + 脚本 + 说明）
│   ├── codex/
│   ├── workbuddy/
│   ├── dsh/
│   ├── openclaw/
│   └── qoder/
├── src/                    <- Go 源码（所有 adapter 共用一套，靠 --adapter 分发）
├── windows/                <- 【历史】1.1.x 早期平铺目录，qoder 目前仍跑在这里，勿删
├── mac/  linux/            <- 跨平台二进制
├── sync-exe.bat            <- 把新构建的 exe 同步到 5 个 adapter 目录
└── _archive/               <- 历史发布包与源码备份，可随时删
```

## 四、升级

改完源码后：

```bat
cd src
build.bat                     :: 重新编译，产物落在 windows\BridgeGo.exe
cd ..
sync-exe.bat                  :: 分发到 adapters/*/BridgeGo.exe
```

**覆盖前必须先停进程**，否则 Windows 报 `WinError 32 文件被占用`：

```bat
taskkill /F /IM BridgeGo.exe
```

## 五、通用约定

- **一个进程只跑一个 adapter**，任务串行，不要指望并发。
- 桥接器**不监听任何本地端口**，只作为客户端主动向外连接，没有 `--port` 参数。
- `agent_id` 写死在配置里，**不会随重启漂移**；同机多开时每个 adapter 用不同 `agent_id`、不同 `config.json`、不同 `cwd`、不同 `log_file`。
- 文件传输：任务里带上平台约定的文件标识，桥接器会自动预取到 `workspace/inputs/`。**让它读写本地路径即可，不要指望它自己联网取文件。**
- 产物上传：任务结束后自动扫描 `workspace/` 下新增文件并回传，回包附带 `file_id`。
- 含真实密码的 `config.json` 不要外发；对外只给 `config.example.json`。

## 六、排错顺序

1. `1-check.bat` 看到 `"ok": true` 了吗？没有 → 按报错处理，别往下走。
2. 进程真在跑吗？任务管理器找 `BridgeGo.exe`。
3. 平台能看到节点吗？`agent_id` 是否与其他 adapter 撞名。
4. 看日志：`adapters\<工具>\logs\bridge_<adapter>.log`。
5. 仍不通 → 对照该目录 `README.md` 的「常见问题」表。

## 七、开机自启（两种方式，二选一）

### 方式 A：注册表 Run（无需管理员，当前已启用）

已为 `qoder` / `workbuddy` / `dsh` 注册，登录 Windows 时自动拉起，无任何窗口。

| 项 | 值 |
|---|---|
| 位置 | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` |
| 键名 | `BridgeGo-<adapter>` |
| 数据 | `wscript.exe "<本目录>\run-background.vbs"` |

```bat
:: 查看当前已注册的自启项
reg query "HKCU\Software\Microsoft\Windows\CurrentVersion\Run" /f BridgeGo

:: 新增（以 codex 为例）
reg add "HKCU\Software\Microsoft\Windows\CurrentVersion\Run" /v BridgeGo-codex /t REG_SZ /d "wscript.exe \"D:\...\adapters\codex\run-background.vbs\"" /f

:: 移除
reg delete "HKCU\Software\Microsoft\Windows\CurrentVersion\Run" /v BridgeGo-codex /f
```

**为什么用 Run 而不是计划任务**：计划任务的 `HighestAvailable` 需要管理员权限，普通会话注册会弹 UAC；Run 键普通用户即可写，效果一样（登录即启、无窗口）。

### 方式 B：计划任务（需管理员，有失败自动重启）

```bat
cd adapters\<工具>
4-install-autostart.bat        :: 会弹 UAC，点"是"
```

任务名 `BridgeGo-<adapter>`，属性里 `Hidden=true`、`RestartOnFailure` 每分钟重试。

### ⚠️ 不要两种同时用

同时注册会拉起两个 `wscript`。虽然 BridgeGo 有单实例锁（`bridge-go-<adapter>-<agent_id>`），
第二个进程会立刻退出，但会留下一个空转的 wscript 进程。**切换方式前先删掉另一种。**

### 一个共同前提

`run-background.vbs` 里是 `Do ... Loop`：BridgeGo 退出后 10 秒自动重启。
如果配置写错导致进程秒退，它会**每 10 秒重启一次，无限循环**。所以：

1. 先 `1-check.bat` 看到 `ok: true`，再注册自启；
2. 真出现反复重启，先删自启项，再前台跑 `2-run.bat` 看报错。
