@echo off
chcp 936 >nul
title ж�ؿ������� - DeepSeek Harness
net session >nul 2>&1
if errorlevel 1 (
  powershell -NoProfile -Command "Start-Process -FilePath '%~f0' -Verb RunAs"
  exit /b
)
schtasks /End /TN BridgeGo-dsh >nul 2>&1
schtasks /Delete /TN BridgeGo-dsh /F
echo.
echo �ƻ����� BridgeGo-dsh ���Ƴ�
echo �� BridgeGo.exe ��������, �뵽���������������
pause
