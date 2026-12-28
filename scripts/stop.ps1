#requires -Version 5.1
<#
.SYNOPSIS
    Stops every service started by dev.ps1.
#>
[CmdletBinding()]
param()

& (Join-Path $PSScriptRoot 'dev.ps1') -Action stop
