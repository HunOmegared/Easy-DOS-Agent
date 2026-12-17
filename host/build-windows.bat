@echo off
rem Builds edahost.exe (console program, needed for MCP over stdin/stdout)
set GOOS=windows
set GOARCH=amd64
go build -trimpath -ldflags "-s -w" -o edahost.exe .
if errorlevel 1 goto end
echo edahost.exe built.
:end
