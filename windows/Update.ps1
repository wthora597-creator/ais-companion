param(
    [Parameter(Mandatory)][string]$PackageDirectory,
    [Parameter(Mandatory)][string]$SignerSha256,
    [string]$ProgramsDirectory = (Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'Programs'),
    [switch]$CleanupRollback
)
$ErrorActionPreference = 'Stop'
try { Add-Type -AssemblyName System.Security.Cryptography.Pkcs }
catch { Add-Type -AssemblyName System.Security }
$trustedPins = @($SignerSha256 -split ',' | ForEach-Object { $_.Trim().ToUpperInvariant() } | Where-Object { $_ -ne '' })
if ($trustedPins.Count -eq 0) { throw 'At least one trusted SHA-256 signer pin is required.' }
foreach ($pinEntry in $trustedPins) {
    if ($pinEntry -notmatch '^[A-F0-9]{64}$') {
        throw 'Each trusted signer pin must be a 64-character SHA-256 hex digest.'
    }
}
if (-not ('AisUpdateNative' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Text;
public static class AisUpdateNative {
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern uint GetLongPathName(string shortPath, StringBuilder longPath, uint buffer);
    public static string NormalizeLongPath(string path) {
        string full = System.IO.Path.GetFullPath(path);
        var sb = new StringBuilder(Math.Max(260, full.Length + 64));
        uint len = GetLongPathName(full, sb, (uint)sb.Capacity);
        if (len > sb.Capacity) {
            sb = new StringBuilder((int)len + 1);
            len = GetLongPathName(full, sb, (uint)sb.Capacity);
        }
        string resolved = (len > 0 && len < sb.Capacity) ? sb.ToString() : full;
        string root = System.IO.Path.GetPathRoot(resolved);
        if (!string.Equals(resolved, root, StringComparison.OrdinalIgnoreCase)) {
            resolved = resolved.TrimEnd('\\', '/');
        }
        return resolved;
    }
}
'@
}
function Get-ScopedShutdownEventName([string]$dir) {
    $norm = [AisUpdateNative]::NormalizeLongPath($dir).ToUpperInvariant()
    $sha = [Security.Cryptography.SHA256]::Create()
    try {
        $bytes = $sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($norm))
        return 'Local\AisCompanionShutdown_' + ([BitConverter]::ToString($bytes, 0, 8).Replace('-', '').ToLowerInvariant())
    } finally { $sha.Dispose() }
}
$parent = [AisUpdateNative]::NormalizeLongPath((Resolve-Path -LiteralPath $ProgramsDirectory).Path)
$parentItem = Get-Item -LiteralPath $parent -Force
if (!$parentItem.PSIsContainer -or ($parentItem.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
    throw 'The companion programs directory must be a local directory.'
}
$target = Join-Path $parent 'AIS Companion Prototype'
$journalPath = Join-Path $parent 'AIS Companion Update Journal.json'

function Write-UpdateJournal([string]$phase, [string]$stageDir, [string]$priorDir, [string]$targetVersion) {
    $tmp = $journalPath + '.tmp'
    $obj = [ordered]@{
        phase = $phase
        stage = $stageDir
        prior = $priorDir
        target_version = $targetVersion
        updated_utc = [DateTime]::UtcNow.ToString('o')
    }
    $bytes = [Text.Encoding]::UTF8.GetBytes(($obj | ConvertTo-Json -Compress))
    $file = [IO.File]::Create($tmp)
    try {
        $file.Write($bytes, 0, $bytes.Length)
        $file.Flush($true)
    } finally { $file.Dispose() }
    if ([IO.File]::Exists($journalPath)) { [IO.File]::Replace($tmp, $journalPath, [System.Management.Automation.Language.NullString]::Value) }
    else { [IO.File]::Move($tmp, $journalPath) }
}

function Recover-InterruptedUpdate {
    if (!(Test-Path -LiteralPath $journalPath -PathType Leaf)) { return }
    $j = [IO.File]::ReadAllText($journalPath, [Text.Encoding]::UTF8) | ConvertFrom-Json
    if ($j.phase -notin @('swapping', 'verifying', 'rolling_back', 'committed')) {
        throw 'The update journal has an unknown phase.'
    }
    foreach ($entry in @(@{Path=$j.stage; Prefix='AIS Companion Stage '}, @{Path=$j.prior; Prefix='AIS Companion Rollback '})) {
        $entryPath = [IO.Path]::GetFullPath($entry.Path)
        if ($entryPath -ne $entry.Path -or [IO.Path]::GetDirectoryName($entryPath) -ne $parent -or
            !(Split-Path -Leaf $entryPath).StartsWith($entry.Prefix, [StringComparison]::OrdinalIgnoreCase)) {
            throw 'The update journal refers to an invalid recovery path.'
        }
        if (Test-Path -LiteralPath $entryPath) {
            $item = Get-Item -LiteralPath $entryPath -Force
            if (!$item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
                throw 'A recovery path is not a local directory.'
            }
        }
    }
    if ($j.phase -ne 'committed' -and (Test-Path -LiteralPath $j.prior -PathType Container)) {
        Write-UpdateJournal 'rolling_back' $j.stage $j.prior $j.target_version
        if (Test-Path -LiteralPath $target) {
            $item = Get-Item -LiteralPath $target -Force
            if (!$item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
                (Test-Path -LiteralPath $j.stage)) {
                throw 'Update rollback cannot move the unverified installation safely.'
            }
            Move-Item -LiteralPath $target -Destination $j.stage
        }
        Move-Item -LiteralPath $j.prior -Destination $target
    } elseif ($j.phase -eq 'verifying' -or !(Test-Path -LiteralPath $target -PathType Container)) {
        throw 'The interrupted update could not locate the previous installation.'
    }
    if (Test-Path -LiteralPath $j.stage -PathType Container) {
        Remove-Item -LiteralPath $j.stage -Recurse -Force
    }
    Remove-Item -LiteralPath $journalPath -Force
}

$commit = [Threading.Mutex]::new($false, 'Local\AisCompanionUpdate')
$ownsCommit = $false
try {
    try { $ownsCommit = $commit.WaitOne(0) }
    catch [Threading.AbandonedMutexException] { $ownsCommit = $true }
    if (!$ownsCommit) { throw 'Another companion update is in progress.' }
    Recover-InterruptedUpdate
} finally {
    if ($ownsCommit) { $commit.ReleaseMutex(); $ownsCommit = $false }
}

function Assert-LocalDirectory([string]$directory) {
    $item = Get-Item -LiteralPath $directory
    if (!$item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'The companion installation and staging paths must be local directories.'
    }
}
Assert-LocalDirectory $target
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
    $thumbprint = [BitConverter]::ToString($sha.ComputeHash($signer.Certificate.RawData)).Replace('-', '').ToUpperInvariant()
} finally { $sha.Dispose() }
if ($thumbprint -notin $trustedPins) { throw 'Update signer does not match the trusted SHA-256 pin.' }
$now = Get-Date
if ($now -lt $signer.Certificate.NotBefore -or $now -gt $signer.Certificate.NotAfter) {
    throw 'The trusted update certificate is outside its validity period.'
}
$package.CheckSignature($true)
$manifest = [Text.Encoding]::UTF8.GetString($package.ContentInfo.Content) | ConvertFrom-Json
function Compare-SemVer([string]$left, [string]$right) {
    $pattern = '^[vV]?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$'
    $a = [regex]::Match($left.Trim(), $pattern)
    $b = [regex]::Match($right.Trim(), $pattern)
    if (!$a.Success -or !$b.Success) { throw 'Invalid SemVer version.' }
    $aPre = $a.Groups[4].Value
    $bPre = $b.Groups[4].Value
    foreach ($pre in @($aPre, $bPre)) {
        if ($pre.Split('.') -match '^0[0-9]+$') { throw 'Invalid SemVer prerelease identifier.' }
    }
    for ($i = 1; $i -le 3; $i++) {
        $x = $a.Groups[$i].Value
        $y = $b.Groups[$i].Value
        if ($x.Length -ne $y.Length) { return $x.Length.CompareTo($y.Length) }
        if ($x -cne $y) { return [string]::CompareOrdinal($x, $y) }
    }
    if ($aPre -ceq $bPre) { return 0 }
    if (!$aPre) { return 1 }
    if (!$bPre) { return -1 }
    $aParts = $aPre.Split('.')
    $bParts = $bPre.Split('.')
    for ($i = 0; $i -lt [Math]::Min($aParts.Length, $bParts.Length); $i++) {
        $x, $y = $aParts[$i], $bParts[$i]
        if ($x -ceq $y) { continue }
        $xNumeric = $x -match '^[0-9]+$'
        $yNumeric = $y -match '^[0-9]+$'
        if ($xNumeric -ne $yNumeric) { if ($xNumeric) { return -1 } else { return 1 } }
        if ($xNumeric -and $x.Length -ne $y.Length) { return $x.Length.CompareTo($y.Length) }
        return [string]::CompareOrdinal($x, $y)
    }
    return $aParts.Length.CompareTo($bParts.Length)
}

