@echo off
rem Switch WorkBuddy bridge to BridgeGo.new.exe (RUN AS ADMINISTRATOR)
setlocal
cd /d "%~dp0"
echo [1/5] End scheduled task ...
schtasks /End /TN "BridgeGo-workbuddy" >nul 2>&1
timeout /t 2 /nobreak >nul
echo [2/5] Kill workbuddy wscript loop ...
wmic process where "name='wscript.exe' and commandline like '%%workbuddy%%'" call terminate >nul 2>&1
echo [3/5] Kill old BridgeGo (workbuddy only) ...
wmic process where "name='BridgeGo.exe' and executablepath like '%%workbuddy%%'" call terminate >nul 2>&1
timeout /t 3 /nobreak >nul
echo [4/5] Start scheduled task (vbs now launches BridgeGo.new.exe) ...
schtasks /Run /TN "BridgeGo-workbuddy" >nul 2>&1
timeout /t 8 /nobreak >nul
echo [5/5] Verify ...
powershell -NoProfile -Command "Get-CimInstance Win32_Process -Filter \"Name='BridgeGo.exe'\" | Where-Object { $_.ExecutablePath -match 'workbuddy' } | Select-Object ProcessId,ExecutablePath | Format-List"
powershell -NoProfile -Command "Get-ChildItem '%~dp0logs\*.log' | Sort-Object LastWriteTime -Descending | Select-Object -First 1 | ForEach-Object { $_.Name; Get-Content $_.FullName -Tail 4 }"
pause
