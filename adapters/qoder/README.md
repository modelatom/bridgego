# Qoder 桥接（adapter = `qoder`）

Qoder CN 接入平台的桥接器。

把本机的 Qoder CN 接成平台节点。Qoder 没有独立命令行工具，桥接器直接调用它内置的 Node 运行时。

**默认 agent_id**：`agent-19921`　|　**单任务超时**：900 秒

> 通用使用说明看 `../../USAGE.md`，硬约束速查看 `../../CONSTRAINTS.md`。本文只讲这个工具。

---

## 一、跑之前先确认

- Qoder CN 已安装（默认路径）
- 已通过浏览器设备码**登录**，账号信息可见
- 不要移动或删除 IDE 安装目录——桥接器要调用其中的运行时文件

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

**1. 每次任务都有固定启动开销**\
每个任务都要拉起一次 IDE 的 Node 运行时，实测 5–17 秒。不适合秒级高频调用。
**2. 权限模式决定能做什么**\
默认模式下写文件可以、执行命令可能被拦。要让它在无人值守下执行命令需放开权限，**风险较高，自行权衡**。
**3. 部分 Windows 命令可能被拦**\
遇到拦截时它会退化成其他 shell 执行，结果通常仍正确，但命令兼容性要注意。
**4. 单任务 900 秒**\
长任务注意与启动开销叠加。
**5. 关闭 IDE 不影响桥接器**\
桥接器直接调用安装目录里的运行时，不依赖 IDE 窗口是否打开；但移动/升级 IDE 会导致路径失效。

## 四、配置项

| 字段 | 说明 |
|---|---|
| `agent_id` | 平台节点名，全局唯一 |
| `host` | 本机名，留空自动取 |
| `log_file` | 日志路径，相对本目录 |
| `qoder.command` | Qoder CN 主程序完整路径 |
| `qoder.worker` | 内置运行时入口，留空自动探测 |
| `qoder.permission_mode` | 权限模式，决定能否执行命令 |
| `qoder.cwd` | 任务工作目录，绝对路径 |
| `qoder.timeout_s` | 单任务超时，默认 900 |
| 接入参数（一） | 平台连接地址与凭据，向管理员索取 |
| 接入参数（二） | 文件通道地址与凭据，向管理员索取 |

> 带凭据的 `config.json` 不要外发，对外只给 `config.example.json`。
> 上面两组的**具体字段名**以 `config.example.json` 为准——它是程序接口，键名不要自行改动。

## 五、常见问题

| 现象 | 处理 |
|---|---|
| 日志提示需要登录 / 账号为空 | 没登录或登录态失效。打开 Qoder CN 登录后重跑 1-check.bat。 |
| 每个任务都要等十几秒 | 正常。固定启动开销，无法消除。 |
| 让它跑 Windows 命令总被拒 | 权限模式限制。需要放开就调整权限模式，并接受风险。 |
| 找不到主程序 | 装在非默认路径。修改 `qoder.command` 指向实际位置。 |
| 平台看不到节点 | 进程是否在跑；`agent_id` 是否与其他节点撞名 |
| 想看实时日志 | 前台跑 `2-run.bat`，或看 `logs/bridge_qoder.log` |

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
