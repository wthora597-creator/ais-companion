$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Security.Cryptography.Pkcs
Add-Type -AssemblyName System.Security.Cryptography.ProtectedData
$root = Split-Path -Parent $PSScriptRoot
$package = Join-Path $root 'dist/windows'
$payload = @('AIS Companion.exe','ais-service.exe','Uninstall.ps1','Update.ps1','LICENSE-upstream.txt')
$trial = Join-Path $root ('.work/update-test-' + [Guid]::NewGuid().ToString('N'))
$programs = Join-Path $trial 'Programs'
$installPath = Join-Path $programs 'AIS Companion Prototype'
$bundle = Join-Path $trial 'bundle'
New-Item -ItemType Directory -Force -Path $bundle,$installPath | Out-Null
$result = $null
$pairingPath = Join-Path $trial 'state/pairing.dpapi'
$signingKey = [Security.Cryptography.RSA]::Create(2048)
$certificate = $null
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
    foreach ($path in $payload) { Copy-Item -LiteralPath (Join-Path $package $path) -Destination $installPath }
    $versionPath = Join-Path $installPath 'version.txt'
    Set-Content -LiteralPath $versionPath -Value '0.1.0' -Encoding ascii
    $updater = Join-Path $installPath 'Update.ps1'
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $pairingPath) | Out-Null
    $pair = [Security.Cryptography.RandomNumberGenerator]::GetBytes(32)
    $sealed = [Security.Cryptography.ProtectedData]::Protect(
        $pair,$null,[Security.Cryptography.DataProtectionScope]::CurrentUser)
    [Array]::Clear($pair,0,$pair.Length)
    [IO.File]::WriteAllBytes($pairingPath,$sealed)
    $pairHash = (Get-FileHash -LiteralPath $pairingPath).Hash
    $files = [ordered]@{}
    foreach ($path in $payload) {
        Copy-Item -LiteralPath (Join-Path $package $path) -Destination $bundle
        $files[$path] = (Get-FileHash -LiteralPath (Join-Path $bundle $path)).Hash
    }
    $spec = [ordered]@{product='ais-companion-windows-x64';protocol=1;version='0.1.1';files=$files}
    $bytes = [Text.Encoding]::UTF8.GetBytes(($spec | ConvertTo-Json -Depth 4 -Compress))
    $request = [Security.Cryptography.X509Certificates.CertificateRequest]::new(
        'CN=AIS Local Update Test',$signingKey,[Security.Cryptography.HashAlgorithmName]::SHA256,
        [Security.Cryptography.RSASignaturePadding]::Pkcs1)
    $now = [DateTimeOffset]::Now
    $certificate = $request.CreateSelfSigned($now.AddMinutes(-2),$now.AddHours(2))
    $cms = [Security.Cryptography.Pkcs.SignedCms]::new([Security.Cryptography.Pkcs.ContentInfo]::new($bytes))
    $signer = [Security.Cryptography.Pkcs.CmsSigner]::new($certificate)
    $signer.IncludeOption = [Security.Cryptography.X509Certificates.X509IncludeOption]::EndCertOnly
    $cms.ComputeSignature($signer)
    $signature = Join-Path $bundle 'update.p7m'
    $signed = $cms.Encode()
    [IO.File]::WriteAllBytes($signature,$signed)
    $pin = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($certificate.RawData))
    Assert-Rejected { & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 ('0' * 64) } 'trusted SHA-256 pin'
    $badSignature = [byte[]]$signed.Clone()
    $last = $badSignature.Length - 1
    $badSignature[$last] = $badSignature[$last] -bxor 1
    [IO.File]::WriteAllBytes($signature,$badSignature)
    Assert-Rejected { & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 $pin } 'signature|签名|ASN|digest|哈希'
    [IO.File]::WriteAllBytes($signature,$signed)
    $tampered = Join-Path $bundle 'ais-service.exe'
    [IO.File]::AppendAllText($tampered,'tamper')
    Assert-Rejected { & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 $pin } 'payload mismatch'
    if ((Get-Content -LiteralPath $versionPath -Raw).Trim() -ne '0.1.0') {throw 'Failed update changed version'}
    Copy-Item -LiteralPath (Join-Path $package 'ais-service.exe') -Destination $tampered -Force
    $result = & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 $pin
    if ((Get-Content -LiteralPath $versionPath -Raw).Trim() -ne '0.1.1' -or
        !(Test-Path -LiteralPath (Join-Path $result.PreviousInstallPath 'ais-service.exe')) -or
        (Get-FileHash -LiteralPath $pairingPath).Hash -ne $pairHash) {
        throw 'Valid update did not replace the installation and preserve rollback files.'
    }
    Assert-Rejected { & $updater -PackageDirectory $bundle -ProgramsDirectory $programs -SignerSha256 $pin } 'incompatible'
    [ordered]@{oldVersion='0.1.0';installedVersion=$result.Version;signerMismatchRejected=$true;
        corruptedSignatureRejected=$true;tamperedPayloadRejected=$true;staleVersionRejected=$true;
        vaultPreserved=$true;rollbackDirectoryRetained=$true} | ConvertTo-Json
} finally {
    if ($certificate) { $certificate.Dispose() }
    $signingKey.Dispose()
}
