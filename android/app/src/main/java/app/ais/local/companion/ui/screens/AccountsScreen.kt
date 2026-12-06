package app.ais.local.companion.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.ais.local.companion.ManagedAccountVault
import app.ais.local.companion.ui.CompanionUiSnapshot
import app.ais.local.companion.ui.accountStateUi
import app.ais.local.companion.ui.components.*
import app.ais.local.companion.ui.theme.MineralColors
import app.ais.local.companion.ui.theme.MineralMetrics

@Composable
fun AccountsScreen(
    ui: CompanionUiSnapshot,
    onOpenAiStudio: () -> Unit,
    onPickSessionFile: (addAsNew: Boolean, displayName: String) -> Unit,
    onOpenSecurePasteDialog: (hasExisting: Boolean) -> Unit,
    onSwitchAccount: (accountId: String, forceCancel: Boolean) -> Unit,
    onVerifyAccount: (accountId: String, isActive: Boolean) -> Unit,
    onRenameAccount: (accountId: String, newName: String) -> Unit,
    onClearCache: (accountId: String) -> Unit,
    onDeleteAccount: (accountId: String) -> Unit,
    onClearAllAccounts: () -> Unit,
) {
    var showFileImportMode by remember { mutableStateOf(false) }
    var fileModeAddNew by remember { mutableStateOf(true) }
    var fileDisplayName by remember { mutableStateOf("") }

    var renameTarget by remember { mutableStateOf<ManagedAccountVault.AccountRecord?>(null) }
    var renameText by remember { mutableStateOf("") }
    var deleteTarget by remember { mutableStateOf<ManagedAccountVault.AccountRecord?>(null) }
    var showClearAllConfirm by remember { mutableStateOf(false) }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = MineralMetrics.OuterPadding)
            .padding(bottom = 28.dp),
    ) {
        MonolithEditorialHeader(
            index = "02",
            sectionName = "晶簇分枝",
            subTag = "KEYSTORE AES-GCM",
            title = "本机凭据管理",
            subtitle = "支持导入 Google AI Studio 会话 JSON、cookies.txt 或单行 Cookie 请求头（上限 256 KiB）。",
            symbol = BionicSymbolId.Accounts,
            gleamKey = ui.gleamKey,
        )

        Spacer(Modifier.height(14.dp))

        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            CeramicButton(
                text = "导入会话文件",
                onClick = {
                    if (ui.accounts.isEmpty()) {
                        onPickSessionFile(true, "")
                    } else {
                        fileModeAddNew = true
                        fileDisplayName = ""
                        showFileImportMode = true
                    }
                },
                style = CeramicButtonStyle.PRIMARY,
                modifier = Modifier.weight(1f),
            )
            CeramicButton(
                text = "输入 Cookie",
                onClick = { onOpenSecurePasteDialog(ui.accounts.isNotEmpty()) },
                style = CeramicButtonStyle.SECONDARY,
                modifier = Modifier.weight(1f),
            )
        }

        Spacer(Modifier.height(10.dp))

        CeramicButton(
            text = "在浏览器打开 Google AI Studio",
            onClick = onOpenAiStudio,
            style = CeramicButtonStyle.GHOST,
            modifier = Modifier.fillMaxWidth(),
        )

        if (ui.indexUnreadable) {
            Spacer(Modifier.height(12.dp))
            EngravedBanner(
                text = "本机账户索引异常，加密凭据已保留。可使用下方「清除全部本机账户」重置后重新导入。",
                tone = StatusTone.ERROR,
            )
        }

        MonolithSectionHeader(code = "02.A", title = "已保存账户（${ui.accounts.size}）")

        if (ui.accounts.isEmpty()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(MineralMetrics.RadiusMd))
                    .border(1.dp, MineralColors.Etched, RoundedCornerShape(MineralMetrics.RadiusMd))
                    .background(MineralColors.Charcoal850)
                    .padding(24.dp),
                contentAlignment = Alignment.Center,
            ) {
                Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text("尚未导入任何账户", fontSize = 14.sp, fontWeight = FontWeight.Medium, color = MineralColors.Bone100)
                    Text(
                        "凭据仅在本机加密保存，绝不上传第三方或写入诊断报告。",
                        fontSize = 12.5.sp,
                        color = MineralColors.Ash400,
                    )
                }
            }
        } else {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .border(1.dp, MineralColors.Etched, RoundedCornerShape(MineralMetrics.RadiusSm)),
            ) {
                ui.accounts.forEachIndexed { idx, acct ->
                    if (idx > 0) HorizontalDivider(thickness = 1.dp, color = MineralColors.Groove)
                    val liveState = if (acct.active) ui.activeAccountState else acct.state
                    val liveModels = if (acct.active) ui.activeAccountModels else acct.modelCount
                    val (stLabel, stTone) = accountStateUi(liveState)

                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .background(if (acct.active) MineralColors.BrandSurface else MineralColors.Charcoal850),
                    ) {
                        if (acct.active) {
                            Box(
                                modifier = Modifier
                                    .width(3.dp)
                                    .heightIn(min = 112.dp)
                                    .background(MineralColors.MistViolet300),
                            )
                        }
                        Column(
                            modifier = Modifier
                                .weight(1f)
                                .padding(14.dp),
                            verticalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Text(
                                    text = acct.displayName,
                                    fontSize = 15.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = MineralColors.Bone100,
                                    modifier = Modifier.weight(1f),
                                )
                                StatusDiamondBadge(label = stLabel, tone = stTone)
                            }

                            Row(
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                if (acct.active) TechnicalTag("当前活动", brand = true)
                                TechnicalTag("模型 $liveModels")
                                if (acct.deviceBound) TechnicalTag("设备绑定 ~2h", warn = true)
                            }

                            Text(
                                text = "ID ${acct.id}${if (acct.lastError.isNotBlank()) " · 错误：${acct.lastError}" else ""}",
                                fontFamily = FontFamily.Monospace,
                                fontSize = 11.sp,
                                color = if (acct.lastError.isNotBlank()) MineralColors.StatusErrorText else MineralColors.Ash400,
                            )

                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                if (!acct.active) {
                                    CeramicButton(
                                        text = "设为活动",
                                        onClick = { onSwitchAccount(acct.id, false) },
                                        style = CeramicButtonStyle.PRIMARY,
                                        compact = true,
                                        modifier = Modifier.weight(1f),
                                    )
                                }
                                CeramicButton(
                                    text = if (acct.active) "验证/刷新" else "验证",
                                    onClick = { onVerifyAccount(acct.id, acct.active) },
                                    enabled = ui.isRunningLike,
                                    compact = true,
                                    modifier = Modifier.weight(1f),
                                )
                                CeramicButton(
                                    text = "改名",
                                    onClick = {
                                        renameTarget = acct
                                        renameText = acct.displayName
                                    },
                                    style = CeramicButtonStyle.GHOST,
                                    compact = true,
                                )
                                CeramicButton(
                                    text = "删除",
                                    onClick = { deleteTarget = acct },
                                    style = CeramicButtonStyle.DANGER,
                                    compact = true,
                                )
                            }

                            if (acct.active && ui.isRunningLike) {
                                CeramicButton(
                                    text = "清除当前账户会话缓存",
                                    onClick = { onClearCache(acct.id) },
                                    style = CeramicButtonStyle.GHOST,
                                    compact = true,
                                    modifier = Modifier.fillMaxWidth(),
                                )
                            }
                        }
                    }
                }
            }

            Spacer(Modifier.height(18.dp))
            CeramicButton(
                text = "退出并清除全部本机账户",
                onClick = { showClearAllConfirm = true },
                style = CeramicButtonStyle.DANGER,
                modifier = Modifier.fillMaxWidth(),
            )
        }
    }

    if (showFileImportMode) {
        AlertDialog(
            onDismissRequest = { showFileImportMode = false },
            containerColor = MineralColors.Charcoal850,
            titleContentColor = MineralColors.Bone100,
            textContentColor = MineralColors.Bone200,
            title = { Text("导入会话文件") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    SegmentedMineralBar(
                        options = listOf(true to "添加新账户", false to "更新当前账户"),
                        selected = fileModeAddNew,
                        onSelect = { fileModeAddNew = it },
                    )
                    if (fileModeAddNew) {
                        MineralTextField(
                            value = fileDisplayName,
                            onValueChange = { fileDisplayName = it.take(64) },
                            label = "账户名称（可选）",
                            placeholder = "留空自动编号",
                        )
                    }
                }
            },
            dismissButton = {
                CeramicButton(text = "取消", onClick = { showFileImportMode = false }, style = CeramicButtonStyle.GHOST, compact = true)
            },
            confirmButton = {
                CeramicButton(
                    text = "选择文件",
                    onClick = {
                        showFileImportMode = false
                        onPickSessionFile(fileModeAddNew, fileDisplayName.trim())
                    },
                    style = CeramicButtonStyle.PRIMARY,
                    compact = true,
                )
            },
        )
    }

    renameTarget?.let { target ->
        AlertDialog(
            onDismissRequest = { renameTarget = null },
            containerColor = MineralColors.Charcoal850,
            titleContentColor = MineralColors.Bone100,
            textContentColor = MineralColors.Bone200,
            title = { Text("修改账户名称") },
            text = {
                MineralTextField(
                    value = renameText,
                    onValueChange = { renameText = it.take(64) },
                    label = "新名称",
                )
            },
            dismissButton = {
                CeramicButton(text = "取消", onClick = { renameTarget = null }, style = CeramicButtonStyle.GHOST, compact = true)
            },
            confirmButton = {
                CeramicButton(
                    text = "保存",
                    onClick = {
                        val trimmed = renameText.trim()
                        if (trimmed.isNotEmpty()) onRenameAccount(target.id, trimmed)
                        renameTarget = null
                    },
                    style = CeramicButtonStyle.PRIMARY,
                    enabled = renameText.trim().isNotEmpty(),
                    compact = true,
                )
            },
        )
    }

    deleteTarget?.let { target ->
        AlertDialog(
            onDismissRequest = { deleteTarget = null },
            containerColor = MineralColors.Charcoal850,
            titleContentColor = MineralColors.Bone100,
            textContentColor = MineralColors.Bone200,
            title = { Text("删除账户「${target.displayName}」？") },
            text = { Text("将删除该账户在本机的 Keystore 加密凭据。若为活动账户将自动切换至其他已保存账户。") },
            dismissButton = {
                CeramicButton(text = "取消", onClick = { deleteTarget = null }, style = CeramicButtonStyle.GHOST, compact = true)
            },
            confirmButton = {
                CeramicButton(
                    text = "确认删除",
                    onClick = {
                        val id = target.id
                        deleteTarget = null
                        onDeleteAccount(id)
                    },
                    style = CeramicButtonStyle.DANGER,
                    compact = true,
                )
            },
        )
    }

    if (showClearAllConfirm) {
        AlertDialog(
            onDismissRequest = { showClearAllConfirm = false },
            containerColor = MineralColors.Charcoal850,
            titleContentColor = MineralColors.Bone100,
            textContentColor = MineralColors.Bone200,
            title = { Text("退出并清除全部本机账户？") },
            text = { Text("原始导入文件仍由你管理。所有本机加密凭据与运行时缓存将被移除。") },
            dismissButton = {
                CeramicButton(text = "取消", onClick = { showClearAllConfirm = false }, style = CeramicButtonStyle.GHOST, compact = true)
            },
            confirmButton = {
                CeramicButton(
                    text = "确认全部清除",
                    onClick = {
                        showClearAllConfirm = false
                        onClearAllAccounts()
                    },
                    style = CeramicButtonStyle.DANGER,
                    compact = true,
                )
            },
        )
    }
}
