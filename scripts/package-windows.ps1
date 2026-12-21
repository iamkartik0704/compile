param([switch]$BinaryOnly)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
Set-Location -LiteralPath (Join-Path $PSScriptRoot '..')

$version = (Get-Content package.json -Raw | ConvertFrom-Json).version
if ($version -cnotmatch '^\d+\.\d+\.\d+$') { throw 'Expected a stable version in package.json.' }
if ((go env GOOS) -ne 'windows' -or (go env GOARCH) -ne 'amd64') { throw 'Use a Windows x64 Go toolchain.' }

$bin = (New-Item -ItemType Directory -Force build/bin).FullName
$metadata = Get-Content build/windows/info.json -Raw | ConvertFrom-Json
$metadata.fixed.file_version = "$version.0"
$metadata.fixed.product_version = "$version.0"
$metadata.info.'0409'.ProductVersion = $version
$metadataPath = Join-Path $bin 'windows-info.json'
[IO.File]::WriteAllText($metadataPath, ($metadata | ConvertTo-Json -Depth 8), [Text.UTF8Encoding]::new($false))

$wailsMod = (go list -m -f '{{.Version}}' github.com/wailsapp/wails/v3)
$wailsBuildInfo = go version -m (Get-Command wails3).Source
if (-not ($wailsBuildInfo -match "^\s+mod\s+github\.com/wailsapp/wails/v3\s+$([regex]::Escape($wailsMod))\s")) {
    throw "Install Wails CLI $wailsMod before building."
}
wails3 generate syso -arch amd64 -icon build/icon.ico -manifest build/windows/wails.exe.manifest -info $metadataPath -out wails_windows_amd64.syso
go build -trimpath -ldflags "-s -w -H=windowsgui -X compile-sidecar/internal/dist.AppVersion=$version" -o "$bin/compile.exe" .
if ($BinaryOnly) { return }

$out = (New-Item -ItemType Directory -Force output/windows).FullName
$nsis = Get-Command makensis.exe -ErrorAction SilentlyContinue
$makensis = if ($nsis) { $nsis.Source } else { Join-Path ${env:ProgramFiles(x86)} 'NSIS/makensis.exe' }
$pfx = $env:COMPILE_WINDOWS_PFX_BASE64
if ($env:COMPILE_REQUIRE_WINDOWS_SIGNING -eq '1' -and (!$pfx -or !$env:COMPILE_WINDOWS_PFX_PASSWORD)) {
    throw 'The Windows signing certificate and password are required for a release.'
}

try {
    if ($pfx) {
        $sdk = Join-Path ${env:ProgramFiles(x86)} 'Windows Kits/10/bin'
        $signtool = Get-ChildItem -LiteralPath $sdk -Directory |
            Sort-Object { [version]$_.Name } -Descending |
            ForEach-Object { Join-Path $_.FullName 'x64/signtool.exe' } |
            Where-Object { Test-Path -LiteralPath $_ } |
            Select-Object -First 1
        if (!$signtool) { throw 'Windows SDK SignTool is required for Windows signing.' }
        $securePassword = ConvertTo-SecureString -AsPlainText -Force $env:COMPILE_WINDOWS_PFX_PASSWORD
        $pfxPath = [IO.Path]::GetTempFileName()
        [IO.File]::WriteAllBytes($pfxPath, [Convert]::FromBase64String($pfx))
        $certificate = Import-PfxCertificate -FilePath $pfxPath -Password $securePassword -CertStoreLocation Cert:\CurrentUser\My |
            Where-Object HasPrivateKey | Select-Object -First 1
        if (!$certificate) { throw 'The PFX did not contain a signing identity.' }
        & $signtool sign /sha1 $certificate.Thumbprint /fd SHA256 /tr 'http://timestamp.digicert.com' /td SHA256 "$bin/compile.exe"
        & $signtool verify /pa "$bin/compile.exe"
    }
    & $makensis /INPUTCHARSET UTF8 "/DAPP_VERSION=$version" build/windows/installer.nsi
    $installer = Join-Path $bin "compile-setup-$version.exe"
    if ($certificate) {
        & $signtool sign /sha1 $certificate.Thumbprint /fd SHA256 /tr 'http://timestamp.digicert.com' /td SHA256 $installer
        & $signtool verify /pa $installer
    }
    Copy-Item -LiteralPath $installer -Destination $out
}
finally {
    if ($certificate) { Remove-Item -LiteralPath "Cert:\CurrentUser\My\$($certificate.Thumbprint)" }
    if ($pfxPath) { Remove-Item -LiteralPath $pfxPath -Force }
}
