# Disposable Chrome profile for the tc35 pilot. No system DNS or trust changes.
[CmdletBinding()]
param([switch]$CheckOnly)
$ErrorActionPreference = 'Stop'
$lan = '192.168.1.35'
$config = ssh -G tc35 2>$null
if ($LASTEXITCODE -ne 0 -or $config -notcontains "hostname $lan" -or $config -notcontains 'user czy') {
    throw 'Expected tc35 to resolve to the approved SSH user and LAN address.'
}
$probe = @'
set -euo pipefail
openssl s_client -connect 192.168.1.35:1180 -servername 192.168.1.35 </dev/null 2>/dev/null |
  openssl x509 -pubkey -noout | openssl pkey -pubin -outform DER |
  openssl dgst -sha256 -binary | openssl base64 -A
echo
openssl s_client -showcerts -connect 192.168.1.35:1180 -servername m112-roam.local </dev/null 2>/dev/null |
  awk '/BEGIN CERTIFICATE/{buf=""; in_cert=1} in_cert{buf=buf $0 "\n"} /END CERTIFICATE/{last=buf; in_cert=0} END{printf "%s", last}' |
  openssl x509 -pubkey -noout | openssl pkey -pubin -outform DER |
  openssl dgst -sha256 -binary | openssl base64 -A
echo
'@
$pins = $probe.Replace("`r", '') | ssh -o BatchMode=yes -o StrictHostKeyChecking=yes tc35 "sed 's/\r$//' | bash -se"
if ($LASTEXITCODE -ne 0 -or $pins.Count -ne 2 -or $pins[0] -ceq $pins[1] -or
    ($pins -notmatch '^[a-zA-Z0-9+/]{43}=$')) {
    throw 'Cannot verify both 1180 endpoints. Check the SSH host key and Vi Roam routing.'
}
$chrome = @("$env:ProgramFiles\Google\Chrome\Application\chrome.exe",
    "${env:ProgramFiles(x86)}\Google\Chrome\Application\chrome.exe",
    "$env:LOCALAPPDATA\Google\Chrome\Application\chrome.exe") |
    Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
if (!$chrome) { throw 'Google Chrome is required.' }
if ($CheckOnly) { Write-Output 'Chrome and both tc35 TLS endpoints are ready.'; return }
$profile = Join-Path ([IO.Path]::GetTempPath()) ("vi-roam-" + [guid]::NewGuid().ToString('N'))
$created = New-Item -ItemType Directory -Path $profile
try {
    $arguments = @(
        "--user-data-dir=`"$profile`"", '--no-first-run', '--no-default-browser-check',
        "--ignore-certificate-errors-spki-list=$($pins -join ',')",
        "https://${lan}:1180/#/app/app-drawer/com.ictrek.vi-roam/workspace"
    )
    Start-Process -FilePath $chrome -ArgumentList $arguments -Wait
} finally {
    if ($created.FullName -eq [IO.Path]::GetFullPath($profile) -and
        (Resolve-Path -LiteralPath $profile).Path -eq $created.FullName -and
        !(Get-Item -LiteralPath $profile).LinkType) {
        Remove-Item -LiteralPath $created.FullName -Recurse -Force
    }
}
