import React, { useCallback, useEffect, useRef, useState } from 'react';
import { host } from './bridge/host';
import type {
  BootstrapPayload,
  ControlEventMessage,
  EngineStatusSnapshot,
  HealthSnapshot,
  ModelRecord,
  PageId,
  RequestHistoryEntry,
  UpdateStatusSnapshot,
} from './bridge/types';
import { BionicGlyph } from './components/BionicGlyph';
import { StatusBadge, serviceStateMeta } from './components/Primitives';
import { AccountsPage } from './pages/AccountsPage';
import { DiagnosticsPage } from './pages/DiagnosticsPage';
import { ModelsPage } from './pages/ModelsPage';
import { NetworkPage } from './pages/NetworkPage';
import { OverviewPage } from './pages/OverviewPage';

interface ToastItem {
  id: number;
  message: string;
  tone: 'brand' | 'ok' | 'error';
}

const NAV_ITEMS: { id: PageId; index: string; label: string }[] = [
  { id: 'overview', index: '01', label: '枢纽' },
  { id: 'accounts', index: '02', label: '凭据' },
  { id: 'models', index: '03', label: '矩阵' },
  { id: 'network', index: '04', label: '拓扑' },
  { id: 'diagnostics', index: '05', label: '断层' },
];

export const App: React.FC = () => {
  const [page, setPage] = useState<PageId>('overview');
  const [data, setData] = useState<BootstrapPayload | null>(null);
  const [bootError, setBootError] = useState('');
  const [models, setModels] = useState<ModelRecord[]>([]);
  const [history, setHistory] = useState<RequestHistoryEntry[]>([]);
  const [health, setHealth] = useState<HealthSnapshot | null>(null);
  const [updateStatus, setUpdateStatus] = useState<UpdateStatusSnapshot | null>(null);
  const [gleamKey, setGleamKey] = useState(0);
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const [busy, setBusy] = useState(false);

  const lastSeqRef = useRef<number>(0);
  const toastIdRef = useRef<number>(0);
  const pageRef = useRef<PageId>(page);
  pageRef.current = page;

  const triggerGleam = useCallback(() => {
    setGleamKey((k) => k + 1);
  }, []);

  const notify = useCallback((message: string, tone: 'brand' | 'ok' | 'error' = 'brand') => {
    const id = ++toastIdRef.current;
    setToasts((prev) => [...prev.slice(-2), { id, message, tone }]);
    window.setTimeout(() => {
      setToasts((prev) => prev.filter((t) => t.id !== id));
    }, 3600);
  }, []);

  const loadModels = useCallback(async () => {
    const res = await host.listModels('');
    if (res.ok && Array.isArray(res.result)) {
      setModels(res.result);
    }
  }, []);

  const loadHistory = useCallback(async () => {
    const res = await host.listHistory(50);
    if (res.ok && Array.isArray(res.result)) {
      setHistory(res.result);
    }
  }, []);

  const refreshDiagnostics = useCallback(async (probeNetwork: boolean) => {
    const [hRes, dRes] = await Promise.all([host.healthCheck(probeNetwork), host.getDiagnostics()]);
    if (hRes.ok && hRes.result) setHealth(hRes.result);
    if (dRes.ok && dRes.result && Object.keys(dRes.result).length > 0) {
      setData((prev) => (prev ? { ...prev, diagnostics: dRes.result! } : prev));
    }
  }, []);

  const refreshAll = useCallback(async () => {
    setBusy(true);
    const res = await host.bootstrap();
    setBusy(false);
    if (!res.ok || !res.result) {
      setBootError(
        res.error ||
          (host.isServerPlugin ? '无法连接 SillyTavern 插件控制接口。' : '无法初始化本地桌面控制器。')
      );
      return;
    }
    setBootError('');
    setData(res.result);
    if (typeof res.result.serviceStatus.latest_event_seq === 'number') {
      lastSeqRef.current = Math.max(lastSeqRef.current, res.result.serviceStatus.latest_event_seq);
    }
    if (res.result.serviceStatus.update) {
      setUpdateStatus(res.result.serviceStatus.update);
    }
    const st = res.result.serviceStatus.service_state || res.result.serviceStatus.state;
    const active = st === 'running' || st === 'network_recovering' || st === 'runtime_recovering' || st === 'reauth_required';
    if (active) {
      await Promise.all([loadModels(), loadHistory()]);
    } else {
      setModels([]);
    }
  }, [loadHistory, loadModels]);

  // Initial authoritative bootstrap
  useEffect(() => {
    void refreshAll();
  }, [refreshAll]);

  // Load page-specific live data when switching to Models or Diagnostics
  useEffect(() => {
    if (!data) return;
    if (page === 'models') void loadModels();
    else if (page === 'diagnostics') {
      void loadHistory();
      void refreshDiagnostics(false);
    }
  }, [page, data !== null, loadHistory, loadModels, refreshDiagnostics]);

  // Real-time ControlEvent subscription with monotonic seq gap / overflow auto-resync
  useEffect(() => {
    const unsub = host.onEvent((evt: ControlEventMessage) => {
      if (evt.seq > 0 && evt.seq <= lastSeqRef.current) return;
      const skipped = lastSeqRef.current > 0 && evt.seq > lastSeqRef.current + 1;
      if (evt.seq > 0) lastSeqRef.current = evt.seq;

      if (evt.type === 'events_overflow') {
        lastSeqRef.current = 0;
        void refreshAll();
        return;
      }

      if (skipped) {
        void refreshAll();
        return;
      }

      if (evt.type === 'engine_state_changed') {
        const p = evt.payload as Partial<EngineStatusSnapshot> | null;
        if (p && typeof p === 'object') {
          setData((prev) => {
            if (!prev?.hostCapabilities) return prev;
            const prevEngine = prev.hostCapabilities.engine;
            const mergedEngine: EngineStatusSnapshot = {
              platformId: p.platformId !== undefined ? p.platformId : (prevEngine?.platformId ?? null),
              supported: p.supported ?? prevEngine?.supported ?? false,
              installed: p.installed ?? prevEngine?.installed ?? false,
              source: p.source ?? prevEngine?.source ?? 'none',
              binaryPath: p.binaryPath ?? prevEngine?.binaryPath ?? '',
              expectedBinaryName: p.expectedBinaryName ?? prevEngine?.expectedBinaryName ?? '',
              manualBinDir: p.manualBinDir ?? prevEngine?.manualBinDir ?? '',
              version: p.version ?? prevEngine?.version ?? '',
              releaseTag: p.releaseTag ?? prevEngine?.releaseTag,
              assetName: p.assetName ?? prevEngine?.assetName,
              downloadState: p.downloadState ?? prevEngine?.downloadState ?? 'idle',
              bytesDownloaded: p.bytesDownloaded ?? prevEngine?.bytesDownloaded,
              totalBytes: p.totalBytes ?? prevEngine?.totalBytes,
              progressPercent: p.progressPercent ?? prevEngine?.progressPercent,
              verifiedSha256: p.verifiedSha256 ?? prevEngine?.verifiedSha256,
              errorCode: p.errorCode ?? '',
              error: p.error ?? '',
            };
            return {
              ...prev,
              hostCapabilities: {
                ...prev.hostCapabilities,
                engine: mergedEngine,
              },
            };
          });
          if (p.downloadState === 'ready' || p.installed) {
            triggerGleam();
          }
        }
        return;
      }

      if (evt.type === 'model_state_changed') {
        const p = evt.payload as { models?: ModelRecord[] } | null;
        if (p && Array.isArray(p.models)) setModels(p.models);
        triggerGleam();
        return;
      }

      if (evt.type === 'update_state_changed') {
        const p = evt.payload as UpdateStatusSnapshot | null;
        if (p) setUpdateStatus(p);
        return;
      }

      if (evt.type === 'service_state_changed' || evt.type === 'account_state_changed' || evt.type === 'config_changed') {
        triggerGleam();
        void refreshAll();
        return;
      }

      if (evt.type === 'queue_state_changed') {
        const q = evt.payload as BootstrapPayload['serviceStatus']['queue'];
        setData((prev) =>
          prev
            ? { ...prev, serviceStatus: { ...prev.serviceStatus, queue: q } }
            : prev
        );
        if (pageRef.current === 'diagnostics') void loadHistory();
        return;
      }

      if (evt.type === 'recovery_state_changed') {
        void refreshAll();
      }
    });
    return unsub;
  }, [loadHistory, refreshAll, triggerGleam]);

  // Keyboard shortcuts Alt+1..5
  useEffect(() => {
    const onKey = (ev: KeyboardEvent) => {
      if (!ev.altKey) return;
      const idx = Number(ev.key) - 1;
      if (idx >= 0 && idx < NAV_ITEMS.length) {
        ev.preventDefault();
        setPage(NAV_ITEMS[idx].id);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  if (!data) {
    return (
      <div
        style={{
          height: '100vh',
          display: 'grid',
          placeItems: 'center',
          background: 'var(--mb-bg-monolith)',
          padding: 24,
        }}
      >
        <div className="mb-col" style={{ alignItems: 'center', gap: 14, maxWidth: 420, textAlign: 'center' }}>
          <BionicGlyph id="brandMark" size={44} />
          <div style={{ fontSize: 15, fontWeight: 500 }}>
            {bootError
              ? host.isServerPlugin
                ? 'ST 服务端插件未就绪'
                : '本地桌面宿主未就绪'
              : '正在连接 AIS 本地伴侣…'}
          </div>
          {bootError && (
            <>
              <div className="mb-banner mb-banner--error" style={{ textAlign: 'left' }}>
                {bootError}
              </div>
              <button type="button" className="mb-btn mb-btn--sm" disabled={busy} onClick={() => void refreshAll()}>
                重新连接
              </button>
            </>
          )}
        </div>
      </div>
    );
  }

  const svcState = data.serviceStatus.service_state || data.serviceStatus.state || 'not_started';
  const svcMeta = serviceStateMeta(svcState);
  const endpoint = data.serviceStatus.base_url || `http://127.0.0.1:${data.appSettings.listenPort}/v1`;
  const hasReauth = svcState === 'reauth_required' || data.serviceStatus.account?.state === 'expired';
  const isServerPlugin = data.hostCapabilities?.kind === 'st-server-plugin';
  const supportsAppUpdater = data.hostCapabilities ? data.hostCapabilities.supportsAppUpdater : true;
  const brandMeta = isServerPlugin
    ? `ST 服务端插件 · ${data.hostCapabilities?.platformId || data.hostCapabilities?.osLabel || 'plugin'}`
    : `v${data.version} · 本机中继`;

  return (
    <div className="mb-shell">
      {/* Left Monolith Navigation Spine */}
      <aside className="mb-spine" aria-label="主导航">
        <div className="mb-brand">
          <div className="mb-brand-mark">
            <BionicGlyph id="brandMark" size={28} gleamKey={gleamKey} />
          </div>
          <div className="mb-brand-copy">
            <div className="mb-brand-title">AIS 本地伴侣</div>
            <div className="mb-brand-meta" title={brandMeta}>
              {brandMeta}
            </div>
          </div>
        </div>

        <nav className="mb-nav">
          {NAV_ITEMS.map((item) => {
            let badge: { text: string; tone?: 'warn' | 'error' } | null = null;
            if (item.id === 'accounts') {
              if (hasReauth) badge = { text: '重登', tone: 'error' };
              else if (data.accounts.length > 0) badge = { text: String(data.accounts.length) };
            } else if (item.id === 'models' && models.length > 0) {
              badge = { text: String(models.filter((m) => !m.hidden).length) };
            } else if (item.id === 'diagnostics' && supportsAppUpdater && updateStatus?.info?.update_available) {
              badge = { text: '新版', tone: 'warn' };
            }

            return (
              <button
                key={item.id}
                type="button"
                className="mb-nav-item"
                aria-current={page === item.id ? 'page' : undefined}
                title={`${item.index} ${item.label} (Alt+${Number(item.index)})`}
                onClick={() => setPage(item.id)}
              >
                <span className="mb-nav-index">{item.index}</span>
                <span className="mb-nav-label">{item.label}</span>
                {badge && (
                  <span className={`mb-nav-badge ${badge.tone ? `mb-nav-badge--${badge.tone}` : ''}`}>
                    {badge.text}
                  </span>
                )}
              </button>
            );
          })}
        </nav>

        <div className="mb-spine-foot">
          <div className="mb-spine-status-row">
            <StatusBadge label={svcMeta.label} tone={svcMeta.tone} title={`${svcMeta.label} · ${endpoint}`} />
          </div>
          <div className="mb-spine-endpoint" title={endpoint}>
            {endpoint.replace(/^http:\/\//, '')}
          </div>
          <div className="mb-spine-motto">LIFE ROOTS · MATTER HOLDS</div>
        </div>
      </aside>

      {/* Monolithic Workspace */}
      <main className="mb-main">
        <div className="mb-scroll">
          {page === 'overview' && (
            <OverviewPage
              data={data}
              gleamKey={gleamKey}
              busy={busy}
              onRefreshAll={refreshAll}
              onNavigate={setPage}
              onNotify={notify}
              onGleam={triggerGleam}
            />
          )}
          {page === 'accounts' && (
            <AccountsPage
              data={data}
              gleamKey={gleamKey}
              onRefreshAll={refreshAll}
              onNotify={notify}
              onGleam={triggerGleam}
            />
          )}
          {page === 'models' && (
            <ModelsPage
              data={data}
              models={models}
              gleamKey={gleamKey}
              onReloadModels={loadModels}
              onModelsUpdated={setModels}
              onNotify={notify}
              onGleam={triggerGleam}
            />
          )}
          {page === 'network' && (
            <NetworkPage
              data={data}
              gleamKey={gleamKey}
              onRefreshAll={refreshAll}
              onNotify={notify}
              onGleam={triggerGleam}
            />
          )}
          {page === 'diagnostics' && (
            <DiagnosticsPage
              data={data}
              health={health}
              history={history}
              updateStatus={updateStatus}
              gleamKey={gleamKey}
              onRefreshDiagnostics={refreshDiagnostics}
              onRefreshHistory={loadHistory}
              onUpdateStatusChange={setUpdateStatus}
              onNotify={notify}
              onGleam={triggerGleam}
            />
          )}
        </div>
      </main>

      {/* Transient Gleam Toast Rack */}
      {toasts.length > 0 && (
        <div className="mb-toast-rack" aria-live="polite">
          {toasts.map((t) => (
            <div key={t.id} className={`mb-toast ${t.tone !== 'brand' ? `mb-toast--${t.tone}` : ''}`}>
              {t.message}
            </div>
          ))}
        </div>
      )}
    </div>
  );
};
