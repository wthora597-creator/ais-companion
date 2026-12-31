param([string]$PackageDirectory, [string]$WorkDirectory)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes
Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class CompanionUiTest {
    [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr window, uint message, IntPtr wParam, IntPtr lParam);
}
'@
$root = Split-Path -Parent $PSScriptRoot
$testRoot = if ($WorkDirectory) { (Resolve-Path -LiteralPath $WorkDirectory).Path } else { Join-Path $root '.work' }
$trial = Join-Path $testRoot ('windows-ui-test-' + [Guid]::NewGuid().ToString('N'))
$dataDirectory = Join-Path $trial 'data'
$data = Join-Path $dataDirectory 'pairing.dpapi'
$account = Join-Path $dataDirectory 'offline-account.dpapi'
$managedIndex = Join-Path $dataDirectory 'accounts-v2.json'
$launcher = Join-Path $trial 'AIS Companion.exe'
$source = Join-Path $trial 'UiTestMain.cs'
New-Item -ItemType Directory -Path $trial | Out-Null
$package = if ($PackageDirectory) { (Resolve-Path -LiteralPath $PackageDirectory).Path } else {
    $unpacked = Join-Path $trial 'package'
    Expand-Archive -LiteralPath (Join-Path $root 'dist/ais-companion-windows-x64-1.0.0.zip') -DestinationPath $unpacked
    $unpacked
}
Copy-Item -LiteralPath (Join-Path $package 'ais-service.exe') -Destination $trial
Set-Content -LiteralPath $source -Encoding UTF8 @'
using System;
using System.IO;
using System.Reflection;
using System.Text;
using System.Windows.Forms;
using AisCompanion;
internal class UiTestMain {
    [STAThread] private static void Main(string[] args) {
        string state = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "data");
        if (args.Length == 1 && args[0] == "--seed-expired") {
            new OfflineAccount(Path.Combine(state, "offline-account.dpapi")).SignIn(DateTime.UtcNow.AddHours(-25));
            return;
        }
        Application.EnableVisualStyles();
        Application.SetCompatibleTextRenderingDefault(false);
        var window = new CompanionForm(false, state, AppDomain.CurrentDomain.BaseDirectory);
        if (args.Length == 1 && args[0] == "--seed-managed") {
            window.Shown += delegate {
                const string sample = "{\"cookies\":[{\"name\":\"ais_mock_session\",\"value\":\"valid\",\"domain\":\"ais-companion.invalid\",\"path\":\"/\",\"expires\":-1}],\"origins\":[]}";
                var import = typeof(CompanionForm).GetMethod("ImportManagedBytes", BindingFlags.NonPublic | BindingFlags.Instance, null, new[] { typeof(byte[]) }, null);
                import.Invoke(window, new object[] { Encoding.UTF8.GetBytes(sample) });
            };
        }
        Application.Run(window);
    }
}
'@
$csc = Join-Path $env:WINDIR 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
& $csc /nologo /codepage:65001 /target:winexe /optimize+ /platform:x64 /main:UiTestMain `
    ('/win32manifest:' + (Join-Path $root 'windows/AISCompanion.manifest')) `
    /reference:System.Security.dll /reference:System.Windows.Forms.dll /reference:System.Drawing.dll /reference:System.Web.Extensions.dll `
    ('/out:' + $launcher) (Join-Path $root 'windows/AppConfig.cs') (Join-Path $root 'windows/Companion.cs') (Join-Path $root 'windows/ManagedAccount.cs') (Join-Path $root 'windows/BrowserKeepAliveHost.cs') (Join-Path $root 'windows/CompanionController.cs') $source
if ($LASTEXITCODE) { throw 'Companion UI test build failed' }
$endpoint = 'http://127.0.0.1:41891'
if (Get-NetTCPConnection -LocalAddress 127.0.0.1 -LocalPort 41891 -State Listen -ErrorAction SilentlyContinue) { throw 'Local port 41891 is in use.' }
$process = $null
function Find-Control([string]$text) {
    $test = [Windows.Automation.PropertyCondition]::new([Windows.Automation.AutomationElement]::NameProperty, $text)
    $window.FindFirst([Windows.Automation.TreeScope]::Descendants, $test)
}
function Invoke-Button([string]$text) {
    $item = Find-Control $text
    if (!$item) { throw "Companion control unavailable: $text" }
    if ($item.Current.ProcessId -ne $process.Id -or !$item.Current.NativeWindowHandle) {
        throw 'Unexpected button owner.'
    }
    if (![CompanionUiTest]::PostMessage([IntPtr]$item.Current.NativeWindowHandle, 0xf5, [IntPtr]::Zero, [IntPtr]::Zero)) {
        throw "Could not click companion control: $text"
    }
}
function Test-Text([string]$text) { $null -ne (Find-Control $text) }
function Open-UI([switch]$SeedManaged) {
    $script:process = if ($SeedManaged) { Start-Process -FilePath $launcher -ArgumentList '--seed-managed' -PassThru }
        else { Start-Process -FilePath $launcher -PassThru }
    $cond = [Windows.Automation.AndCondition]::new(
        [Windows.Automation.PropertyCondition]::new([Windows.Automation.AutomationElement]::ProcessIdProperty, $process.Id),
        [Windows.Automation.PropertyCondition]::new([Windows.Automation.AutomationElement]::NameProperty, 'AIS 本地伴侣')
    )
    $ms = Wait-Probe {
        $found = [Windows.Automation.AutomationElement]::RootElement.FindFirst([Windows.Automation.TreeScope]::Children, $cond)
        if ($found) { $script:window = $found; return $true }
        return $false
    }
    $ms
}
function Close-UI {
    if ($process -and !$process.HasExited) {
        if ($window -and $window.Current.NativeWindowHandle) {
            $null = [CompanionUiTest]::PostMessage([IntPtr]$window.Current.NativeWindowHandle, 0x0010, [IntPtr]::Zero, [IntPtr]::Zero)
        } else {
            $null = $process.CloseMainWindow()
        }
        if (!$process.WaitForExit(7000)) { throw 'The companion test window did not exit.' }
    }
}
function Wait-Probe([scriptblock]$test) {
    $timer = [Diagnostics.Stopwatch]::StartNew()
    do {
        try { if (& $test) { return $timer.Elapsed.TotalMilliseconds } } catch {}
        Start-Sleep -Milliseconds 60
    } while ($timer.Elapsed.TotalSeconds -lt 12)
    throw 'Companion test operation timed out'
}
function Snapshot {
    $process.Refresh()
    $worker.Refresh()
    [ordered]@{ workingSetMiB = [Math]::Round(($process.WorkingSet64 + $worker.WorkingSet64)/1MB, 2)
                privateMiB = [Math]::Round(($process.PrivateMemorySize64 + $worker.PrivateMemorySize64)/1MB, 2)
                treeCpuSeconds = [Math]::Round(($process.TotalProcessorTime.TotalSeconds + $worker.TotalProcessorTime.TotalSeconds), 4) }
}
$stage = 'initial UI'
$activeAccountText = '本地测试会话有效。启动服务后在酒馆刷新模型，选择 ais-session-fixture。'
try {
    $uiMs = Open-UI -SeedManaged
    $null = Wait-Probe { Test-Text '尚未创建本地测试会话。无需录入真实账户。' }
    $null = Wait-Probe { (Test-Path -LiteralPath $managedIndex) -and (Test-Text '账户材料已加密保存，启动服务后读取。') }
    Invoke-Button '创建测试会话'
    $null = Wait-Probe { (Test-Path -LiteralPath $account) -and (Test-Text $activeAccountText) }
    Close-UI
    $null = Open-UI
    $null = Wait-Probe { Test-Text $activeAccountText }
    $process.Refresh()
    $stoppedWindow = [ordered]@{ workingSetMiB=[Math]::Round($process.WorkingSet64 / 1MB,2); privateMiB=[Math]::Round($process.PrivateMemorySize64 / 1MB,2) }
    $stage = 'start and query service'
    Invoke-Button '启动服务'
    $startMs = Wait-Probe { (Invoke-RestMethod "$endpoint/health" -TimeoutSec 1).engine -eq 'mag-client-spidermonkey-fixture' }
    $workerPid = (Get-NetTCPConnection -LocalAddress 127.0.0.1 -LocalPort 41891 -State Listen).OwningProcess
    $worker = Get-Process -Id $workerPid
    if ($worker.Path -ne (Join-Path (Split-Path -Parent $launcher) 'ais-service.exe')) {throw 'Unexpected listener'}
    $idleStart = Snapshot
    Start-Sleep -Seconds 10
    $idleEnd = Snapshot
    if (!(Test-Path -LiteralPath $data)) { throw 'DPAPI file was not created' }
    Add-Type -AssemblyName System.Security.Cryptography.ProtectedData
    $raw = [Security.Cryptography.ProtectedData]::Unprotect(
        [IO.File]::ReadAllBytes($data), $null, [Security.Cryptography.DataProtectionScope]::CurrentUser)
    $key = [Convert]::ToBase64String($raw).TrimEnd('=').Replace('+', '-').Replace('/', '_')
    [Array]::Clear($raw, 0, $raw.Length)
    $indexJson = Get-Content -LiteralPath $managedIndex -Raw | ConvertFrom-Json
    $acctId = $indexJson.activeAccountId
    $managed = Join-Path $dataDirectory ("accounts\" + $acctId + ".dpapi")
    $ciphertext = [IO.File]::ReadAllBytes($managed)
    if ([Text.Encoding]::UTF8.GetString($ciphertext).Contains('ais_mock_session')) { throw 'Mock session was saved in plaintext' }
    $cleartext = [Security.Cryptography.ProtectedData]::Unprotect($ciphertext,
        [Text.Encoding]::UTF8.GetBytes('AIS Companion Managed Account v2:' + $acctId), [Security.Cryptography.DataProtectionScope]::CurrentUser)
    try {
        if (![Text.Encoding]::UTF8.GetString($cleartext).Contains('ais_mock_session')) { throw 'Managed DPAPI record was not restored' }
    } finally { [Array]::Clear($cleartext, 0, $cleartext.Length) }
    $model = Invoke-RestMethod "$endpoint/v1/models" -Headers @{Authorization="Bearer $key"}
    if ($model.data[0].id -ne 'ais-offline' -or $model.data.id -notcontains 'ais-session-fixture') { throw 'Wrong model list for the restored test session' }
    $body = @{ model='ais-offline'; stream=$false; messages=@(@{role='user'; content=('x'*1MB)}) } | ConvertTo-Json -Depth 4 -Compress
    $reply = Invoke-RestMethod "$endpoint/v1/chat/completions" -Method Post -ContentType 'application/json' -Body $body -Headers @{Authorization="Bearer $key"}
    if ($reply.choices[0].message.content -ne '本地响应🙂') { throw 'Wrong fixture completion' }
    $diagnostic = Invoke-RestMethod "$endpoint/v1/diagnostics" -Headers @{Authorization="Bearer $key"}
    if ($diagnostic.successful -ne 1 -or $diagnostic.core_version -notmatch '0\.3\.16' -or
        $diagnostic.request_path -ne 'mag-client-spidermonkey-fixture') { throw 'Unexpected diagnostics snapshot' }
    $stage = 'export the diagnostic report'
    Invoke-Button '导出诊断报告'
    $null = Wait-Probe { @(Get-ChildItem -LiteralPath $trial -Filter 'ais-diagnostics-*.json' -File).Count -eq 1 }
    $report = Get-ChildItem -LiteralPath $trial -Filter 'ais-diagnostics-*.json' -File
    $savedText = Get-Content -LiteralPath $report.FullName -Raw
    $savedReport = $savedText | ConvertFrom-Json
    if ($savedText.Contains($key) -or $savedText.Contains('本地响应') -or $savedReport.successful -ne 1 -or !$savedReport.fixture_session_active -or
        $savedReport.request_path -ne $diagnostic.request_path) { throw 'Bad exported diagnostic report.' }
    $afterLong = Snapshot
    $stage = 'managed account restore and invalidation'
    $null = Wait-Probe { (Invoke-RestMethod "$endpoint/v1/models" -TimeoutSec 1 -Headers @{Authorization="Bearer $key"}).data.id -contains 'ais-account-mock' }
    $mock = @{ model='ais-account-mock'; stream=$false; messages=@(@{role='user'; content='验证账户生成'}) }
    $reply = Invoke-RestMethod "$endpoint/v1/chat/completions" -Method Post -ContentType 'application/json' -Body ($mock | ConvertTo-Json -Depth 4 -Compress) -Headers @{Authorization="Bearer $key"}
    if ($reply.choices[0].message.content -ne '本地响应🙂') { throw 'Unexpected managed account completion' }
    $mock.messages[0].content = '[ais-test:auth-expired]'
    $expired = Invoke-RestMethod "$endpoint/v1/chat/completions" -Method Post -ContentType 'application/json' -Body ($mock | ConvertTo-Json -Depth 4 -Compress) -Headers @{Authorization="Bearer $key"} -SkipHttpErrorCheck -StatusCodeVariable expiredStatus
    if ($expiredStatus -ne 403 -or $expired.error.code -ne 'account_auth_expired') { throw 'Missing authentication terminal' }
    $null = Wait-Probe { Test-Text '账户登录状态已失效或已过期。请重新导入最新的 Cookie 或会话文件。' }
    $workerTCP = @(Get-NetTCPConnection -OwningProcess $workerPid -ErrorAction SilentlyContinue)
    $workerUDP = @(Get-NetUDPEndpoint -OwningProcess $workerPid -ErrorAction SilentlyContinue)
    if ($workerTCP.Count -eq 0 -or $workerUDP.Count -ne 0 -or
        @($workerTCP | Where-Object { $_.LocalAddress -ne '127.0.0.1' -or $_.RemoteAddress -notin @('0.0.0.0','127.0.0.1') }).Count -ne 0) {
        throw 'Unexpected worker socket in connection snapshot'
    }
    if ($savedText.Contains('ais_mock_session')) { throw 'Managed credential reached diagnostic export' }
    $stage = 'revoke an active worker test session'
    $sessionBody = @{ model='ais-session-fixture'; stream=$false; messages=@(@{role='user'; content='验证本地会话'}) } | ConvertTo-Json -Depth 4 -Compress
    $reply = Invoke-RestMethod "$endpoint/v1/chat/completions" -Method Post -ContentType 'application/json' -Body $sessionBody -Headers @{Authorization="Bearer $key"}
    if ($reply.model -ne 'ais-session-fixture' -or $reply.choices[0].message.content -ne '本地响应🙂') { throw 'Wrong test-session completion' }
    Invoke-Button '退出测试账户'
    $null = Wait-Probe { (Test-Text '本地测试账户已退出。') -and (Test-Path -LiteralPath $account) }
    $null = Wait-Probe { (Invoke-RestMethod "$endpoint/v1/models" -TimeoutSec 1 -Headers @{Authorization="Bearer $key"}).data.id -notcontains 'ais-session-fixture' }
    $denied = Invoke-RestMethod "$endpoint/v1/chat/completions" -Method Post -ContentType 'application/json' -Body $sessionBody -Headers @{Authorization="Bearer $key"} -SkipHttpErrorCheck -StatusCodeVariable deniedStatus
    if ($deniedStatus -ne 403 -or $denied.error.code -ne 'fixture_session_required' -or $worker.HasExited) { throw 'Signing out did not revoke only the account model' }
    $stage = 'restart and revoke pairing'
    Invoke-Button '停止服务'
    $null = Wait-Probe { $worker.HasExited }
    Invoke-Button '启动服务'
    $null = Wait-Probe { (Invoke-RestMethod "$endpoint/v1/models" -TimeoutSec 1 -Headers @{Authorization="Bearer $key"}).data[0].id -eq 'ais-offline' }
    Invoke-Button '删除密钥并停止'
    $null = Wait-Probe { !(Test-Path -LiteralPath $data) }
    $stage = 'logout, verify expiry and erase the test account'
    Close-UI
    $null = Start-Process -FilePath $launcher -ArgumentList '--seed-expired' -Wait
    $null = Open-UI
    $null = Wait-Probe { Test-Text '本地测试会话已过期，可重新创建。' }
    Invoke-Button '清除账户数据'
    $null = Wait-Probe { !(Test-Path -LiteralPath $account) -and (Test-Text '尚未创建本地测试会话。无需录入真实账户。') }
    $result = [ordered]@{ uiMs=$uiMs; clickToHealthMs=$startMs; stoppedWindow=$stoppedWindow
        initializedFixture=$idleStart; idleAfter10Seconds=$idleEnd; after1MiBRequest=$afterLong
        usedDpapi=$true; pairingPersistedAcrossServiceRestart=$true; removePairing=$true
        createTestAccount=$true; restoreTestAccount=$true; expiredTestAccount=$true; signOut=$true; eraseTestAccount=$true
        accountModelDiscoveredAndRevokedWhileRunning=$true
        managedDpapi=$true; managedValidatedAndRestored=$true; managedAuthFailureUI=$true; workerSocketSnapshot='loopback TCP only; zero UDP'
        diagnosticEndpoint=$true; redactedDiagnosticExport=$true; profile='isolated Windows test UI built from Companion.cs' }
} catch {
    throw "Windows UI regression failed at $stage. $($_.Exception.Message)"
} finally {
    try { Close-UI } catch {
        if ($process -and !$process.HasExited -and $process.Path -eq $launcher) { $process.Kill(); $null = $process.WaitForExit(3000) }
        Write-Warning $_.Exception.Message
    }
    if (Test-Path -LiteralPath $trial) { Remove-Item -LiteralPath $trial -Recurse -Force -ErrorAction SilentlyContinue }
}
$result | ConvertTo-Json -Depth 5
