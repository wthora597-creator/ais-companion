param(
    [ValidatePattern('^emulator-[0-9]+$')][string]$Serial = 'emulator-5558',
    [string]$Sdk = 'D:/android-sdk',
    [string]$Java = 'D:/airi-toolchain/jdk21/jdk-21.0.12.1+1'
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
try {
    $v1 = 'dist/ais-companion-android-arm64-debug.apk'
    $v2 = 'dist/ais-companion-android-arm64-v2-debug.apk'
    $v1Install = adb -s $Serial install -r --abi arm64-v8a $v1
    if ($LASTEXITCODE -ne 0) { throw 'Start with a clean emulator running the v1 prototype.' }
    python scripts/build.py android --sdk $Sdk --java $Java --version-code 2 --version-name 0.1.1-offline | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Android v2 build failed.' }
    python scripts/build.py android-test --sdk $Sdk --java $Java | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Instrumentation build failed.' }
    adb -s $Serial install -r .work/android/test.apk | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Instrumentation install failed.' }
    $old = Pairing-Fingerprint
    adb -s $Serial install -r --abi arm64-v8a $v2 | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Same-signer APK upgrade failed.' }
    $new = Pairing-Fingerprint
    if ($old -ne $new) { throw 'The upgrade lost the pairing vault.' }
    $suffix = [Guid]::NewGuid().ToString('N')
    $foreignKey = Join-Path $root ".work/android/foreign-$suffix.jks"
    $foreignApk = Join-Path $root ".work/android/foreign-$suffix.apk"
    & (Join-Path $Java 'bin/keytool.exe') -genkeypair -keystore $foreignKey -storepass android `
        -alias foreign -keypass android -keyalg RSA -keysize 2048 -validity 1 `
        -dname 'CN=AIS Wrong Signer Test' | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Could not generate alternate test signer.' }
    & (Join-Path $Sdk 'build-tools/36.0.0/apksigner.bat') sign --v4-signing-enabled false `
        --ks $foreignKey --ks-pass pass:android --out $foreignApk $v2 | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Could not sign alternate test bundle.' }
    $mismatch = adb -s $Serial install -r --abi arm64-v8a $foreignApk 2>&1 | Out-String
    if ($LASTEXITCODE -eq 0 -or $mismatch -notmatch 'INSTALL_FAILED_UPDATE_INCOMPATIBLE') { throw 'Expected APK signer mismatch rejection.' }
    $downgrade = adb -s $Serial install -r --abi arm64-v8a $v1 2>&1 | Out-String
    if ($LASTEXITCODE -eq 0 -or $downgrade -notmatch 'INSTALL_FAILED_VERSION_DOWNGRADE') { throw 'Expected APK version downgrade rejection.' }
    adb -s $Serial uninstall app.ais.local.companion | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Companion uninstall failed.' }
    adb -s $Serial install --abi arm64-v8a $v2 | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Clean reinstall failed.' }
    $fresh = Pairing-Fingerprint
    if ($fresh -eq $old) { throw 'Uninstall left the pairing vault behind.' }
    [ordered]@{abi='arm64-v8a translated on API 35 emulator';oldVersionCode=1;newVersionCode=2;
        sameSignerUpgrade=$true;vaultPreserved=$true;foreignSignerRejected=$true;downgradeRejected=$true;vaultRemovedOnUninstall=$true} |
        ConvertTo-Json
} finally {
    foreach ($file in @($foreignKey,$foreignApk)) {
        if ($file -and (Test-Path -LiteralPath $file -PathType Leaf)) { Remove-Item -LiteralPath $file }
    }
    $env:JAVA_HOME = $javaWas
    Pop-Location
}
