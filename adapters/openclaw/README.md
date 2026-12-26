# OpenClaw 桥接（adapter = `openclaw`）

小龙虾 接入平台的桥接器。

把本机的 OpenClaw 接成平台节点。OpenClaw 是 Node.js 生态的智能体工具，桥接器通过它的命令行接口调用。

**默认 agent_id**：`agent-19923`　|　**单任务超时**：660 秒

> 通用使用说明看 `../../USAGE.md`，硬约束速查看 `../../CONSTRAINTS.md`。本文只讲这个工具。

---

## 一、跑之前先确认

- Node.js 18+ 可用，`node -v` 版本正确
- OpenClaw 已全局安装，`openclaw health` 能通（**不是** `--version`）
- OpenClaw 已完成模型服务配置，能独立跑通一次对话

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

**1. Node 版本必须正确，PATH 顺序很关键**\
若 PATH 首位被其他软件自带的旧版 Node 占据，会报模块加载错误。必须把正确 Node 目录前置（配置项 `path_prepend`）。
**2. 状态目录要用自动模式**\
`state_dir_auto=true`。手动指定时退出阶段会报文件被占用清理失败，该错误会让正常回复变成空。
**3. 工作目录必须独立且可写**\
`cwd` 配错或指向不存在的目录时，程序回退到安装目录，产物扫描会把缓存数据库全部上传。
**4. 探活要用 health 而非 version**\
`--version` 只证明文件能执行，`health` 才证明服务真在线。
**5. 单任务 660 秒**\
内部还有 600 秒的智能体级超时，两层都要留余量。

## 四、配置项

| 字段 | 说明 |
|---|---|
| `agent_id` | 平台节点名，全局唯一 |
| `host` | 本机名，留空自动取 |
| `log_file` | 日志路径，相对本目录 |
| `openclaw.command` | OpenClaw 可执行入口完整路径 |
| `openclaw.path_prepend` | 要前置到 PATH 的 Node 目录，解决版本冲突 |
| `openclaw.state_dir_auto` | 状态目录自动模式，必须 true |
| `openclaw.cwd` | 任务工作目录，必须是独立可写绝对路径 |
| `openclaw.health_timeout_s` | 探活超时 |
| 接入参数（一） | 平台连接地址与凭据，向管理员索取 |
| 接入参数（二） | 文件通道地址与凭据，向管理员索取 |

> 带凭据的 `config.json` 不要外发，对外只给 `config.example.json`。
> 上面两组的**具体字段名**以 `config.example.json` 为准——它是程序接口，键名不要自行改动。

## 五、常见问题

| 现象 | 处理 |
|---|---|
| 报模块加载错误 `ERR_REQUIRE_ESM` | PATH 首位是旧版 Node。配置 `path_prepend` 指向正确 Node 目录后重启。 |
| 退出时报文件被占用，且回复为空 | `state_dir_auto` 被设为 false。改回 true。 |
| 产物里多出一堆几 MB 的数据库文件 | `cwd` 配置错误导致扫描范围失控。改成独立可写目录。 |
| 模型明明答完了但平台收不到 | 看日志结尾是否有正常结束标记。有则是收尾阶段报错，重点查状态清理。 |
| 平台看不到节点 | 进程是否在跑；`agent_id` 是否与其他节点撞名 |
| 想看实时日志 | 前台跑 `2-run.bat`，或看 `logs/bridge_openclaw.log` |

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
