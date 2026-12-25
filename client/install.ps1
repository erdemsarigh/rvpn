#Requires -RunAsAdministrator
# Geçit client'ı arayüz olmadan kurar. Wintun'u indirip doğrulama işini gecit-client yapar.
param([Parameter(Mandatory = $true)][string]$Config)
$ErrorActionPreference = 'Stop'
if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64') { throw 'Bu paket yalnızca 64 bit Intel/AMD Windows içindir.' }
$exe = Join-Path (Split-Path -Parent $MyInvocation.MyCommand.Path) 'gecit-client.exe'
& $exe import $Config
if ($LASTEXITCODE -ne 0) { throw 'Ayar yüklenemedi.' }
& $exe install
if ($LASTEXITCODE -ne 0) { throw 'Servis kurulamadı.' }
Start-Sleep 5
$installed = Join-Path $env:ProgramFiles 'Gecit Client\gecit-client.exe'
& $installed status
Write-Host "Komutlar için: & '$installed'"
