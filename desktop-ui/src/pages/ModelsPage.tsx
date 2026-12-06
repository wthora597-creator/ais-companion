import React, { useEffect, useMemo, useState } from 'react';
import { host } from '../bridge/host';
import type { BootstrapPayload, ModelRecord } from '../bridge/types';
import { BionicGlyph } from '../components/BionicGlyph';
import { IconRefresh, IconSearch } from '../components/Icons';
import { MechanicalSwitch, StatusBadge, type StatusTone } from '../components/Primitives';

interface ModelsPageProps {
  data: BootstrapPayload;
  models: ModelRecord[];
  gleamKey: number;
  onReloadModels: () => Promise<void>;
  onModelsUpdated: (next: ModelRecord[]) => void;
  onNotify: (msg: string, tone?: 'brand' | 'ok' | 'error') => void;
  onGleam: () => void;
}

type FilterKey = 'all' | 'visible' | 'hidden' | 'degraded';

function modelStatusMeta(rec: ModelRecord, nowMs: number): { label: string; tone: StatusTone } {
  if (rec.hidden || rec.status === 'hidden') return { label: '已隐藏', tone: 'idle' };
  const cooldownSec =
    rec.cooldown_until_ms && rec.cooldown_until_ms > nowMs
      ? Math.ceil((rec.cooldown_until_ms - nowMs) / 1000)
      : 0;
  switch (rec.status) {
    case 'available':
      return { label: '可用', tone: 'ok' };
    case 'unverified':
      return { label: '待首次验证', tone: 'brand' };
    case 'rate_limited':
      return { label: cooldownSec > 0 ? `限流冷却 ${cooldownSec}s` : '限流', tone: 'warn' };
    case 'temporarily_unavailable':
      return { label: cooldownSec > 0 ? `暂不可用 ${cooldownSec}s` : '暂不可用', tone: 'warn' };
    case 'permission_denied':
      return { label: '权限拒绝', tone: 'error' };
    case 'retired':
      return { label: '已下线', tone: 'idle' };
    default:
      return { label: rec.status || '未知', tone: 'idle' };
  }
}

