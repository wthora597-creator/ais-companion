package app.ais.local.companion

import android.Manifest
import android.app.AlertDialog
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.PersistableBundle
import android.os.SystemClock
import android.text.InputFilter
import android.text.InputType
import android.view.View
import android.view.WindowManager
import android.view.inputmethod.EditorInfo
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.RadioButton
import android.widget.RadioGroup
import android.widget.TextView
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.ais.local.companion.ui.*
import app.ais.local.companion.ui.components.BionicSymbolGlyph
import app.ais.local.companion.ui.components.BionicSymbolId
import app.ais.local.companion.ui.components.StatusDiamondBadge
import app.ais.local.companion.ui.components.StatusTone
import app.ais.local.companion.ui.screens.*
import app.ais.local.companion.ui.theme.MineralBloomTheme
import app.ais.local.companion.ui.theme.MineralColors
import app.ais.local.companion.ui.theme.MineralMetrics
import org.json.JSONException
import org.json.JSONObject
import java.nio.charset.StandardCharsets
import java.util.Arrays
import java.util.function.Consumer

class MainActivity : ComponentActivity() {
    companion object {
        private const val NOTIFICATIONS = 1
        private const val EXPORT = 2
        private const val IMPORT_ACCOUNT = 3
        private var copyVersion = 0
        private var pairingCopiedAt = 0L
        private var pendingClipboardClear = false
    }

    private lateinit var controller: CompanionController
    private val handler = Handler(Looper.getMainLooper())
    private var resumed = false
    private var pendingReport: String? = null
    private var pendingImportAddAsNew = true
    private var pendingImportDisplayName = ""

    private val uiState = mutableStateOf(CompanionUiSnapshot())

    private val serviceListener = Runnable { refreshCoreSnapshot() }
    private val eventListener = Consumer<JSONObject> { evt ->
        val type = evt.optString("type")
        if (type == "service_state_changed" || type == "account_state_changed" || type == "config_changed" || type == "events_overflow") {
            bumpGleam()
            refreshAll()
        } else if (type == "model_state_changed") {
            val payload = evt.optJSONObject("payload")
            val models = parseModelItems(payload?.optJSONArray("models"))
            uiState.value = uiState.value.copy(models = models, gleamKey = uiState.value.gleamKey + 1)
        } else if (type == "update_state_changed") {
            val payload = evt.optJSONObject("payload")
            if (payload != null) uiState.value = uiState.value.copy(updateStatus = payload)
        } else if (type == "queue_state_changed") {
            val q = evt.optJSONObject("payload")
            if (q != null) {
                uiState.value = uiState.value.copy(
                    queueRunning = q.optInt("running", 0),
                    queueQueued = q.optInt("queued", 0),
                    queueMaxSize = q.optInt("max_queue_size", uiState.value.queueMaxSize),
                    currentModel = q.optString("current_model", ""),
                )
            }
        }
    }

    private val countdownTick: Runnable = object : Runnable {
        override fun run() {
            if (!pendingClipboardClear) {
                if (uiState.value.clipboardCountdownSec != 0) {
                    uiState.value = uiState.value.copy(clipboardCountdownSec = 0)
                }
                return
            }
            val remainingMs = 60_000L - (SystemClock.elapsedRealtime() - pairingCopiedAt)
            if (remainingMs <= 0L) {
                if (resumed && hasWindowFocus()) clearPairingClipboard(copyVersion)
                uiState.value = uiState.value.copy(clipboardCountdownSec = 0)
            } else {
                uiState.value = uiState.value.copy(clipboardCountdownSec = ((remainingMs + 999L) / 1000L).toInt())
                handler.postDelayed(this, 1000L)
            }
        }
    }

    private val pollAccountVerify = Runnable { refreshManagedAndModels() }