$versionFile = Join-Path $target 'version.txt'
function Get-InstalledVersion {
    if (Test-Path -LiteralPath $versionFile) {
        $version = [IO.File]::ReadAllText($versionFile).Trim()
        if (!$version) { throw 'The installed version file is empty.' }
        return $version
    }
    return '0.1.0'
}
if ($manifest.product -ne 'ais-companion-windows-x64' -or $manifest.protocol -ne 1 -or
    (Compare-SemVer $manifest.version (Get-InstalledVersion)) -le 0) {
    throw 'The update product, protocol or version is incompatible with this installation.'
}
$payload = @('AIS Companion.exe', 'ais-service.exe', 'Uninstall.ps1', 'Update.ps1', 'LICENSE-upstream.txt')
$extensionFiles = @(
    'extensions/firefox/manifest.json',
    'extensions/firefox/background.js',
    'extensions/firefox/popup.html',
    'extensions/firefox/popup.js',
    'extensions/firefox/icons/icon.svg',
    'extensions/firefox/ais-companion-keepalive.xpi',
    'extensions/firefox/安装说明.txt',
    'extensions/chrome-edge/background.js',
    'extensions/chrome-edge/popup.html',
    'extensions/chrome-edge/popup.js',
    'extensions/chrome-edge/安装说明.txt',
    'extensions/chrome-edge/manifest.json',
    'extensions/chrome-edge/icons/icon16.png',
    'extensions/chrome-edge/icons/icon32.png',
    'extensions/chrome-edge/icons/icon48.png',
    'extensions/chrome-edge/icons/icon128.png'
)
$extensionDirs = @('extensions/firefox/icons', 'extensions/chrome-edge/icons', 'extensions/firefox', 'extensions/chrome-edge', 'extensions')
$payload += $extensionFiles
if (@($manifest.files.PSObject.Properties.Name).Count -ne $payload.Count) {
    throw 'Unexpected update payload.'
}

