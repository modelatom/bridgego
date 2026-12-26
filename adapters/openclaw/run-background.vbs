' run-background.vbs - start openclaw bridge with NO console window, auto-restart.
' Runs BridgeGo.exe --config config.json --adapter openclaw in OpenClaw folder.
Option Explicit
Dim fso, sh, dir, cmdline
Set fso = CreateObject("Scripting.FileSystemObject")
Set sh  = CreateObject("WScript.Shell")
dir = fso.GetParentFolderName(WScript.ScriptFullName)
sh.CurrentDirectory = dir
cmdline = """" & dir & "\BridgeGo.exe"" --config config.json --adapter openclaw"
Do
    sh.Run cmdline, 0, True
    WScript.Sleep 10000
Loop
