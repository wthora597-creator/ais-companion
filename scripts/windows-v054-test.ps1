param(
    [string]$CandidateVersion = '0.5.5',
    [string]$BaselineVersion = '0.5.4'
)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Security.Cryptography.Pkcs
Add-Type -AssemblyName System.Security.Cryptography.ProtectedData

$root = Split-Path -Parent $PSScriptRoot
Push-Location -LiteralPath $root
$trial = Join-Path $root ('.work/v054-test-' + [Guid]::NewGuid().ToString('N'))
$programs = Join-Path $trial 'Programs'
$installPath = Join-Path $programs 'AIS Companion Prototype'
$bundle = Join-Path $trial 'bundle'
$payload = @('AIS Companion.exe','ais-service.exe','Uninstall.ps1','Update.ps1','LICENSE-upstream.txt')

$keyA = [Security.Cryptography.RSA]::Create(2048)
$keyB = [Security.Cryptography.RSA]::Create(2048)
$certA = $null
$certB = $null
$proc = $null

try {
    New-Item -ItemType Directory -Force -Path $programs, $bundle | Out-Null
    $candidateDir = Join-Path $root "dist/windows-$CandidateVersion"
    $baselineDir = Join-Path $root "dist/windows-$BaselineVersion"

    # 1. Install baseline 0.5.3
    $launcher = & (Join-Path $baselineDir 'Install.ps1') -ProgramsDirectory $programs -SkipShellIntegration
    if (!(Test-Path -LiteralPath $launcher)) { throw 'Baseline install failed' }

    # 2. Simulate interrupted swap power-loss state (journal phase=swapping, target missing, prior exists)
    $priorDir = Join-Path $programs ('AIS Companion Rollback ' + [Guid]::NewGuid().ToString('N'))
    $staleStage = Join-Path $programs ('AIS Companion Stage ' + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Force -Path $staleStage | Out-Null
    [IO.File]::WriteAllText((Join-Path $staleStage 'stale.tmp'), 'leftover')
    Move-Item -LiteralPath $installPath -Destination $priorDir
    $journalPath = Join-Path $programs 'AIS Companion Update Journal.json'
    [IO.File]::WriteAllText($journalPath, (@{
        phase = 'swapping'
        stage = $staleStage
        prior = $priorDir
        target_version = $CandidateVersion
        updated_utc = [DateTime]::UtcNow.ToString('o')
    } | ConvertTo-Json -Compress), [Text.UTF8Encoding]::new($false))

    # 3. Prepare signed 0.5.4 bundle using certB (rotation target), trusted pins = "pinA,pinB"
    $files = [ordered]@{}
    foreach ($name in $payload) {
        Copy-Item -LiteralPath (Join-Path $candidateDir $name) -Destination $bundle -Force
        $files[$name] = (Get-FileHash -LiteralPath (Join-Path $bundle $name)).Hash
    }
    $spec = [ordered]@{ product = 'ais-companion-windows-x64'; protocol = 1; version = $CandidateVersion; files = $files }
    $now = [DateTimeOffset]::Now
    $certA = ([Security.Cryptography.X509Certificates.CertificateRequest]::new(
        'CN=AIS Rotation Old', $keyA, [Security.Cryptography.HashAlgorithmName]::SHA256,
        [Security.Cryptography.RSASignaturePadding]::Pkcs1)).CreateSelfSigned($now.AddMinutes(-2), $now.AddHours(2))
    $certB = ([Security.Cryptography.X509Certificates.CertificateRequest]::new(
        'CN=AIS Rotation New', $keyB, [Security.Cryptography.HashAlgorithmName]::SHA256,
        [Security.Cryptography.RSASignaturePadding]::Pkcs1)).CreateSelfSigned($now.AddMinutes(-2), $now.AddHours(2))
    $pinA = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($certA.RawData))
    $pinB = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($certB.RawData))

    $manifestBytes = [Text.Encoding]::UTF8.GetBytes(($spec | ConvertTo-Json -Depth 4 -Compress))
    $cms = [Security.Cryptography.Pkcs.SignedCms]::new([Security.Cryptography.Pkcs.ContentInfo]::new($manifestBytes))
    $signer = [Security.Cryptography.Pkcs.CmsSigner]::new($certB)
    $signer.IncludeOption = [Security.Cryptography.X509Certificates.X509IncludeOption]::EndCertOnly
    $cms.ComputeSignature($signer)
    [IO.File]::WriteAllBytes((Join-Path $bundle 'update.p7m'), $cms.Encode())

    # 4. Run candidate Update.ps1 with comma-separated multi-pin rotation + power-loss journal recovery + CleanupRollback
    $updater = Join-Path $candidateDir 'Update.ps1'
    $res = & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 "$pinA,$pinB" -CleanupRollback
    if ($res.Version -ne $CandidateVersion) { throw "Expected version $CandidateVersion, got $($res.Version)" }
    if (Test-Path -LiteralPath $staleStage) { throw 'Stale stage directory was not cleaned up' }
    if (Test-Path -LiteralPath $journalPath) { throw 'Journal file was not cleaned after commit' }
    if (Test-Path -LiteralPath $res.PreviousInstallPath) { throw 'Rollback directory should be cleaned when -CleanupRollback is set' }
    if ((Get-Content -LiteralPath (Join-Path $installPath 'version.txt') -Raw).Trim() -ne $CandidateVersion) {
        throw 'Installed version mismatch after power-loss recovery + rotation upgrade'
    }

    # 5. Live worker RPC verification: service.health_check, network.changed, service.recover, events.status, update.status
    $workerPath = Join-Path $installPath 'ais-service.exe'
    $proc = [Diagnostics.Process]::new()
    $proc.StartInfo.FileName = $workerPath
    $proc.StartInfo.WorkingDirectory = $installPath
    $proc.StartInfo.UseShellExecute = $false
    $proc.StartInfo.CreateNoWindow = $true
    $proc.StartInfo.RedirectStandardInput = $true
    $proc.StartInfo.RedirectStandardOutput = $true
    $proc.StartInfo.RedirectStandardError = $true
    $keyBytes = [Security.Cryptography.RandomNumberGenerator]::GetBytes(32)
    $pairing = [Convert]::ToBase64String($keyBytes).TrimEnd('=').Replace('+', '-').Replace('/', '_')
    [Array]::Clear($keyBytes, 0, $keyBytes.Length)
    $null = $proc.Start()
    $proc.BeginErrorReadLine()
    $proc.StandardInput.WriteLine((@{
        pairingKey = $pairing
        listen = '127.0.0.1:0'
        eventsSubscribe = $true
    } | ConvertTo-Json -Compress))
    $proc.StandardInput.Flush()

    function Read-LineMatch([string]$prefix, [int]$timeoutMs = 6000) {
        $sw = [Diagnostics.Stopwatch]::StartNew()
        while ($sw.ElapsedMilliseconds -lt $timeoutMs) {
            $task = $proc.StandardOutput.ReadLineAsync()
            if (!$task.Wait([Math]::Max(50, $timeoutMs - [int]$sw.ElapsedMilliseconds))) { break }
            $line = $task.Result
            if ($null -eq $line) { break }
            if ($line.StartsWith($prefix)) { return $line.Substring($prefix.Length) }
        }
        throw "Timed out waiting for prefix '$prefix'"
    }

    $readyUrl = Read-LineMatch 'ready '
    if ($readyUrl -notmatch '^http://127\.0\.0\.1:\d+/v1$') { throw "Bad ready URL: $readyUrl" }

    $proc.StandardInput.WriteLine('ctrl {"id":"h1","method":"service.health_check","params":{"probe_network":false}}')
    $proc.StandardInput.Flush()
    $healthReply = (Read-LineMatch 'ctrl_reply ') | ConvertFrom-Json
    if (!$healthReply.ok -or $healthReply.result.local_listener -ne 'ok' -or $healthReply.result.upstream_verified_live -ne $false) {
        throw "Unexpected health_check reply: $($healthReply | ConvertTo-Json -Compress)"
    }

    $proc.StandardInput.WriteLine('ctrl {"id":"n1","method":"network.changed","params":{"available":false,"reason":"test_offline"}}')
    $proc.StandardInput.Flush()
    $netOffReply = (Read-LineMatch 'ctrl_reply ') | ConvertFrom-Json
    if (!$netOffReply.ok) { throw 'network.changed offline failed' }

    $proc.StandardInput.WriteLine('ctrl {"id":"n2","method":"network.changed","params":{"available":true,"reason":"test_online"}}')
    $proc.StandardInput.Flush()
    $netOnReply = (Read-LineMatch 'ctrl_reply ') | ConvertFrom-Json
    if (!$netOnReply.ok) { throw 'network.changed online failed' }

    $proc.StandardInput.WriteLine('ctrl {"id":"e1","method":"events.status"}')
    $proc.StandardInput.Flush()
    $evtReply = (Read-LineMatch 'ctrl_reply ') | ConvertFrom-Json
    if (!$evtReply.ok -or $evtReply.result.latest_seq -lt 1) { throw 'events.status failed' }

    $proc.StandardInput.WriteLine('ctrl {"id":"u1","method":"update.status"}')
    $proc.StandardInput.Flush()
    $updReply = (Read-LineMatch 'ctrl_reply ') | ConvertFrom-Json
    if (!$updReply.ok -or $updReply.result.current_version -ne $CandidateVersion) { throw 'update.status failed' }

    $proc.StandardInput.Close()
    if (!$proc.WaitForExit(5000) -or $proc.ExitCode -ne 0) { throw 'Worker did not exit cleanly' }
    $proc.Dispose()

    # 6. Clean uninstall
    & (Join-Path $installPath 'Uninstall.ps1') -ProgramsDirectory $programs -DataDirectory (Join-Path $trial 'state') -SkipShellIntegration
    if (Test-Path -LiteralPath $installPath) { throw 'Uninstall left install dir behind' }

    [ordered]@{
        version = $CandidateVersion
        powerLossJournalRecovery = $true
        multiPinCertRotationAccepted = $true
        staleStageCleaned = $true
        rollbackCleaned = $true
        liveWorkerHealthCheck = $healthReply.result
        liveWorkerNetworkRecovery = $true
        liveWorkerEventSeq = $evtReply.result.latest_seq
        liveWorkerUpdateVersion = $updReply.result.current_version
        cleanUninstall = $true
    } | ConvertTo-Json -Depth 6
} finally {
    if ($proc) {
        try { if (!$proc.HasExited) { $proc.Kill(); $null = $proc.WaitForExit(2000) } } catch {}
        try { $proc.Dispose() } catch {}
    }
    if ($certA) { $certA.Dispose() }
    if ($certB) { $certB.Dispose() }
    $keyA.Dispose()
    $keyB.Dispose()
    if (Test-Path -LiteralPath $trial) { Remove-Item -LiteralPath $trial -Recurse -Force -ErrorAction SilentlyContinue }
    Pop-Location
}