$suffix = [Guid]::NewGuid().ToString('N')
$stage = Join-Path $parent ('AIS Companion Stage ' + $suffix)
$prior = Join-Path $parent ('AIS Companion Rollback ' + $suffix)
New-Item -ItemType Directory -Path $stage | Out-Null
$restartApp = $false
$restartService = $false
$reopened = $false
$installedVersion = $null

function Get-InstallProcesses {
    $expectedApp = [AisUpdateNative]::NormalizeLongPath((Join-Path $target 'AIS Companion.exe'))
    $expectedWorker = [AisUpdateNative]::NormalizeLongPath((Join-Path $target 'ais-service.exe'))
    Get-Process 'AIS Companion','ais-service' -ErrorAction SilentlyContinue | Where-Object {
        if (!$_.Path) { return $false }
        $procPath = [AisUpdateNative]::NormalizeLongPath($_.Path)
        $procPath.Equals($expectedApp, [StringComparison]::OrdinalIgnoreCase) -or
            $procPath.Equals($expectedWorker, [StringComparison]::OrdinalIgnoreCase)
    }
}

function Set-OutsideWorkingDirectory {
    if ((Get-Location).Provider.Name -eq 'FileSystem' -and
        ((Get-Location).Path -eq $target -or (Get-Location).Path.StartsWith("$target\", [StringComparison]::OrdinalIgnoreCase))) {
        Set-Location -LiteralPath $parent
    }
    if ([Environment]::CurrentDirectory -eq $target -or
        [Environment]::CurrentDirectory.StartsWith("$target\", [StringComparison]::OrdinalIgnoreCase)) {
        [Environment]::CurrentDirectory = $parent
    }
}

function Test-StagedWorker {
    $process = [Diagnostics.Process]::new()
    $process.StartInfo.FileName = Join-Path $stage 'ais-service.exe'
    $process.StartInfo.WorkingDirectory = $stage
    $process.StartInfo.UseShellExecute = $false
    $process.StartInfo.CreateNoWindow = $true
    $process.StartInfo.RedirectStandardInput = $true
    $process.StartInfo.RedirectStandardOutput = $true
    $process.StartInfo.RedirectStandardError = $true
    $fixtureKey = New-Object byte[] 32
    $random = [Security.Cryptography.RandomNumberGenerator]::Create()
    $started = $false
    try {
        $random.GetBytes($fixtureKey)
        $pairing = [Convert]::ToBase64String($fixtureKey).TrimEnd('=').Replace('+', '-').Replace('/', '_')
        $started = $process.Start()
        if (!$started) { throw 'Could not start the worker.' }
        $process.BeginErrorReadLine()
        $process.StandardInput.WriteLine((@{pairingKey=$pairing;listen='127.0.0.1:0'} | ConvertTo-Json -Compress))
        $process.StandardInput.Flush()
        $ready = $process.StandardOutput.ReadLineAsync()
        if (!$ready.Wait(5000) -or $ready.Result -notmatch '^ready http://127\.0\.0\.1:[1-9][0-9]{0,4}/v1$') {
            throw 'The worker did not announce readiness on an ephemeral loopback port.'
        }
        $process.StandardInput.Close()
        if (!$process.WaitForExit(5000) -or $process.ExitCode -ne 0) { throw 'The staged worker could not shut down normally.' }
    } catch { throw 'Signed update rejected during staged worker preflight. The current installation was preserved.' }
    finally {
        if ($started -and !$process.HasExited) {
            $process.Kill()
            $null = $process.WaitForExit(1000)
        }
        [Array]::Clear($fixtureKey, 0, $fixtureKey.Length)
        $random.Dispose()
        $process.Dispose()
    }
}

try {
    foreach ($name in $payload) {
        $hash = $manifest.files.$name
        if ($hash -notmatch '^[a-fA-F0-9]{64}$') { throw "Missing signed hash for $name" }
        $file = Join-Path $stage $name
        [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($file)) | Out-Null
        Copy-Item -LiteralPath (Join-Path $source $name) -Destination $file
        if ((Get-FileHash -LiteralPath $file).Hash -ne $hash) { throw "Update payload mismatch for $name" }
    }
    Set-Content -LiteralPath (Join-Path $stage 'version.txt') -Value $manifest.version -Encoding ascii
    try { $ownsCommit = $commit.WaitOne(0) }
    catch [Threading.AbandonedMutexException] { $ownsCommit = $true }
    if (!$ownsCommit) { throw 'Another companion update is in progress.' }
    Recover-InterruptedUpdate
    Assert-LocalDirectory $parent
    Assert-LocalDirectory $target
    Assert-LocalDirectory $stage
    if ((Compare-SemVer $manifest.version (Get-InstalledVersion)) -le 0) {
        throw 'The installed version changed while preparing the update.'
    }
    Test-StagedWorker
    $running = @(Get-InstallProcesses)
    $window = @($running | Where-Object ProcessName -eq 'AIS Companion')
    $hadWorker = [bool]($running | Where-Object ProcessName -eq 'ais-service')
    if ($window.Count -gt 0) {
        $restartApp = $true
        $scopedEvent = Get-ScopedShutdownEventName $target
        try {
            $sig = [Threading.EventWaitHandle]::OpenExisting($scopedEvent)
            try { $null = $sig.Set() } finally { $sig.Dispose() }
        } catch {}
        foreach ($process in $window) { $null = $process.CloseMainWindow() }
    } elseif ($hadWorker) {
        # Orphan ais-service.exe belonging solely to this installation directory with no GUI owner.
        foreach ($orphan in @($running | Where-Object ProcessName -eq 'ais-service')) {
            try { Stop-Process -Id $orphan.Id -Force -ErrorAction SilentlyContinue } catch {}
        }
    }
    $clock = [Diagnostics.Stopwatch]::StartNew()
    while ((Get-InstallProcesses) -and $clock.Elapsed.TotalSeconds -lt 10) { Start-Sleep -Milliseconds 150 }
    if (Get-InstallProcesses) { throw 'Close the companion and its worker before updating.' }
    $restartService = $restartApp -and $hadWorker
    Assert-LocalDirectory $parent
    Assert-LocalDirectory $target
    Assert-LocalDirectory $stage
    if ((Resolve-Path -LiteralPath $target).Path -ne $target -or
        (Resolve-Path -LiteralPath $stage).Path -ne $stage -or
        (Test-Path -LiteralPath $prior)) {
        throw 'The installation or staging path changed.'
    }
    Set-OutsideWorkingDirectory
    Write-UpdateJournal 'swapping' $stage $prior $manifest.version
    Move-Item -LiteralPath $target -Destination $prior
    try {
        if (Test-Path -LiteralPath $target) { throw 'The installation path became occupied during the update.' }
        Move-Item -LiteralPath $stage -Destination $target
        Write-UpdateJournal 'verifying' $stage $prior $manifest.version
        foreach ($name in $payload) {
            if ((Get-FileHash -LiteralPath (Join-Path $target $name)).Hash -ne $manifest.files.$name) {
                throw "Installed update verification failed for $name."
            }
        }
        if ((Get-InstalledVersion) -cne $manifest.version) { throw 'Installed update version verification failed.' }
        $installedVersion = $manifest.version
        Write-UpdateJournal 'committed' $stage $prior $manifest.version
        Remove-Item -LiteralPath $journalPath -Force -ErrorAction SilentlyContinue
        if ($CleanupRollback -and (Test-Path -LiteralPath $prior)) {
            Remove-Item -LiteralPath $prior -Recurse -Force -ErrorAction SilentlyContinue
        }
    } catch {
        Recover-InterruptedUpdate
        throw
    }
} finally {
    try {
        if (Test-Path -LiteralPath $stage) {
            foreach ($name in $payload + 'version.txt') {
                $file = Join-Path $stage $name
                if (Test-Path -LiteralPath $file -PathType Leaf) { Remove-Item -LiteralPath $file -Force }
            }
            foreach ($relative in $extensionDirs) {
                $dir = Join-Path $stage $relative
                if ((Test-Path -LiteralPath $dir -PathType Container) -and !(Get-ChildItem -LiteralPath $dir -Force)) { [IO.Directory]::Delete($dir) }
            }
            if (!(Get-ChildItem -LiteralPath $stage -Force)) { [IO.Directory]::Delete($stage) }
        }
    } finally {
        if ($ownsCommit) { $commit.ReleaseMutex() }
        $commit.Dispose()
        $launcher = Join-Path $target 'AIS Companion.exe'
        # Restart the visible app that was open before the update, including after a rollback.
        if ($restartApp -and (Test-Path -LiteralPath $launcher -PathType Leaf)) {
            try {
                if ($restartService) { Start-Process -FilePath $launcher -WorkingDirectory $target -ArgumentList '--resume-service' }
                else { Start-Process -FilePath $launcher -WorkingDirectory $target }
                $reopened = $true
            } catch { Write-Warning 'The companion could not reopen automatically. Open it from Start.' }
        }
    }
}
[pscustomobject]@{Version=$installedVersion; PreviousInstallPath=$prior; RestartedApp=$reopened}
