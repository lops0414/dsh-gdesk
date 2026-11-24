# Build dsh-vdesktop-go: one static Go sidecar plus the E2E test GUI.
# Usage: powershell -NoProfile -ExecutionPolicy Bypass -File scripts/build.ps1
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
Push-Location $root
try {
    $env:CGO_ENABLED = '0'
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    # Build identity: /vdesk/version and the X-Build* headers let the panel tell
    # a stale sidecar (old binary on a lower port) from the one this build
    # produced. -X only injects string values, hence the string timestamps.
    $commit = (git rev-parse --short HEAD 2>$null | Out-String).Trim()
    if (-not $commit) { $commit = 'dev' }
    if ((git status --porcelain 2>$null | Out-String).Trim()) { $commit = "$($commit)-dirty" }
    $buildTime = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
    $builtAt = [DateTime]::UtcNow.ToString('yyyy-MM-ddTHH:mm:ssZ')
    $ld = "-s -w -X dsh-vdesktop-go/internal/buildinfo.Commit=$commit " +
          "-X dsh-vdesktop-go/internal/buildinfo.BuildTime=$buildTime " +
          "-X dsh-vdesktop-go/internal/buildinfo.BuiltAt=$builtAt"
    New-Item -ItemType Directory -Force plugin\bin, build | Out-Null
    go build -trimpath -ldflags $ld -o plugin\bin\dshv-desktop.exe .\cmd\dshv-desktop
    go build -trimpath -ldflags '-s -w' -o build\dshv-testgui.exe .\cmd\dshv-testgui
    Write-Host "built: plugin\bin\dshv-desktop.exe ($commit @ $builtAt)"
    Write-Host "built: build\dshv-testgui.exe"
} finally {
    Pop-Location
}
