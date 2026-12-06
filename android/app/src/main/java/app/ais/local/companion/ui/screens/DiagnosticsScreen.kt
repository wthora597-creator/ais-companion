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
import org.json.JSONObject
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

@Composable
fun DiagnosticsScreen(
    ui: CompanionUiSnapshot,
    onRefreshDiagnostics: (probeNetwork: Boolean) -> Unit,
    onExportDiagnostics: () -> Unit,
    onClearHistory: () -> Unit,
    onExplainError: (code: String, (JSONObject?) -> Unit) -> Unit,
    onCheckUpdates: (channel: String) -> Unit,
    onDownloadUpdate: (url: String, assetName: String, sha256: String) -> Unit,
    onCancelUpdate: () -> Unit,
    onInstallDownloadedApk: (path: String, sha256: String) -> Unit,
) {
    var probeNetwork by remember { mutableStateOf(false) }
    var updateChannel by remember(ui.updateStatus) {
        mutableStateOf(ui.updateStatus?.optString("channel", "stable")?.ifBlank { "stable" } ?: "stable")
    }
    var explainedError by remember { mutableStateOf<JSONObject?>(null) }

    val diag = ui.diagnostics
    val health = ui.health ?: diag?.optJSONObject("health")
    val layers = listOf(
        Triple("L1", "本地环回监听", health?.optString("local_listener") ?: if (ui.isRunningLike) "ok" else "stopped"),
        Triple("L2", "Go 核心引擎", health?.optString("go_core") ?: if (ui.isRunningLike) "ok" else "stopped"),
        Triple("L3", "JNI 控制通道", health?.optString("control_channel") ?: if (ui.isRunningLike) "ok" else "stopped"),
        Triple("L4", "上游网络层", health?.optString("upstream_network") ?: "idle"),
        Triple("L5", "活动账户认证", health?.optString("active_account_auth") ?: ui.activeAccountState),
        Triple("L6", "生成运行时", health?.optString("generation_runtime") ?: "idle"),
    )

    val timeFmt = remember { SimpleDateFormat("HH:mm:ss", Locale.getDefault()) }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = MineralMetrics.OuterPadding)
            .padding(bottom = 28.dp),
    ) {
        MonolithEditorialHeader(
            index = "05",
            sectionName = "节律断层",
            subTag = "6 层零探活 · 更新",
            title = "健康诊断与更新",
            subtitle = "脱敏诊断绝不包含 Cookie、密钥或对话正文。健康检查绝不发送模型生成请求。",
            symbol = BionicSymbolId.Diagnostics,
            gleamKey = ui.gleamKey,
        )

        Spacer(Modifier.height(14.dp))

        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            CeramicButton(
                text = "导出脱敏诊断",
                onClick = onExportDiagnostics,
                style = CeramicButtonStyle.PRIMARY,
                modifier = Modifier.weight(1f),
            )
            CeramicButton(
                text = "刷新诊断",
                onClick = { onRefreshDiagnostics(probeNetwork) },
                style = CeramicButtonStyle.SECONDARY,
                modifier = Modifier.weight(1f),
            )
        }

        // 05.A 6-Layer Health Matrix
        MonolithSectionHeader(
            code = "05.A",
            title = "6 层健康矩阵",
            trailing = {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    Text("探测网络", fontSize = 11.5.sp, color = MineralColors.Ash400)
                    MechanicalSwitch(checked = probeNetwork, onCheckedChange = { probeNetwork = it })
                }
            },
        )

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(MineralMetrics.RadiusMd))
                .border(1.dp, MineralColors.Groove, RoundedCornerShape(MineralMetrics.RadiusMd))
                .background(MineralColors.Charcoal850),
        ) {
            layers.chunked(2).forEachIndexed { rowIdx, pair ->
                if (rowIdx > 0) HorizontalDivider(thickness = 1.dp, color = MineralColors.Groove)
                Row(modifier = Modifier.fillMaxWidth().height(IntrinsicSize.Min)) {
                    pair.forEachIndexed { colIdx, (code, name, rawVal) ->
                        if (colIdx > 0) Box(modifier = Modifier.width(1.dp).fillMaxHeight().background(MineralColors.Groove))
                        val (lbl, tone) = healthStateUi(rawVal)
                        Column(
                            modifier = Modifier.weight(1f).padding(12.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(code, fontFamily = FontFamily.Monospace, fontSize = 10.5.sp, color = MineralColors.Ash500)
                                StatusDiamondBadge(label = lbl, tone = tone)
                            }
                            Text(name, fontSize = 13.sp, fontWeight = FontWeight.Medium, color = MineralColors.Bone100)
                            Text(rawVal, fontFamily = FontFamily.Monospace, fontSize = 10.5.sp, color = MineralColors.Ash400, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                    }
                }
            }
        }

        Spacer(Modifier.height(12.dp))

        // Runtime & 0.5.5 Environment Summary
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(MineralMetrics.RadiusSm))
                .border(1.dp, MineralColors.Groove, RoundedCornerShape(MineralMetrics.RadiusSm))
                .background(MineralColors.Charcoal950)
                .padding(12.dp),
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            val coreVer = diag?.optString("core_version")?.ifBlank { "待启动" } ?: "待启动"
            val sm = diag?.optString("spidermonkey")?.ifBlank { "—" } ?: "—"
            val envText = if (ui.envTimezone.isNotBlank()) "${ui.envTimezone} / ${ui.envLocale} (${envSourceCn(ui.envSource)})" else "待探测"
            val succ = diag?.optLong("successful", 0L) ?: 0L
            val fail = diag?.optLong("failed", 0L) ?: 0L
            val canc = diag?.optLong("cancelled", 0L) ?: 0L
            Text("核心：$coreVer · ABI ${diag?.optString("abi", "arm64-v8a") ?: "arm64-v8a"}", fontFamily = FontFamily.Monospace, fontSize = 11.5.sp, color = MineralColors.Bone200)
            Text("出口环境 (0.5.5)：$envText", fontFamily = FontFamily.Monospace, fontSize = 11.5.sp, color = MineralColors.MistViolet300)
            Text("SpiderMonkey：$sm", fontFamily = FontFamily.Monospace, fontSize = 11.sp, color = MineralColors.Ash400)
            Text("请求统计：成功 $succ · 失败 $fail · 取消 $canc · 回收 ${diag?.optString("cleanup", "—") ?: "—"}", fontFamily = FontFamily.Monospace, fontSize = 11.sp, color = MineralColors.Ash400)
        }

        // 05.B Request History
        MonolithSectionHeader(
            code = "05.B",
            title = "最近请求遥测（${ui.history.size}）",
            trailing = if (ui.history.isNotEmpty()) {
                { CeramicButton(text = "清空", onClick = onClearHistory, style = CeramicButtonStyle.GHOST, compact = true) }
            } else null,
        )

        if (ui.history.isEmpty()) {
            EngravedBanner(text = "尚无请求遥测记录。发起聊天后将记录耗时、Token 统计与重试分类（绝不含文本）。", tone = StatusTone.IDLE)
        } else {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(MineralMetrics.RadiusSm))
                    .border(1.dp, MineralColors.Etched, RoundedCornerShape(MineralMetrics.RadiusSm))
                    .background(MineralColors.Charcoal850),
            ) {
                ui.history.take(20).forEachIndexed { idx, item ->
                    if (idx > 0) HorizontalDivider(thickness = 1.dp, color = MineralColors.Groove)
                    val ok = item.status == "completed" || item.status == "ok"
                    val tone = when {
                        item.errorCode.isNotBlank() -> StatusTone.ERROR
                        ok -> StatusTone.OK
                        item.status == "cancelled" -> StatusTone.WARN
                        else -> StatusTone.IDLE
                    }
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clickable(enabled = item.errorCode.isNotBlank()) {
                                onExplainError(item.errorCode) { exp -> explainedError = exp }
                            }
                            .padding(horizontal = 12.dp, vertical = 10.dp),
                        verticalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text(
                                text = item.modelId,
                                fontFamily = FontFamily.Monospace,
                                fontSize = 12.5.sp,
                                fontWeight = FontWeight.Medium,
                                color = MineralColors.Bone100,
                                modifier = Modifier.weight(1f),
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                            StatusDiamondBadge(
                                label = item.errorCode.ifBlank { item.finishReason.ifBlank { item.status } },
                                tone = tone,
                            )
                        }
                        val tStr = if (item.timestampMs > 0) timeFmt.format(Date(item.timestampMs)) else "—"
                        val retryStr = if (item.retried) " · 重试 ${item.attempts}次(${item.recoveryOutcome})" else ""
                        val tokStr = if (item.promptTokens + item.completionTokens > 0) " · ${item.promptTokens}+${item.completionTokens} tok" else ""
                        Text(
                            text = "$tStr · 首字 ${item.firstByteMs}ms / 总 ${item.totalMs}ms$tokStr$retryStr",
                            fontFamily = FontFamily.Monospace,
                            fontSize = 11.sp,
                            color = MineralColors.Ash400,
                        )
                    }
                }
            }
        }

        // 05.C In-App Updates
        MonolithSectionHeader(code = "05.C", title = "应用内安全更新")

        val upd = ui.updateStatus
        val updState = upd?.optString("state", "idle") ?: "idle"
        val updInfo = upd?.optJSONObject("info")

        Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
            SegmentedMineralBar(
                options = listOf("stable" to "稳定版通道", "prerelease" to "测试版通道"),
                selected = updateChannel,
                onSelect = { updateChannel = it },
            )

            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                CeramicButton(
                    text = if (updState == "checking") "检查中…" else "检查更新 (v${ui.versionName})",
                    onClick = { onCheckUpdates(updateChannel) },
                    enabled = ui.isRunningLike && updState != "checking",
                    modifier = Modifier.weight(1f),
                )
                if (updState == "downloading") {
                    CeramicButton(
                        text = "取消下载",
                        onClick = onCancelUpdate,
                        style = CeramicButtonStyle.DANGER,
                    )
                }
            }

            if (updState == "downloading") {
                val pct = upd?.optInt("progress_percent", 0) ?: 0
                Text("正在下载并准备 SHA-256 校验：$pct%", fontFamily = FontFamily.Monospace, fontSize = 11.5.sp, color = MineralColors.MistViolet300)
                LinearProgressIndicator(
                    progress = { pct / 100f },
                    modifier = Modifier.fillMaxWidth().height(4.dp),
                    color = MineralColors.MistViolet300,
                    trackColor = MineralColors.Charcoal950,
                )
            }

            if (updInfo != null && updInfo.optBoolean("update_available", false)) {
                val latest = updInfo.optString("latest_version")
                val url = updInfo.optString("asset_url")
                val name = updInfo.optString("asset_name")
                val sha = updInfo.optString("asset_sha256")
                val downloadedPath = upd?.optString("downloaded_path") ?: ""

                EngravedBanner(
                    text = "发现新版本 v$latest（$name）。安装前强制校验同签名证书、包名与 SHA-256，并调用系统安装确认。",
                    tone = StatusTone.BRAND,
                )
                if (updState == "ready_to_install" && downloadedPath.isNotBlank()) {
                    CeramicButton(
                        text = "校验并安装 v$latest",
                        onClick = { onInstallDownloadedApk(downloadedPath, sha) },
                        style = CeramicButtonStyle.PRIMARY,
                        modifier = Modifier.fillMaxWidth(),
                    )
                } else if (url.isNotBlank() && updState != "downloading") {
                    CeramicButton(
                        text = "下载更新 APK (v$latest)",
                        onClick = { onDownloadUpdate(url, name, sha) },
                        style = CeramicButtonStyle.PRIMARY,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            } else if (updState == "up_to_date") {
                EngravedBanner(text = "当前已是最新版本（v${ui.versionName}）。", tone = StatusTone.OK)
            } else if (updState == "failed" && !upd?.optString("error").isNullOrBlank()) {
                EngravedBanner(text = upd!!.optString("error"), tone = StatusTone.ERROR)
            }
        }
    }

    explainedError?.let { exp ->
        AlertDialog(
            onDismissRequest = { explainedError = null },
            containerColor = MineralColors.Charcoal850,
            titleContentColor = MineralColors.Bone100,
            textContentColor = MineralColors.Bone200,
            title = { Text(exp.optString("title", "错误诊断说明")) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    TechnicalTag(exp.optString("code"), brand = true)
                    Text(exp.optString("message"), fontSize = 13.sp)
                    EngravedBanner(text = "建议：${exp.optString("suggestion")}", tone = StatusTone.BRAND)
                }
            },
            confirmButton = {
                CeramicButton(text = "知道了", onClick = { explainedError = null }, style = CeramicButtonStyle.PRIMARY, compact = true)
            },
        )
    }
}
