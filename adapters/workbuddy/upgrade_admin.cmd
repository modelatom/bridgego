@echo off
rem ???????? -> ?? -> ??
taskkill /F /IM BridgeGo.exe
timeout /t 2 /nobreak >nul
copy /Y "%~dp0BridgeGo.new.exe" "%~dp0BridgeGo.exe"
start "" "%~dp0BridgeGo.exe" -config config.json
