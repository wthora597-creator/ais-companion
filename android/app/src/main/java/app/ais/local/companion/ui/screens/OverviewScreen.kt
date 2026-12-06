package app.ais.local.companion.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.ais.local.companion.ui.*
import app.ais.local.companion.ui.components.*
import app.ais.local.companion.ui.theme.MineralColors
import app.ais.local.companion.ui.theme.MineralMetrics
import java.text.DateFormat
import java.util.Date

@Composable
fun OverviewScreen(
    ui: CompanionUiSnapshot,
    onStartService: () -> Unit,
    onStopService: () -> Unit,
    onRecoverService: () -> Unit,
    onCopyEndpoint: () -> Unit,
    onCopyPairingKey: () -> Unit,
    onFetchPairingKey: ((String?) -> Unit) -> Unit,
    onForgetPairing: () -> Unit,
    onCancelActive: () -> Unit,
    onSignInOffline: () -> Unit,
    onClearOffline: () -> Unit,
    onNavigate: (MobileTab) -> Unit,
) {
    val (stateLabel, stateTone) = serviceStateUi(ui.serviceState)
    val (acctLabel, _) = accountStateUi(ui.activeAccountState)
    val activeAcct = ui.accounts.firstOrNull { it.active } ?: ui.accounts.firstOrNull()

    var revealKey by remember { mutableStateOf(false) }
    var secretText by remember { mutableStateOf("") }
    var showForgetConfirm by remember { mutableStateOf(false) }
    var offlineExpanded by remember { mutableStateOf(false) }
    var showClearOfflineConfirm by remember { mutableStateOf(false) }

    val nodeColor = when (stateTone) {
        StatusTone.OK -> MineralColors.StatusOkText
        StatusTone.WARN -> MineralColors.StatusWarnText
        StatusTone.ERROR -> MineralColors.StatusErrorText
        else -> MineralColors.StatusIdleText
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = MineralMetrics.OuterPadding)
            .padding(bottom = 28.dp),
    ) {
        MonolithEditorialHeader(
            index = "01",
            sectionName = "根脉枢纽",
            subTag = "v${ui.versionName}",
            title = "本机中继枢纽",
            subtitle = "在 127.0.0.1 环回提供 OpenAI 兼容端点，凭据由 Android Keystore 硬件级加密保存。",
            symbol = BionicSymbolId.Overview,
            gleamKey = ui.gleamKey,
            nodeAccent = nodeColor,
        )

        Spacer(Modifier.height(16.dp))

        // Primary Tactile Control Bench
        val benchShape = RoundedCornerShape(MineralMetrics.RadiusMd)
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(benchShape)
                .background(MineralColors.Ceramic800)
                .border(1.dp, MineralColors.Etched, benchShape)
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                StatusDiamondBadge(label = stateLabel, tone = stateTone)
                Text(
                    text = if (ui.isRunningLike) "端口 ${ui.listenPort}" else ui.runtimeLabel,
                    fontFamily = FontFamily.Monospace,
                    fontSize = 11.sp,
                    color = MineralColors.Ash400,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }

            Text(
                text = ui.serviceMessage.ifBlank { stateLabel },
                fontSize = 14.sp,
                lineHeight = 20.sp,
                color = MineralColors.Bone100,
            )

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                if (!ui.isRunningLike) {
                    CeramicButton(
                        text = if (ui.serviceState == "starting") "正在启动…" else "启动服务",
                        onClick = onStartService,
                        style = CeramicButtonStyle.PRIMARY,
                        enabled = !ui.isBusyTransition,
                        modifier = Modifier.weight(1f),
                    )
                } else {
                    CeramicButton(
                        text = if (ui.serviceState == "stopping") "正在停止…" else "停止服务",
                        onClick = onStopService,
                        style = CeramicButtonStyle.SECONDARY,
                        enabled = !ui.isBusyTransition,
                        modifier = Modifier.weight(1f),
                    )
                }
                if (ui.serviceState == "network_recovering" || ui.serviceState == "runtime_recovering" || ui.serviceState == "fatal_error") {
                    CeramicButton(
                        text = "立即恢复",
                        onClick = onRecoverService,
                        style = CeramicButtonStyle.GHOST,
                    )
                } else if (ui.serviceState == "reauth_required") {
                    CeramicButton(
                        text = "重导凭据",
                        onClick = { onNavigate(MobileTab.Accounts) },
                        style = CeramicButtonStyle.PRIMARY,
                    )
                }
            }
        }

        Spacer(Modifier.height(16.dp))

        // 2x2 Engraved Telemetry Grid
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .border(1.dp, MineralColors.Groove, RoundedCornerShape(MineralMetrics.RadiusMd))
                .clip(RoundedCornerShape(MineralMetrics.RadiusMd))
                .background(MineralColors.Charcoal850),
        ) {
            Row(modifier = Modifier.fillMaxWidth().height(IntrinsicSize.Min)) {
                MetricCell(
                    label = "活动账户",
                    value = activeAcct?.displayName ?: "未导入",
                    sub = "$acctLabel · ${ui.activeAccountModels} 模型",
                    monoValue = false,
                    modifier = Modifier.weight(1f),
                )
                Box(modifier = Modifier.width(1.dp).fillMaxHeight().background(MineralColors.Groove))
                MetricCell(
                    label = "出口环境 (0.5.5)",
                    value = ui.envTimezone.ifBlank { "待探测" },
                    sub = if (ui.envLocale.isNotBlank()) "${ui.envLocale} · ${envSourceCn(ui.envSource)}" else "验证后自动匹配",
                    monoValue = true,
                    modifier = Modifier.weight(1f),
                )
            }
            HorizontalDivider(thickness = 1.dp, color = MineralColors.Groove)
            Row(modifier = Modifier.fillMaxWidth().height(IntrinsicSize.Min)) {
                MetricCell(
                    label = "FIFO 队列",
                    value = "${ui.queueRunning} / ${ui.queueQueued}/${ui.queueMaxSize}",
                    sub = if (ui.currentModel.isNotBlank()) ui.currentModel else "执行 / 排队",
                    monoValue = true,
                    modifier = Modifier.weight(1f),
                )
                Box(modifier = Modifier.width(1.dp).fillMaxHeight().background(MineralColors.Groove))
                MetricCell(
                    label = "代理模式",
                    value = ui.proxy.mode.ifBlank { "system" },
                    sub = if (ui.proxy.host.isNotBlank()) "${ui.proxy.host}:${ui.proxy.port}" else "监听系统网络",
                    monoValue = true,
                    modifier = Modifier.weight(1f),
                )
            }
        }

        if (ui.activeDeviceBound) {
            Spacer(Modifier.height(12.dp))
            EngravedBanner(
                text = "当前为设备绑定会话（__Secure-1PSIDRTS），约 2 小时后可能失效，失效后重新导入即可。",
                tone = StatusTone.WARN,
                actionLabel = "账户",
                onAction = { onNavigate(MobileTab.Accounts) },
            )
        }

        if (ui.queueRunning > 0) {
            Spacer(Modifier.height(12.dp))
            EngravedBanner(
                text = "正在生成 ${ui.currentModel.ifBlank { "活跃请求" }}${if (ui.queueQueued > 0) "（排队 ${ui.queueQueued}）" else ""}",
                tone = StatusTone.BRAND,
                actionLabel = "中止",
                onAction = onCancelActive,
            )
        }

        // 01.A Loopback & Pairing Bench
        MonolithSectionHeader(code = "01.A", title = "连接酒馆（ST / TT）")

        Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Text("本地 API 地址（Custom OpenAI-compatible）", fontSize = 12.sp, color = MineralColors.Ash400)
            RecessedSlot(
                value = ui.baseUrl,
                trailing = {
                    CeramicButton(text = "复制", onClick = onCopyEndpoint, compact = true)
                },
            )

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("配对密钥（API Key）", fontSize = 12.sp, color = MineralColors.Ash400)
                Text(
                    text = if (ui.clipboardCountdownSec > 0) "剪贴板 ${ui.clipboardCountdownSec}s 后清空" else "Keystore 加密",
                    fontFamily = FontFamily.Monospace,
                    fontSize = 11.sp,
                    color = if (ui.clipboardCountdownSec > 0) MineralColors.MistViolet300 else MineralColors.Ash500,
                )
            }
            RecessedSlot(
                value = if (revealKey && secretText.isNotEmpty()) secretText else "••••••••••••••••••••••••••••••••",
                muted = !revealKey,
                trailing = {
                    CeramicButton(
                        text = if (revealKey) "隐藏" else "查看",
                        onClick = {
                            if (revealKey) {
                                revealKey = false
                                secretText = ""
                            } else {
                                onFetchPairingKey { k ->
                                    if (!k.isNullOrBlank()) {
                                        secretText = k
                                        revealKey = true
                                    }
                                }
                            }
                        },
                        style = CeramicButtonStyle.GHOST,
                        compact = true,
                    )
                    CeramicButton(
                        text = "复制",
                        onClick = onCopyPairingKey,
                        style = CeramicButtonStyle.PRIMARY,
                        compact = true,
                    )
                },
            )
            if (ui.clipboardCountdownSec > 0) {
                LinearProgressIndicator(
                    progress = { ui.clipboardCountdownSec / 60f },
                    modifier = Modifier.fillMaxWidth().height(3.dp),
                    color = MineralColors.MistViolet300,
                    trackColor = MineralColors.Charcoal950,
                )
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                CeramicButton(
                    text = "端口与代理",
                    onClick = { onNavigate(MobileTab.Network) },
                    style = CeramicButtonStyle.GHOST,
                    modifier = Modifier.weight(1f),
                )
                CeramicButton(
                    text = "删除密钥并停止",
                    onClick = { showForgetConfirm = true },
                    style = CeramicButtonStyle.DANGER,
                    modifier = Modifier.weight(1f),
                )
            }
        }

        Spacer(Modifier.height(18.dp))

        // 01.B Collapsible Offline Test Session
        val accShape = RoundedCornerShape(MineralMetrics.RadiusMd)
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(accShape)
                .background(MineralColors.Charcoal950.copy(alpha = 0.7f))
                .border(1.dp, MineralColors.Groove, accShape),
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = 52.dp)
                    .clickable { offlineExpanded = !offlineExpanded }
                    .padding(horizontal = 14.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text("01.B · 离线连通性自检", fontSize = 13.5.sp, fontWeight = FontWeight.Medium, color = MineralColors.Bone200)
                    Text(
                        text = if (ui.offlineState == "active") "ais-session-fixture 有效" else "内置测试账户（离线调试用）",
                        fontSize = 11.5.sp,
                        color = MineralColors.Ash400,
                    )
                }
                Text(
                    text = if (offlineExpanded) "收起" else "展开",
                    fontFamily = FontFamily.Monospace,
                    fontSize = 11.5.sp,
                    color = MineralColors.MistViolet300,
                )
            }
            if (offlineExpanded) {
                HorizontalDivider(thickness = 1.dp, color = MineralColors.Groove)
                Column(
                    modifier = Modifier.padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    val info = when (ui.offlineState) {
                        "active" -> "测试会话有效至 ${DateFormat.getDateTimeInstance().format(Date(ui.offlineExpiresAtMs))}。在酒馆选择 ais-session-fixture。"
                        "expired" -> "测试会话已失效，可重新创建。"
                        "unavailable" -> "无法读取或保存测试会话，请清除后重试。"
                        else -> "未登录测试账户。离线模型 ais-offline 可独立用于连通性自检。"
                    }
                    Text(info, fontSize = 12.5.sp, color = MineralColors.Bone200)
                    Row(horizontalArrangement = Arrangement.spacedBy(10.dp), modifier = Modifier.fillMaxWidth()) {
                        CeramicButton(
                            text = "登录测试账户",
                            onClick = onSignInOffline,
                            compact = true,
                            modifier = Modifier.weight(1f),
                        )
                        CeramicButton(
                            text = "退出并清除",
                            onClick = { showClearOfflineConfirm = true },
                            style = CeramicButtonStyle.DANGER,
                            enabled = ui.offlineState != "signed_out",
                            compact = true,
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            }
        }
    }

    if (showForgetConfirm) {
        AlertDialog(
            onDismissRequest = { showForgetConfirm = false },
            containerColor = MineralColors.Charcoal850,
            titleContentColor = MineralColors.Bone100,
            textContentColor = MineralColors.Bone200,
            title = { Text("撤销现有的酒馆配对？") },
            text = { Text("将立即停止本地服务并删除当前配对密钥，下次连接需在酒馆中重新填写新密钥。") },
            dismissButton = {
                CeramicButton(text = "取消", onClick = { showForgetConfirm = false }, style = CeramicButtonStyle.GHOST, compact = true)
            },
            confirmButton = {
                CeramicButton(
                    text = "确认撤销",
                    onClick = {
                        showForgetConfirm = false
                        revealKey = false
                        secretText = ""
                        onForgetPairing()
                    },
                    style = CeramicButtonStyle.DANGER,
                    compact = true,
                )
            },
        )
    }

    if (showClearOfflineConfirm) {
        AlertDialog(
            onDismissRequest = { showClearOfflineConfirm = false },
            containerColor = MineralColors.Charcoal850,
            titleContentColor = MineralColors.Bone100,
            textContentColor = MineralColors.Bone200,
            title = { Text("清除测试账户？") },
            text = { Text("此设备上的 24 小时离线测试会话将失效。") },
            dismissButton = {
                CeramicButton(text = "取消", onClick = { showClearOfflineConfirm = false }, style = CeramicButtonStyle.GHOST, compact = true)
            },
            confirmButton = {
                CeramicButton(
                    text = "退出并清除",
                    onClick = {
                        showClearOfflineConfirm = false
                        onClearOffline()
                    },
                    style = CeramicButtonStyle.DANGER,
                    compact = true,
                )
            },
        )
    }
}

@Composable
private fun MetricCell(
    label: String,
    value: String,
    sub: String,
    monoValue: Boolean,
    modifier: Modifier = Modifier,
) {
    Column(
        modifier = modifier.padding(horizontal = 12.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        Text(label, fontSize = 11.sp, color = MineralColors.Ash400, maxLines = 1, overflow = TextOverflow.Ellipsis)
        Text(
            text = value,
            fontFamily = if (monoValue) FontFamily.Monospace else FontFamily.SansSerif,
            fontSize = 14.5.sp,
            fontWeight = FontWeight.Medium,
            color = MineralColors.Bone100,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Text(sub, fontSize = 11.sp, color = MineralColors.Ash400, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}
