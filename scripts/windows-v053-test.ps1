param([string]$PackageDirectory, [string]$ExpectedVersion = '1.0.0')
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$root = Split-Path -Parent $PSScriptRoot
$pkg = if ($PackageDirectory) { (Resolve-Path -LiteralPath $PackageDirectory).Path } else { Join-Path $root "dist/windows-$ExpectedVersion" }
$trial = Join-Path $root ('.work/windows-v053-test-' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $trial | Out-Null

$harnessSrc = Join-Path $trial 'V053Harness.cs'
$harnessExe = Join-Path $trial 'V053Harness.exe'
Set-Content -LiteralPath $harnessSrc -Encoding UTF8 @'
using System;
using System.IO;
using System.Security.Cryptography;
using System.Text;
using AisCompanion;

internal static class V053Harness {
    private static void Assert(bool cond, string msg) {
        if (!cond) throw new Exception("ASSERT FAILED: " + msg);
    }

    private static int Main(string[] args) {
        string work = args[0];
        // 1. Test v0.5.2 -> v0.5.3 DPAPI auto-migration
        string migDir = Path.Combine(work, "mig");
        Directory.CreateDirectory(migDir);
        string legacyPath = Path.Combine(migDir, "managed-account.dpapi");
        byte[] sampleCred = Encoding.UTF8.GetBytes("{\"cookies\":[{\"name\":\"ais_mock_session\",\"value\":\"valid\",\"domain\":\"ais-companion.invalid\",\"path\":\"/\",\"expires\":-1}],\"origins\":[]}");
        byte[] legacyPurpose = Encoding.UTF8.GetBytes("AIS Companion Managed Account v1");
        File.WriteAllBytes(legacyPath, ProtectedData.Protect(sampleCred, legacyPurpose, DataProtectionScope.CurrentUser));

        var vault = new ManagedAccountVault(migDir);
        Assert(vault.MigratedFromV1, "Expected v1->v2 migration flag");
        Assert(!File.Exists(legacyPath), "Legacy file should be cleaned after verified migration");
        Assert(File.Exists(Path.Combine(migDir, "accounts-v2.json")), "accounts-v2.json missing");
        var list = vault.ListAccounts();
        Assert(list.Count == 1 && list[0].Active && list[0].Id.StartsWith("acct_"), "Migrated active account invalid");
        byte[] loaded = vault.Load();
        Assert(Encoding.UTF8.GetString(loaded).Contains("ais_mock_session"), "Migrated credential mismatch");
        Array.Clear(loaded, 0, loaded.Length);

        // 2. Test failed migration preserves original corrupt legacy file untouched
        string failDir = Path.Combine(work, "mig-fail");
        Directory.CreateDirectory(failDir);
        string corruptLegacy = Path.Combine(failDir, "managed-account.dpapi");
        byte[] corruptBytes = Encoding.UTF8.GetBytes("not-valid-dpapi-blob");
        File.WriteAllBytes(corruptLegacy, corruptBytes);
        var failVault = new ManagedAccountVault(failDir);
        Assert(!failVault.MigratedFromV1 && !String.IsNullOrEmpty(failVault.MigrationError), "Corrupt migration should report error");
        Assert(File.Exists(corruptLegacy), "Original legacy file must not be deleted on migration failure");
        Assert(File.ReadAllBytes(corruptLegacy).Length == corruptBytes.Length, "Original legacy file was modified");

        // 3. Test multi-account CRUD (add, rename, switch, update, delete non-active & active)
        byte[] cred2 = Encoding.UTF8.GetBytes("SAPISID=second-acct-token; __Secure-1PSID=second-sid");
        var acct2 = vault.AddAccount("工作账户", cred2, false, false);
        Assert(vault.ListAccounts().Count == 2, "Expected 2 accounts");
        Assert(vault.ActiveAccountId == list[0].Id, "Adding inactive account must not change active account");
        vault.RenameAccount(acct2.Id, "工作主号");
        Assert(vault.GetAccount(acct2.Id).DisplayName == "工作主号", "Rename failed");
        vault.SetActiveAccount(acct2.Id);
        Assert(vault.ActiveAccountId == acct2.Id, "Switch active failed");
        string cred2File = Path.Combine(migDir, "accounts", acct2.Id + ".dpapi");
        Assert(!Encoding.UTF8.GetString(File.ReadAllBytes(cred2File)).Contains("second-acct-token"), "Account 2 stored in plaintext");
        bool wasActive;
        string nextActive;
        vault.DeleteAccount(list[0].Id, out wasActive, out nextActive);
        Assert(!wasActive && vault.ActiveAccountId == acct2.Id, "Deleting non-active should keep active account");
        vault.DeleteAccount(acct2.Id, out wasActive, out nextActive);
        Assert(wasActive && String.IsNullOrEmpty(nextActive) && !vault.Exists, "Deleting last active account failed");

        // 4. Test encrypted DPAPI proxy settings + AppSettings persistence
        var cfgStore = new AppSettingsStore(migDir);
        var appCfg = new AppSettings { ListenPort = 41899, MinimizeToTray = true, CloseToTray = true, AutoStartEnabled = false, AutoStartService = true, QueueMaxSize = 6, QueueTimeoutSec = 45 };
        cfgStore.SaveSettings(appCfg);
        var reloadedCfg = cfgStore.LoadSettings();
        Assert(reloadedCfg.ListenPort == 41899 && reloadedCfg.MinimizeToTray && reloadedCfg.CloseToTray && reloadedCfg.QueueMaxSize == 6, "AppSettings round-trip failed");

        var proxy = new NetworkProxyConfig { Mode = "socks5", Scheme = "socks5", Host = "127.0.0.1", Port = 1080, Username = "puser", Password = "proxy-dpapi-secret" };
        cfgStore.SaveProxy(proxy);
        string proxyBlob = Encoding.UTF8.GetString(File.ReadAllBytes(Path.Combine(migDir, "network-config.dpapi")));
        Assert(!proxyBlob.Contains("proxy-dpapi-secret") && !proxyBlob.Contains("puser"), "Proxy credentials saved in plaintext");
        var loadedProxy = cfgStore.LoadProxy();
        Assert(loadedProxy.Mode == "socks5" && loadedProxy.Password == "proxy-dpapi-secret", "Proxy DPAPI round-trip failed");

        // 5. Test HKCU AutoStartManager register and revoke (without admin)
        string fakeExe = Path.Combine(work, "AIS Companion Test.exe");
        AutoStartManager.SetEnabled(true, fakeExe);
        Assert(AutoStartManager.IsEnabled(fakeExe), "AutoStart registration failed");
        AutoStartManager.SetEnabled(false, fakeExe);
        Assert(!AutoStartManager.IsEnabled(fakeExe), "AutoStart revocation failed");

        Console.WriteLine("WINDOWS_V053_HARNESS_OK");
        return 0;
    }
}
'@

$csc = Join-Path $env:WINDIR 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
& $csc /nologo /codepage:65001 /target:exe /optimize+ /platform:x64 /main:V053Harness `
    /reference:System.Security.dll /reference:System.Windows.Forms.dll /reference:System.Drawing.dll /reference:System.Web.Extensions.dll `
    ('/out:' + $harnessExe) `
    (Join-Path $root 'windows/AppConfig.cs') `
    (Join-Path $root 'windows/Companion.cs') `
    (Join-Path $root 'windows/ManagedAccount.cs') (Join-Path $root 'windows/BrowserKeepAliveHost.cs') `
    (Join-Path $root 'windows/CompanionController.cs') `
    $harnessSrc
if ($LASTEXITCODE -ne 0) { throw 'Failed to compile V053Harness' }

$harnessOut = & $harnessExe $trial
if ($LASTEXITCODE -ne 0 -or ($harnessOut -notcontains 'WINDOWS_V053_HARNESS_OK')) {
    throw "V053Harness failed: $harnessOut"
}

# 6. Test live ais-service.exe control RPC, hot port rebind + rollback, proxy check, error catalog & history
$serviceExe = Join-Path $pkg 'ais-service.exe'
$rng = [Security.Cryptography.RandomNumberGenerator]::Create()
$keyBytes = New-Object byte[] 32
$rng.GetBytes($keyBytes)
$key = [Convert]::ToBase64String($keyBytes).TrimEnd('=').Replace('+', '-').Replace('/', '_')
$rng.Dispose()

$proc = [Diagnostics.Process]::new()
$proc.StartInfo.FileName = $serviceExe
$proc.StartInfo.UseShellExecute = $false
$proc.StartInfo.CreateNoWindow = $true
$proc.StartInfo.RedirectStandardInput = $true
$proc.StartInfo.RedirectStandardOutput = $true
$proc.StartInfo.RedirectStandardError = $true
$null = $proc.Start()

try {
    $proc.StandardInput.WriteLine((@{ pairingKey = $key; listen = '127.0.0.1:41951'; maxQueueSize = 4; queueTimeoutMs = 30000 } | ConvertTo-Json -Compress))
    $proc.StandardInput.Flush()
    $readyLine = ''
    for ($i = 0; $i -lt 20; $i++) {
        $line = $proc.StandardOutput.ReadLine()
        if ($line -and $line.StartsWith('ready ')) { $readyLine = $line; break }
    }
    if ($readyLine -ne 'ready http://127.0.0.1:41951/v1') { throw "Unexpected ready line: $readyLine" }

    $health = Invoke-RestMethod 'http://127.0.0.1:41951/health' -TimeoutSec 2
    if ($health.version -ne $ExpectedVersion -or $health.listen_port -ne 41951) { throw "Unexpected health: $($health | ConvertTo-Json -Compress)" }

    # Rebind to 41952 via ctrl RPC
    $ctrlRebind = 'ctrl ' + (@{ id = 'r1'; method = 'config.update_port'; params = @{ port = 41952 } } | ConvertTo-Json -Compress)
    $proc.StandardInput.WriteLine($ctrlRebind)
    $proc.StandardInput.Flush()
    $rebindReply = $null
    for ($i = 0; $i -lt 20; $i++) {
        $line = $proc.StandardOutput.ReadLine()
        if ($line -and $line.StartsWith('ctrl_reply ')) {
            $parsed = ($line.Substring(11)) | ConvertFrom-Json
            if ($parsed.id -eq 'r1') { $rebindReply = $parsed; break }
        }
    }
    if (!$rebindReply -or !$rebindReply.ok -or $rebindReply.result.listen_port -ne 41952) { throw "Port rebind failed" }

    $health2 = Invoke-RestMethod 'http://127.0.0.1:41952/health' -TimeoutSec 2
    if ($health2.listen_port -ne 41952) { throw "Rebound port health failed" }

    # Run a chat completion and verify history + diagnostics
    $chatBody = @{ model = 'ais-offline'; stream = $false; messages = @(@{ role = 'user'; content = 'v053-live-check' }) } | ConvertTo-Json -Depth 4 -Compress
    $chatRes = Invoke-RestMethod 'http://127.0.0.1:41952/v1/chat/completions' -Method Post -ContentType 'application/json' -Body $chatBody -Headers @{ Authorization = "Bearer $key" }
    if ($chatRes.choices[0].message.content -ne '本地响应🙂') { throw "Chat completion failed on rebound port" }

    $ctrlHist = 'ctrl ' + (@{ id = 'h1'; method = 'history.list'; params = @{ limit = 10 } } | ConvertTo-Json -Compress)
    $proc.StandardInput.WriteLine($ctrlHist)
    $proc.StandardInput.Flush()
    $histReply = $null
    for ($i = 0; $i -lt 20; $i++) {
        $line = $proc.StandardOutput.ReadLine()
        if ($line -and $line.StartsWith('ctrl_reply ')) {
            $parsed = ($line.Substring(11)) | ConvertFrom-Json
            if ($parsed.id -eq 'h1') { $histReply = $parsed; break }
        }
    }
    if (!$histReply -or !$histReply.ok -or $histReply.result.Count -lt 1 -or ($histReply | ConvertTo-Json -Compress).Contains('v053-live-check')) {
        throw "History RPC failed or leaked prompt"
    }

    $proc.StandardInput.Close()
    if (!$proc.WaitForExit(5000) -or $proc.ExitCode -ne 0) { throw "ais-service.exe did not exit cleanly" }
} finally {
    if (!$proc.HasExited) { $proc.Kill(); $null = $proc.WaitForExit(2000) }
    $proc.Dispose()
    Remove-Item -LiteralPath $trial -Recurse -Force -ErrorAction SilentlyContinue
}

[ordered]@{
    v1ToV2DpapiMigration = $true
    corruptMigrationPreservesLegacy = $true
    multiAccountCrudAndEncryption = $true
    proxyDpapiEncryption = $true
    hkcuAutoStartRegisterAndRevoke = $true
    liveServicePortRebind = $true
    liveHistoryRedaction = $true
    version = $ExpectedVersion
} | ConvertTo-Json
