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
$parent = (Resolve-Path -LiteralPath $ProgramsDirectory).Path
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
    [IO.File]::WriteAllText($tmp, ($obj | ConvertTo-Json -Compress), [Text.UTF8Encoding]::new($false))
    Move-Item -LiteralPath $tmp -Destination $journalPath -Force
}

function Recover-InterruptedUpdate {
    if (!(Test-Path -LiteralPath $journalPath -PathType Leaf)) { return }
    try {
        $j = Get-Content -LiteralPath $journalPath -Raw | ConvertFrom-Json
        if ($j.phase -in @('swapping', 'verifying') -and
            !(Test-Path -LiteralPath $target) -and
            $j.prior -and (Test-Path -LiteralPath $j.prior -PathType Container)) {
            Move-Item -LiteralPath $j.prior -Destination $target
        }
        if ($j.stage -and (Test-Path -LiteralPath $j.stage -PathType Container) -and
            (Split-Path -Leaf $j.stage) -like 'AIS Companion Stage *') {
            Remove-Item -LiteralPath $j.stage -Recurse -Force -ErrorAction SilentlyContinue
        }
    } finally {
        Remove-Item -LiteralPath $journalPath -Force -ErrorAction SilentlyContinue
    }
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
    $thumbprint = [BitConverter]::ToString($sha.ComputeHash($signer.Certificate.RawData)).Replace('-', '').ToUpperInvariant()
} finally { $sha.Dispose() }
if ($thumbprint -notin $trustedPins) { throw 'Update signer does not match the trusted SHA-256 pin.' }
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
$restartApp = $false
$restartService = $false
$reopened = $false
$installedVersion = $null

function Get-InstallProcesses {
    Get-Process 'AIS Companion','ais-service' -ErrorAction SilentlyContinue | Where-Object {
        $_.Path -and $_.Path -in @((Join-Path $target 'AIS Companion.exe'), (Join-Path $target 'ais-service.exe'))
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
    Test-StagedWorker
    $running = @(Get-InstallProcesses)
    $window = @($running | Where-Object ProcessName -eq 'AIS Companion')
    $hadWorker = [bool]($running | Where-Object ProcessName -eq 'ais-service')
    if ($window.Count -gt 0) {
        $restartApp = $true
        try {
            $sig = [Threading.EventWaitHandle]::OpenExisting('Local\AisCompanionShutdown')
            try { $null = $sig.Set() } finally { $sig.Dispose() }
        } catch {}
        foreach ($process in $window) { $null = $process.CloseMainWindow() }
    }
    $clock = [Diagnostics.Stopwatch]::StartNew()
    while ((Get-InstallProcesses) -and $clock.Elapsed.TotalSeconds -lt 10) { Start-Sleep -Milliseconds 150 }
    if (Get-InstallProcesses) { throw 'Close the companion and its worker before updating.' }
    $restartService = $restartApp -and $hadWorker
    if ((Resolve-Path -LiteralPath $target).Path -ne $target -or
        (Resolve-Path -LiteralPath $stage).Path -ne $stage -or
        (Test-Path -LiteralPath $prior)) {
        throw 'The installation or staging path changed.'
    }
    Set-OutsideWorkingDirectory
    Write-UpdateJournal 'swapping' $stage $prior $manifest.version
    Move-Item -LiteralPath $target -Destination $prior
    $promoted = $false
    try {
        if (Test-Path -LiteralPath $target) { throw 'The installation path became occupied during the update.' }
        Move-Item -LiteralPath $stage -Destination $target
        $promoted = $true
        Write-UpdateJournal 'verifying' $stage $prior $manifest.version
        foreach ($name in $payload) {
            if ((Get-FileHash -LiteralPath (Join-Path $target $name)).Hash -ne $manifest.files.$name) {
                throw "Installed update verification failed for $name."
            }
        }
        if ((Get-InstalledVersion) -ne [version]$manifest.version) { throw 'Installed update version verification failed.' }
        $installedVersion = $manifest.version
        Write-UpdateJournal 'committed' $stage $prior $manifest.version
        Remove-Item -LiteralPath $journalPath -Force -ErrorAction SilentlyContinue
        if ($CleanupRollback -and (Test-Path -LiteralPath $prior)) {
            Remove-Item -LiteralPath $prior -Recurse -Force -ErrorAction SilentlyContinue
        }
    } catch {
        if ($promoted) { Move-Item -LiteralPath $target -Destination $stage }
        if (Test-Path -LiteralPath $target) { throw "Update could not restore the installation. Previous version remains at $prior." }
        Move-Item -LiteralPath $prior -Destination $target
        Remove-Item -LiteralPath $journalPath -Force -ErrorAction SilentlyContinue
        throw
    }
} finally {
    try {
        if (Test-Path -LiteralPath $stage) {
            foreach ($name in $payload + 'version.txt') {
                $file = Join-Path $stage $name
                if (Test-Path -LiteralPath $file -PathType Leaf) { Remove-Item -LiteralPath $file -Force }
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
