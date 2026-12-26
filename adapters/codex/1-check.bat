@echo off
chcp 936 >nul
cd /d "%~dp0"
title Codex �Ž��Լ�
set "CFG=config.json"
if not exist "%CFG%" set "CFG=config.example.json"
if not exist "%CFG%" (
  echo [����] �Ҳ��� config.json��Ҳû�� config.example.json
  pause & exit /b 1
)
echo ================================================
echo  Codex �Ž��Լ�  adapter=codex
echo  �����ļ�: %CFG%
echo  ˵��: ������ֻ����ͨ�Լ��, ���᳣פ����
echo ================================================
echo.
BridgeGo.exe --config "%CFG%" --adapter codex --doctor
echo.
echo �˳��� = %ERRORLEVEL%
echo ���� "ok": true ��Ϊͨ��; ʧ���뿴����� logs\ Ŀ¼
echo.
pause
