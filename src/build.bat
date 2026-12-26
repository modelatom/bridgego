@echo off
setlocal
cd /d "%~dp0"
set GOPROXY=https://goproxy.cn,direct
set GOSUMDB=off
if not exist "..\bin" mkdir "..\bin"
go build -ldflags "-s -w -X main.bridgeVersion=1.2.0-go-20261225" -o "..\bin\BridgeGo.exe" .
if errorlevel 1 (
  echo [FAIL] build error
  exit /b 1
)
echo [OK] Built ..\bin\BridgeGo.exe  version=1.2.0-go-20261225
echo Next: run ..\sync-exe.bat to distribute to adapters\*
