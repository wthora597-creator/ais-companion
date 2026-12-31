param([string]$PackageDirectory, [string]$BaselineDirectory, [string]$WorkDirectory, [switch]$Live,
    [string]$CandidateVersion='1.0.0', [string]$BaselineVersion='0.5.5', [string]$InstallerVersion=$CandidateVersion)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Security.Cryptography.Pkcs
Add-Type -AssemblyName System.Security.Cryptography.ProtectedData
$root = Split-Path -Parent $PSScriptRoot
$payload = @('AIS Companion.exe','ais-service.exe','Uninstall.ps1','Update.ps1','LICENSE-upstream.txt')
$testRoot = if ($WorkDirectory) { (Resolve-Path -LiteralPath $WorkDirectory).Path } else { Join-Path $root '.work' }
$trial = Join-Path $testRoot ('update-test-' + [Guid]::NewGuid().ToString('N'))
$programs = Join-Path $trial ('Programs-' + [char]0x6D4B + [char]0x8BD5)
$installPath = Join-Path $programs 'AIS Companion Prototype'
$bundle = Join-Path $trial 'bundle'
New-Item -ItemType Directory -Force -Path $bundle,$programs | Out-Null
$package = if ($PackageDirectory) { (Resolve-Path -LiteralPath $PackageDirectory).Path } else {
    $unpacked = Join-Path $trial 'package'
    Expand-Archive -LiteralPath (Join-Path $root "dist/ais-companion-windows-x64-$CandidateVersion.zip") -DestinationPath $unpacked
    $unpacked
}
$baseline = if ($BaselineDirectory) { (Resolve-Path -LiteralPath $BaselineDirectory).Path } else { Join-Path $root "dist/windows-$BaselineVersion" }
$result = $null
$pairingPath = Join-Path $trial 'state/pairing.dpapi'
$accountPath = Join-Path $trial 'state/offline-account.dpapi'
$signingKey = [Security.Cryptography.RSA]::Create(2048)
$certificate = $null
function Wait-Ready([scriptblock]$Test) {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    do {
        if (& $Test) { return }
        Start-Sleep -Milliseconds 100
    } while ($clock.Elapsed.TotalSeconds -lt 10)
    throw 'The running-update fixture did not reach the expected state.'
}
function Assert-Rejected([scriptblock]$invocation,[string]$matches) {
    try {
        & $invocation
    } catch {
        if ($_.Exception.Message -match $matches) { return }
        throw
    }
    throw 'The invalid update was accepted.'
}
try {
    $launcher = & (Join-Path $package 'Install.ps1') -ProgramsDirectory $programs -SkipShellIntegration
    if ($launcher -ne (Join-Path $installPath 'AIS Companion.exe') -or !(Test-Path -LiteralPath $launcher)) { throw 'Install failed' }
    $versionPath = Join-Path $installPath 'version.txt'
    if ((Get-Content -LiteralPath $versionPath -Raw).Trim() -ne $InstallerVersion) { throw 'Unexpected newly installed version' }
    $updater = Join-Path $package 'Update.ps1'
    foreach ($path in $payload) {
        Copy-Item -LiteralPath (Join-Path $baseline $path) -Destination $installPath -Force
    }
    Set-Content -LiteralPath $versionPath -Value $BaselineVersion -Encoding ascii
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $pairingPath) | Out-Null
    $pair = [Security.Cryptography.RandomNumberGenerator]::GetBytes(32)
    $sealed = [Security.Cryptography.ProtectedData]::Protect(
        $pair,$null,[Security.Cryptography.DataProtectionScope]::CurrentUser)
    [Array]::Clear($pair,0,$pair.Length)
    [IO.File]::WriteAllBytes($pairingPath,$sealed)
    $pairHash = (Get-FileHash -LiteralPath $pairingPath).Hash
    [IO.File]::WriteAllBytes($accountPath,[Security.Cryptography.ProtectedData]::Protect(
        [byte[]]@(0),[Text.Encoding]::UTF8.GetBytes('AIS Companion Offline Account v1'),
        [Security.Cryptography.DataProtectionScope]::CurrentUser))
    $accountHash = (Get-FileHash -LiteralPath $accountPath).Hash
    $files = [ordered]@{}
    foreach ($path in $payload) {
        Copy-Item -LiteralPath (Join-Path $package $path) -Destination $bundle
        $files[$path] = (Get-FileHash -LiteralPath (Join-Path $bundle $path)).Hash
    }
    $extensionDir = Join-Path $package 'extensions'
    if (Test-Path -LiteralPath $extensionDir) {
        Copy-Item -LiteralPath $extensionDir -Destination (Join-Path $bundle 'extensions') -Recurse
        foreach ($entry in Get-ChildItem -LiteralPath $extensionDir -File -Recurse) {
            $relative = 'extensions/' + $entry.FullName.Substring($extensionDir.Length + 1).Replace('\','/')
            $files[$relative] = (Get-FileHash -LiteralPath $entry.FullName).Hash
        }
    }
    $spec = [ordered]@{product='ais-companion-windows-x64';protocol=1;version=$CandidateVersion;files=$files}
    $request = [Security.Cryptography.X509Certificates.CertificateRequest]::new(
        'CN=AIS Local Update Test',$signingKey,[Security.Cryptography.HashAlgorithmName]::SHA256,
        [Security.Cryptography.RSASignaturePadding]::Pkcs1)
    $now = [DateTimeOffset]::Now
    $certificate = $request.CreateSelfSigned($now.AddMinutes(-2),$now.AddHours(2))
    function New-SignedManifest {
        $bytes = [Text.Encoding]::UTF8.GetBytes(($spec | ConvertTo-Json -Depth 4 -Compress))
        $cms = [Security.Cryptography.Pkcs.SignedCms]::new([Security.Cryptography.Pkcs.ContentInfo]::new($bytes))
        $signer = [Security.Cryptography.Pkcs.CmsSigner]::new($certificate)
        $signer.IncludeOption = [Security.Cryptography.X509Certificates.X509IncludeOption]::EndCertOnly
        $cms.ComputeSignature($signer)
        return ,$cms.Encode()
    }
    $signature = Join-Path $bundle 'update.p7m'
    $signed = New-SignedManifest
    [IO.File]::WriteAllBytes($signature,$signed)
    $pin = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($certificate.RawData))
    Assert-Rejected { & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 ('0' * 64) } 'trusted SHA-256 pin'
    $badSignature = [byte[]]$signed.Clone()
    $last = $badSignature.Length - 1
    $badSignature[$last] = $badSignature[$last] -bxor 1
    [IO.File]::WriteAllBytes($signature,$badSignature)
    Assert-Rejected { & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 $pin } 'signature|签名|ASN|digest|哈希'
    [IO.File]::WriteAllBytes($signature,$signed)
    $workerScript = 'extensions/chrome-edge/background.js'
    if ($files.Contains($workerScript)) {
        [IO.File]::AppendAllText((Join-Path $bundle $workerScript),'tamper')
        Assert-Rejected { & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 $pin } 'payload mismatch'
        Copy-Item -LiteralPath (Join-Path $package $workerScript) -Destination (Join-Path $bundle $workerScript) -Force
    }
    $tampered = Join-Path $bundle 'ais-service.exe'
    [IO.File]::AppendAllText($tampered,'tamper')
    Assert-Rejected { & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 $pin } 'payload mismatch'
    if ((Get-Content -LiteralPath $versionPath -Raw).Trim() -ne $BaselineVersion) {throw 'Failed update changed version'}
    [IO.File]::WriteAllText($tampered, 'Signed synthetic worker that cannot load')
    $files['ais-service.exe'] = (Get-FileHash -LiteralPath $tampered).Hash
    [IO.File]::WriteAllBytes($signature,(New-SignedManifest))
    Assert-Rejected { & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 $pin } 'staged worker preflight'
    if ((Get-Content -LiteralPath $versionPath -Raw).Trim() -ne $BaselineVersion) { throw 'Preflight changed the existing installation' }
    Copy-Item -LiteralPath (Join-Path $package 'ais-service.exe') -Destination $tampered -Force
    $files['ais-service.exe'] = (Get-FileHash -LiteralPath $tampered).Hash
    [IO.File]::WriteAllBytes($signature,$signed)
    $oldExe = (Get-FileHash -LiteralPath $launcher).Hash
    & {
        function Move-Item([string]$LiteralPath,[string]$Destination) {
            if ((Split-Path -Leaf $LiteralPath) -like 'AIS Companion Stage *') { throw 'Synthetic swap failure' }
            Microsoft.PowerShell.Management\Move-Item -LiteralPath $LiteralPath -Destination $Destination
        }
        Assert-Rejected { & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 $pin } 'Synthetic swap failure'
    }
    if ((Get-Content -LiteralPath $versionPath -Raw).Trim() -ne $BaselineVersion -or (Get-FileHash -LiteralPath $launcher).Hash -ne $oldExe) {
        throw 'Interrupted swap failed to roll back.'
    }
    # Simulate power loss after the staged payload was promoted but before it was verified.
    $suffix = [Guid]::NewGuid().ToString('N')
    $interruptedPrior = Join-Path $programs ('AIS Companion Rollback ' + $suffix)
    $interruptedStage = Join-Path $programs ('AIS Companion Stage ' + $suffix)
    $journal = Join-Path $programs 'AIS Companion Update Journal.json'
    Move-Item -LiteralPath $installPath -Destination $interruptedPrior
    New-Item -ItemType Directory -Path $installPath | Out-Null
    Set-Content -LiteralPath $launcher -Value 'corrupt launcher' -Encoding ascii
    Set-Content -LiteralPath (Join-Path $installPath 'ais-service.exe') -Value 'corrupt worker' -Encoding ascii
    Set-Content -LiteralPath $versionPath -Value $CandidateVersion -Encoding ascii
    @{phase='verifying'; stage=$interruptedStage; prior=$interruptedPrior; target_version=$CandidateVersion} |
        ConvertTo-Json | Set-Content -LiteralPath $journal -Encoding utf8
    New-Item -ItemType Directory -Path $interruptedStage | Out-Null
    Assert-Rejected { & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 $pin } 'cannot move'
    if (!(Test-Path -LiteralPath $journal) -or !(Test-Path -LiteralPath $interruptedPrior)) {
        throw 'Failed recovery discarded the journal or rollback.'
    }
    [IO.Directory]::Delete($interruptedStage)
    $result = & $updater -PackageDirectory $bundle -ProgramsDirectory ($programs + '\') -SignerSha256 $pin
    if ((Test-Path -LiteralPath $journal) -or (Test-Path -LiteralPath $interruptedStage) -or
        (Get-FileHash -LiteralPath (Join-Path $result.PreviousInstallPath 'AIS Companion.exe')).Hash -ne $oldExe) {
        throw 'Interrupted verification did not restore the previous installation before updating.'
    }
    if ((Get-Content -LiteralPath $versionPath -Raw).Trim() -ne $CandidateVersion -or
        !(Test-Path -LiteralPath (Join-Path $result.PreviousInstallPath 'ais-service.exe')) -or
        (Get-FileHash -LiteralPath $pairingPath).Hash -ne $pairHash -or (Get-FileHash -LiteralPath $accountPath).Hash -ne $accountHash) {
        throw 'Valid update did not replace the installation and preserve rollback files.'
    }
    Assert-Rejected { & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 $pin } 'incompatible'
    $spec.version = $BaselineVersion
    [IO.File]::WriteAllBytes($signature,(New-SignedManifest))
    Assert-Rejected { & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 $pin } 'incompatible'
    $liveUpdated = $false
    if ($Live) {
        if (Get-NetTCPConnection -LocalAddress 127.0.0.1 -LocalPort 41891 -State Listen -ErrorAction SilentlyContinue) {
            throw 'Local port 41891 is in use.'
        }
        $source = Join-Path $trial 'LiveUpdateMain.cs'
        Set-Content -LiteralPath $source -Encoding UTF8 @'
using System;
using System.IO;
using System.Windows.Forms;
using AisCompanion;
internal class LiveUpdateMain {
    [STAThread] private static void Main(string[] args) {
        string state = Path.Combine(Directory.GetParent(AppDomain.CurrentDomain.BaseDirectory.TrimEnd('\\')).Parent.FullName, "state");
        Application.EnableVisualStyles();
        Application.SetCompatibleTextRenderingDefault(false);
        Application.Run(new CompanionForm(args.Length == 1 && args[0] == "--resume-service", state));
    }
}
'@
        $bundleLauncher = Join-Path $bundle 'AIS Companion.exe'
        $csc = Join-Path $env:WINDIR 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
        & $csc /nologo /codepage:65001 /target:winexe /optimize+ /platform:x64 /main:LiveUpdateMain `
            /reference:System.Security.dll /reference:System.Windows.Forms.dll /reference:System.Drawing.dll /reference:System.Web.Extensions.dll `
            ('/out:' + $bundleLauncher) (Join-Path $root 'windows/AppConfig.cs') (Join-Path $root 'windows/Companion.cs') (Join-Path $root 'windows/CompanionController.cs') (Join-Path $root 'windows/ManagedAccount.cs') (Join-Path $root 'windows/BrowserKeepAliveHost.cs') $source
        if ($LASTEXITCODE) { throw 'Running-update fixture build failed' }
        Copy-Item -LiteralPath $bundleLauncher -Destination $launcher -Force
        $files['AIS Companion.exe'] = (Get-FileHash -LiteralPath $bundleLauncher).Hash
        $candidate = [version]$CandidateVersion
        $spec.version = [version]::new($candidate.Major, $candidate.Minor, ($candidate.Build + 1)).ToString()
        [IO.File]::WriteAllBytes($signature,(New-SignedManifest))
        $workerPath = Join-Path $installPath 'ais-service.exe'
        function Find-Worker {
            Get-Process 'ais-service' -ErrorAction SilentlyContinue | Where-Object Path -eq $workerPath
        }
        $beforeApp = Start-Process -FilePath $launcher -WorkingDirectory $installPath -ArgumentList '--resume-service' -PassThru
        Wait-Ready { $beforeApp.Refresh(); $beforeApp.MainWindowHandle -ne 0 -and [bool](Find-Worker) }
        $beforeWorker = Find-Worker
        $after = & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 $pin
        Wait-Ready { $beforeApp.HasExited -and $beforeWorker.HasExited -and [bool](Find-Worker) }
        $afterWorker = Find-Worker
        Wait-Ready {
            try { (Invoke-RestMethod 'http://127.0.0.1:41891/health' -TimeoutSec 1).engine -eq 'mag-client-spidermonkey-fixture' }
            catch { $false }
        }
        $health = Invoke-RestMethod 'http://127.0.0.1:41891/health' -TimeoutSec 2
        if (!$after.RestartedApp -or $afterWorker.Id -eq $beforeWorker.Id -or
            $health.engine -ne 'mag-client-spidermonkey-fixture' -or
            (Get-FileHash -LiteralPath $pairingPath).Hash -ne $pairHash -or
            (Get-FileHash -LiteralPath $accountPath).Hash -ne $accountHash) { throw 'Running update did not resume the paired service.' }
        $liveUpdated = $true
    }
    $previousDirectory = Get-Location
    $lockProbe = $null
    try {
        if (!$Live) {
            $lockProbe = Start-ThreadJob -ScriptBlock {
                param($path)
                $stream = [IO.File]::Open($path, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
                try { Write-Output 'locked'; Start-Sleep -Milliseconds 1500 }
                finally { $stream.Dispose() }
            } -ArgumentList $launcher
            Wait-Ready { (Receive-Job $lockProbe -Keep) -contains 'locked' }
        }
        Set-Location -LiteralPath $installPath
        & (Join-Path $installPath 'Uninstall.ps1') -ProgramsDirectory $programs -DataDirectory (Split-Path -Parent $accountPath) -SkipShellIntegration
    } finally {
        Set-Location -LiteralPath $previousDirectory.Path
        if ($lockProbe) { $null = Wait-Job $lockProbe; Remove-Job $lockProbe }
    }
    if ((Test-Path -LiteralPath $installPath) -or (Test-Path -LiteralPath $result.PreviousInstallPath) -or
        (Test-Path -LiteralPath $pairingPath) -or (Test-Path -LiteralPath $accountPath)) { throw 'Uninstall left product files.' }
    [ordered]@{oldVersion=$BaselineVersion;installedVersion=$result.Version;cleanInstall=$true;signerMismatchRejected=$true;
        corruptedSignatureRejected=$true;tamperedPayloadRejected=$true;staleVersionRejected=$true;
        downgradeRejected=$true;pairingVaultPreserved=$true;accountVaultPreserved=$true;interruptedSwapRolledBack=$true;interruptedVerificationRolledBack=$true;failedRecoveryRetainedJournal=$true;
        signedBrokenWorkerRejectedBeforeSwap=$true;
        rollbackDirectoryRetained=$true;uninstalledFromInstallDirectory=$true;accountAndPairingCleared=$true;
        runningUpdateResumedWorker=$(if ($Live) { $liveUpdated }); uninstalledWhileRunning=$(if ($Live) { $afterWorker.HasExited });
        uninstalledDuringTransientExeLock=$(if (!$Live) { $true }) } | ConvertTo-Json
} finally {
    if ($Live) {
        Get-Process 'AIS Companion' -ErrorAction SilentlyContinue | Where-Object Path -eq $launcher | ForEach-Object {
            $null = $_.CloseMainWindow()
            $null = $_.WaitForExit(7000)
        }
    }
    if ($certificate) { $certificate.Dispose() }
    $signingKey.Dispose()
    if (Test-Path -LiteralPath $trial) { Remove-Item -LiteralPath $trial -Recurse -Force -ErrorAction SilentlyContinue }
}
