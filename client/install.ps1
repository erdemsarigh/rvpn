#Requires -RunAsAdministrator
# Geçit client kurulumu: resmî wintun.dll'i indirir, hash'ini doğrular, servisi kurar.
param([Parameter(Mandatory = $true)][string]$Config)
$ErrorActionPreference = 'Stop'
$here = Split-Path -Parent $MyInvocation.MyCommand.Path
$exe = Join-Path $here 'gecit-client.exe'
$dll = Join-Path $here 'wintun.dll'
if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64') { throw 'Bu paket yalnızca 64 bit Intel/AMD Windows içindir.' }

if (-not (Test-Path $dll)) {
    Write-Host 'Wintun sürücüsü indiriliyor (wintun.net)...'
    [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    $tmp = Join-Path ([IO.Path]::GetTempPath()) ([Guid]::NewGuid().ToString())
    New-Item -ItemType Directory $tmp | Out-Null
    try {
        $zip = Join-Path $tmp 'wintun.zip'
        Invoke-WebRequest -UseBasicParsing 'https://www.wintun.net/builds/wintun-0.14.1.zip' -OutFile $zip
        $want = '07C256185D6EE3652E09FA55C0B673E2624B565E02C4B9091C79CA7D2F24EF51'
        if ((Get-FileHash $zip -Algorithm SHA256).Hash -ne $want) { throw 'Wintun hash doğrulaması başarısız; kurulum durduruldu.' }
        Expand-Archive $zip $tmp
        Copy-Item (Join-Path $tmp 'wintun\bin\amd64\wintun.dll') $dll
    } finally { Remove-Item -Recurse -Force $tmp }
}
& $exe import $Config
if ($LASTEXITCODE -ne 0) { throw 'Ayar yüklenemedi.' }
& $exe install
if ($LASTEXITCODE -ne 0) { throw 'Servis kurulamadı.' }
Start-Sleep 5
$installed = Join-Path $env:ProgramFiles 'Gecit Client\gecit-client.exe'
& $installed status
Write-Host "Komutlar için: & '$installed'"
