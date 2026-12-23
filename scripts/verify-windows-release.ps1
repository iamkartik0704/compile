param(
    [Parameter(Mandatory)][string]$Installer,
    [Parameter(Mandatory)][string]$ChecksumFile
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false

$package = Get-Item -LiteralPath $Installer
if ($package.PSIsContainer -or $package.Name -cnotmatch '^compile-setup-[0-9]+\.[0-9]+\.[0-9]+\.exe$') {
    throw 'Select a Compile Windows release installer.'
}

$defender = Get-MpComputerStatus
if (!$defender.AntivirusEnabled -or !$defender.RealTimeProtectionEnabled -or
    $defender.AntivirusSignatureAge -gt 2) {
    throw 'Verify the installer on a Windows machine with active, up-to-date Defender protection.'
}

$pattern = '^([0-9a-fA-F]{64})  ' + [regex]::Escape($package.Name) + '$'
$checksum = @(Get-Content -LiteralPath $ChecksumFile | Where-Object { $_ -cmatch $pattern })
if ($checksum.Count -ne 1) { throw 'Expected one SHA-256 entry for this exact installer filename.' }
$expected = [regex]::Match($checksum[0], $pattern).Groups[1].Value

$scanner = Join-Path $env:ProgramFiles 'Windows Defender/MpCmdRun.exe'
$currentScanner = Join-Path $env:ProgramData 'Microsoft/Windows Defender/Platform/CurrentVersion/MpCmdRun.exe'
if (Test-Path -LiteralPath $currentScanner -PathType Leaf) { $scanner = $currentScanner }
if (!(Test-Path -LiteralPath $scanner -PathType Leaf)) {
    throw 'The Microsoft Defender command-line scanner is unavailable.'
}

& $scanner -Scan -ScanType 3 -File $package.FullName
if ($LASTEXITCODE -ne 0 -or !(Test-Path -LiteralPath $package.FullName -PathType Leaf)) {
    throw 'Defender could not clear the installer. Keep the release unpublished.'
}

$detections = @(Get-MpThreatDetection | Where-Object {
    $_.Resources -match [regex]::Escape($package.FullName)
})
if ($detections.Count -gt 0) {
    throw 'Defender recorded a detection for this installer. Keep the release unpublished.'
}

$verified = (Get-FileHash -LiteralPath $package.FullName -Algorithm SHA256).Hash
if ($verified -ne $expected) { throw 'Installer SHA-256 does not match the release manifest.' }
Write-Output "Defender scan and SHA-256 verification passed for $($package.Name)."
