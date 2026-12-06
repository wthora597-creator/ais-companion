package app.ais.local.companion.ui.screens

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.ais.local.companion.ConfigVault
import app.ais.local.companion.ui.CompanionUiSnapshot
import app.ais.local.companion.ui.components.*
import app.ais.local.companion.ui.theme.MineralColors
import app.ais.local.companion.ui.theme.MineralMetrics

@Composable
fun NetworkScreen(
    ui: CompanionUiSnapshot,
    onSavePortAndQueue: (port: Int, queueMax: Int, queueTimeoutSec: Int) -> Unit,
    onTestProxy: (ConfigVault.ProxySettings, (Boolean, String) -> Unit) -> Unit,
    onSaveProxy: (ConfigVault.ProxySettings, preserveAuth: Boolean) -> Unit,
    onResetProxy: () -> Unit,
) {
    var portText by remember(ui.listenPort) { mutableStateOf(ui.listenPort.toString()) }
    var queueMaxText by remember(ui.queueMaxSize) { mutableStateOf(ui.queueMaxSize.toString()) }
    var queueTimeoutText by remember(ui.queueTimeoutSec) { mutableStateOf(ui.queueTimeoutSec.toString()) }

    var proxyMode by remember(ui.proxy.mode) { mutableStateOf(ui.proxy.mode.ifBlank { "system" }) }
    var proxyScheme by remember(ui.proxy.scheme, ui.proxy.mode) {
        mutableStateOf(ui.proxy.scheme.ifBlank { if (ui.proxy.mode == "socks5") "socks5" else "http" })
    }
    var proxyHost by remember(ui.proxy.host) { mutableStateOf(ui.proxy.host) }
    var proxyPort by remember(ui.proxy.port) { mutableStateOf(if (ui.proxy.port > 0) ui.proxy.port.toString() else "") }
    var proxyUser by remember(ui.proxy.username) { mutableStateOf("") }
    var proxyPass by remember(ui.proxy.password) { mutableStateOf("") }
    var authEdited by remember(ui.proxy) { mutableStateOf(false) }

    val hasSavedAuth = ui.proxy.username.isNotEmpty() || ui.proxy.password.isNotEmpty()
    val isCustom = proxyMode == "http" || proxyMode == "socks5"

    var testing by remember { mutableStateOf(false) }
    var testResult by remember { mutableStateOf<Pair<Boolean, String>?>(null) }

    fun buildProxy(): ConfigVault.ProxySettings = ConfigVault.ProxySettings().apply {
        mode = proxyMode
        scheme = if (proxyMode == "socks5") "socks5" else proxyScheme.ifBlank { "http" }
        host = proxyHost.trim()
        port = proxyPort.trim().toIntOrNull() ?: 0
        username = if (!authEdited && hasSavedAuth) ui.proxy.username else proxyUser
        password = if (!authEdited && hasSavedAuth) ui.proxy.password else proxyPass
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .imePadding()
            .padding(horizontal = MineralMetrics.OuterPadding)
            .padding(bottom = 28.dp),
    ) {
        MonolithEditorialHeader(
            index = "04",
            sectionName = "导管拓扑",
            subTag = "端口 · 代理 · 队列",
            title = "网络与调度配置",
            subtitle = "修改严格环回监听端口、有界 FIFO 队列以及上游代理（凭据以 Android Keystore 加密存储）。",
            symbol = BionicSymbolId.Network,
            gleamKey = ui.gleamKey,
        )

        // 04.A Listen Port & Queue
        MonolithSectionHeader(code = "04.A", title = "环回监听与请求队列")

        Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
            MineralTextField(
                value = portText,
                onValueChange = { portText = it.filter { c -> c.isDigit() }.take(5) },
                label = "本地监听端口（127.0.0.1，1024–65535）",
                monospace = true,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
            )
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                MineralTextField(
                    value = queueMaxText,
                    onValueChange = { queueMaxText = it.filter { c -> c.isDigit() }.take(2) },
                    label = "排队容量 (0–32)",
                    monospace = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                    modifier = Modifier.weight(1f),
                )
                MineralTextField(
                    value = queueTimeoutText,
                    onValueChange = { queueTimeoutText = it.filter { c -> c.isDigit() }.take(3) },
                    label = "排队超时 (1–300s)",
                    monospace = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                    modifier = Modifier.weight(1f),
                )
            }
            CeramicButton(
                text = "保存监听与队列配置",
                onClick = {
                    val p = portText.trim().toIntOrNull() ?: ui.listenPort
                    val qm = queueMaxText.trim().toIntOrNull() ?: ui.queueMaxSize
                    val qt = queueTimeoutText.trim().toIntOrNull() ?: ui.queueTimeoutSec
                    onSavePortAndQueue(p, qm, qt)
                },
                style = CeramicButtonStyle.PRIMARY,
                modifier = Modifier.fillMaxWidth(),
            )
        }

        // 04.B Upstream Proxy
        MonolithSectionHeader(code = "04.B", title = "上游代理配置")

        Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Text("代理模式", fontSize = 12.sp, color = MineralColors.Bone200)
            SegmentedMineralBar(
                options = listOf(
                    "system" to "跟随系统",
                    "direct" to "直连",
                    "http" to "HTTP",
                    "socks5" to "SOCKS5",
                ),
                selected = proxyMode,
                onSelect = { next ->
                    proxyMode = next
                    if (next == "socks5") proxyScheme = "socks5"
                    else if (next == "http" && proxyScheme == "socks5") proxyScheme = "http"
                },
            )

            if (isCustom) {
                if (proxyMode == "http") {
                    Text("代理协议", fontSize = 12.sp, color = MineralColors.Bone200)
                    SegmentedMineralBar(
                        options = listOf("http" to "HTTP", "https" to "HTTPS"),
                        selected = if (proxyScheme == "https") "https" else "http",
                        onSelect = { proxyScheme = it },
                    )
                }

                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    MineralTextField(
                        value = proxyHost,
                        onValueChange = { proxyHost = it },
                        label = "代理主机",
                        placeholder = "127.0.0.1",
                        monospace = true,
                        modifier = Modifier.weight(1.6f),
                    )
                    MineralTextField(
                        value = proxyPort,
                        onValueChange = { proxyPort = it.filter { c -> c.isDigit() }.take(5) },
                        label = "端口",
                        placeholder = "7890",
                        monospace = true,
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                        modifier = Modifier.weight(1f),
                    )
                }

                MineralTextField(
                    value = proxyUser,
                    onValueChange = {
                        proxyUser = it
                        authEdited = true
                    },
                    label = if (hasSavedAuth && !authEdited) "代理用户名（已加密留存）" else "代理用户名（可选）",
                    placeholder = if (hasSavedAuth && !authEdited) "留空保持原凭据" else "无认证可留空",
                )

                MineralTextField(
                    value = proxyPass,
                    onValueChange = {
                        proxyPass = it
                        authEdited = true
                    },
                    label = "代理密码（Keystore 加密）",
                    placeholder = if (hasSavedAuth && !authEdited) "••••••••（留空不变）" else "无认证可留空",
                    visualTransformation = PasswordVisualTransformation(),
                )
            } else {
                EngravedBanner(
                    text = if (proxyMode == "system") {
                        "自动跟随 Android VPN / Wi-Fi 系统代理变化，切换节点时执行去抖动恢复。"
                    } else {
                        "当前为直连模式，忽略系统 HTTP 代理。"
                    },
                    tone = StatusTone.IDLE,
                )
            }

            testResult?.let { (ok, msg) ->
                EngravedBanner(
                    text = msg,
                    tone = if (ok) StatusTone.OK else StatusTone.ERROR,
                )
            }

            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                CeramicButton(
                    text = if (testing) "测试中…" else "测试代理",
                    onClick = {
                        testing = true
                        testResult = null
                        onTestProxy(buildProxy()) { ok, msg ->
                            testing = false
                            testResult = ok to msg
                        }
                    },
                    style = CeramicButtonStyle.GHOST,
                    enabled = !testing && ui.isRunningLike,
                    modifier = Modifier.weight(1f),
                )
                CeramicButton(
                    text = "恢复默认",
                    onClick = {
                        testResult = null
                        onResetProxy()
                    },
                    style = CeramicButtonStyle.GHOST,
                    modifier = Modifier.weight(1f),
                )
            }

            CeramicButton(
                text = "保存并应用代理",
                onClick = {
                    onSaveProxy(buildProxy(), !authEdited && hasSavedAuth)
                    authEdited = false
                    proxyPass = ""
                },
                style = CeramicButtonStyle.PRIMARY,
                modifier = Modifier.fillMaxWidth(),
            )
        }
    }
}
