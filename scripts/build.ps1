#requires -Version 5.1
<#
.SYNOPSIS
    Builds the walking skeleton: syncs the Python environment and compiles Go binaries into bin/.
.PARAMETER SkipPython
    Skip `uv sync` (useful when only Go sources changed).
.PARAMETER SkipGo
    Skip the Go build (useful when only Python sources changed).
#>
[CmdletBinding()]
param(
    [switch]$SkipPython,
    [switch]$SkipGo
)

$ErrorActionPreference = 'Stop'
$Root = Split-Path -Parent $PSScriptRoot
Set-Location $Root

function Resolve-GoTool {
    $command = Get-Command go -ErrorAction SilentlyContinue
    if ($command) { return $command.Source }
    $candidates = @()
    if ($env:GOROOT) { $candidates += (Join-Path $env:GOROOT 'bin\go.exe') }
    $candidates += @(
        (Join-Path $env:USERPROFILE '.local\go-sdk\go\bin\go.exe'),
        (Join-Path $env:LOCALAPPDATA 'Programs\Go\bin\go.exe'),
        'C:\Program Files\Go\bin\go.exe'
    )
    foreach ($candidate in $candidates) {
        if ($candidate -and (Test-Path $candidate)) { return $candidate }
    }
    throw 'Go toolchain not found. Install Go 1.24+ or set GOROOT.'
}

if (-not $SkipPython) {
    Write-Host '[build] uv sync'
    & uv sync
    if ($LASTEXITCODE -ne 0) { throw "uv sync failed with exit code $LASTEXITCODE" }
}

if (-not $SkipGo) {
    $go = Resolve-GoTool
    Write-Host "[build] go build ($go)"
    New-Item -ItemType Directory -Force -Path (Join-Path $Root 'bin') | Out-Null
    $previousToolchain = $env:GOTOOLCHAIN
    $env:GOTOOLCHAIN = 'local'
    try {
        & $go build -o bin/ ./serving/cmd/... ./control/cmd/...
        if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }
    }
    finally {
        $env:GOTOOLCHAIN = $previousToolchain
    }
}

Write-Host '[build] ok'