export const ModelsPage: React.FC<ModelsPageProps> = ({
  data,
  models,
  gleamKey,
  onReloadModels,
  onModelsUpdated,
  onNotify,
  onGleam,
}) => {
  const activeAccount = data.accounts.find((a) => a.active) ?? data.accounts[0];
  const svcState = data.serviceStatus.service_state || data.serviceStatus.state || 'not_started';
  const isRunningLike =
    svcState === 'running' ||
    svcState === 'network_recovering' ||
    svcState === 'runtime_recovering' ||
    svcState === 'reauth_required';

  const [query, setQuery] = useState('');
  const [filter, setFilter] = useState<FilterKey>('all');
  const [busy, setBusy] = useState(false);
  const [nowMs, setNowMs] = useState(() => Date.now());

  useEffect(() => {
    const hasCooldown = models.some((m) => m.cooldown_until_ms && m.cooldown_until_ms > Date.now());
    if (!hasCooldown) return;
    const t = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, [models]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return models.filter((m) => {
      if (filter === 'visible' && m.hidden) return false;
      if (filter === 'hidden' && !m.hidden) return false;
      if (
        filter === 'degraded' &&
        !['rate_limited', 'permission_denied', 'temporarily_unavailable', 'retired'].includes(m.status)
      ) {
        return false;
      }
      if (!q) return true;
      return m.id.toLowerCase().includes(q) || (m.display_name || '').toLowerCase().includes(q);
    });
  }, [models, query, filter]);

  const visibleCount = models.filter((m) => !m.hidden).length;
  const hiddenCount = models.length - visibleCount;

  const handleToggleVisible = async (rec: ModelRecord, nextVisible: boolean) => {
    const acctId = rec.account_id || activeAccount?.id || '';
    const res = await host.setModelHidden(acctId, rec.id, !nextVisible);
    if (!res.ok) {
      onNotify(res.error || '更新模型显示状态失败。', 'error');
      return;
    }
    if (Array.isArray(res.result?.models)) {
      onModelsUpdated(res.result.models);
    } else {
      await onReloadModels();
    }
    onGleam();
    onNotify(`${rec.id} ${nextVisible ? '已在 /v1/models 显示' : '已从 /v1/models 隐藏'}。`, 'ok');
  };

  const handleRefreshCatalog = async () => {
    if (!isRunningLike) {
      onNotify('请先启动本地服务后刷新模型目录。', 'error');
      return;
    }
    setBusy(true);
    const res = await host.refreshActiveAccount();
    await onReloadModels();
    setBusy(false);
    if (res.ok) {
      onGleam();
      onNotify('已触发模型目录刷新，请稍候片刻查看最新列表。', 'ok');
    } else {
      onNotify(res.error || '刷新模型目录失败。', 'error');
    }
  };

  const handleResetStates = async (includeHidden: boolean) => {
    if (!isRunningLike) return;
    setBusy(true);
    const res = await host.resetModelStates(activeAccount?.id || '', includeHidden);
    setBusy(false);
    if (res.ok) {
      if (Array.isArray(res.result)) onModelsUpdated(res.result);
      else await onReloadModels();
      onGleam();
      onNotify(includeHidden ? '已重置全部模型状态并取消隐藏。' : '已重置模型限流与异常状态。', 'ok');
    } else {
      onNotify(res.error || '重置模型状态失败。', 'error');
    }
  };

  return (
    <div>
      <header className="mb-masthead">
        <div className="mb-masthead-copy">
          <div className="mb-eyebrow">
            <span>03</span>
            <span className="mb-eyebrow-sep">//</span>
            <span>放射花萼</span>
            <span className="mb-eyebrow-sep">·</span>
            <span className="mb-eyebrow-sub">
              {activeAccount ? activeAccount.displayName : '无活动账户'} · 可见 {visibleCount} / 共 {models.length}
            </span>
          </div>
          <h1 className="mb-page-title">模型可用性矩阵</h1>
          <p className="mb-page-subtitle">
            控制同设备酒馆通过 /v1/models 拉取到的可见模型目录，实时查看单模型限流冷却与能力标记。
          </p>
          <div className="mb-masthead-actions">
            <button
              type="button"
              className="mb-btn mb-btn--primary"
              disabled={!isRunningLike || busy}
              onClick={() => void handleRefreshCatalog()}
            >
              <IconRefresh size={14} />
              <span>刷新模型目录</span>
            </button>
            <button
              type="button"
              className="mb-btn mb-btn--ghost"
              disabled={!isRunningLike || busy || models.length === 0}
              onClick={() => void handleResetStates(false)}
            >
              重置冷却状态
            </button>
            {hiddenCount > 0 && (
              <button
                type="button"
                className="mb-btn mb-btn--ghost"
                disabled={!isRunningLike || busy}
                onClick={() => void handleResetStates(true)}
              >
                全部恢复显示 ({hiddenCount})
              </button>
            )}
          </div>
        </div>
        <div className="mb-masthead-glyph">
          <BionicGlyph id="models" size={96} gleamKey={gleamKey} />
        </div>
      </header>

      <section className="mb-section">
        <div className="mb-row-between" style={{ marginBottom: 14 }}>
          <div style={{ position: 'relative', flex: '1 1 240px', maxWidth: 360 }}>
            <span
              style={{
                position: 'absolute',
                left: 10,
                top: '50%',
                transform: 'translateY(-50%)',
                color: 'var(--mb-ink-muted)',
                pointerEvents: 'none',
                display: 'flex',
              }}
            >
              <IconSearch size={14} />
            </span>
            <input
              type="search"
              className="mb-input mb-input--mono"
              style={{ paddingLeft: 32 }}
              placeholder="筛选模型 ID 或名称…"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </div>

          <div className="mb-segment" role="group" aria-label="模型状态筛选">
            {(
              [
                ['all', `全部 (${models.length})`],
                ['visible', `可见 (${visibleCount})`],
                ['hidden', `已隐藏 (${hiddenCount})`],
                ['degraded', '限流/异常'],
              ] as [FilterKey, string][]
            ).map(([k, label]) => (
              <button
                key={k}
                type="button"
                className="mb-segment-btn"
                aria-pressed={filter === k}
                onClick={() => setFilter(k)}
              >
                {label}
              </button>
            ))}
          </div>
        </div>

        {!isRunningLike ? (
          <div className="mb-empty">
            <div style={{ color: 'var(--mb-ink-primary)', fontWeight: 500 }}>本地服务尚未启动</div>
            <div style={{ fontSize: 12.5 }}>请先在「01 枢纽」启动服务，待活动账户验证完成后自动拉取真实模型列表。</div>
          </div>
        ) : filtered.length === 0 ? (
          <div className="mb-empty">
            <div style={{ color: 'var(--mb-ink-primary)', fontWeight: 500 }}>
              {models.length === 0 ? '暂无在线模型记录' : '没有符合当前筛选条件的模型'}
            </div>
            <div style={{ fontSize: 12.5 }}>
              {models.length === 0
                ? '确认已导入有效的 Google AI Studio 账户并完成验证；若仅离线调试，酒馆可直接使用 ais-offline。'
                : '尝试清空搜索关键词或切换筛选标签。'}
            </div>
          </div>
        ) : (
          <div className="mb-table-wrap">
            <table className="mb-table">
              <thead>
                <tr>
                  <th>模型标识 / 名称</th>
                  <th>能力标记</th>
                  <th>实时状态</th>
                  <th style={{ textAlign: 'right' }}>酒馆可见</th>
                </tr>
              </thead>
              <tbody>
                {filtered.map((m) => {
                  const st = modelStatusMeta(m, nowMs);
                  const caps = m.capabilities ?? {};
                  return (
                    <tr key={m.id}>
                      <td>
                        <div className="mb-mono" style={{ color: 'var(--mb-ink-primary)', fontWeight: 500 }}>
                          {m.id}
                        </div>
                        {m.display_name && m.display_name !== m.id && (
                          <div className="mb-muted" style={{ fontSize: 11.5, marginTop: 2 }}>
                            {m.display_name}
                          </div>
                        )}
                        {m.last_error && (
                          <div style={{ fontSize: 11, color: 'var(--mb-status-error-text)', marginTop: 2 }}>
                            {m.last_error}
                          </div>
                        )}
                      </td>
                      <td>
                        <div className="mb-row" style={{ gap: 4 }}>
                          {caps.tools && <span className="mb-tag">Tools</span>}
                          {caps.thinking && <span className="mb-tag mb-tag--brand">Thinking</span>}
                          {caps.vision && <span className="mb-tag">Vision</span>}
                          {(caps.structured_output || caps.json_mode) && <span className="mb-tag">JSON</span>}
                          {!caps.tools && !caps.thinking && !caps.vision && !caps.structured_output && !caps.json_mode && (
                            <span className="mb-muted">—</span>
                          )}
                        </div>
                      </td>
                      <td>
                        <StatusBadge label={st.label} tone={st.tone} />
                      </td>
                      <td style={{ textAlign: 'right' }}>
                        <MechanicalSwitch
                          checked={!m.hidden}
                          label={`切换 ${m.id} 在酒馆中的可见性`}
                          onChange={(next) => void handleToggleVisible(m, next)}
                        />
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  );
};
