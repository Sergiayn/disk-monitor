[CmdletBinding()]
param(
    [string]$Version = "0.1.0-stage1",
    [switch]$RebuildImage
)

$ErrorActionPreference = "Stop"

$projectRoot = Split-Path -Parent $MyInvocation.MyCommand.Path
Push-Location $projectRoot
try {
    New-Item -ItemType Directory -Force -Path (Join-Path $projectRoot "dist") | Out-Null

    $env:APP_VERSION = $Version

    if ($RebuildImage) {
        Write-Host "[1/2] Building Docker builder image..." -ForegroundColor Cyan
        docker compose build builder
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    } else {
        $imageExists = docker images -q disk-monitor-builder:latest
        if (-not $imageExists) {
            Write-Host "[1/2] Builder image not found; building Docker image..." -ForegroundColor Cyan
            docker compose build builder
            if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
        }
    }

    Write-Host "[2/2] Cross-compiling windows/amd64 inside Docker (version: $Version)..." -ForegroundColor Cyan
    docker compose run --rm builder
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    $exePath = Join-Path $projectRoot "dist\disk-monitor.exe"
    if (-not (Test-Path $exePath)) {
        throw "Build finished, but $exePath was not found."
    }

    $fileInfo = Get-Item $exePath
    Write-Host "Build succeeded: $($fileInfo.FullName) ($([Math]::Round($fileInfo.Length / 1MB, 2)) MB)" -ForegroundColor Green
}
finally {
    Pop-Location
}
