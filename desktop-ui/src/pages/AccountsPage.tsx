import React, { useState } from 'react';
import { host } from '../bridge/host';
import type { AccountRecord, BootstrapPayload } from '../bridge/types';
import { BionicGlyph } from '../components/BionicGlyph';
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
  gleamKey: number;
  onRefreshAll: () => Promise<void>;
  onNotify: (msg: string, tone?: 'brand' | 'ok' | 'error') => void;
  onGleam: () => void;
}

export const AccountsPage: React.FC<AccountsPageProps> = ({
  data,
  gleamKey,
  onRefreshAll,
  onNotify,
  onGleam,
}) => {
  const accounts = data.accounts;
  const activeAccount = accounts.find((a) => a.active) ?? accounts[0];
  const isPlugin = data.hostCapabilities?.kind === 'st-server-plugin';
  const svcState = data.serviceStatus.service_state || data.serviceStatus.state || 'not_started';
  const isRunningLike =
    svcState === 'running' ||
    svcState === 'network_recovering' ||
    svcState === 'runtime_recovering' ||
    svcState === 'reauth_required';

  const [busyId, setBusyId] = useState<string | null>(null);
  const [cookieModalOpen, setCookieModalOpen] = useState(false);
  const [cookieMode, setCookieMode] = useState<'add' | 'update'>(accounts.length > 0 ? 'add' : 'add');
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

  const handleImportCookie = async () => {
    const trimmed = cookieText.trim();
    if (!trimmed) {
      onNotify('请先粘贴 Google AI Studio 的 Cookie 或 JSON 会话内容。', 'error');
      return;
    }
    setBusyId('import_cookie');
    const addAsNew = accounts.length === 0 || cookieMode === 'add';
    const res = await host.importAccountText(trimmed, addAsNew, cookieName.trim());
    setBusyId(null);
    setCookieText('');
    if (!res.ok) {
      onNotify(res.error || '无法识别会话格式或缺少所需 Google Cookie。', 'error');
      return;
    }
    setCookieModalOpen(false);
    setCookieName('');
    onGleam();
    onNotify(addAsNew ? '已加密保存并添加新账户。' : '已更新当前活动账户凭据。', 'ok');
    if (res.result?.deviceBound) setDeviceBoundDialog(true);
    await onRefreshAll();
  };

  const handleImportFile = async (addAsNew: boolean, displayName: string) => {
    setFileImportModalOpen(false);
    setBusyId('import_file');
    const res = await host.importAccountFile(addAsNew, displayName.trim());
    setBusyId(null);
    if (!res.ok) {
      onNotify(res.error || '导入会话文件失败。', 'error');
      return;
    }
    if (res.result?.cancelled) return;
    setFileDisplayName('');
    onGleam();
    onNotify(addAsNew ? '已从本地文件导入新账户。' : '已从本地文件更新活动账户凭据。', 'ok');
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
      onNotify(res.error || '切换账户失败。', 'error');
      return;
    }
    setBusySwitchTarget(null);
    onGleam();
    onNotify(`已切换至「${acct.displayName}」。`, 'ok');
    await onRefreshAll();
  };

  const handleVerify = async (acct: AccountRecord) => {
    if (!isRunningLike) {
      onNotify('请先在「01 枢纽」启动服务后再执行在线验证。', 'error');
      return;
    }
    setBusyId(acct.id);
    const res = acct.active ? await host.refreshActiveAccount() : await host.verifyAccount(acct.id);
    setBusyId(null);
    if (!res.ok) {
      onNotify(res.error || '验证账户失败。', 'error');
    } else {
      onGleam();
      onNotify(`已完成「${acct.displayName}」的在线验证与模型刷新。`, 'ok');
      await onRefreshAll();
    }
  };

  const handleRenameSubmit = async () => {
    if (!renameTarget || !renameInput.trim()) return;
    setBusyId(renameTarget.id);
    const res = await host.renameAccount(renameTarget.id, renameInput.trim());
    setBusyId(null);
    if (!res.ok) {
      onNotify(res.error || '重命名账户失败。', 'error');
      return;
    }
    setRenameTarget(null);
    onNotify('账户名称已更新。', 'ok');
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
      onNotify(res.error || '删除账户失败。', 'error');
      return;
    }
    onNotify(`已删除账户「${name}」及其加密凭据。`, 'brand');
    await onRefreshAll();
  };

  const handleClearCache = async (acct: AccountRecord) => {
    if (!isRunningLike) {
      onNotify('请先启动服务后再清除运行时会话缓存。', 'error');
      return;
    }
    const res = await host.clearAccountCache(acct.id);
    if (res.ok) {
      onGleam();
      onNotify(`已清除「${acct.displayName}」的思考签名、会话缓存与临时模型状态。`, 'ok');
    } else {
      onNotify(res.error || '清除会话缓存失败。', 'error');
    }
  };

  const handleClearAll = async () => {
    setConfirmClearAll(false);
    setBusyId('clear_all');
    const res = await host.clearAllAccounts();
    setBusyId(null);
    if (res.ok) {
      onNotify('已清除全部本机账户记录与运行时缓存。', 'brand');
      await onRefreshAll();
    } else {
      onNotify(res.error || '清除全部账户失败。', 'error');
    }
  };

  return (
    <div>
      <header className="mb-masthead">
        <div className="mb-masthead-copy">
          <div className="mb-eyebrow">
            <span>02</span>
            <span className="mb-eyebrow-sep">//</span>
            <span>晶簇分枝</span>
            <span className="mb-eyebrow-sep">·</span>
            <span className="mb-eyebrow-sub">
              {isPlugin ? 'AES-256-GCM 独立多账户隔离' : 'DPAPI V2 独立多账户隔离'}
            </span>
          </div>
          <h1 className="mb-page-title">本机凭据管理</h1>
          <p className="mb-page-subtitle">
            支持导入 Playwright storage_state.json、Cookie-Editor JSON、Netscape cookies.txt 或单行 Cookie 请求头（上限 256 KiB）。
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
              <IconUpload size={14} />
              <span>导入会话文件</span>
            </button>
            <button
              type="button"
              className="mb-btn"
              disabled={busyId !== null}
              onClick={() => {
                setCookieMode(accounts.length > 0 ? 'add' : 'add');
                setCookieText('');
                setCookieName('');
                setCookieVisible(false);
                setCookieModalOpen(true);
              }}
            >
              <IconKey size={14} />
              <span>输入 Cookie</span>
            </button>
            <button
              type="button"
              className="mb-btn mb-btn--ghost"
              onClick={() => void host.openExternal('https://aistudio.google.com/')}
            >
              <IconExternal size={14} />
              <span>打开 Google AI Studio</span>
            </button>
          </div>
        </div>
        <div className="mb-masthead-glyph">
          <BionicGlyph id="accounts" size={96} gleamKey={gleamKey} />
        </div>
      </header>

      {(data.indexUnreadable || data.migrationError) && (
        <section className="mb-section">
          <div className="mb-banner mb-banner--error">
            <div>
              {data.indexUnreadable
                ? '账户索引损坏，本机加密凭据已保留。可使用下方「清除全部账户」重置后重新导入。'
                : `检测到旧版账户迁移告警（${data.migrationError}），原有旧文件已原样保留。`}
            </div>
          </div>
        </section>
      )}

      {/* Multi-Account List */}
      <section className="mb-section">
        <div className="mb-section-head">
          <div className="mb-section-title-group">
            <span className="mb-section-code">02.A</span>
            <h2 className="mb-section-title">已保存账户（{accounts.length}）</h2>
          </div>
          {activeAccount && (
            <div className="mb-row">
              <button
                type="button"
                className="mb-btn mb-btn--sm"
                disabled={!isRunningLike || busyId !== null}
                onClick={() => void handleVerify(activeAccount)}
              >
                <IconRefresh size={13} />
                <span>验证 / 刷新模型</span>
              </button>
              <button
                type="button"
                className="mb-btn mb-btn--ghost mb-btn--sm"
                disabled={!isRunningLike || busyId !== null}
                onClick={() => void handleClearCache(activeAccount)}
              >
                <span>清除会话缓存</span>
              </button>
            </div>
          )}
        </div>

        {accounts.length === 0 ? (
          <div className="mb-empty">
            <IconShield size={22} />
            <div style={{ color: 'var(--mb-ink-primary)', fontWeight: 500 }}>尚未导入 Google AI Studio 账户</div>
            <div style={{ fontSize: 12.5, maxWidth: '48ch' }}>
              使用浏览器登录 Google AI Studio 后导出 Cookie JSON 或复制请求头导入。凭据仅在本机加密，绝不上传第三方。
            </div>
          </div>
        ) : (
          <div className="mb-list">
            {accounts.map((acct) => {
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

              return (
                <div
                  key={acct.id}
                  className={`mb-list-row ${acct.active ? 'mb-list-row--active' : ''}`}
                >
                  <div className="mb-col" style={{ gap: 5, minWidth: 0, flex: 1 }}>
                    <div className="mb-row" style={{ gap: 8 }}>
                      <span style={{ fontWeight: 600, fontSize: 14, color: 'var(--mb-ink-primary)' }}>
                        {acct.displayName}
                      </span>
                      {acct.active && <span className="mb-tag mb-tag--brand">当前活动</span>}
                      <StatusBadge label={st.label} tone={st.tone} />
                      {acct.deviceBound && (
                        <span className="mb-tag mb-tag--warn" title="含 __Secure-1PSIDRTS，通常约 2 小时后可能失效">
                          设备绑定 ~2h
                        </span>
                      )}
                    </div>
                    <div className="mb-row mb-muted" style={{ fontSize: 12, gap: 14 }}>
                      <span className="mb-mono">ID {acct.id}</span>
                      <span className="mb-mono">模型 {liveModels}</span>
                      <span>最近验证 {formatTime(acct.lastVerifiedAtMs)}</span>
                      {acct.lastError && (
                        <span style={{ color: 'var(--mb-status-error-text)' }}>错误：{acct.lastError}</span>
                      )}
                    </div>
                  </div>

                  <div className="mb-row" style={{ gap: 6 }}>
                    {!acct.active && (
                      <button
                        type="button"
                        className="mb-btn mb-btn--primary mb-btn--sm"
                        disabled={isBusy}
                        onClick={() => void handleSwitch(acct, false)}
                      >
                        设为活动
                      </button>
                    )}
                    <button
                      type="button"
                      className="mb-btn mb-btn--ghost mb-btn--sm"
                      disabled={!isRunningLike || isBusy}
                      onClick={() => void handleVerify(acct)}
                      title="验证并刷新模型列表"
                    >
                      <IconRefresh size={12} />
                      <span>验证</span>
                    </button>
                    <button
                      type="button"
                      className="mb-btn mb-btn--ghost mb-btn--sm"
                      disabled={isBusy}
                      onClick={() => {
                        setRenameTarget(acct);
                        setRenameInput(acct.displayName);
                      }}
                      title="重命名账户"
                    >
                      <IconEdit size={12} />
                    </button>
                    <button
                      type="button"
                      className="mb-btn mb-btn--danger mb-btn--sm"
                      disabled={isBusy}
                      onClick={() => setDeleteTarget(acct)}
                      title="删除账户"
                    >
                      <IconTrash size={12} />
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* Danger Zone */}
      {accounts.length > 0 && (
        <section className="mb-section">
          <div className="mb-row-between">
            <div className="mb-col" style={{ gap: 3 }}>
              <span style={{ fontWeight: 500, fontSize: 13.5 }}>退出并清除全部本机账户</span>
              <span className="mb-muted" style={{ fontSize: 12 }}>
                {isPlugin
                  ? '立即终止当前生成、删除 AES-256-GCM 加密账户库与运行时缓存（原始导出文件需自行管理）。'
                  : '立即终止当前生成、删除 DPAPI 加密账户库与运行时缓存（原始导出文件需自行管理）。'}
              </span>
            </div>
            <button
              type="button"
              className="mb-btn mb-btn--danger mb-btn--sm"
              disabled={busyId !== null}
              onClick={() => setConfirmClearAll(true)}
            >
              <IconTrash size={13} />
              <span>退出并清除本机账户</span>
            </button>
          </div>
        </section>
      )}

      {/* Cookie Input Modal */}
      <Modal
        open={cookieModalOpen}
        title="导入本人 Cookie / 会话文本"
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
              加密并导入
            </button>
          </>
        }
      >
        <div className="mb-banner">
          {isPlugin
            ? '凭据仅保存于本机 AES-256-GCM 加密存储，启动服务后直连 Google AI Studio 验证。'
            : '凭据仅保存于本机 Windows DPAPI 加密存储，启动服务后直连 Google AI Studio 验证。'}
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
                作为新账户添加并启用
              </button>
              <button
                type="button"
                className="mb-segment-btn"
                aria-pressed={cookieMode === 'update'}
                onClick={() => setCookieMode('update')}
              >
                更新当前活动账户
              </button>
            </div>
          </div>
        )}
        {(accounts.length === 0 || cookieMode === 'add') && (
          <div className="mb-field">
            <label className="mb-label" htmlFor="acct-name-input">
              <span>账户名称（可选）</span>
              <span className="mb-label-hint">留空自动编号</span>
            </label>
            <input
              id="acct-name-input"
              className="mb-input"
              maxLength={64}
              placeholder="例如：主号 / Firefox 长效会话"
              value={cookieName}
              onChange={(e) => setCookieName(e.target.value)}
            />
          </div>
        )}
        <div className="mb-field">
          <div className="mb-label">
            <label htmlFor="acct-cookie-input">Cookie 请求头 / JSON 凭据</label>
            <button
              type="button"
              className="mb-btn mb-btn--ghost mb-btn--sm"
              onClick={() => setCookieVisible((v) => !v)}
            >
              {cookieVisible ? '掩码隐藏' : '明文核对'}
            </button>
          </div>
          {cookieVisible ? (
            <textarea
              id="acct-cookie-input"
              className="mb-textarea mb-textarea--mono"
              placeholder="粘贴 Cookie-Editor JSON、storage_state.json 或单行 Cookie..."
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
              placeholder="粘贴凭据（默认掩码保护，上限 256 KiB）"
              value={cookieText}
              onChange={(e) => setCookieText(e.target.value)}
              autoComplete="off"
            />
          )}
        </div>
      </Modal>

      {/* File Import Mode Modal (when accounts already exist) */}
      <Modal
        open={fileImportModalOpen}
        title="从本地文件导入会话"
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
              选择本地文件
            </button>
          </>
        }
      >
        <div className="mb-field">
          <span className="mb-label">导入目标</span>
          <div className="mb-segment">
            <button
              type="button"
              className="mb-segment-btn"
              aria-pressed={fileImportMode === 'add'}
              onClick={() => setFileImportMode('add')}
            >
              作为新账户添加并启用
            </button>
            <button
              type="button"
              className="mb-segment-btn"
              aria-pressed={fileImportMode === 'update'}
              onClick={() => setFileImportMode('update')}
            >
              更新当前活动账户
            </button>
          </div>
        </div>
        {fileImportMode === 'add' && (
          <div className="mb-field">
            <label className="mb-label" htmlFor="file-acct-name">账户名称（可选）</label>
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
        title="修改账户名称"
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
              保存名称
            </button>
          </>
        }
      >
        <div className="mb-field">
          <label className="mb-label" htmlFor="rename-acct-input">新账户名称</label>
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
        title={`删除账户「${deleteTarget?.displayName ?? ''}」？`}
        onClose={() => setDeleteTarget(null)}
        footer={
          <>
            <button type="button" className="mb-btn mb-btn--ghost" onClick={() => setDeleteTarget(null)}>
              取消
            </button>
            <button type="button" className="mb-btn mb-btn--danger" onClick={() => void handleDeleteConfirm()}>
              确认删除
            </button>
          </>
        }
      >
        <p style={{ margin: 0, fontSize: 13, color: 'var(--mb-ink-secondary)' }}>
          {isPlugin
            ? '将删除该账户的本机 AES-256-GCM 加密凭据。若为当前活动账户，将自动切换至剩余其他账户。'
            : '将删除该账户的本机 DPAPI 加密凭据。若为当前活动账户，将自动切换至剩余其他账户。'}
        </p>
      </Modal>

      {/* Busy Switch Confirm */}
      <Modal
        open={busySwitchTarget !== null}
        title="当前账户有在途请求"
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
              取消在途请求并切换
            </button>
          </>
        }
      >
        <p style={{ margin: 0, fontSize: 13, color: 'var(--mb-ink-secondary)' }}>
          当前活动账户仍有进行中或排队中的生成请求，是否立即取消并切换至「{busySwitchTarget?.displayName}」？
        </p>
      </Modal>

      {/* Clear All Accounts Confirm */}
      <Modal
        open={confirmClearAll}
        title="退出并清除全部本机账户？"
        onClose={() => setConfirmClearAll(false)}
        footer={
          <>
            <button type="button" className="mb-btn mb-btn--ghost" onClick={() => setConfirmClearAll(false)}>
              取消
            </button>
            <button type="button" className="mb-btn mb-btn--danger" onClick={() => void handleClearAll()}>
              确认全部清除
            </button>
          </>
        }
      >
        <p style={{ margin: 0, fontSize: 13, color: 'var(--mb-ink-secondary)' }}>
          将删除所有已保存账户的加密凭据并清理运行时缓存。你保存在磁盘上的原始导出文件不受影响。
        </p>
      </Modal>

      {/* Device Bound Session Notice */}
      <Modal
        open={deviceBoundDialog}
        title="已导入设备绑定会话"
        onClose={() => setDeviceBoundDialog(false)}
        footer={
          <button type="button" className="mb-btn mb-btn--primary" onClick={() => setDeviceBoundDialog(false)}>
            知道了
          </button>
        }
      >
        <p style={{ margin: 0, fontSize: 13, color: 'var(--mb-ink-secondary)', lineHeight: 1.65 }}>
          检测到此 Cookie 含设备绑定字段（<span className="mb-mono">__Secure-1PSIDRTS</span>），已放行并继续验证。
          该会话绑定原浏览器设备，通常约 2 小时后可能失效，失效后重新导出导入即可；如需更长有效期，建议改用 Firefox 或无痕窗口重新登录 Google AI Studio 后导出。
        </p>
      </Modal>
    </div>
  );
};
