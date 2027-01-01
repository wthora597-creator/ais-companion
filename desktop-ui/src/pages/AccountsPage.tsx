import React, { useState } from 'react';
import { host } from '../bridge/host';
import type { AccountRecord, BootstrapPayload, DesktopKeepaliveSnapshot } from '../bridge/types';
import {
  IconEdit,
  IconExternal,
  IconKey,
  IconRefresh,
  IconShield,
  IconTrash,
  IconUpload,
} from '../components/Icons';
import { Modal, StatusBadge, accountStateMeta, formatTime } from '../components/Primitives';

interface AccountsPageProps {
  data: BootstrapPayload;
  onRefreshAll: () => Promise<void>;
  onNotify: (msg: string, tone?: 'brand' | 'ok' | 'error') => void;
  onGleam: () => void;
}

export const AccountsPage: React.FC<AccountsPageProps> = ({
  data,
  onRefreshAll,
  onNotify,
  onGleam,
}) => {
  const accounts = data.accounts;
  const enabledCount = accounts.filter((a) => a.enabled !== false).length;
  const activeAccount = accounts.find((a) => a.active) ?? accounts[0];
  const svcState = data.serviceStatus.service_state || data.serviceStatus.state || 'not_started';
  const isRunningLike =
    svcState === 'running' ||
    svcState === 'network_recovering' ||
    svcState === 'runtime_recovering' ||
    svcState === 'reauth_required';

  const [busyId, setBusyId] = useState<string | null>(null);
  const [cookieModalOpen, setCookieModalOpen] = useState(false);
  const [cookieMode, setCookieMode] = useState<'add' | 'update'>('add');
  const [cookieName, setCookieName] = useState('');
  const [cookieText, setCookieText] = useState('');
  const [cookieVisible, setCookieVisible] = useState(false);

  const [fileImportModalOpen, setFileImportModalOpen] = useState(false);
  const [fileImportMode, setFileImportMode] = useState<'add' | 'update'>('add');
  const [fileDisplayName, setFileDisplayName] = useState('');

  const [renameTarget, setRenameTarget] = useState<AccountRecord | null>(null);
  const [renameInput, setRenameInput] = useState('');

  const [deleteTarget, setDeleteTarget] = useState<AccountRecord | null>(null);
  const [confirmClearAll, setConfirmClearAll] = useState(false);
  const [busySwitchTarget, setBusySwitchTarget] = useState<AccountRecord | null>(null);
  const [deviceBoundDialog, setDeviceBoundDialog] = useState(false);
  const [firefoxGuideOpen, setFirefoxGuideOpen] = useState(false);
  const [firefoxGuidePath, setFirefoxGuidePath] = useState('');
  const [chromeGuideOpen, setChromeGuideOpen] = useState(false);
  const [chromeGuidePath, setChromeGuidePath] = useState('');

  const isWindowsDesktop =
    !host.isServerPlugin && (data.hostCapabilities?.kind ?? 'windows-desktop') === 'windows-desktop';
  const keepalive: DesktopKeepaliveSnapshot | null = isWindowsDesktop ? (data.keepalive ?? null) : null;

  const handleSaveKeepalive = async (patch: Partial<{
    enabled: boolean;
    syncIntervalMinutes: number;
    autoLaunchBrowserOnStartup: boolean;
    autoLaunchProfileKeys: string[];
    autoSwitchOnQuota: boolean;
  }>) => {
    const cur = keepalive ?? {
      enabled: true,
      syncIntervalMinutes: 30,
      autoLaunchBrowserOnStartup: false,
      autoLaunchProfileKeys: [] as string[],
      autoSwitchOnQuota: true,
    };
    setBusyId('keepalive_cfg');
    const res = await host.updateKeepaliveConfig({
      enabled: patch.enabled ?? cur.enabled,
      syncIntervalMinutes: patch.syncIntervalMinutes ?? cur.syncIntervalMinutes,
      autoLaunchBrowserOnStartup: patch.autoLaunchBrowserOnStartup ?? cur.autoLaunchBrowserOnStartup,
      autoLaunchProfileKeys: patch.autoLaunchProfileKeys ?? cur.autoLaunchProfileKeys,
      autoSwitchOnQuota: patch.autoSwitchOnQuota ?? cur.autoSwitchOnQuota ?? true,
    });
    setBusyId(null);
    if (!res.ok) {
      onNotify(res.error || '保存浏览器保活设置失败。', 'error');
      return;
    }
    onGleam();
    await onRefreshAll();
  };

  const handleTriggerExtensionImport = async () => {
    if (!isRunningLike) {
      onNotify('请先在「首页」启动本地伴侣服务，再从浏览器一键导入。', 'error');
      return;
    }
    setBusyId('ext_import');
    const res = await host.triggerExtensionImport();
    setBusyId(null);
    if (!res.ok || res.result?.ok === false) {
      onNotify(res.result?.error || res.error || '未检测到在线扩展或浏览器尚未登录 AI Studio。', 'error');
      return;
    }
    onGleam();
    onNotify(
      res.result?.error ||
        `已从浏览器自动拆分并同步 ${res.result?.updated_count ?? 1} 个 Google 子账号。`,
      'ok'
    );
    await onRefreshAll();
  };

  const handleTriggerExtensionRefresh = async () => {
    if (!isRunningLike) {
      onNotify('请先在「首页」启动本地伴侣服务，再执行无感续期。', 'error');
      return;
    }
    setBusyId('ext_refresh');
    const res = await host.triggerExtensionRefresh();
    setBusyId(null);
    if (!res.ok || res.result?.ok === false) {
      onNotify(
        res.result?.needs_login
          ? '浏览器内 Google 登录已退出，请在浏览器打开 AI Studio 重新登录一次。'
          : (res.result?.error || res.error || '无感续期未完成，请确认对应浏览器已安装并启用保活扩展。'),
        'error'
      );
      return;
    }
    onGleam();
    onNotify('已在浏览器后台完成登录凭据无感续期并同步至本机。', 'ok');
    await onRefreshAll();
  };

  const handleOpenFirefoxGuide = async () => {
    const res = await host.openExtensionGuide('firefox');
    const xpiOrDir = res.result?.xpiPath || res.result?.directory || 'extensions\\firefox\\ais-companion-keepalive.xpi';
    setFirefoxGuidePath(xpiOrDir);
    setFirefoxGuideOpen(true);
    onNotify('已定位 Firefox 扩展。未签名版本仅供临时调试。', 'ok');
  };

  const handleOpenChromeGuide = async () => {
    const res = await host.openExtensionGuide('chrome-edge');
    const dir = res.result?.directory || 'extensions\\chrome-edge';
    setChromeGuidePath(dir);
    setChromeGuideOpen(true);
    onNotify(`已复制扩展目录路径并打开：${dir}`, 'ok');
  };

  const handleLaunchSelectedBrowsers = async () => {
    setBusyId('ext_launch');
    const res = await host.launchKeepaliveBrowsers(false);
    setBusyId(null);
    const launched = res.result?.launched ?? [];
    const alreadyOpen = res.result?.alreadyOpen ?? [];
    if (launched.length > 0) {
      onGleam();
      onNotify(`已拉起浏览器配置（空白页停留约 3.5 秒后自动收起至任务栏）：${launched.join('、')}`, 'ok');
    } else if (alreadyOpen.length > 0) {
      onNotify('所选浏览器已在运行中，无需重复打开新窗口。', 'brand');
    } else {
      onNotify('请先在下方勾选至少一个已安装扩展的 Firefox 或 Chrome/Edge 配置。', 'error');
    }
  };

  const handleImportCookie = async () => {
    const trimmed = cookieText.trim();
    if (!trimmed) {
      onNotify('请先粘贴 Google AI Studio 的 Cookie 或导出的 JSON 内容。', 'error');
      return;
    }
    setBusyId('import_cookie');
    const addAsNew = accounts.length === 0 || cookieMode === 'add';
    const res = await host.importAccountText(trimmed, addAsNew, cookieName.trim());
    setBusyId(null);
    setCookieText('');
    if (!res.ok) {
      onNotify(res.error || '无法识别登录内容，请确认是从 Google AI Studio 导出的有效 Cookie。', 'error');
      return;
    }
    setCookieModalOpen(false);
    setCookieName('');
    onGleam();
    const splitTotal = res.result?.totalSplitCount ?? 1;
    if (splitTotal > 1) {
      onNotify(
        `检测到同浏览器多账号 Cookie，已自动拆分为 ${splitTotal} 个独立子账号（新增 ${res.result?.importedCount ?? 0}，更新 ${res.result?.updatedCount ?? 0}）。`,
        'ok'
      );
    } else {
      onNotify(addAsNew ? '已识别并添加账号。' : '已更新账号登录信息。', 'ok');
    }
    if (res.result?.deviceBound) setDeviceBoundDialog(true);
    await onRefreshAll();
  };

  const handleImportFile = async (addAsNew: boolean, displayName: string) => {
    setFileImportModalOpen(false);
    setBusyId('import_file');
    const res = await host.importAccountFile(addAsNew, displayName.trim());
    setBusyId(null);
    if (!res.ok) {
      onNotify(res.error || '导入文件失败。', 'error');
      return;
    }
    if (res.result?.cancelled) return;
    setFileDisplayName('');
    onGleam();
    const splitTotal = res.result?.totalSplitCount ?? 1;
    if (splitTotal > 1) {
      onNotify(
        `检测到同浏览器多账号会话文件，已自动拆分为 ${splitTotal} 个独立子账号（新增 ${res.result?.importedCount ?? 0}，更新 ${res.result?.updatedCount ?? 0}）。`,
        'ok'
      );
    } else {
      onNotify(addAsNew ? '已从文件导入账号。' : '已从文件更新账号。', 'ok');
    }
    if (res.result?.deviceBound) setDeviceBoundDialog(true);
    await onRefreshAll();
  };

  const handleSwitch = async (acct: AccountRecord, forceCancel = false) => {
    setBusyId(acct.id);
    const res = await host.switchAccount(acct.id, forceCancel);
    setBusyId(null);
    if (!res.ok) {
      if (res.error_code === 'busy' && !forceCancel) {
        setBusySwitchTarget(acct);
        return;
      }
      onNotify(res.error || '切换账号失败。', 'error');
      return;
    }
    setBusySwitchTarget(null);
    onGleam();
    onNotify(`已切换为「${acct.displayName}」。`, 'ok');
    await onRefreshAll();
  };

  const handleToggleAccountEnabled = async (acct: AccountRecord, nextEnabled: boolean) => {
    setBusyId(acct.id);
    const res = await host.setAccountEnabled(acct.id, nextEnabled, true);
    setBusyId(null);
    if (!res.ok) {
      onNotify(res.error || (nextEnabled ? '启用账号失败。' : '停用账号失败。'), 'error');
      return;
    }
    onGleam();
    if (nextEnabled) {
      onNotify(`已启用「${acct.displayName}」，已加入可用与 429 自动切换账号范围。`, 'ok');
    } else if (res.result?.switchedToNext) {
      onNotify(`已停用「${acct.displayName}」，并自动顺延切换至下一个已启用账号。`, 'brand');
    } else if (res.result?.allDisabled) {
      onNotify('已停用全部账号（已暂停对外请求，浏览器扩展后台自动续期仍照常保持）。', 'brand');
    } else {
      onNotify(`已停用「${acct.displayName}」（不参与 429 自动切换账号，后台保活照常续期）。`, 'brand');
    }
    await onRefreshAll();
  };

  const handleBatchSetEnabled = async (enabled: boolean) => {
    setBusyId(enabled ? 'batch_enable_all' : 'batch_disable_all');
    const res = await host.batchSetAccountsEnabled(enabled, true);
    setBusyId(null);
    if (!res.ok) {
      onNotify(res.error || (enabled ? '批量启用账号失败。' : '批量停用账号失败。'), 'error');
      return;
    }
    onGleam();
    if (enabled) {
      onNotify(
        `已全部启用 ${res.result?.count ?? accounts.length} 个账号，均已加入可用与 429 自动切换账号范围。`,
        'ok'
      );
    } else {
      onNotify('已停用全部账号（已暂停对外请求，浏览器扩展后台自动续期仍照常保持）。', 'brand');
    }
    await onRefreshAll();
  };

  const handleVerify = async (acct: AccountRecord) => {
    if (!isRunningLike) {
      onNotify('请先在「首页」启动服务后再检查账号状态。', 'error');
      return;
    }
    setBusyId(acct.id);
    const res = acct.active ? await host.refreshActiveAccount() : await host.verifyAccount(acct.id);
    setBusyId(null);
    if (!res.ok) {
      onNotify(res.error || '检查账号失败。', 'error');
    } else {
      onGleam();
      onNotify(`已刷新「${acct.displayName}」的登录状态与模型列表。`, 'ok');
      await onRefreshAll();
    }
  };

  const handleRenameSubmit = async () => {
    if (!renameTarget || !renameInput.trim()) return;
    setBusyId(renameTarget.id);
    const res = await host.renameAccount(renameTarget.id, renameInput.trim());
    setBusyId(null);
    if (!res.ok) {
      onNotify(res.error || '改名失败。', 'error');
      return;
    }
    setRenameTarget(null);
    onNotify('备注名已更新。', 'ok');
    await onRefreshAll();
  };

  const handleDeleteConfirm = async () => {
    if (!deleteTarget) return;
    const name = deleteTarget.displayName;
    setBusyId(deleteTarget.id);
    const res = await host.deleteAccount(deleteTarget.id, true);
    setBusyId(null);
    setDeleteTarget(null);
    if (!res.ok) {
      onNotify(res.error || '删除账号失败。', 'error');
      return;
    }
    onNotify(`已移除账号「${name}」。`, 'brand');
    await onRefreshAll();
  };

  const handleClearCache = async (acct: AccountRecord) => {
    if (!isRunningLike) {
      onNotify('请先启动服务后再清理缓存。', 'error');
      return;
    }
    const res = await host.clearAccountCache(acct.id);
    if (res.ok) {
      onGleam();
      onNotify(`已清理「${acct.displayName}」的临时对话缓存。`, 'ok');
    } else {
      onNotify(res.error || '清理缓存失败。', 'error');
    }
  };

  const handleClearAll = async () => {
    setConfirmClearAll(false);
    setBusyId('clear_all');
    const res = await host.clearAllAccounts();
    setBusyId(null);
    if (res.ok) {
      onNotify('已清空全部账号记录与缓存。', 'brand');
      await onRefreshAll();
    } else {
      onNotify(res.error || '清空失败。', 'error');
    }
  };

  return (
    <div>
      <header className="mb-masthead">
        <div className="mb-masthead-top">
          <div className="mb-masthead-title-row">
            <h1 className="mb-page-title">账号管理</h1>
            <span className="mb-version-pill">仅保存在本机</span>
          </div>
        </div>
        <p className="mb-page-subtitle">
          支持导入浏览器导出的 Google AI Studio 登录文件（JSON / cookies.txt），或直接粘贴 Cookie 文本。
        </p>
        <div className="mb-masthead-actions">
          <button
            type="button"
            className="mb-btn mb-btn--primary"
            disabled={busyId !== null}
            onClick={() => {
              if (accounts.length === 0) {
                void handleImportFile(true, '');
              } else {
                setFileImportMode('add');
                setFileImportModalOpen(true);
              }
            }}
          >
            <IconUpload size={15} />
            <span>从文件导入</span>
          </button>
          <button
            type="button"
            className="mb-btn"
            disabled={busyId !== null}
            onClick={() => {
              setCookieMode('add');
              setCookieText('');
              setCookieName('');
              setCookieVisible(false);
              setCookieModalOpen(true);
            }}
          >
            <IconKey size={15} />
            <span>粘贴 Cookie</span>
          </button>
          <button
            type="button"
            className="mb-btn mb-btn--ghost"
            onClick={() => void host.openExternal('https://aistudio.google.com/')}
          >
            <IconExternal size={15} />
            <span>打开 AI Studio 登录</span>
          </button>
        </div>
      </header>

      {(data.indexUnreadable || data.migrationError) && (
        <section className="mb-section">
          <div className="mb-banner mb-banner--error">
            <div>
              {data.indexUnreadable
                ? '本地账号列表读取异常，可点击下方「清空全部账号」重置后重新导入。'
                : `旧版本账号迁移时出现提示（${data.migrationError}），原有文件已保留。`}
            </div>
          </div>
        </section>
      )}

      {isWindowsDesktop && (
        <section className="mb-section">
          <div className="mb-card mb-card--padded" style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
            <div className="mb-row-between" style={{ flexWrap: 'wrap', gap: 10 }}>
              <div className="mb-col" style={{ gap: 4 }}>
                <div className="mb-row" style={{ gap: 8, flexWrap: 'wrap' }}>
                  <span style={{ fontWeight: 600, fontSize: 15, color: 'var(--mb-ink-primary)' }}>
                    浏览器扩展持续保活（后台无感续期）
                  </span>
                  <StatusBadge
                    label={
                      keepalive?.connected
                        ? `已连接 ${keepalive.connectedCount} 个浏览器`
                        : '等待扩展连接'
                    }
                    tone={keepalive?.connected ? 'ok' : 'idle'}
                  />
                  <span className="mb-tag">纯本机 127.0.0.1</span>
                </div>
                <span className="mb-muted" style={{ fontSize: 12.5 }}>
                  请保持浏览器在后台运行。扩展将 Google 登录信息同步给本机伴侣，账号库加密保存。Google 要求重新登录时，请在原浏览器中完成验证。
                </span>
              </div>

              <div className="mb-row" style={{ gap: 8, flexWrap: 'wrap' }}>
                <button
                  type="button"
                  className="mb-btn mb-btn--primary mb-btn--sm"
                  disabled={!isRunningLike || busyId !== null}
                  onClick={() => void handleTriggerExtensionImport()}
                >
                  <IconUpload size={14} />
                  <span>从浏览器一键导入</span>
                </button>
                <button
                  type="button"
                  className="mb-btn mb-btn--sm"
                  disabled={!isRunningLike || busyId !== null}
                  onClick={() => void handleTriggerExtensionRefresh()}
                >
                  <IconRefresh size={14} />
                  <span>立即无感续期</span>
                </button>
                <button
                  type="button"
                  className="mb-btn mb-btn--ghost mb-btn--sm"
                  disabled={busyId !== null}
                  onClick={() => void handleOpenFirefoxGuide()}
                >
                  <span>安装 Firefox 扩展</span>
                </button>
                <button
                  type="button"
                  className="mb-btn mb-btn--ghost mb-btn--sm"
                  disabled={busyId !== null}
                  onClick={() => void handleOpenChromeGuide()}
                >
                  <span>安装 Chrome/Edge 扩展</span>
                </button>
              </div>
            </div>

            {keepalive && (keepalive.instances.length > 0 || keepalive.lastSyncMs > 0) && (
              <div className="mb-row" style={{ gap: 8, flexWrap: 'wrap', fontSize: 12 }}>
                {keepalive.instances.map((inst) => (
                  <span
                    key={inst.instance_id}
                    className={`mb-tag ${inst.connected ? 'mb-tag--brand' : ''}`}
                  >
                    {inst.connected ? '● ' : '○ '}
                    {inst.browser_label || inst.browser_hint} ({inst.instance_id.slice(-6)})
                  </span>
                ))}
                {keepalive.lastSyncMs > 0 && (
                  <span className="mb-muted">
                    最近同步：{formatTime(keepalive.lastSyncMs)}
                    {keepalive.lastSyncSummary ? ` · ${keepalive.lastSyncSummary}` : ''}
                  </span>
                )}
              </div>
            )}

            <div
              style={{
                borderTop: '1px solid var(--mb-outline-subtle, rgba(128,128,128,0.18))',
                paddingTop: 12,
                display: 'flex',
                flexDirection: 'column',
                gap: 10,
              }}
            >
              <div className="mb-row-between" style={{ flexWrap: 'wrap', gap: 10 }}>
                <label className="mb-row" style={{ gap: 8, fontSize: 13, cursor: 'pointer' }}>
                  <input
                    type="checkbox"
                    checked={keepalive?.enabled ?? true}
                    disabled={busyId === 'keepalive_cfg'}
                    onChange={(e) => void handleSaveKeepalive({ enabled: e.target.checked })}
                  />
                  <span>启用后台自动无感续期与 401 无感恢复（同浏览器多账号共享一次刷新全组续期）</span>
                </label>

                <div className="mb-row" style={{ gap: 6 }}>
                  <span className="mb-muted" style={{ fontSize: 12 }}>续期间隔：</span>
                  <div className="mb-segment" role="group" aria-label="续期间隔">
                    {[15, 30, 60].map((mins) => (
                      <button
                        key={mins}
                        type="button"
                        className="mb-segment-btn"
                        aria-pressed={(keepalive?.syncIntervalMinutes ?? 30) === mins}
                        disabled={busyId === 'keepalive_cfg'}
                        onClick={() => void handleSaveKeepalive({ syncIntervalMinutes: mins })}
                      >
                        {mins} 分钟
                      </button>
                    ))}
                  </div>
                </div>
              </div>

              <div className="mb-row-between" style={{ flexWrap: 'wrap', gap: 10 }}>
                <label className="mb-row" style={{ gap: 8, fontSize: 13, cursor: 'pointer' }}>
                  <input
                    type="checkbox"
                    checked={keepalive?.autoSwitchOnQuota ?? true}
                    disabled={busyId === 'keepalive_cfg'}
                    onChange={(e) => void handleSaveKeepalive({ autoSwitchOnQuota: e.target.checked })}
                  />
                  <span>
                    额度用尽（429）时，若尚未输出回复，允许用下一个已启用账号重新发送本次对话。仅在所有启用账号都适合接收对话内容时开启。
                  </span>
                </label>
              </div>

              <div className="mb-row-between" style={{ flexWrap: 'wrap', gap: 10 }}>
                <label className="mb-row" style={{ gap: 8, fontSize: 13, cursor: 'pointer' }}>
                  <input
                    type="checkbox"
                    checked={keepalive?.autoLaunchBrowserOnStartup ?? false}
                    disabled={busyId === 'keepalive_cfg'}
                    onChange={(e) =>
                      void handleSaveKeepalive({ autoLaunchBrowserOnStartup: e.target.checked })
                    }
                  />
                  <span>
                    智能按需联动：启动伴侣 5 秒后若扩展未在线，自动拉起勾选的浏览器配置（空白页停留约 3.5 秒后收起至任务栏；浏览器已开启时不会重复新开窗口）
                  </span>
                </label>

                {(keepalive?.profiles?.length ?? 0) > 0 && (
                  <button
                    type="button"
                    className="mb-btn mb-btn--ghost mb-btn--sm"
                    disabled={busyId !== null}
                    onClick={() => void handleLaunchSelectedBrowsers()}
                  >
                    <span>立即静默拉起勾选浏览器</span>
                  </button>
                )}
              </div>

              {keepalive && keepalive.profiles.length > 0 && (
                <div className="mb-row" style={{ gap: 10, flexWrap: 'wrap', paddingLeft: 2 }}>
                  {keepalive.profiles.map((prof) => {
                    const checked = (keepalive.autoLaunchProfileKeys ?? []).includes(prof.profileKey);
                    return (
                      <label
                        key={prof.profileKey}
                        className="mb-row"
                        style={{
                          gap: 6,
                          fontSize: 12.5,
                          padding: '4px 10px',
                          borderRadius: 999,
                          border: '1px solid var(--mb-outline-subtle, rgba(128,128,128,0.22))',
                          cursor: 'pointer',
                        }}
                      >
                        <input
                          type="checkbox"
                          checked={checked}
                          disabled={busyId === 'keepalive_cfg'}
                          onChange={(e) => {
                            const prev = keepalive.autoLaunchProfileKeys ?? [];
                            const next = e.target.checked
                              ? Array.from(new Set([...prev, prof.profileKey]))
                              : prev.filter((k) => k !== prof.profileKey);
                            void handleSaveKeepalive({ autoLaunchProfileKeys: next });
                          }}
                        />
                        <span>{prof.displayName}</span>
                        {prof.extensionInstalled && (
                          <span className="mb-tag mb-tag--brand" style={{ fontSize: 11 }}>
                            已装扩展
                          </span>
                        )}
                      </label>
                    );
                  })}
                </div>
              )}
            </div>
          </div>
        </section>
      )}

      {/* Account List */}
      <section className="mb-section">
        <div className="mb-section-head">
          <h2 className="mb-section-title">
            {accounts.length > 0
              ? `已添加的账号（已启用 ${enabledCount} / 共 ${accounts.length}）`
              : '已添加的账号（0）'}
          </h2>
          {activeAccount && (
            <div className="mb-row" style={{ gap: 8 }}>
              {accounts.length > 1 && (
                <>
                  <button
                    type="button"
                    className="mb-btn mb-btn--ghost mb-btn--sm"
                    disabled={busyId !== null || enabledCount === accounts.length}
                    onClick={() => void handleBatchSetEnabled(true)}
                  >
                    <span>全部启用</span>
                  </button>
                  <button
                    type="button"
                    className="mb-btn mb-btn--ghost mb-btn--sm"
                    disabled={busyId !== null || enabledCount === 0}
                    onClick={() => void handleBatchSetEnabled(false)}
                  >
                    <span>全部停用</span>
                  </button>
                </>
              )}
              <button
                type="button"
                className="mb-btn mb-btn--sm"
                disabled={!isRunningLike || busyId !== null}
                onClick={() => void handleVerify(activeAccount)}
              >
                <IconRefresh size={14} />
                <span>刷新状态与模型</span>
              </button>
              <button
                type="button"
                className="mb-btn mb-btn--ghost mb-btn--sm"
                disabled={!isRunningLike || busyId !== null}
                onClick={() => void handleClearCache(activeAccount)}
              >
                <span>清理缓存</span>
              </button>
            </div>
          )}
        </div>

        {accounts.length === 0 ? (
          <div className="mb-empty">
            <IconShield size={24} />
            <div style={{ color: 'var(--mb-ink-primary)', fontWeight: 500 }}>还没有添加 Google 账号</div>
            <div style={{ fontSize: 13, maxWidth: '48ch' }}>
              在浏览器登录 Google AI Studio 后，导出 Cookie 文件或复制 Cookie 文本导入即可。数据只保存在你自己的设备里。
            </div>
          </div>
        ) : (
          <div className="mb-list">
            {(() => {
              const anchorCounts = new Map<string, number>();
              for (const item of accounts) {
                if (item.sessionAnchor) {
                  anchorCounts.set(item.sessionAnchor, (anchorCounts.get(item.sessionAnchor) ?? 0) + 1);
                }
              }
              const exhaustedSet = new Set(keepalive?.quotaExhaustedIds ?? []);

              return accounts.map((acct) => {
                const isAcctEnabled = acct.enabled !== false;
                const liveState =
                  acct.active && data.serviceStatus.account?.state
                    ? data.serviceStatus.account.state
                    : acct.state;
                const liveModels =
                  acct.active && typeof data.serviceStatus.account?.model_count === 'number'
                    ? data.serviceStatus.account.model_count
                    : acct.modelCount;
                const st = accountStateMeta(liveState);
                const isBusy = busyId === acct.id;
                const siblingCount = acct.sessionAnchor ? (anchorCounts.get(acct.sessionAnchor) ?? 0) : 0;
                const showSlotTag =
                  typeof acct.authUser === 'number' &&
                  (acct.authUser > 0 || siblingCount > 1 || Boolean(acct.email));
                const isPaidTier =
                  Boolean(acct.benefitTier) &&
                  (acct.benefitTier!.startsWith('Pro') || acct.benefitTier!.startsWith('Ultra'));
                const isQuotaExhaustedInSession = exhaustedSet.has(acct.id);

                return (
                  <div
                    key={acct.id}
                    className={`mb-list-row ${acct.active && isAcctEnabled ? 'mb-list-row--active' : ''}`}
                    style={!isAcctEnabled ? { opacity: 0.68 } : undefined}
                  >
                    <div className="mb-col" style={{ gap: 6, minWidth: 0, flex: 1 }}>
                      <div className="mb-row" style={{ gap: 8, flexWrap: 'wrap' }}>
                        <span style={{ fontWeight: 500, fontSize: 14.5, color: 'var(--mb-ink-primary)' }}>
                          {acct.displayName}
                        </span>
                        {acct.active && isAcctEnabled && <span className="mb-tag mb-tag--brand">使用中</span>}
                        {!isAcctEnabled && <span className="mb-tag">已停用（仅后台续期）</span>}
                        {showSlotTag && (
                          <span className="mb-tag" title={`同浏览器 Google 多账号槽位 u/${acct.authUser ?? 0}`}>
                            u/{acct.authUser ?? 0}
                          </span>
                        )}
                        {acct.benefitTier && (
                          <span className={`mb-tag ${isPaidTier ? 'mb-tag--brand' : ''}`}>
                            {acct.benefitTier}
                          </span>
                        )}
                        <StatusBadge label={st.label} tone={st.tone} />
                        {isQuotaExhaustedInSession && (
                          <span
                            className="mb-tag mb-tag--warn"
                            title="本次会话内曾触发 429 限额，自动接力将跳过此账号；点击右侧「切换使用」可手动重新启用"
                          >
                            本次会话已 429
                          </span>
                        )}
                        {acct.hasExtensionBinding ? (
                          <span className="mb-tag mb-tag--brand" title="已绑定浏览器扩展后台无感持续续期">
                            无感保活{acct.ownerBrowserLabel ? ` · ${acct.ownerBrowserLabel}` : ''}
                            {siblingCount > 1 ? ` · 同组 ${siblingCount} 号共享` : ''}
                          </span>
                        ) : (
                          acct.deviceBound && (
                            <span className="mb-tag mb-tag--warn" title="此登录方式大约 2 小时后可能失效，建议安装上方浏览器保活扩展自动续期">
                              短期有效 (~2小时)
                            </span>
                          )
                        )}
                      </div>
                      <div className="mb-row mb-muted" style={{ fontSize: 12, gap: 14, flexWrap: 'wrap' }}>
                        {acct.email && acct.displayName.toLowerCase() !== acct.email.toLowerCase() && (
                          <span>邮箱：{acct.email}</span>
                        )}
                        <span>{liveModels} 个可用模型</span>
                        <span>上次检查 {formatTime(acct.lastVerifiedAtMs)}</span>
                        {acct.lastKeepaliveSyncAtMs ? (
                          <span>上次续期 {formatTime(acct.lastKeepaliveSyncAtMs)}</span>
                        ) : null}
                        {acct.lastError && (
                          <span style={{ color: 'var(--mb-status-error-text)' }}>错误：{acct.lastError}</span>
                        )}
                      </div>
                    </div>

                    <div className="mb-row" style={{ gap: 6 }}>
                      <label
                        title={
                          isAcctEnabled
                            ? '点击停用此账号（暂停对外请求与 429 自动切换账号，后台保活照常续期）'
                            : '点击启用此账号（加入可用调度与 429 自动切换账号范围）'
                        }
                        style={{
                          display: 'inline-flex',
                          alignItems: 'center',
                          gap: 6,
                          height: 32,
                          padding: '0 12px',
                          borderRadius: 9999,
                          fontSize: 12.5,
                          fontWeight: 500,
                          userSelect: 'none',
                          cursor: busyId !== null ? 'not-allowed' : 'pointer',
                          opacity: busyId !== null ? 0.5 : 1,
                          background: isAcctEnabled
                            ? 'var(--mb-status-ok-surface)'
                            : 'var(--mb-surface-ceramic-raised)',
                          color: isAcctEnabled
                            ? 'var(--mb-status-ok-text)'
                            : 'var(--mb-ink-muted)',
                          border: `1px solid ${
                            isAcctEnabled ? 'var(--mb-status-ok-border)' : 'var(--mb-border-etched)'
                          }`,
                          transition:
                            'background-color var(--mb-dur-snap) var(--mb-ease-mechanical), border-color var(--mb-dur-snap) var(--mb-ease-mechanical), color var(--mb-dur-snap) var(--mb-ease-mechanical)',
                        }}
                      >
                        <input
                          type="checkbox"
                          checked={isAcctEnabled}
                          disabled={busyId !== null}
                          onChange={(e) => void handleToggleAccountEnabled(acct, e.target.checked)}
                          style={{
                            margin: 0,
                            cursor: busyId !== null ? 'not-allowed' : 'pointer',
                            accentColor: 'var(--mb-status-ok)',
                          }}
                        />
                        <span>{isAcctEnabled ? '已启用' : '已停用'}</span>
                      </label>
                      {!acct.active && isAcctEnabled && (
                        <button
                          type="button"
                          className="mb-btn mb-btn--primary mb-btn--sm"
                          disabled={isBusy}
                          onClick={() => void handleSwitch(acct, false)}
                        >
                          切换使用
                        </button>
                      )}
                      <button
                        type="button"
                        className="mb-btn mb-btn--ghost mb-btn--sm"
                        disabled={!isRunningLike || isBusy}
                        onClick={() => void handleVerify(acct)}
                        title="检查登录状态并刷新模型"
                      >
                        <IconRefresh size={13} />
                        <span>检查</span>
                      </button>
                      <button
                        type="button"
                        className="mb-btn mb-btn--ghost mb-btn--sm"
                        disabled={isBusy}
                        onClick={() => {
                          setRenameTarget(acct);
                          setRenameInput(acct.displayName);
                        }}
                        title="修改备注名"
                      >
                        <IconEdit size={13} />
                      </button>
                      <button
                        type="button"
                        className="mb-btn mb-btn--danger mb-btn--sm"
                        disabled={isBusy}
                        onClick={() => setDeleteTarget(acct)}
                        title="删除账号"
                      >
                        <IconTrash size={13} />
                      </button>
                    </div>
                  </div>
                );
              });
            })()}
          </div>
        )}
      </section>

      {/* Danger Zone */}
      {accounts.length > 0 && (
        <section className="mb-section">
          <div className="mb-card mb-card--padded mb-row-between">
            <div className="mb-col" style={{ gap: 3 }}>
              <span style={{ fontWeight: 500, fontSize: 14 }}>清空所有账号</span>
              <span className="mb-muted" style={{ fontSize: 12.5 }}>
                移除所有已保存的登录信息与临时缓存（不会删除你原本导出的文件）。
              </span>
            </div>
            <button
              type="button"
              className="mb-btn mb-btn--danger mb-btn--sm"
              disabled={busyId !== null}
              onClick={() => setConfirmClearAll(true)}
            >
              <IconTrash size={14} />
              <span>清空全部账号</span>
            </button>
          </div>
        </section>
      )}

      {/* Cookie Input Modal */}
      <Modal
        open={cookieModalOpen}
        title="粘贴 Cookie 登录"
        onClose={() => {
          setCookieModalOpen(false);
          setCookieText('');
        }}
        footer={
          <>
            <button
              type="button"
              className="mb-btn mb-btn--ghost"
              onClick={() => {
                setCookieModalOpen(false);
                setCookieText('');
              }}
            >
              取消
            </button>
            <button
              type="button"
              className="mb-btn mb-btn--primary"
              disabled={busyId === 'import_cookie' || !cookieText.trim()}
              onClick={() => void handleImportCookie()}
            >
              保存并导入
            </button>
          </>
        }
      >
        <div className="mb-banner">
          登录信息仅加密保存在你的设备上，启动服务后直接连接 Google AI Studio。
        </div>
        {accounts.length > 0 && (
          <div className="mb-field">
            <span className="mb-label">导入方式</span>
            <div className="mb-segment" role="group" aria-label="导入方式">
              <button
                type="button"
                className="mb-segment-btn"
                aria-pressed={cookieMode === 'add'}
                onClick={() => setCookieMode('add')}
              >
                添加为新账号
              </button>
              <button
                type="button"
                className="mb-segment-btn"
                aria-pressed={cookieMode === 'update'}
                onClick={() => setCookieMode('update')}
              >
                覆盖当前账号
              </button>
            </div>
          </div>
        )}
        {(accounts.length === 0 || cookieMode === 'add') && (
          <div className="mb-field">
            <label className="mb-label" htmlFor="acct-name-input">
              <span>账号备注（可选）</span>
              <span className="mb-label-hint">留空自动命名</span>
            </label>
            <input
              id="acct-name-input"
              className="mb-input"
              maxLength={64}
              placeholder="例如：主号 / 备用号"
              value={cookieName}
              onChange={(e) => setCookieName(e.target.value)}
            />
          </div>
        )}
        <div className="mb-field">
          <div className="mb-label">
            <label htmlFor="acct-cookie-input">Cookie 或 JSON 内容</label>
            <button
              type="button"
              className="mb-btn mb-btn--ghost mb-btn--sm"
              onClick={() => setCookieVisible((v) => !v)}
            >
              {cookieVisible ? '隐藏内容' : '显示明文'}
            </button>
          </div>
          {cookieVisible ? (
            <textarea
              id="acct-cookie-input"
              className="mb-textarea mb-textarea--mono"
              placeholder="在此粘贴 Cookie 文本或导出的 JSON..."
              value={cookieText}
              onChange={(e) => setCookieText(e.target.value)}
              spellCheck={false}
              autoComplete="off"
            />
          ) : (
            <input
              id="acct-cookie-input"
              type="password"
              className="mb-input mb-input--mono"
              placeholder="在此粘贴 Cookie（默认打码隐藏）"
              value={cookieText}
              onChange={(e) => setCookieText(e.target.value)}
              autoComplete="off"
            />
          )}
        </div>
      </Modal>

      {/* File Import Mode Modal */}
      <Modal
        open={fileImportModalOpen}
        title="从文件导入账号"
        onClose={() => setFileImportModalOpen(false)}
        footer={
          <>
            <button type="button" className="mb-btn mb-btn--ghost" onClick={() => setFileImportModalOpen(false)}>
              取消
            </button>
            <button
              type="button"
              className="mb-btn mb-btn--primary"
              onClick={() => void handleImportFile(fileImportMode === 'add', fileDisplayName)}
            >
              选择文件
            </button>
          </>
        }
      >
        <div className="mb-field">
          <span className="mb-label">导入方式</span>
          <div className="mb-segment">
            <button
              type="button"
              className="mb-segment-btn"
              aria-pressed={fileImportMode === 'add'}
              onClick={() => setFileImportMode('add')}
            >
              添加为新账号
            </button>
            <button
              type="button"
              className="mb-segment-btn"
              aria-pressed={fileImportMode === 'update'}
              onClick={() => setFileImportMode('update')}
            >
              覆盖当前账号
            </button>
          </div>
        </div>
        {fileImportMode === 'add' && (
          <div className="mb-field">
            <label className="mb-label" htmlFor="file-acct-name">
              账号备注（可选）
            </label>
            <input
              id="file-acct-name"
              className="mb-input"
              maxLength={64}
              placeholder="留空自动命名"
              value={fileDisplayName}
              onChange={(e) => setFileDisplayName(e.target.value)}
            />
          </div>
        )}
      </Modal>

      {/* Rename Modal */}
      <Modal
        open={renameTarget !== null}
        title="修改账号备注"
        onClose={() => setRenameTarget(null)}
        footer={
          <>
            <button type="button" className="mb-btn mb-btn--ghost" onClick={() => setRenameTarget(null)}>
              取消
            </button>
            <button
              type="button"
              className="mb-btn mb-btn--primary"
              disabled={!renameInput.trim()}
              onClick={() => void handleRenameSubmit()}
            >
              保存
            </button>
          </>
        }
      >
        <div className="mb-field">
          <label className="mb-label" htmlFor="rename-acct-input">
            新备注名
          </label>
          <input
            id="rename-acct-input"
            className="mb-input"
            maxLength={64}
            value={renameInput}
            onChange={(e) => setRenameInput(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') void handleRenameSubmit();
            }}
          />
        </div>
      </Modal>

      {/* Delete Single Account Confirm */}
      <Modal
        open={deleteTarget !== null}
        title={`移除账号「${deleteTarget?.displayName ?? ''}」？`}
        onClose={() => setDeleteTarget(null)}
        footer={
          <>
            <button type="button" className="mb-btn mb-btn--ghost" onClick={() => setDeleteTarget(null)}>
              取消
            </button>
            <button type="button" className="mb-btn mb-btn--danger" onClick={() => void handleDeleteConfirm()}>
              确认移除
            </button>
          </>
        }
      >
        <p style={{ margin: 0, fontSize: 13.5, color: 'var(--mb-ink-secondary)', lineHeight: 1.6 }}>
          将删除该账号在本机保存的登录信息。如果正在使用它，会自动切换到其他已保存的账号。
        </p>
      </Modal>

      {/* Busy Switch Confirm */}
      <Modal
        open={busySwitchTarget !== null}
        title="当前正在回复中"
        onClose={() => setBusySwitchTarget(null)}
        footer={
          <>
            <button type="button" className="mb-btn mb-btn--ghost" onClick={() => setBusySwitchTarget(null)}>
              取消
            </button>
            <button
              type="button"
              className="mb-btn mb-btn--primary"
              onClick={() => busySwitchTarget && void handleSwitch(busySwitchTarget, true)}
            >
              中止当前回复并切换
            </button>
          </>
        }
      >
        <p style={{ margin: 0, fontSize: 13.5, color: 'var(--mb-ink-secondary)', lineHeight: 1.6 }}>
          当前账号还有对话正在生成，是否中止它并立即切换到「{busySwitchTarget?.displayName}」？
        </p>
      </Modal>

      {/* Clear All Accounts Confirm */}
      <Modal
        open={confirmClearAll}
        title="清空所有账号？"
        onClose={() => setConfirmClearAll(false)}
        footer={
          <>
            <button type="button" className="mb-btn mb-btn--ghost" onClick={() => setConfirmClearAll(false)}>
              取消
            </button>
            <button type="button" className="mb-btn mb-btn--danger" onClick={() => void handleClearAll()}>
              确认清空
            </button>
          </>
        }
      >
        <p style={{ margin: 0, fontSize: 13.5, color: 'var(--mb-ink-secondary)', lineHeight: 1.6 }}>
          将删除所有已保存的账号和缓存。你电脑里自己保存的原始导出文件不受影响。
        </p>
      </Modal>

      {/* Device Bound Session Notice */}
      <Modal
        open={deviceBoundDialog}
        title="短期登录提醒"
        onClose={() => setDeviceBoundDialog(false)}
        footer={
          <button type="button" className="mb-btn mb-btn--primary" onClick={() => setDeviceBoundDialog(false)}>
            知道了
          </button>
        }
      >
        <p style={{ margin: 0, fontSize: 13.5, color: 'var(--mb-ink-secondary)', lineHeight: 1.65 }}>
          这份 Cookie 绑定了原浏览器，大约 2 小时后可能会失效，失效后重新导入即可；如果希望登录状态保持更久，建议改用 Firefox 或无痕窗口登录 Google AI Studio 后再导出。
        </p>
      </Modal>
      {/* Firefox Extension Install Guide Modal */}
      <Modal
        open={firefoxGuideOpen}
        title="安装 Firefox 扩展"
        onClose={() => setFirefoxGuideOpen(false)}
        footer={
          <button
            type="button"
            className="mb-btn mb-btn--primary"
            onClick={() => setFirefoxGuideOpen(false)}
          >
            我已了解
          </button>
        }
      >
        <div className="mb-col" style={{ gap: 10, fontSize: 13, lineHeight: 1.65 }}>
          <div className="mb-banner">
            当前 XPI 未经 Mozilla 签名，仅供临时调试。请保留浏览器签名验证。重启 Firefox 后需要重新加载。
          </div>
          <div>
            <strong>第 1 步：</strong> 打开 <code>about:debugging#/runtime/this-firefox</code>，点击「临时载入附加组件」。
          </div>
          <div>
            <strong>第 2 步：</strong> 选择 <strong>ais-companion-keepalive.xpi</strong>。仅在信任该扩展时授予 Google 网站权限。
          </div>
          <div>
            默认容器支持后台同步，其他容器仅支持手动导入。
          </div>
          <div>
            <strong>第 3 步：</strong> 确保浏览器已登录 Google AI Studio，回到本页面点击{' '}
            <strong>「从浏览器一键导入」</strong> 即可开启后台无感保活。
          </div>
          {firefoxGuidePath && (
            <div className="mb-muted" style={{ fontSize: 12, wordBreak: 'break-all' }}>
              扩展文件路径：{firefoxGuidePath}
            </div>
          )}
        </div>
      </Modal>
      {/* Chrome / Edge Extension Install Guide Modal */}
      <Modal
        open={chromeGuideOpen}
        title="安装 Chrome / Edge 扩展"
        onClose={() => setChromeGuideOpen(false)}
        footer={
          <button
            type="button"
            className="mb-btn mb-btn--primary"
            onClick={() => setChromeGuideOpen(false)}
          >
            我已了解
          </button>
        }
      >
        <div className="mb-col" style={{ gap: 10, fontSize: 13, lineHeight: 1.65 }}>
          <div className="mb-banner">
            已自动复制扩展目录路径到剪贴板，并在资源管理器中打开了 <strong>chrome-edge</strong> 扩展文件夹。
          </div>
          <div>
            <strong>第 1 步：</strong> 在 Chrome 地址栏输入 <code>chrome://extensions</code>（或 Edge 输入{' '}
            <code>edge://extensions</code>）回车，开启页面上的 <strong>「开发人员模式」</strong>。
          </div>
          <div>
            <strong>第 2 步：</strong> 点击 <strong>「加载已解压的扩展程序」</strong>（Edge 为「加载解压缩的扩展」），直接粘贴路径并选中该{' '}
            <strong>chrome-edge</strong> 文件夹。
          </div>
          <div>
            <strong>第 3 步：</strong> 确保浏览器已登录 Google AI Studio，回到本页面点击{' '}
            <strong>「从浏览器一键导入」</strong> 即可开启后台无感保活。
          </div>
          {chromeGuidePath && (
            <div className="mb-muted" style={{ fontSize: 12, wordBreak: 'break-all' }}>
              扩展目录路径：{chromeGuidePath}
            </div>
          )}
        </div>
      </Modal>
    </div>
  );
};
