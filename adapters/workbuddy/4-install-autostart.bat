@echo off
chcp 936 >nul
cd /d "%~dp0"
title ��װ�������� - WorkBuddy
net session >nul 2>&1
if errorlevel 1 (
  echo ��Ҫ����ԱȨ��, ����ͨ�� UAC ��Ȩ, ���ڵ������"��"...
  powershell -NoProfile -Command "Start-Process -FilePath '%~f0' -Verb RunAs"
  exit /b
)
echo ����ע��ƻ����� BridgeGo-workbuddy ...
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0install-autostart.ps1"
echo.
echo ������������: schtasks /Run /TN BridgeGo-workbuddy
pause
