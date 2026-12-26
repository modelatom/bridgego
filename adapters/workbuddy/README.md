# WorkBuddy 桥接（adapter = `workbuddy`）

WorkBuddy 桌面端 接入平台的桥接器。

把本机的 WorkBuddy 桌面端接成平台节点。WorkBuddy 是图形程序，桥接器通过它自带的本地服务与之通信，因此依赖桌面端处于登录且活跃状态。

**默认 agent_id**：`agent-19911`　|　**单任务超时**：600 秒

> 通用使用说明看 `../../USAGE.md`，硬约束速查看 `../../CONSTRAINTS.md`。本文只讲这个工具。

---

## 一、跑之前先确认

- WorkBuddy 桌面端已安装并**启动**
- 已**登录**账号
- **打开过至少一个对话**——没有会话时本地服务不监听
- 知道该桌面端的服务口令，填入配置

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

**1. 强依赖图形界面登录态**\
这是五个工具里唯一必须人先登录、且必须开着窗口的。关机重启后不会自己恢复，必须有人登录桌面端。
**2. 服务地址必须自动探测，不能写死**\
WorkBuddy 每次启动监听的本地端口都不一样，实测三次分别是不同值。写死端口必然失效。
**3. 重启桌面端后约 3 秒自动重连**\
桥接器每 3 秒强制重探一次，并用旧地址做一次鉴权校验，失效就全量重扫。**不需要重启桥接器**。
**4. 口令必须与当前登录账号一致**\
扫到端口但鉴权失败时，日志会明确写 found but auth failed，不会静默失败。
**5. 单任务 600 秒**\
图形端本身有交互延迟，长任务要留余量。

## 四、配置项

| 字段 | 说明 |
|---|---|
| `agent_id` | 平台节点名，全局唯一 |
| `host` | 本机名，留空自动取 |
| `log_file` | 日志路径，相对本目录 |
| `workbuddy.gateway_url` | 必须为 auto，不要填具体地址 |
| `workbuddy.gateway_auto` | 自动探测开关，必须 true |
| `workbuddy.gateway_password` | 桌面端服务口令，与当前登录账号一致 |
| `workbuddy.gateway_refresh_s` | 任务路径的缓存窗口，不影响后台 3 秒重探 |
| `workbuddy.cwd` | 任务工作目录，绝对路径 |
| 接入参数（一） | 平台连接地址与凭据，向管理员索取 |
| 接入参数（二） | 文件通道地址与凭据，向管理员索取 |

> 带凭据的 `config.json` 不要外发，对外只给 `config.example.json`。
> 上面两组的**具体字段名**以 `config.example.json` 为准——它是程序接口，键名不要自行改动。

## 五、常见问题

| 现象 | 处理 |
|---|---|
| 日志 `gateway DOWN` 一直刷 | WorkBuddy 没启动，或启动了没登录，或没打开对话。三者缺一不可。 |
| 日志 `gateway found but auth failed` | 端口在但口令不对。核对配置里的口令是否与当前登录账号匹配。 |
| 刚才还能用，突然不行了 | WorkBuddy 重启过。等 3 秒会自动重连；超过 30 秒仍不行就看桌面端是否真的起来了。 |
| 任务偶尔失败、重试就好 | 端口探测与桌面端就绪之间存在毫秒级竞态，属已知抖动，不是桥接器缺陷。 |
| 平台看不到节点 | 进程是否在跑；`agent_id` 是否与其他节点撞名 |
| 想看实时日志 | 前台跑 `2-run.bat`，或看 `logs/bridge_workbuddy.log` |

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