    private fun installedVersion(): String {
        return try {
            packageManager.getPackageInfo(packageName, 0).versionName ?: ""
        } catch (_: PackageManager.NameNotFoundException) {
            ""
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge(
            statusBarStyle = SystemBarStyle.dark(0xFF1C1B20.toInt()),
            navigationBarStyle = SystemBarStyle.dark(0xFF1C1B20.toInt()),
        )
        super.onCreate(savedInstanceState)
        if (savedInstanceState != null) {
            pendingReport = savedInstanceState.getString("report")
        }
        controller = CompanionController(this)
        val ver = installedVersion()
        val rt = if (BuildConfig.HAS_MAG_RUNTIME) "Mag Client + SpiderMonkey" else "Mag 接收侧夹具"
        uiState.value = uiState.value.copy(
            versionName = ver,
            runtimeLabel = rt,
            listenPort = controller.listenPort,
            baseUrl = controller.baseUrl,
        )

        setContent {
            MineralBloomTheme {
                MineralCompanionApp()
            }
        }
    }

    @Composable
    private fun MineralCompanionApp() {
        val ui by uiState
        var selectedTab by remember { mutableStateOf(MobileTab.Overview) }
        val config = LocalConfiguration.current
        val useRail = config.screenWidthDp >= 600

        LaunchedEffect(selectedTab) {
            when (selectedTab) {
                MobileTab.Models -> loadModels()
                MobileTab.Diagnostics -> refreshDiagnostics(false)
                MobileTab.Accounts -> refreshAccountsList()
                else -> {}
            }
        }

        val screenContent: @Composable (Modifier) -> Unit = { mod ->
            Box(modifier = mod.background(MineralColors.Charcoal900)) {
                when (selectedTab) {
                    MobileTab.Overview -> OverviewScreen(
                        ui = ui,
                        onStartService = ::requestStart,
                        onStopService = { controller.stopService(); bumpGleam() },
                        onRecoverService = {
                            controller.recoverService("manual_recover", false) {
                                bumpGleam()
                                toast("已触发连接恢复")
                                refreshAll()
                            }
                        },
                        onCopyEndpoint = {
                            copyToClipboard("AIS 本地端点", controller.baseUrl, false)
                            bumpGleam()
                            toast("已复制 API 地址")
                        },
                        onCopyPairingKey = {
                            controller.getPairingKey { key ->
                                if (key.isNullOrBlank()) {
                                    toast("无法读取密钥，请先重置配对密钥。")
                                } else {
                                    copyToClipboard("AIS 配对密钥", key, true)
                                    bumpGleam()
                                    toast("已复制配对密钥（60 秒后自动清空）")
                                }
                            }
                        },
                        onFetchPairingKey = { cb -> controller.getPairingKey { cb(it) } },
                        onForgetPairing = {
                            clearPairingClipboard()
                            controller.forgetPairing {
                                bumpGleam()
                                toast("已撤销配对密钥并停止服务")
                                refreshAll()
                            }
                        },
                        onCancelActive = {
                            controller.cancelActiveRequest {
                                toast("已请求中止当前在途生成")
                                refreshAll()
                            }
                        },
                        onSignInOffline = {
                            controller.signInOfflineTestSession { refreshOfflineSession(); toast("已启用 24 小时离线测试会话") }
                        },
                        onClearOffline = {
                            controller.clearOfflineTestSession { refreshOfflineSession(); toast("已清除测试账户数据") }
                        },
                        onNavigate = { selectedTab = it },
                    )

                    MobileTab.Accounts -> AccountsScreen(
                        ui = ui,
                        onOpenAiStudio = ::openGoogleAiStudio,
                        onPickSessionFile = { addNew, name ->
                            pendingImportAddAsNew = addNew
                            pendingImportDisplayName = name
                            pickAccountFile()
                        },
                        onOpenSecurePasteDialog = ::openSecureCookieDialog,
                        onSwitchAccount = ::switchManagedAccount,
                        onVerifyAccount = { id, isActive ->
                            if (!ui.isRunningLike) {
                                toast("请先启动本机服务。")
                            } else if (isActive) {
                                controller.refreshActiveAccount {
                                    bumpGleam()
                                    toast("已触发在线验证与模型刷新")
                                    refreshAll()
                                }
                            } else {
                                controller.verifyAccount(id) {
                                    bumpGleam()
                                    toast("账户验证完成")
                                    refreshAll()
                                }
                            }
                        },
                        onRenameAccount = { id, name ->
                            controller.renameAccountAsync(id, name) { reply ->
                                if (reply.optBoolean("ok")) {
                                    toast("已重命名账户")
                                    refreshAccountsList()
                                } else {
                                    toast("重命名失败")
                                }
                            }
                        },
                        onClearCache = { id ->
                            controller.clearAccountCache(id) {
                                bumpGleam()
                                toast("已清除当前账户会话缓存")
                            }
                        },
                        onDeleteAccount = { id ->
                            controller.deleteAccount(id, true) { ok ->
                                toast(if (ok) "已删除账户" else "删除账户失败")
                                refreshAll()
                            }
                        },
                        onClearAllAccounts = {
                            controller.clearAccounts {
                                toast("已清除全部本机账户")
                                refreshAll()
                            }
                        },
                    )

                    MobileTab.Models -> ModelsScreen(
                        ui = ui,
                        onRefreshCatalog = {
                            controller.refreshActiveAccount {
                                bumpGleam()
                                toast("已刷新模型目录")
                                loadModels()
                            }
                        },
                        onToggleHidden = { model, hidden ->
                            controller.setModelHidden(model.accountId, model.id, hidden) { reply ->
                                if (reply.optBoolean("ok")) {
                                    val arr = reply.optJSONObject("result")?.optJSONArray("models")
                                    if (arr != null) uiState.value = uiState.value.copy(models = parseModelItems(arr))
                                    else loadModels()
                                    bumpGleam()
                                } else {
                                    toast("更新模型显示状态失败")
                                }
                            }
                        },
                        onResetStates = { includeHidden ->
                            val activeId = ui.accounts.firstOrNull { it.active }?.id ?: ""
                            controller.resetModelStates(activeId, includeHidden) {
                                bumpGleam()
                                toast(if (includeHidden) "已恢复全部模型显示" else "已重置模型冷却状态")
                                loadModels()
                            }
                        },
                    )

                    MobileTab.Network -> NetworkScreen(
                        ui = ui,
                        onSavePortAndQueue = { port, qMax, qTimeout ->
                            if (port !in 1024..65535) {
                                toast("监听端口必须在 1024–65535 之间")
                                return@NetworkScreen
                            }
                            if (qMax !in 0..32 || qTimeout !in 1..300) {
                                toast("队列容量须为 0–32，超时须为 1–300 秒")
                                return@NetworkScreen
                            }
                            if (port != ui.listenPort) {
                                controller.updateListenPort(port) { reply ->
                                    if (reply.optBoolean("ok")) {
                                        bumpGleam()
                                        toast("端口已更新为 $port，请在酒馆同步更新 API 地址。")
                                    } else {
                                        toast("端口更新失败（可能被占用），已保留原端口。")
                                    }
                                    refreshAll()
                                }
                            }
                            controller.updateSchedulerConfig(qMax, qTimeout) {
                                bumpGleam()
                                toast("调度队列配置已保存")
                                refreshAll()
                            }
                        },
                        onTestProxy = { proxy, cb ->
                            controller.testProxyConfig(proxy) { reply ->
                                if (reply.optBoolean("ok")) {
                                    val res = reply.optJSONObject("result")
                                    cb(res?.optBoolean("ok", true) ?: true, res?.optString("message", "代理连通性正常") ?: "代理连通性正常")
                                } else {
                                    cb(false, reply.optString("error", "代理测试失败，请确认服务已启动。"))
                                }
                            }
                        },
                        onSaveProxy = { proxy, preserveAuth ->
                            controller.updateProxyConfig(proxy, false, preserveAuth) { reply ->
                                if (reply.optBoolean("ok")) {
                                    bumpGleam()
                                    toast("上游代理已加密保存并应用")
                                    refreshAll()
                                } else {
                                    toast("代理配置无效，未应用。")
                                }
                            }
                        },
                        onResetProxy = {
                            controller.resetProxyConfig {
                                bumpGleam()
                                toast("已恢复为默认跟随系统代理")
                                refreshAll()
                            }
                        },
                    )

                    MobileTab.Diagnostics -> DiagnosticsScreen(
                        ui = ui,
                        onRefreshDiagnostics = { probe ->
                            refreshDiagnostics(probe)
                            bumpGleam()
                            toast("诊断快照已刷新")
                        },
                        onExportDiagnostics = ::startExportDiagnostics,
                        onClearHistory = {
                            controller.clearRequestHistory {
                                uiState.value = uiState.value.copy(history = emptyList())
                                toast("已清空请求历史")
                            }
                        },
                        onExplainError = { code, cb ->
                            controller.explainError(code) { reply ->
                                cb(reply.optJSONObject("result"))
                            }
                        },
                        onCheckUpdates = { chan ->
                            controller.checkForUpdates(chan) { reply ->
                                if (reply.optBoolean("ok")) {
                                    val res = reply.optJSONObject("result")
                                    uiState.value = uiState.value.copy(updateStatus = res)
                                    bumpGleam()
                                    val avail = res?.optJSONObject("info")?.optBoolean("update_available") == true
                                    toast(if (avail) "发现新版本" else "当前已是最新版本")
                                } else {
                                    toast(reply.optString("error", "检查更新失败"))
                                }
                            }
                        },
                        onDownloadUpdate = { url, name, sha ->
                            controller.downloadUpdate(url, name, sha) { reply ->
                                if (reply.optBoolean("ok")) {
                                    uiState.value = uiState.value.copy(updateStatus = reply.optJSONObject("result"))
                                    toast("已启动后台下载与 SHA-256 校验")
                                } else {
                                    toast(reply.optString("error", "下载启动失败"))
                                }
                            }
                        },
                        onCancelUpdate = {
                            controller.cancelUpdateDownload { reply ->
                                uiState.value = uiState.value.copy(updateStatus = reply.optJSONObject("result"))
                                toast("已取消下载")
                            }
                        },
                        onInstallDownloadedApk = { path, sha ->
                            controller.installDownloadedApk(this@MainActivity, path, sha) { reply ->
                                if (!reply.optBoolean("ok")) {
                                    toast(reply.optString("error", "APK 校验失败或无法唤起系统安装器"))
                                }
                            }
                        },
                    )
                }
            }
        }

        if (useRail) {
            // Landscape / Tablet Left Monolith Rail
            Row(
                modifier = Modifier
                    .fillMaxSize()
                    .background(MineralColors.Charcoal900)
                    .windowInsetsPadding(WindowInsets.safeDrawing),
            ) {
                Column(
                    modifier = Modifier
                        .width(80.dp)
                        .fillMaxHeight()
                        .background(MineralColors.Charcoal850),
                    horizontalAlignment = Alignment.CenterHorizontally,
                ) {
                    val (_, railTone) = serviceStateUi(ui.serviceState)
                    val railDotColor = when (railTone) {
                        StatusTone.OK -> MineralColors.StatusOkText
                        StatusTone.WARN -> MineralColors.StatusWarnText
                        StatusTone.ERROR -> MineralColors.StatusErrorText
                        StatusTone.BRAND -> MineralColors.MistViolet300
                        StatusTone.IDLE -> MineralColors.StatusIdleText
                    }
                    Row(
                        modifier = Modifier.padding(vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        BionicSymbolGlyph(symbol = BionicSymbolId.BrandMark, size = 24.dp, gleamKey = ui.gleamKey)
                        Box(
                            modifier = Modifier
                                .size(6.dp)
                                .rotate(45f)
                                .background(railDotColor),
                        )
                    }
                    HorizontalDivider(thickness = 1.dp, color = MineralColors.Groove)
                    Column(
                        modifier = Modifier
                            .weight(1f)
                            .verticalScroll(rememberScrollState())
                            .padding(vertical = 4.dp, horizontal = 6.dp),
                        verticalArrangement = Arrangement.spacedBy(2.dp),
                    ) {
                        MobileTab.entries.forEach { tab ->
                            val active = tab == selectedTab
                            val shape = RoundedCornerShape(MineralMetrics.RadiusSm)
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .defaultMinSize(minHeight = 46.dp)
                                    .clip(shape)
                                    .background(if (active) MineralColors.Ceramic800 else androidx.compose.ui.graphics.Color.Transparent)
                                    .border(1.dp, if (active) MineralColors.AccentRim else androidx.compose.ui.graphics.Color.Transparent, shape)
                                    .clickable { selectedTab = tab }
                                    .padding(vertical = 4.dp),
                                horizontalAlignment = Alignment.CenterHorizontally,
                                verticalArrangement = Arrangement.Center,
                            ) {
                                Text(
                                    tab.index,
                                    fontFamily = FontFamily.Monospace,
                                    fontSize = 9.5.sp,
                                    color = if (active) MineralColors.MistViolet300 else MineralColors.Ash500,
                                )
                                Text(
                                    tab.label,
                                    fontSize = 11.sp,
                                    fontWeight = if (active) FontWeight.SemiBold else FontWeight.Normal,
                                    color = if (active) MineralColors.Bone100 else MineralColors.Ash400,
                                )
                            }
                        }
                    }
                }
                Box(modifier = Modifier.width(1.dp).fillMaxHeight().background(MineralColors.Groove))
                screenContent(Modifier.weight(1f).fillMaxHeight())
            }
        } else {
            // Portrait Top Brand Strip + Content + Etched Bottom Ceramic Bar
            Column(
                modifier = Modifier
                    .fillMaxSize()
                    .background(MineralColors.Charcoal900)
                    .statusBarsPadding(),
            ) {
                // Compact Top Monolith Bar
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(MineralColors.Charcoal850)
                        .padding(horizontal = 16.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        BionicSymbolGlyph(symbol = BionicSymbolId.BrandMark, size = 24.dp, gleamKey = ui.gleamKey)
                        Text(
                            text = "AIS 本地伴侣",
                            fontSize = 14.5.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = MineralColors.Bone100,
                        )
                    }
                    val (lbl, tone) = serviceStateUi(ui.serviceState)
                    StatusDiamondBadge(label = lbl, tone = tone)
                }
                HorizontalDivider(thickness = 1.dp, color = MineralColors.Groove)

                screenContent(Modifier.weight(1f).fillMaxWidth())

                // Etched Bottom Navigation Bar
                HorizontalDivider(thickness = 1.dp, color = MineralColors.Etched)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(MineralColors.Charcoal850)
                        .navigationBarsPadding()
                        .height(MineralMetrics.BottomBarHeight)
                        .padding(horizontal = 6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MobileTab.entries.forEach { tab ->
                        val active = tab == selectedTab
                        Column(
                            modifier = Modifier
                                .weight(1f)
                                .fillMaxHeight()
                                .clickable { selectedTab = tab },
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.Center,
                        ) {
                            Box(
                                modifier = Modifier
                                    .width(24.dp)
                                    .height(2.dp)
                                    .background(if (active) MineralColors.MistViolet300 else androidx.compose.ui.graphics.Color.Transparent),
                            )
                            Spacer(Modifier.height(6.dp))
                            Text(
                                text = tab.index,
                                fontFamily = FontFamily.Monospace,
                                fontSize = 10.sp,
                                color = if (active) MineralColors.MistViolet300 else MineralColors.Ash500,
                            )
                            Text(
                                text = tab.label,
                                fontSize = 11.5.sp,
                                fontWeight = if (active) FontWeight.SemiBold else FontWeight.Normal,
                                color = if (active) MineralColors.Bone100 else MineralColors.Ash400,
                            )
                        }
                    }
                }
            }
        }
    }

