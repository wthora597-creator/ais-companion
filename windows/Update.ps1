param(
    [Parameter(Mandatory)][string]$PackageDirectory,
    [Parameter(Mandatory)][ValidatePattern('^[a-fA-F0-9]{64}$')][string]$SignerSha256,
    [string]$ProgramsDirectory = (Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'Programs')
)
$ErrorActionPreference = 'Stop'
try { Add-Type -AssemblyName System.Security.Cryptography.Pkcs }
catch { Add-Type -AssemblyName System.Security }
$parent = (Resolve-Path -LiteralPath $ProgramsDirectory).Path
$target = Join-Path $parent 'AIS Companion Prototype'
$installed = Get-Item -LiteralPath $target
if (!$installed.PSIsContainer -or ($installed.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
    throw 'The companion installation must be a local directory.'
}
if (!(Test-Path -LiteralPath (Join-Path $target 'AIS Companion.exe') -PathType Leaf) -or
    !(Test-Path -LiteralPath (Join-Path $target 'ais-service.exe') -PathType Leaf)) {
    throw 'The selected directory does not contain a companion installation.'
}
$source = (Resolve-Path -LiteralPath $PackageDirectory).Path
$package = [Security.Cryptography.Pkcs.SignedCms]::new()
$package.Decode([IO.File]::ReadAllBytes((Join-Path $source 'update.p7m')))
if ($package.SignerInfos.Count -ne 1) { throw 'Expected one update signer.' }
$signer = $package.SignerInfos[0]
if (!$signer.Certificate -or $signer.DigestAlgorithm.Value -notin @('2.16.840.1.101.3.4.2.1','2.16.840.1.101.3.4.2.2','2.16.840.1.101.3.4.2.3')) {
    throw 'The update signature requires a certificate and a SHA-2 digest.'
}
$sha = [Security.Cryptography.SHA256]::Create()
try {
    $thumbprint = [BitConverter]::ToString($sha.ComputeHash($signer.Certificate.RawData)).Replace('-', '')
} finally { $sha.Dispose() }
if ($thumbprint -ne $SignerSha256) { throw 'Update signer does not match the trusted SHA-256 pin.' }
$now = Get-Date
if ($now -lt $signer.Certificate.NotBefore -or $now -gt $signer.Certificate.NotAfter) {
    throw 'The trusted update certificate is outside its validity period.'
}
$package.CheckSignature($true)
$manifest = [Text.Encoding]::UTF8.GetString($package.ContentInfo.Content) | ConvertFrom-Json
$versionFile = Join-Path $target 'version.txt'
function Get-InstalledVersion {
    if (Test-Path -LiteralPath $versionFile) {
        return [version](Get-Content -LiteralPath $versionFile -Raw).Trim()
    }
    return [version]'0.1.0'
}
if ($manifest.product -ne 'ais-companion-windows-x64' -or $manifest.protocol -ne 1 -or
    [version]$manifest.version -le (Get-InstalledVersion)) {
    throw 'The update product, protocol or version is incompatible with this installation.'
}
$payload = @('AIS Companion.exe', 'ais-service.exe', 'Uninstall.ps1', 'Update.ps1', 'LICENSE-upstream.txt')
if (@($manifest.files.PSObject.Properties.Name).Count -ne $payload.Count) {
    throw 'Unexpected update payload.'
}

$suffix = [Guid]::NewGuid().ToString('N')
$stage = Join-Path $parent ('AIS Companion Stage ' + $suffix)
$prior = Join-Path $parent ('AIS Companion Rollback ' + $suffix)
New-Item -ItemType Directory -Path $stage | Out-Null
$commit = [Threading.Mutex]::new($false, 'Local\AisCompanionUpdate')
$ownsCommit = $false
try {
    foreach ($name in $payload) {
        $hash = $manifest.files.$name
        if ($hash -notmatch '^[a-fA-F0-9]{64}$') { throw "Missing signed hash for $name" }
        $file = Join-Path $stage $name
        Copy-Item -LiteralPath (Join-Path $source $name) -Destination $file
        if ((Get-FileHash -LiteralPath $file).Hash -ne $hash) { throw "Update payload mismatch for $name" }
    }
    Set-Content -LiteralPath (Join-Path $stage 'version.txt') -Value $manifest.version -Encoding ascii
    try { $ownsCommit = $commit.WaitOne(0) }
    catch [Threading.AbandonedMutexException] { $ownsCommit = $true }
    if (!$ownsCommit) { throw 'Another companion update is in progress.' }
    if ([version]$manifest.version -le (Get-InstalledVersion)) {
        throw 'The installed version changed while preparing the update.'
    }
    $running = Get-Process 'AIS Companion','ais-service' -ErrorAction SilentlyContinue | Where-Object {
        $_.Path -and (Split-Path -Parent $_.Path) -eq $target
    }
    if ($running) { throw 'Close the companion and its worker before updating.' }
    if ((Resolve-Path -LiteralPath $target).Path -ne $target -or
        (Resolve-Path -LiteralPath $stage).Path -ne $stage -or
        (Test-Path -LiteralPath $prior)) {
        throw 'The installation or staging path changed.'
    }
    Move-Item -LiteralPath $target -Destination $prior
    try {
        Move-Item -LiteralPath $stage -Destination $target
    } catch {
        Move-Item -LiteralPath $prior -Destination $target
        throw
    }
} finally {
    if ($ownsCommit) { $commit.ReleaseMutex() }
    $commit.Dispose()
    if (Test-Path -LiteralPath $stage) {
        foreach ($name in $payload + 'version.txt') {
            $file = Join-Path $stage $name
            if (Test-Path -LiteralPath $file -PathType Leaf) { Remove-Item -LiteralPath $file }
        }
        if (!(Get-ChildItem -LiteralPath $stage -Force)) { Remove-Item -LiteralPath $stage }
    }
}
[pscustomobject]@{Version=$manifest.version; PreviousInstallPath=$prior}
