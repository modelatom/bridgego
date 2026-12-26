import io
p = "upgrade_admin2.cmd"
s = io.open(p, encoding="utf-8").read()
i = s.find('if exist "%~dp0logs"')
if i > 0:
    s = s[:i] + 'powershell -NoProfile -Command "Get-ChildItem \'%~dp0logs\\*.log\' | Sort-Object LastWriteTime -Descending | Select-Object -First 1 | ForEach-Object { $_.Name; Get-Content $_.FullName -Tail 3 }"\r\necho DONE. If size is still 8200192, reboot then run this script again.\r\npause\r\n'
io.open(p, "w", encoding="ascii", newline="").write(s)
print("script simplified, ascii-only")
