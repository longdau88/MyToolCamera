@echo off
chcp 65001 >nul
title Build MyToolCamera.exe (Go)
set CGO_ENABLED=0
set GOOS=windows
set GOARCH=amd64
if not exist "%~dp0dist" mkdir "%~dp0dist"
echo Dang bien dich MyToolCamera.exe (Go + embed Web UI)...
go build -trimpath -ldflags="-s -w" -o "%~dp0dist\MyToolCamera.exe" "%~dp0."
if errorlevel 1 (
  echo [LOI] Bien dich that bai!
  pause
  exit /b 1
)
echo Hoan tat! Tep portable tai: %~dp0dist\MyToolCamera.exe
