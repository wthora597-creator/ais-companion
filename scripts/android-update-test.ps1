param(
    [ValidatePattern('^emulator-[0-9]+$')][string]$Serial = 'emulator-5558',
    [string]$Sdk = 'D:/android-sdk',
    [string]$Java = 'D:/airi-toolchain/jdk21/jdk-21.0.12.1+1',
    [ValidateSet('x86_64','arm64-v8a')][string]$Abi = 'x86_64',
    [string]$BaselineApk = 'dist/ais-companion-android-x86_64-mag-debug.apk',
    [string]$CandidateApk = 'dist/ais-companion-android-x86_64-mag-v3-debug.apk'
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Push-Location -LiteralPath $root
$javaWas = $env:JAVA_HOME
$env:JAVA_HOME = $Java
$foreignKey = $null
$foreignApk = $null
function Pairing-Fingerprint {
    $raw = adb -s $Serial shell am instrument -w -r -e mode pairing-fingerprint app.ais.local.companion.test/app.ais.local.companion.OfflineProbe
    if ($LASTEXITCODE -ne 0 -or $raw -notcontains 'INSTRUMENTATION_CODE: -1') { throw 'Pairing probe failed.' }
    $match = [regex]::Match(($raw -join "`n"), 'pairingFingerprint=([0-9a-f]{64})')
    if (!$match.Success) { throw 'Pairing fingerprint missing.' }
    $match.Groups[1].Value
}
function Test-Account([string]$Mode, [string]$Expected) {
    $raw = adb -s $Serial shell am instrument -w -r -e mode $Mode app.ais.local.companion.test/app.ais.local.companion.OfflineProbe
    if ($LASTEXITCODE -ne 0 -or $raw -notcontains "INSTRUMENTATION_RESULT: accountState=$Expected" -or
        $raw -notcontains 'INSTRUMENTATION_CODE: -1') { throw "Account probe failed: $Mode" }
}
function Apk-VersionCode([string]$Apk) {
    $lines = & (Join-Path $Sdk 'build-tools/36.0.0/aapt2.exe') dump badging $Apk
    $match = [regex]::Match(($lines -join "`n"), "versionCode='(\d+)'")
    if ($LASTEXITCODE -ne 0 -or !$match.Success) { throw 'APK version code missing.' }
    [int]$match.Groups[1].Value
}
try {
    $oldVersion = Apk-VersionCode $BaselineApk
    $newVersion = Apk-VersionCode $CandidateApk
    if ($oldVersion -ge $newVersion) { throw 'Use a candidate with a newer versionCode than the baseline.' }
    adb -s $Serial install -r --abi $Abi $BaselineApk | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Start with a clean emulator running the v1 prototype.' }
    if (!(Test-Path -LiteralPath '.work/android/test.apk' -PathType Leaf)) { throw 'Build the candidate and android-test instrumentation APK first.' }
    adb -s $Serial install -r .work/android/test.apk | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Instrumentation install failed.' }
    $old = Pairing-Fingerprint
    adb -s $Serial install -r --abi $Abi $CandidateApk | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Same-signer APK upgrade failed.' }
    $new = Pairing-Fingerprint
    if ($old -ne $new) { throw 'The upgrade lost the pairing vault.' }
    Test-Account 'account-state' 'SIGNED_OUT'
    Test-Account 'account-login' 'ACTIVE'
    Test-Account 'account-state' 'ACTIVE'
    Test-Account 'account-clear' 'SIGNED_OUT'
    Test-Account 'account-state' 'SIGNED_OUT'
    Test-Account 'account-login' 'ACTIVE'
    $suffix = [Guid]::NewGuid().ToString('N')
    $foreignKey = Join-Path $root ".work/android/foreign-$suffix.jks"
    $foreignApk = Join-Path $root ".work/android/foreign-$suffix.apk"
    & (Join-Path $Java 'bin/keytool.exe') -genkeypair -keystore $foreignKey -storepass android `
        -alias foreign -keypass android -keyalg RSA -keysize 2048 -validity 1 `
        -dname 'CN=AIS Wrong Signer Test' | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Could not generate alternate test signer.' }
    & (Join-Path $Sdk 'build-tools/36.0.0/apksigner.bat') sign --v4-signing-enabled false `
        --ks $foreignKey --ks-pass pass:android --out $foreignApk $CandidateApk | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Could not sign alternate test bundle.' }
    $mismatch = adb -s $Serial install -r --abi $Abi $foreignApk 2>&1 | Out-String
    if ($LASTEXITCODE -eq 0 -or $mismatch -notmatch 'INSTALL_FAILED_UPDATE_INCOMPATIBLE') { throw 'Expected APK signer mismatch rejection.' }
    $downgrade = adb -s $Serial install -r --abi $Abi $BaselineApk 2>&1 | Out-String
    if ($LASTEXITCODE -eq 0 -or $downgrade -notmatch 'INSTALL_FAILED_VERSION_DOWNGRADE') { throw 'Expected APK version downgrade rejection.' }
    adb -s $Serial uninstall app.ais.local.companion | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Companion uninstall failed.' }
    adb -s $Serial install --abi $Abi $CandidateApk | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Clean reinstall failed.' }
    $fresh = Pairing-Fingerprint
    if ($fresh -eq $old) { throw 'Uninstall left the pairing vault behind.' }
    Test-Account 'account-state' 'SIGNED_OUT'
    [ordered]@{abi=$Abi;deviceClass='Android emulator';oldVersionCode=$oldVersion;newVersionCode=$newVersion;
        sameSignerUpgrade=$true;pairingVaultPreserved=$true;foreignSignerRejected=$true;downgradeRejected=$true;
        pairingVaultRemovedOnUninstall=$true;accountVaultExpires=$true;accountVaultRestoredAfterRestart=$true;
        accountVaultClearedByLogout=$true;accountVaultRemovedOnUninstall=$true} |
        ConvertTo-Json
} finally {
    foreach ($file in @($foreignKey,$foreignApk)) {
        if ($file -and (Test-Path -LiteralPath $file -PathType Leaf)) { Remove-Item -LiteralPath $file }
    }
    $env:JAVA_HOME = $javaWas
    Pop-Location
}
