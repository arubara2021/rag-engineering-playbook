#requires -Version 5.1
<#
.SYNOPSIS
    End-to-end smoke test against a running skeleton (implemented in Python for
    reliable JSON handling; see scripts/smoke.py for the checks).
.EXAMPLE
    .\scripts\smoke.ps1
    .\scripts\smoke.ps1 -SkipGates
#>
[CmdletBinding()]
param(
    [string]$GatewayUrl = 'http://127.0.0.1:8080',
    [string]$IngestionUrl = 'http://127.0.0.1:8084',
    [string]$ControlUrl = 'http://127.0.0.1:8083',
    [string]$GoldenDir = 'eval/golden',
    [switch]$SkipGates
)

$ErrorActionPreference = 'Stop'
$Root = Split-Path -Parent $PSScriptRoot
Set-Location $Root

$arguments = @(
    'run', 'python', 'scripts/smoke.py',
    '--gateway-url', $GatewayUrl,
    '--ingestion-url', $IngestionUrl,
    '--control-url', $ControlUrl,
    '--golden-dir', $GoldenDir
)
if ($SkipGates) { $arguments += '--skip-gates' }

& uv @arguments
exit $LASTEXITCODE
