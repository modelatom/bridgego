# Codex 桥接（adapter = `codex`）

OpenAI Codex CLI 接入平台的桥接器。

把本机的 Codex CLI 接成平台节点。Codex 是个纯命令行工具，桥接器通过管道把任务送进去、把答案取回来。

**默认 agent_id**：`agent-19913`　|　**单任务超时**：600 秒

> 通用使用说明看 `../../USAGE.md`，硬约束速查看 `../../CONSTRAINTS.md`。本文只讲这个工具。

---

## 一、跑之前先确认

- Codex CLI 已安装：`codex --version` 有版本输出
- 已登录：`codex login status` 有输出（不是提示未登录）
- 以**普通用户**身份运行，不要用管理员/elevated 启动
- `codex.command` 留空会自动从 PATH 找；装了多个版本时填绝对路径

少一条都跑不起来。`1-check.bat` 会把不满足的项直接指出来。

## 二、三步启动

```bat
copy config.example.json config.json    :: 只需做一次
notepad config.json                     :: 填掉所有 REPLACE_ME
1-check.bat                             :: 必须看到 "ok": true
```

自检通过后：

```bat
2-run.bat                  :: 前台，能看日志，关窗口即停（首次部署用这个）
run-background.vbs         :: 后台无窗口，挂了自动重启（日常用）
4-install-autostart.bat    :: 开机自启（管理员）
```

## 三、这个工具的硬约束

**1. 必须允许写工作目录**\
`codex.sandbox=workspace-write`。设为只读时任务能跑但产物永远是空的。
**2. 不要以管理员身份运行**\
elevated 下 Codex 的审批与沙箱行为会变，容易出现静默拒绝。
**3. 信任目录要跳过询问**\
`codex.trust=true`。否则无人值守时卡在"是否信任此目录"的交互上。
**4. 不保留会话历史**\
`codex.ephemeral=true`。否则多次任务之间会互相污染上下文。
**5. 单任务 600 秒**\
超时后判定失败，但 Codex 子进程可能仍在跑，需要手工清理。

## 四、配置项

| 字段 | 说明 |
|---|---|
| `agent_id` | 平台节点名，全局唯一 |
| `host` | 本机名，留空自动取 |
| `log_file` | 日志路径，相对本目录 |
| `codex.command` | codex 可执行文件路径，留空自动探测 |
| `codex.cwd` | 任务工作目录，绝对路径，建议指向本目录的 workspace/ |
| `codex.sandbox` | 沙箱级别，必须允许写工作目录 |
| `codex.trust` | 跳过目录信任询问，无人值守必须 true |
| `codex.ephemeral` | 不落会话历史，建议 true |
| 接入参数（一） | 平台连接地址与凭据，向管理员索取 |
| 接入参数（二） | 文件通道地址与凭据，向管理员索取 |

> 带凭据的 `config.json` 不要外发，对外只给 `config.example.json`。
> 上面两组的**具体字段名**以 `config.example.json` 为准——它是程序接口，键名不要自行改动。

## 五、常见问题

| 现象 | 处理 |
|---|---|
| 启动后立刻退出，日志有 `login required` | 没登录或登录态过期。手工 `codex login` 后重跑 1-check.bat。 |
| 报 `not a git repository` | 配置里 `skip_git_repo_check` 要为 true；仍报错说明二进制版本旧，重新同步 exe。 |
| 任务成功但产物为空 | `sandbox` 是只读，或 `cwd` 不可写。改成 workspace-write 并确认目录可写。 |
| 回复被截断 | `max_output_chars` 默认 20000。长输出请让 Codex 写到 `cwd` 下的文件里。 |
| 平台看不到节点 | 进程是否在跑；`agent_id` 是否与其他节点撞名 |
| 想看实时日志 | 前台跑 `2-run.bat`，或看 `logs/bridge_codex.log` |

## 六、目录文件

| 文件 | 用途 |
|---|---|
| `BridgeGo.exe` | 主程序（1.1.7） |
| `config.example.json` | 脱敏模板，可外发 |
| `config.json` | 实际配置，含凭据，禁止外发 |
| `1-check.bat` | 自检 |
| `2-run.bat` | 前台运行 |
| `run-background.vbs` | 后台无窗口运行 |
| `4-install-autostart.bat` | 注册开机自启 |
| `9-uninstall-autostart.bat` | 卸载开机自启 |
| `certs/` | 平台证书 |
| `logs/` | 运行日志 |
| `workspace/` | 任务工作目录，产物扫描范围 |

## 七、升级

```bat
taskkill /F /IM BridgeGo.exe     :: 必须先停，否则覆盖失败
:: 覆盖 BridgeGo.exe
1-check.bat                      :: 确认仍 ok:true
```

五个工具目录里的 `BridgeGo.exe` 是同一个文件，升级要同步，否则会跑在两个版本上。
