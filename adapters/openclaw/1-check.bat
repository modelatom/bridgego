@echo off
chcp 936 >nul
cd /d "%~dp0"
title OpenClaw �Ž��Լ�
set "CFG=config.json"
if not exist "%CFG%" set "CFG=config.example.json"
if not exist "%CFG%" (
  echo [����] �Ҳ��� config.json��Ҳû�� config.example.json
  pause & exit /b 1
)
echo ================================================
echo  OpenClaw �Ž��Լ�  adapter=openclaw
echo  �����ļ�: %CFG%
echo  ˵��: ������ֻ����ͨ�Լ��, ���᳣פ����
echo ================================================
echo.
BridgeGo.exe --config "%CFG%" --adapter openclaw --doctor
echo.
echo �˳��� = %ERRORLEVEL%
echo ���� "ok": true ��Ϊͨ��; ʧ���뿴����� logs\ Ŀ¼
echo.
pause
