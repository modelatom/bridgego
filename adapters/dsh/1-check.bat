@echo off
chcp 936 >nul
cd /d "%~dp0"
title DeepSeek Harness �Ž��Լ�
set "CFG=config.json"
if not exist "%CFG%" set "CFG=config.example.json"
if not exist "%CFG%" (
  echo [����] �Ҳ��� config.json��Ҳû�� config.example.json
  pause & exit /b 1
)
echo ================================================
echo  DeepSeek Harness �Ž��Լ�  adapter=dsh
echo  �����ļ�: %CFG%
echo  ˵��: ������ֻ����ͨ�Լ��, ���᳣פ����
echo ================================================
echo.
BridgeGo.exe --config "%CFG%" --adapter dsh --doctor
echo.
echo �˳��� = %ERRORLEVEL%
echo ���� "ok": true ��Ϊͨ��; ʧ���뿴����� logs\ Ŀ¼
echo.
pause
