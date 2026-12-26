@echo off
chcp 936 >nul
title ж�ؿ������� - WorkBuddy
net session >nul 2>&1
if errorlevel 1 (
  powershell -NoProfile -Command "Start-Process -FilePath '%~f0' -Verb RunAs"
  exit /b
)
schtasks /End /TN BridgeGo-workbuddy >nul 2>&1
schtasks /Delete /TN BridgeGo-workbuddy /F
echo.
echo �ƻ����� BridgeGo-workbuddy ���Ƴ�
echo �� BridgeGo.exe ��������, �뵽���������������
pause
