@echo off
chcp 936 >nul
cd /d "%~dp0"
title Qoder �Ž�ǰ̨���� - �رձ����ڼ�ֹͣ
set "CFG=config.json"
if not exist "%CFG%" set "CFG=config.example.json"
echo ================================================
echo  Qoder �Ž�  adapter=qoder
echo  ����: %CFG%
echo  ����ǰ̨ģʽ, ��������ֱ�ӿ���������־
echo  ������������� 4-install-autostart.bat ע�Ὺ������
echo ================================================
echo.
BridgeGo.exe --config "%CFG%" --adapter qoder
echo.
echo [���˳�] ����������ֶ�ͣ��, ������ı���������
pause
