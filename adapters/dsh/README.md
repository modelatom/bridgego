# DeepSeek Harness 桥接（adapter = `dsh`）

DSH 接入平台的桥接器。

把本机的 DeepSeek Harness 接成平台节点。DSH 提供无界面运行模式，适合无人值守的批量任务。

**默认 agent_id**：`agent-19912`　|　**单任务超时**：900 秒

> 通用使用说明看 `../../USAGE.md`，硬约束速查看 `../../CONSTRAINTS.md`。本文只讲这个工具。

---

## 一、跑之前先确认

- DSH 已安装（默认路径），命令行入口 `dsh.cmd` 存在
- DSH 已登录，headless 配置可用
- `dsh.command` 指向真实的命令行入口，路径含空格也直接写正斜杠路径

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

**1. 必须用无界面模式**\
`dsh.profile=headless`。图形模式在无人值守环境会卡在等待界面。
**2. 审批策略必须预先配好**\
遇到需要人工确认的步骤会直接卡住直到超时。要么配好自动策略，要么避免触发确认类操作。
**3. 单任务 900 秒**\
五个工具里最长的超时之一，适合长分析。
**4. 安装路径变更要同时改两处**\
`install_dir` 与 `command` 要一致，只改一处会找不到入口。

## 四、配置项

| 字段 | 说明 |
|---|---|
| `agent_id` | 平台节点名，全局唯一 |
| `host` | 本机名，留空自动取 |
| `log_file` | 日志路径，相对本目录 |
| `dsh.install_dir` | 安装根目录 |
| `dsh.command` | 命令行入口完整路径 |
| `dsh.profile` | 运行模式，必须 headless |
| `dsh.timeout_s` | 单任务超时，默认 900 |
| `dsh.cwd` | 任务工作目录，绝对路径 |
| 接入参数（一） | 平台连接地址与凭据，向管理员索取 |
| 接入参数（二） | 文件通道地址与凭据，向管理员索取 |

> 带凭据的 `config.json` 不要外发，对外只给 `config.example.json`。
> 上面两组的**具体字段名**以 `config.example.json` 为准——它是程序接口，键名不要自行改动。

## 五、常见问题

| 现象 | 处理 |
|---|---|
| 报 `dsh.cmd 不存在` | 安装路径不对。同时修正 `install_dir` 和 `command`。 |
| 任务卡住不返回，直到超时 | 卡在人工确认步骤。配 `approval_policy` / `permission_mode`。 |
| 输出被截断 | `max_output_chars` 默认 60000。超长输出让任务写入 `cwd` 下文件。 |
| 自检显示版本号但任务失败 | 自检只验证入口可执行，不代表登录态有效。看日志里的实际报错。 |
| 平台看不到节点 | 进程是否在跑；`agent_id` 是否与其他节点撞名 |
| 想看实时日志 | 前台跑 `2-run.bat`，或看 `logs/bridge_dsh.log` |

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
