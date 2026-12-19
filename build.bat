@echo off
rem Compila RTS Launcher. Uso: build.bat 1.0.0
set V=%1
if "%V%"=="" set V=1.0.0
set GOOS=windows
set GOARCH=amd64
set CGO_ENABLED=0
go build -trimpath -ldflags "-H=windowsgui -X main.appVersion=%V%" -o "RTS Launcher.exe" .
