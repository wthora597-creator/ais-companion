import React, { useState } from 'react';
import { host } from '../bridge/host';
import type {
  BootstrapPayload,
  ErrorExplanation,
  HealthSnapshot,
  RequestHistoryEntry,
  UpdateStatusSnapshot,
} from '../bridge/types';
import { BionicGlyph } from '../components/BionicGlyph';
import { IconDownload, IconFolder, IconRefresh, IconTrash } from '../components/Icons';
import {
  MechanicalSwitch,
  Modal,
  StatusBadge,
  envSourceLabel,
  formatBytes,
  formatDurationMs,
  formatTime,
  healthValueMeta,
} from '../components/Primitives';

interface DiagnosticsPageProps {
  data: BootstrapPayload;
  health: HealthSnapshot | null;
  history: RequestHistoryEntry[];
  updateStatus: UpdateStatusSnapshot | null;
  gleamKey: number;
  onRefreshDiagnostics: (probeNetwork: boolean) => Promise<void>;
  onRefreshHistory: () => Promise<void>;
  onUpdateStatusChange: (next: UpdateStatusSnapshot | null) => void;
  onNotify: (msg: string, tone?: 'brand' | 'ok' | 'error') => void;
  onGleam: () => void;
}

export const DiagnosticsPage: React.FC<DiagnosticsPageProps> = ({
  data,
  health,
  history,
  updateStatus,
  gleamKey,
  onRefreshDiagnostics,
  onRefreshHistory,
  onUpdateStatusChange,
  onNotify,
  onGleam,
}) => {
  const diag = data.diagnostics;
  const effectiveHealth = health ?? diag.health ?? null;
  const effectiveUpdate = updateStatus ?? data.serviceStatus.update ?? null;
  const supportsAppUpdater = data.hostCapabilities ? data.hostCapabilities.supportsAppUpdater : true;
  const supportsOpenDir = data.hostCapabilities ? data.hostCapabilities.supportsOpenDiagnosticsDir : true;
  const svcState = data.serviceStatus.service_state || data.serviceStatus.state || 'not_started';
  const isRunningLike =
    svcState === 'running' ||
    svcState === 'network_recovering' ||
    svcState === 'runtime_recovering' ||
    svcState === 'reauth_required';

  const [probeNetwork, setProbeNetwork] = useState(false);
  const [busy, setBusy] = useState(false);
  const [savedPath, setSavedPath] = useState('');
  const [explainedError, setExplainedError] = useState<ErrorExplanation | null>(null);

  const [updateChannel, setUpdateChannel] = useState(
    effectiveUpdate?.channel || data.appSettings.updateChannel || 'stable'
  );
  const [autoCheck, setAutoCheck] = useState(
    effectiveUpdate?.auto_check_enabled ?? data.appSettings.autoCheckUpdates
  );

  const handleHealthRefresh = async () => {
    setBusy(true);
    await onRefreshDiagnostics(probeNetwork);
    setBusy(false);
    onGleam();
    onNotify('6 层健康检查与遥测快照已更新。', 'ok');
  };

  const handleExport = async () => {
    setBusy(true);
    const res = await host.saveDiagnostics();
    setBusy(false);
    if (res.ok && res.result?.path) {
      setSavedPath(res.result.path);
      onGleam();
      onNotify(
        supportsOpenDir ? `已导出脱敏诊断报告：${res.result.path}` : res.result.path,
        'ok'
      );
    } else {
      onNotify(res.error || '导出诊断报告失败。', 'error');
    }
  };

  const handleClearHistory = async () => {
    const res = await host.clearHistory();
    if (res.ok) {
      await onRefreshHistory();
      onNotify('已清空内存请求历史记录。', 'brand');
    }
  };

  const handleExplainError = async (code: string) => {
    if (!code) return;
    const res = await host.explainError(code);
    if (res.ok && res.result) {
      setExplainedError(res.result);
    } else {
      onNotify(`错误码：${code}`, 'error');
    }
  };

  const handleCheckUpdate = async () => {
    if (!isRunningLike) {
      onNotify('请先启动本地服务后经统一代理检查更新。', 'error');
      return;
    }
    setBusy(true);
    const res = await host.checkUpdates(updateChannel);
    setBusy(false);
    if (res.ok && res.result) {
      onUpdateStatusChange(res.result);
      onGleam();
      if (res.result.info?.update_available) {
        onNotify(`发现新版本 ${res.result.info.latest_version}。`, 'ok');
      } else {
        onNotify(`当前已是最新 ${updateChannel === 'prerelease' ? '测试版' : '稳定版'}（v${data.version}）。`, 'ok');
      }
    } else {
      onNotify(res.error || '检查更新失败，请确认网络或代理状态。', 'error');
    }
  };

  const handleSaveUpdatePrefs = async (nextChan: string, nextAuto: boolean) => {
    setUpdateChannel(nextChan);
    setAutoCheck(nextAuto);
    const res = await host.configureUpdates(nextChan, nextAuto, data.appSettings.updateCheckIntervalHours || 24);
    if (res.ok) {
      onNotify('更新通道偏好已保存。', 'ok');
    }
  };

  const handleDownloadUpdate = async () => {
    const info = effectiveUpdate?.info;
    if (!info?.asset_url || !info.asset_name) return;
    setBusy(true);
    const res = await host.downloadUpdate(info.asset_url, info.asset_name, info.asset_sha256 || '');
    setBusy(false);
    if (res.ok && res.result) {
      onUpdateStatusChange(res.result);
      onGleam();
      onNotify('已启动更新包后台下载与 SHA-256 校验。', 'brand');
    } else {
      onNotify(res.error || '启动更新下载失败。', 'error');
    }
  };

  const handleCancelDownload = async () => {
    const res = await host.cancelUpdateDownload();
    if (res.ok && res.result) {
      onUpdateStatusChange(res.result);
      onNotify('已取消更新下载。', 'brand');
    }
  };

  const layers: { key: string; name: string; val: string }[] = [
    { key: 'L1', name: '本地环回监听', val: effectiveHealth?.local_listener || (isRunningLike ? 'ok' : 'stopped') },
    { key: 'L2', name: 'Go 核心引擎', val: effectiveHealth?.go_core || (isRunningLike ? 'ok' : 'stopped') },
    { key: 'L3', name: '私有控制通道', val: effectiveHealth?.control_channel || (isRunningLike ? 'ok' : 'stopped') },
    { key: 'L4', name: '上游网络层', val: effectiveHealth?.upstream_network || 'idle' },
    { key: 'L5', name: '活动账户认证', val: effectiveHealth?.active_account_auth || diag.account_state || 'empty' },
    { key: 'L6', name: '生成运行时', val: effectiveHealth?.generation_runtime || 'idle' },
  ];

  const env = diag.account_environment;
  const heapBytes = diag.memory?.go_heap_objects_bytes;
  const goroutines = diag.memory?.go_goroutines;

  return (
    <div>
      <header className="mb-masthead">
        <div className="mb-masthead-copy">
          <div className="mb-eyebrow">
            <span>05</span>
            <span className="mb-eyebrow-sep">//</span>
            <span>节律断层</span>
            <span className="mb-eyebrow-sep">·</span>
            <span className="mb-eyebrow-sub">
              {supportsAppUpdater ? '6 层零探活健康 · 请求遥测 · 安全更新' : '6 层零探活健康 · 请求遥测 · 脱敏导出'}
            </span>
          </div>
          <h1 className="mb-page-title">{supportsAppUpdater ? '健康诊断与安全更新' : '健康诊断与遥测'}</h1>
          <p className="mb-page-subtitle">
            脱敏诊断绝不包含 Cookie、配对密钥、代理密码或对话正文。健康检查绝不向 Google 发送任何模型生成请求。
          </p>
          <div className="mb-masthead-actions">
            <button
              type="button"
              className="mb-btn mb-btn--primary"
              disabled={busy}
              onClick={() => void handleExport()}
            >
              <IconDownload size={14} />
              <span>导出诊断报告</span>
            </button>
            <button
              type="button"
              className="mb-btn"
              disabled={busy}
              onClick={() => void handleHealthRefresh()}
            >
              <IconRefresh size={14} />
              <span>刷新诊断</span>
            </button>
            {supportsOpenDir && (
              <button
                type="button"
                className="mb-btn mb-btn--ghost"
                onClick={() => void host.openDiagnosticsFolder()}
              >
                <IconFolder size={14} />
                <span>打开报告目录</span>
              </button>
            )}
          </div>
        </div>
        <div className="mb-masthead-glyph">
          <BionicGlyph id="diagnostics" size={96} gleamKey={gleamKey} />
        </div>
      </header>

      {savedPath && (
        <section className="mb-section">
          <div className="mb-banner mb-banner--ok">
            <div>
              {supportsOpenDir ? (
                <>
                  脱敏诊断报告已保存至：<span className="mb-mono">{savedPath}</span>
                </>
              ) : (
                <span>{savedPath}</span>
              )}
            </div>
            {supportsOpenDir && (
              <button
                type="button"
                className="mb-btn mb-btn--ghost mb-btn--sm"
                onClick={() => void host.openDiagnosticsFolder()}
              >
                定位目录
              </button>
            )}
          </div>
        </section>
      )}

      {/* 05.A 6-Layer Health Matrix */}
      <section className="mb-section">
        <div className="mb-section-head">
          <div className="mb-section-title-group">
            <span className="mb-section-code">05.A</span>
            <h2 className="mb-section-title">6 层零探活健康矩阵</h2>
          </div>
          <div className="mb-row">
            <span className="mb-muted" style={{ fontSize: 12 }}>探测上游连通性</span>
            <MechanicalSwitch
              checked={probeNetwork}
              label="健康检查时包含上游网络探测"
              onChange={setProbeNetwork}
            />
          </div>
        </div>

        <div className="mb-grid-3">
          {layers.map((layer) => {
            const m = healthValueMeta(layer.val);
            return (
              <div key={layer.key} className="mb-cell">
                <div className="mb-row-between" style={{ marginBottom: 6 }}>
                  <span className="mb-section-code">{layer.key}</span>
                  <StatusBadge label={m.label} tone={m.tone} />
                </div>
                <div style={{ fontWeight: 500, fontSize: 13.5 }}>{layer.name}</div>
                <div className="mb-mono mb-muted" style={{ fontSize: 11, marginTop: 3 }}>
                  {layer.val}
                </div>
              </div>
            );
          })}
        </div>

        {/* Runtime & 0.5.5 Environment Telemetry */}
        <div className="mb-grid-4" style={{ marginTop: 14 }}>
          <div className="mb-metric">
            <div className="mb-metric-label">核心 / ABI</div>
            <div className="mb-metric-value">{diag.core_version || '待启动'}</div>
            <div className="mb-metric-sub">{diag.abi || 'amd64'} · {diag.spidermonkey || 'SpiderMonkey'}</div>
          </div>
          <div className="mb-metric">
            <div className="mb-metric-label">出口环境</div>
            <div className="mb-metric-value">{env?.timezone || '未探测'}</div>
            <div className="mb-metric-sub">
              {env?.locale ? `${env.locale} · ${envSourceLabel(env.timezone_source)}` : '无出口环境快照'}
            </div>
          </div>
          <div className="mb-metric">
            <div className="mb-metric-label">请求计数</div>
            <div className="mb-metric-value">
              {diag.successful ?? 0} / {diag.failed ?? 0} / {diag.cancelled ?? 0}
            </div>
            <div className="mb-metric-sub">成功 / 失败 / 已取消</div>
          </div>
          <div className="mb-metric">
            <div className="mb-metric-label">核心内存 / 协程</div>
            <div className="mb-metric-value">{heapBytes ? formatBytes(heapBytes) : '—'}</div>
            <div className="mb-metric-sub">
              Goroutines {goroutines ?? '—'} · 回收 {diag.cleanup || '待启动'}
            </div>
          </div>
        </div>
      </section>

      {/* 05.B Request History & Retry Telemetry */}
      <section className="mb-section">
        <div className="mb-section-head">
          <div className="mb-section-title-group">
            <span className="mb-section-code">05.B</span>
            <h2 className="mb-section-title">最近请求遥测（仅元数据，上限 100 条）</h2>
          </div>
          <div className="mb-row">
            <button type="button" className="mb-btn mb-btn--ghost mb-btn--sm" onClick={() => void onRefreshHistory()}>
              <IconRefresh size={12} />
              <span>刷新</span>
            </button>
            {history.length > 0 && (
              <button type="button" className="mb-btn mb-btn--ghost mb-btn--sm" onClick={() => void handleClearHistory()}>
                <IconTrash size={12} />
                <span>清空</span>
              </button>
            )}
          </div>
        </div>

        {history.length === 0 ? (
          <div className="mb-empty" style={{ padding: '22px 16px' }}>
            <div>尚无请求遥测记录</div>
            <div style={{ fontSize: 12 }}>在酒馆发起对话请求后，这里会记录耗时、Token 用量与重试分类，绝不留存任何文本内容。</div>
          </div>
        ) : (
          <div className="mb-table-wrap">
            <table className="mb-table">
              <thead>
                <tr>
                  <th>时刻</th>
                  <th>模型</th>
                  <th>结果</th>
                  <th>首字 / 总耗时</th>
                  <th>Token 用量</th>
                  <th>重试遥测</th>
                </tr>
              </thead>
              <tbody>
                {history.slice(0, 25).map((item) => {
                  const ok = item.status === 'completed' || item.status === 'ok';
                  const cancelled = item.status === 'cancelled';
                  return (
                    <tr key={item.request_id}>
                      <td className="mb-mono mb-muted">{formatTime(item.timestamp_ms)}</td>
                      <td className="mb-mono">{item.model_id}</td>
                      <td>
                        {item.error_code ? (
                          <button
                            type="button"
                            className="mb-btn mb-btn--danger mb-btn--sm"
                            style={{ height: 24, padding: '0 8px', fontSize: 11 }}
                            onClick={() => void handleExplainError(item.error_code!)}
                          >
                            {item.error_code}
                          </button>
                        ) : (
                          <StatusBadge
                            label={ok ? item.finish_reason || 'completed' : cancelled ? 'cancelled' : item.status}
                            tone={ok ? 'ok' : cancelled ? 'warn' : 'error'}
                          />
                        )}
                      </td>
                      <td className="mb-mono">
                        {item.first_byte_ms}ms / {formatDurationMs(item.total_ms)}
                      </td>
                      <td className="mb-mono mb-muted">
                        {item.total_tokens ? `${item.prompt_tokens ?? 0}+${item.completion_tokens ?? 0}` : '—'}
                      </td>
                      <td className="mb-mono mb-muted">
                        {item.retried
                          ? `${item.attempts ?? 1}次 · ${item.recovery_outcome || item.raw_error_category || 'retried'}`
                          : '1次直通'}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* 05.C In-App Safe Updates (Windows Desktop Only) */}
      {supportsAppUpdater && (
        <section className="mb-section">
          <div className="mb-section-head">
            <div className="mb-section-title-group">
              <span className="mb-section-code">05.C</span>
              <h2 className="mb-section-title">应用内版本检测与安全更新</h2>
            </div>
            <div className="mb-row">
              <div className="mb-segment" role="group" aria-label="更新通道">
                <button
                  type="button"
                  className="mb-segment-btn"
                  aria-pressed={updateChannel === 'stable'}
                  onClick={() => void handleSaveUpdatePrefs('stable', autoCheck)}
                >
                  稳定版
                </button>
                <button
                  type="button"
                  className="mb-segment-btn"
                  aria-pressed={updateChannel === 'prerelease'}
                  onClick={() => void handleSaveUpdatePrefs('prerelease', autoCheck)}
                >
                  预发布测试版
                </button>
              </div>
              <button
                type="button"
                className="mb-btn mb-btn--sm"
                disabled={!isRunningLike || busy}
                onClick={() => void handleCheckUpdate()}
              >
                <IconRefresh size={13} />
                <span>检查更新</span>
              </button>
            </div>
          </div>

          <div className="mb-control-bench">
            <div className="mb-bench-left">
              <div className="mb-bench-title-row">
                <span className="mb-mono" style={{ fontWeight: 600 }}>v{data.version}</span>
                <StatusBadge
                  label={
                    effectiveUpdate?.state === 'available'
                      ? `发现新版 v${effectiveUpdate.info?.latest_version}`
                      : effectiveUpdate?.state === 'downloading'
                        ? `下载中 ${effectiveUpdate.progress_percent ?? 0}%`
                        : effectiveUpdate?.state === 'ready_to_install'
                          ? '校验通过待安装'
                          : effectiveUpdate?.state === 'up_to_date'
                            ? '已是最新'
                            : '待检测'
                  }
                  tone={
                    effectiveUpdate?.state === 'available' || effectiveUpdate?.state === 'ready_to_install'
                      ? 'brand'
                      : effectiveUpdate?.state === 'failed'
                        ? 'error'
                        : effectiveUpdate?.state === 'up_to_date'
                          ? 'ok'
                          : 'idle'
                  }
                />
              </div>
              <div className="mb-bench-desc">
                {effectiveUpdate?.error
                  ? effectiveUpdate.error
                  : effectiveUpdate?.info?.update_available
                    ? `资产 ${effectiveUpdate.info.asset_name} (${formatBytes(effectiveUpdate.info.asset_size)}) · 升级前强制 SHA-256 与 CMS 证书指纹校验，绝不在生成中自动重启。`
                    : '经统一代理访问 GitHub Releases；默认绝不强制静默更新。'}
              </div>
              {effectiveUpdate?.state === 'downloading' && (
                <div className="mb-progress-track" style={{ marginTop: 6 }}>
                  <div
                    className="mb-progress-fill"
                    style={{ width: `${effectiveUpdate.progress_percent ?? 0}%` }}
                  />
                </div>
              )}
            </div>

            <div className="mb-bench-actions">
              {effectiveUpdate?.state === 'available' && effectiveUpdate.info?.asset_url && (
                <button
                  type="button"
                  className="mb-btn mb-btn--primary mb-btn--sm"
                  disabled={busy}
                  onClick={() => void handleDownloadUpdate()}
                >
                  <IconDownload size={13} />
                  <span>下载更新包</span>
                </button>
              )}
              {effectiveUpdate?.state === 'downloading' && (
                <button
                  type="button"
                  className="mb-btn mb-btn--danger mb-btn--sm"
                  onClick={() => void handleCancelDownload()}
                >
                  取消下载
                </button>
              )}
            </div>
          </div>

          <div className="mb-switch-row" style={{ marginTop: 8 }}>
            <div className="mb-switch-copy">
              <span className="mb-switch-title">启动后定期自动检查更新</span>
              <span className="mb-switch-desc">每 24 小时检查一次新版本，仅提示不自动安装。</span>
            </div>
            <MechanicalSwitch
              checked={autoCheck}
              label="自动检查更新"
              onChange={(v) => void handleSaveUpdatePrefs(updateChannel, v)}
            />
          </div>
        </section>
      )}

      <Modal
        open={explainedError !== null}
        title={explainedError?.title || '错误诊断说明'}
        onClose={() => setExplainedError(null)}
        footer={
          <button type="button" className="mb-btn mb-btn--primary" onClick={() => setExplainedError(null)}>
            知道了
          </button>
        }
      >
        {explainedError && (
          <div className="mb-col" style={{ gap: 10 }}>
            <div className="mb-row">
              <span className="mb-tag mb-tag--brand">{explainedError.code}</span>
              {explainedError.http_status && <span className="mb-tag">HTTP {explainedError.http_status}</span>}
              {explainedError.category && <span className="mb-tag">{explainedError.category}</span>}
            </div>
            <p style={{ margin: 0, fontSize: 13 }}>{explainedError.message}</p>
            <div className="mb-banner mb-banner--brand">
              <div>
                <strong>建议处理：</strong>
                {explainedError.suggestion}
              </div>
            </div>
          </div>
        )}
      </Modal>
    </div>
  );
};