    // --- Lifecycle & Data Sync ---

    override fun onResume() {
        super.onResume()
        resumed = true
        controller.addServiceListener(serviceListener)
        controller.addControlEventListener(eventListener)
        if ("stopped" == CompanionService.state && CompanionService.wasRunning(this) &&
            getSharedPreferences("companion-service", MODE_PRIVATE).getBoolean("boot_recovery_deferred", false)
        ) {
            controller.startService()
        }
        refreshAll()
        flushPendingClipboardClear()
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus) flushPendingClipboardClear()
    }

    override fun onPause() {
        resumed = false
        controller.removeServiceListener(serviceListener)
        controller.removeControlEventListener(eventListener)
        handler.removeCallbacks(pollAccountVerify)
        handler.removeCallbacks(countdownTick)
        super.onPause()
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        if (pendingReport != null) outState.putString("report", pendingReport)
    }

    private fun bumpGleam() {
        uiState.value = uiState.value.copy(gleamKey = uiState.value.gleamKey + 1)
    }

    private fun refreshAll() {
        refreshCoreSnapshot()
        refreshAccountsList()
        refreshOfflineSession()
        refreshManagedAndModels()
        refreshDiagnostics(false)
    }

    private fun refreshCoreSnapshot() {
        val st = CompanionService.state
        val msg = if ("stopped" == st && CompanionService.wasRunning(this)) {
            "上次服务已结束。点击启动可恢复连接。"
        } else {
            CompanionService.status
        }
        val svcCfg = ConfigVault.loadServiceConfig(this)
        val proxyCfg = ConfigVault.loadProxy(this)
        uiState.value = uiState.value.copy(
            serviceState = st,
            serviceMessage = msg,
            listenPort = svcCfg.listenPort,
            baseUrl = CompanionService.currentEndpoint(this),
            queueMaxSize = svcCfg.queueMaxSize,
            queueTimeoutSec = svcCfg.queueTimeoutSec,
            proxy = proxyCfg,
        )
        controller.getServiceStatus { reply ->
            if (!resumed || !reply.optBoolean("ok")) return@getServiceStatus
            val res = reply.optJSONObject("result") ?: return@getServiceStatus
            val q = res.optJSONObject("queue")
            val acct = res.optJSONObject("account")
            val upd = res.optJSONObject("update")
            uiState.value = uiState.value.copy(
                uptimeMs = res.optLong("uptime_ms", uiState.value.uptimeMs),
                queueRunning = q?.optInt("running", 0) ?: 0,
                queueQueued = q?.optInt("queued", 0) ?: 0,
                currentModel = q?.optString("current_model", "") ?: "",
                activeAccountState = acct?.optString("state", uiState.value.activeAccountState) ?: uiState.value.activeAccountState,
                activeAccountModels = acct?.optInt("model_count", uiState.value.activeAccountModels) ?: uiState.value.activeAccountModels,
                activeDeviceBound = acct?.optBoolean("device_bound", uiState.value.activeDeviceBound) ?: uiState.value.activeDeviceBound,
                updateStatus = upd ?: uiState.value.updateStatus,
            )
        }
    }

    private fun refreshAccountsList() {
        controller.listAccountsAsync { list ->
            if (!resumed) return@listAccountsAsync
            uiState.value = uiState.value.copy(
                accounts = list,
                indexUnreadable = controller.isAccountIndexUnreadable,
            )
        }
    }

    private fun refreshOfflineSession() {
        controller.getOfflineTestSession { obj ->
            if (!resumed) return@getOfflineTestSession
            uiState.value = uiState.value.copy(
                offlineState = obj.optString("state", "signed_out"),
                offlineExpiresAtMs = obj.optLong("expires_at_ms", 0L),
            )
        }
    }

    private fun refreshManagedAndModels() {
        handler.removeCallbacks(pollAccountVerify)
        CompanionService.managedAccountStatus(this) { status ->
            if (!resumed) return@managedAccountStatus
            uiState.value = uiState.value.copy(
                activeAccountState = status,
                activeAccountModels = CompanionService.managedModelCount(),
                activeDeviceBound = CompanionService.isManagedDeviceBound(),
            )
            if (status == "verifying" || status == "online_ready" || status == "mock_ready") {
                loadModels()
            }
            if (status == "verifying") {
                handler.postDelayed(pollAccountVerify, 1500L)
            }
        }
    }

    private fun loadModels() {
        if (!CompanionService.isRunningLikeState(CompanionService.state)) return
        controller.listModels("") { reply ->
            if (!resumed || !reply.optBoolean("ok")) return@listModels
            uiState.value = uiState.value.copy(models = parseModelItems(reply.optJSONArray("result")))
        }
    }

    private fun refreshDiagnostics(probeNetwork: Boolean) {
        controller.getDiagnostics { report ->
            if (!resumed || report == null) return@getDiagnostics
            val env = report.optJSONObject("account_environment")
            uiState.value = uiState.value.copy(
                diagnostics = report,
                envTimezone = env?.optString("timezone", "") ?: "",
                envLocale = env?.optString("locale", "") ?: "",
                envSource = env?.optString("timezone_source", "") ?: "",
            )
        }
        if (CompanionService.isRunningLikeState(CompanionService.state)) {
            controller.healthCheck(probeNetwork) { reply ->
                if (resumed && reply.optBoolean("ok")) {
                    uiState.value = uiState.value.copy(health = reply.optJSONObject("result"))
                }
            }
            controller.listRequestHistory(40) { reply ->
                if (resumed && reply.optBoolean("ok")) {
                    uiState.value = uiState.value.copy(history = parseHistoryItems(reply.optJSONArray("result")))
                }
            }
        }
    }

    // --- Platform Intents, Security & Clipboard ---

    private fun requestStart() {
        if (Build.VERSION.SDK_INT >= 33 &&
            checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED &&
            !getPreferences(MODE_PRIVATE).getBoolean("notification_prompted", false)
        ) {
            getPreferences(MODE_PRIVATE).edit().putBoolean("notification_prompted", true).apply()
            requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), NOTIFICATIONS)
            return
        }
        if (!controller.startService()) {
            toast("Android 拒绝了前台服务操作，请在应用前台重试。")
        } else {
            bumpGleam()
        }
    }

    @Suppress("DEPRECATION", "OVERRIDE_DEPRECATION")
    override fun onRequestPermissionsResult(requestCode: Int, permissions: Array<String>, grantResults: IntArray) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults)
        if (requestCode == NOTIFICATIONS) {
            controller.startService()
            bumpGleam()
        }
    }

    private fun openGoogleAiStudio() {
        val browser = Intent(Intent.ACTION_VIEW, Uri.parse("https://aistudio.google.com/"))
        browser.addCategory(Intent.CATEGORY_BROWSABLE)
        try {
            startActivity(browser)
        } catch (_: Exception) {
            toast("无法打开浏览器。请在浏览器中访问 aistudio.google.com。")
        }
    }

    @Suppress("DEPRECATION")
    private fun pickAccountFile() {
        val picker = Intent(Intent.ACTION_GET_CONTENT).setType("*/*")
            .addCategory(Intent.CATEGORY_OPENABLE).putExtra(Intent.EXTRA_LOCAL_ONLY, true)
        try {
            startActivityForResult(picker, IMPORT_ACCOUNT)
        } catch (_: Exception) {
            toast("无法打开本机文件选择器。")
        }
    }

    private fun openSecureCookieDialog(hasExisting: Boolean) {
        val dp = resources.displayMetrics.density
        val pad = (18 * dp).toInt()
        val container = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(pad, pad / 2, pad, pad / 2)
        }

        val addNewRadio = RadioButton(this).apply { text = "作为新账户添加并启用"; isChecked = true }
        val updateRadio = RadioButton(this).apply { text = "更新当前活动账户凭据" }
        if (hasExisting) {
            val rg = RadioGroup(this).apply {
                orientation = RadioGroup.VERTICAL
                addView(addNewRadio)
                addView(updateRadio)
            }
            container.addView(rg)
        }

        val nameInput = EditText(this).apply {
            hint = "账户名称（可选，留空自动编号）"
            isSingleLine = true
            filters = arrayOf(InputFilter.LengthFilter(64))
        }
        container.addView(nameInput)

        val cookieInput = EditText(this).apply {
            hint = "粘贴 Cookie / JSON（默认掩码，防截屏）"
            isSingleLine = true
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
            imeOptions = EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING or EditorInfo.IME_FLAG_NO_EXTRACT_UI
            importantForAutofill = View.IMPORTANT_FOR_AUTOFILL_NO
            isSaveEnabled = false
            filters = arrayOf(InputFilter.LengthFilter(ManagedAccountVault.MAX_BYTES))
        }
        container.addView(cookieInput)

        val dialog = AlertDialog.Builder(this)
            .setTitle("输入自己的 Cookie")
            .setMessage("凭据仅保存在本机 Keystore 加密存储，启动服务后直连 Google AI Studio 验证。")
            .setView(container)
            .setNegativeButton("取消", null)
            .setPositiveButton("加密导入") { _, _ ->
                val bytes = cookieInput.text.toString().toByteArray(StandardCharsets.UTF_8)
                val addNew = !hasExisting || addNewRadio.isChecked
                val displayName = nameInput.text.toString().trim()
                cookieInput.text.clear()
                importManagedBytes(displayName.ifEmpty { null }, addNew, bytes)
            }
            .create()
        dialog.setOnDismissListener { cookieInput.text.clear() }
        dialog.window?.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        dialog.show()
    }

    private fun importManagedBytes(displayName: String?, addAsNew: Boolean, rawBytes: ByteArray) {
        CompanionService.importManagedAccount(this, displayName, addAsNew, { rawBytes }) { result ->
            Arrays.fill(rawBytes, 0.toByte())
            handleImportResult(result)
        }
    }

    private fun handleImportResult(result: String?) {
        if (!resumed) return
        val deviceBoundNotice = result != null && result.endsWith(":bound")
        val state = if (deviceBoundNotice) result!!.removeSuffix(":bound") else result ?: "unavailable"
        when (state) {
            "invalid" -> toast("无法识别会话格式、缺少所需 Google Cookie，或文件超过 256 KiB。")
            "unsupported" -> toast("当前构建不支持此会话类型（如外部浏览器自动续签扩展）。")
            "expired" -> toast("此虚拟会话已失效。")
            "unavailable" -> toast("无法读取、保存或恢复本机账户。")
            else -> {
                bumpGleam()
                toast("账户已加密导入")
            }
        }
        if (deviceBoundNotice && !isFinishing && !isDestroyed) {
            AlertDialog.Builder(this)
                .setTitle("已导入设备绑定会话")
                .setMessage("检测到此 Cookie 含设备绑定字段（__Secure-1PSIDRTS），已放行并继续验证。\n\n该会话绑定原浏览器设备，通常约 2 小时后可能失效，失效后重新导出导入即可；如需更长有效期，建议改用 Firefox 或无痕窗口重新登录 Google AI Studio 后导出。")
                .setPositiveButton("知道了", null)
                .show()
        }
        refreshAll()
    }

    private fun switchManagedAccount(accountId: String, forceCancel: Boolean) {
        controller.switchActiveAccount(accountId, forceCancel) { reply ->
            if (isFinishing || isDestroyed) return@switchActiveAccount
            if (!reply.optBoolean("ok") && "busy" == reply.optString("error_code")) {
                AlertDialog.Builder(this)
                    .setTitle("账户忙碌")
                    .setMessage("当前账户仍有进行中或排队中的请求，是否取消并切换？")
                    .setNegativeButton("取消", null)
                    .setPositiveButton("取消并切换") { _, _ -> switchManagedAccount(accountId, true) }
                    .show()
            } else {
                bumpGleam()
                refreshAll()
            }
        }
    }

    @Suppress("DEPRECATION")
    private fun startExportDiagnostics() {
        controller.getDiagnostics { report ->
            if (!resumed || isFinishing) return@getDiagnostics
            if (report == null) {
                toast("无法读取诊断，请重试。")
                return@getDiagnostics
            }
            try {
                pendingReport = report.toString(2) + "\n"
                val picker = Intent(Intent.ACTION_CREATE_DOCUMENT)
                    .addCategory(Intent.CATEGORY_OPENABLE)
                    .setType("application/json")
                    .putExtra(Intent.EXTRA_TITLE, "ais-diagnostics.json")
                startActivityForResult(picker, EXPORT)
            } catch (_: Exception) {
                pendingReport = null
                toast("无法打开文件保存界面。")
            }
        }
    }

    @Suppress("DEPRECATION", "OVERRIDE_DEPRECATION")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode == IMPORT_ACCOUNT) {
            if (resultCode == RESULT_OK && data?.data != null) {
                val uri = data.data!!
                val addNew = pendingImportAddAsNew
                val name = pendingImportDisplayName.ifEmpty { null }
                CompanionService.importManagedAccount(this, name, addNew, { app ->
                    ManagedAccountVault.readBounded(app.contentResolver.openInputStream(uri), ManagedAccountVault.MAX_BYTES)
                }) { result ->
                    handleImportResult(result)
                }
            }
            return
        }
        if (requestCode != EXPORT) return
        val report = pendingReport
        pendingReport = null
        if (resultCode != RESULT_OK || data?.data == null || report == null) return
        controller.saveDiagnostics(data.data, report) { saved ->
            toast(if (saved) "已导出脱敏诊断报告" else "文件保存失败，请重试。")
        }
    }

    private fun copyToClipboard(label: String, value: String, sensitive: Boolean) {
        val clip = ClipData.newPlainText(label, value)
        if (sensitive) {
            val flags = PersistableBundle()
            flags.putBoolean("android.content.extra.IS_SENSITIVE", true)
            flags.putInt("aisCopyVersion", ++copyVersion)
            clip.description.extras = flags
            pairingCopiedAt = SystemClock.elapsedRealtime()
            pendingClipboardClear = true
            handler.removeCallbacks(countdownTick)
            handler.post(countdownTick)
        }
        getSystemService(ClipboardManager::class.java)?.setPrimaryClip(clip)
    }

    private fun flushPendingClipboardClear() {
        handler.removeCallbacks(countdownTick)
        if (!pendingClipboardClear || !resumed || !hasWindowFocus()) return
        val remaining = 60_000L - (SystemClock.elapsedRealtime() - pairingCopiedAt)
        if (remaining > 0L) {
            handler.post(countdownTick)
        } else {
            clearPairingClipboard(copyVersion)
            uiState.value = uiState.value.copy(clipboardCountdownSec = 0)
        }
    }

    private fun clearPairingClipboard() {
        pendingClipboardClear = false
        clearPairingClipboard(0)
        uiState.value = uiState.value.copy(clipboardCountdownSec = 0)
    }

    private fun clearPairingClipboard(version: Int) {
        pendingClipboardClear = false
        val clipboard = getSystemService(ClipboardManager::class.java) ?: return
        val description = clipboard.primaryClipDescription ?: return
        if ("AIS 配对密钥" != description.label?.toString()) return
        if (version != 0 && (description.extras == null || description.extras.getInt("aisCopyVersion") != version)) return
        if (Build.VERSION.SDK_INT >= 28) clipboard.clearPrimaryClip()
        else clipboard.setPrimaryClip(ClipData.newPlainText("", ""))
    }

    private fun toast(message: String) {
        Toast.makeText(this, message, Toast.LENGTH_SHORT).show()
    }
}
