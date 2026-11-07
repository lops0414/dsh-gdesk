# Build dsh-vdesktop-go: one static Go sidecar plus the E2E test GUI.
# Usage: powershell -NoProfile -ExecutionPolicy Bypass -File scripts/build.ps1
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
Push-Location $root
try {
    $env:CGO_ENABLED = '0'
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    New-Item -ItemType Directory -Force plugin\bin, build | Out-Null
    go build -trimpath -ldflags '-s -w' -o plugin\bin\dshv-desktop.exe .\cmd\dshv-desktop
    go build -trimpath -ldflags '-s -w' -o build\dshv-testgui.exe .\cmd\dshv-testgui
    Write-Host "built: plugin\bin\dshv-desktop.exe"
    Write-Host "built: build\dshv-testgui.exe"
} finally {
    Pop-Location
}