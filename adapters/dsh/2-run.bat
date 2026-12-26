@echo off
chcp 936 >nul
cd /d "%~dp0"
title DeepSeek Harness �Ž�ǰ̨���� - �رձ����ڼ�ֹͣ
set "CFG=config.json"
if not exist "%CFG%" set "CFG=config.example.json"
echo ================================================
echo  DeepSeek Harness �Ž�  adapter=dsh
echo  ����: %CFG%
echo  ����ǰ̨ģʽ, ��������ֱ�ӿ���������־
echo  ������������� 4-install-autostart.bat ע�Ὺ������
echo ================================================
echo.
BridgeGo.exe --config "%CFG%" --adapter dsh
echo.
echo [���˳�] ����������ֶ�ͣ��, ������ı���������
pause
