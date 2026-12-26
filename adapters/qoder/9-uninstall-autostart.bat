@echo off
chcp 936 >nul
title ж�ؿ������� - Qoder
net session >nul 2>&1
if errorlevel 1 (
  powershell -NoProfile -Command "Start-Process -FilePath '%~f0' -Verb RunAs"
  exit /b
)
schtasks /End /TN BridgeGo-qoder >nul 2>&1
schtasks /Delete /TN BridgeGo-qoder /F
echo.
echo �ƻ����� BridgeGo-qoder ���Ƴ�
echo �� BridgeGo.exe ��������, �뵽���������������
pause
