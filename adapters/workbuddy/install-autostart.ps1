<#
  安装开机自启（不弹任何窗口）—— WorkBuddy 桥接
  由 4-install-autostart.bat 以管理员身份调用，一般不需要直接运行本文件。
  原理：创建隐藏的计划任务 BridgeGo-workbuddy，用户登录时用 wscript 静默执行 run-background.vbs。
#>
$ErrorActionPreference = 'Stop'
$dir = Split-Path -Parent $MyInvocation.MyCommand.Path
$vbs = Join-Path $dir 'run-background.vbs'
$exe = Join-Path $dir 'BridgeGo.exe'
$cfg = Join-Path $dir 'config.json'

if (-not (Test-Path $vbs)) { throw "缺少 run-background.vbs：$vbs" }
if (-not (Test-Path $exe)) { throw "缺少 BridgeGo.exe：$exe" }
if (-not (Test-Path $cfg)) { throw "缺少 config.json：请先把 config.example.json 复制为 config.json 并填好" }

$user = "$env:USERDOMAIN\$env:USERNAME"
$task = 'BridgeGo-workbuddy'

$xml = @"
<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>WorkBuddy BridgeGo bridge - hidden autostart (adapter=workbuddy)</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger><Enabled>true</Enabled><UserId>$user</UserId></LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>$user</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Hidden>true</Hidden>
    <RestartOnFailure><Interval>PT1M</Interval><Count>999</Count></RestartOnFailure>
    <Enabled>true</Enabled>
  </Settings>
  <Actions Context="Author">
    <Exec><Command>wscript.exe</Command><Arguments>"$vbs"</Arguments></Exec>
  </Actions>
</Task>
"@

$tmp = Join-Path $env:TEMP 'bridgego_task_workbuddy.xml'
[IO.File]::WriteAllText($tmp, $xml, [Text.Encoding]::Unicode)
schtasks /Create /TN $task /XML $tmp /F | Out-Null
if ($LASTEXITCODE -ne 0) { throw "schtasks 创建失败，退出码 $LASTEXITCODE" }
Remove-Item $tmp -Force -ErrorAction SilentlyContinue

Write-Host ""
Write-Host "已注册计划任务：$task"
Write-Host "  触发：用户登录  动作：wscript.exe run-background.vbs  隐藏：是"
Write-Host ""
Write-Host "立即启动（不必重启机器）：  schtasks /Run /TN $task"
Write-Host "查看状态：                  schtasks /Query /TN $task /V /FO LIST"
Write-Host "停止：                      schtasks /End /TN $task"
Write-Host "卸载：                      9-uninstall-autostart.bat"
