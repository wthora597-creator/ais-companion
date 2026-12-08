import React, { useEffect, useState } from 'react';
import { host } from '../bridge/host';
import type { BootstrapPayload, PageId } from '../bridge/types';
import { BionicGlyph } from '../components/BionicGlyph';
import {
  IconCheck,
  IconChevron,
  IconCopy,
  IconDownload,
  IconEye,
  IconEyeOff,
  IconGlobe,
  IconKey,
  IconPlay,
  IconRefresh,
  IconStop,
  IconTrash,
} from '../components/Icons';
import {
  Modal,
  StatusBadge,
  type StatusTone,
  accountStateMeta,
  envSourceLabel,
  formatBytes,
  formatDurationMs,
  serviceStateMeta,
} from '../components/Primitives';

interface OverviewPageProps {
  data: BootstrapPayload;
  gleamKey: number;
  busy: boolean;
  onRefreshAll: () => Promise<void>;
  onNavigate: (page: PageId) => void;
  onNotify: (msg: string, tone?: 'brand' | 'ok' | 'error') => void;
  onGleam: () => void;
}

export const OverviewPage: React.FC<OverviewPageProps> = ({
  data,
  gleamKey,
  busy,
  onRefreshAll,
  onNavigate,
  onNotify,
  onGleam,
}) => {
  const svcState = data.serviceStatus.service_state || data.serviceStatus.state || 'not_started';
  const meta = serviceStateMeta(svcState);
  const isRunningLike =
    svcState === 'running' ||
    svcState === 'network_recovering' ||
    svcState === 'runtime_recovering' ||
    svcState === 'reauth_required';
  const isTransitioning = svcState === 'starting' || svcState === 'stopping';

  const activeAccount = data.accounts.find((a) => a.active) ?? data.accounts[0];
  const acctState = data.serviceStatus.account?.state || activeAccount?.state || 'empty';
  const acctMeta = accountStateMeta(acctState);
  const modelCount =
    data.serviceStatus.account?.model_count ??
    data.diagnostics.online_models ??
    activeAccount?.modelCount ??
    0;
  const deviceBound = Boolean(
    data.serviceStatus.account?.device_bound ??
      data.diagnostics.account_device_bound ??
      activeAccount?.deviceBound
  );
  const env = data.diagnostics.account_environment;
  const queue = data.serviceStatus.queue ?? data.diagnostics.queue;
  const endpoint = data.serviceStatus.base_url || `http://127.0.0.1:${data.appSettings.listenPort}/v1`;
  const isPlugin = data.hostCapabilities?.kind === 'st-server-plugin';
  const engine = isPlugin ? (data.hostCapabilities?.engine ?? null) : null;
  const engineInstalled = isPlugin ? Boolean(engine?.installed) : true;
  const engineState = engine?.downloadState || 'idle';
  const engineDownloading = engineState === 'downloading' || engineState === 'verifying';
  const showEngineCard =
    isPlugin &&
    (!engine?.installed ||
      engineState === 'downloading' ||
      engineState === 'verifying' ||
      (engineState === 'failed' && !engine?.installed));
  const gatewayError =
    isPlugin && data.hostCapabilities?.gatewayListening === false ? data.hostCapabilities?.gatewayError : null;

  const [endpointCopied, setEndpointCopied] = useState(false);
  const [pairingVisible, setPairingVisible] = useState(false);
  const [pairingSecret, setPairingSecret] = useState('');
  const [clipSeconds, setClipSeconds] = useState(0);
  const [confirmForget, setConfirmForget] = useState(false);
  const [offlineOpen, setOfflineOpen] = useState(false);
  const [actionBusy, setActionBusy] = useState(false);
  const [engineBusy, setEngineBusy] = useState(false);

  useEffect(() => {
    if (clipSeconds <= 0) return;
    const t = window.setInterval(() => {
      setClipSeconds((prev) => (prev <= 1 ? 0 : prev - 1));
    }, 1000);
    return () => window.clearInterval(t);
  }, [clipSeconds]);

  const handleStart = async () => {
    setActionBusy(true);
    const res = await host.startService();
    setActionBusy(false);
    if (!res.ok) {
      onNotify(res.error || '无法启动服务。', 'error');
    } else {
      onGleam();
      onNotify('正在启动 AIS 本地伴侣核心…', 'brand');
      await onRefreshAll();
    }
  };

  const handleStop = async () => {
    setActionBusy(true);
    const res = await host.stopService();
    setActionBusy(false);
    if (!res.ok) {
      onNotify(res.error || '停止服务失败。', 'error');
    } else {
      onGleam();
      onNotify('本地服务已停止。', 'brand');
      await onRefreshAll();
    }
  };

  const handleRecover = async () => {
    setActionBusy(true);
    const res = await host.recoverService('manual_recover', false);
    setActionBusy(false);
    if (!res.ok) onNotify(res.error || '触发恢复失败。', 'error');
    else {
      onGleam();
      onNotify('已触发去抖动连接恢复。', 'brand');
      await onRefreshAll();
    }
  };

  const handleCopyEndpoint = async () => {
    const res = await host.copyEndpoint();
    if (res.ok) {
      setEndpointCopied(true);
      onGleam();
      onNotify(`已复制端点 ${endpoint}`, 'ok');
      window.setTimeout(() => setEndpointCopied(false), 1600);
    } else {
      onNotify(res.error || '复制端点失败。', 'error');
    }
  };

  const handleCopyPairing = async () => {
    const res = await host.copyPairingKey();
    if (res.ok) {
      setClipSeconds(res.result?.expiresInSec ?? 60);
      onGleam();
      onNotify(
        isPlugin
          ? '配对密钥已复制（60 秒后将在浏览器处于前台时尝试自动清空）。'
          : '配对密钥已安全复制（已排除云剪贴板，60 秒后自动清空）。',
        'ok'
      );
    } else {
      onNotify(res.error || '无法读取配对密钥。', 'error');
    }
  };

  const handleDownloadEngine = async () => {
    setEngineBusy(true);
    const res = await host.downloadEngine();
    setEngineBusy(false);
    if (res.ok) {
      onGleam();
      onNotify('原生核心引擎下载并校验完成，现在可以启动服务。', 'ok');
      await onRefreshAll();
    } else if (res.error_code === 'cancelled') {
      onNotify('已取消原生核心引擎下载。', 'brand');
      await onRefreshAll();
    } else {
      onNotify(res.error || '核心引擎下载失败，请检查网络或代理设置后重试。', 'error');
      await onRefreshAll();
    }
  };

  const handleCancelEngineDownload = async () => {
    const res = await host.cancelEngineDownload();
    if (res.ok) {
      onNotify(res.result?.cancelled ? '已请求取消引擎下载。' : '当前无进行中的下载任务。', 'brand');
      await onRefreshAll();
    } else {
      onNotify(res.error || '取消引擎下载失败。', 'error');
    }
  };

  const handleRescanEngine = async () => {
    setEngineBusy(true);
    const res = await host.rescanEngine();
    setEngineBusy(false);
    if (res.ok) {
      if (res.result?.installed) {
        onGleam();
        onNotify('已检测到原生核心引擎，现在可以启动服务。', 'ok');
      } else {
        onNotify(
          `尚未检测到 ${engine?.expectedBinaryName || 'ais-service'}，请确认文件已放入指定目录。`,
          'brand'
        );
      }
      await onRefreshAll();
    } else {
      onNotify(res.error || '重新扫描核心引擎失败。', 'error');
    }
  };

  const handleToggleReveal = async () => {
    if (pairingVisible) {
      setPairingVisible(false);
      setPairingSecret('');
      return;
    }
    const res = await host.getPairingKey();
    if (res.ok && res.result?.key) {
      setPairingSecret(res.result.key);
      setPairingVisible(true);
    } else {
      onNotify(res.error || '无法读取配对密钥。', 'error');
    }
  };

  const handleForgetPairing = async () => {
    setConfirmForget(false);
    setPairingVisible(false);
    setPairingSecret('');
    setClipSeconds(0);
    const res = await host.forgetPairing();
    if (res.ok) {
      onNotify('已撤销配对密钥并停止服务，下次启动将生成新密钥。', 'brand');
      await onRefreshAll();
    } else {
      onNotify(res.error || '撤销配对密钥失败。', 'error');
    }
  };

  const handleCancelActive = async () => {
    const res = await host.cancelActiveRequest();
    if (res.ok) {
      onNotify(res.result?.cancelled ? '已请求中止当前在途生成。' : '当前无在途生成请求。', 'brand');
      await onRefreshAll();
    }
  };

  const handleOfflineAction = async (mode: 'sign_in' | 'sign_out' | 'clear') => {
    const fn =
      mode === 'sign_in'
        ? host.signInOffline()
        : mode === 'sign_out'
          ? host.signOutOffline()
          : host.clearOffline();
    const res = await fn;
    if (res.ok) {
      onNotify(
        mode === 'sign_in'
          ? '已创建 24 小时离线测试会话（ais-session-fixture）。'
          : mode === 'sign_out'
            ? '已退出离线测试账户。'
            : '已清除离线测试账户数据。',
        'ok'
      );
      await onRefreshAll();
    } else {
      onNotify(res.error || '操作离线测试账户失败。', 'error');
    }
  };

  const nodeColor =
    meta.tone === 'ok'
      ? 'var(--mb-status-ok-text)'
      : meta.tone === 'warn'
        ? 'var(--mb-status-warn-text)'
        : meta.tone === 'error'
          ? 'var(--mb-status-error-text)'
          : 'var(--mb-status-idle-text)';

  const offlineStateText: Record<string, string> = {
    valid: '本地测试会话有效（可在酒馆选择 ais-session-fixture）。',
    expired: '本地测试会话已过期，可重新创建。',
    signed_out: '本地测试账户已退出。',
    invalid: '本地测试会话无效，请清除后重试。',
    cleared: '尚未创建本地测试会话。离线模型 ais-offline 可直接用于连通性自检。',
  };

  const engineBadgeMeta: { label: string; tone: StatusTone } =
    engineState === 'downloading'
      ? { label: `下载中 ${engine?.progressPercent ?? 0}%`, tone: 'brand' }
      : engineState === 'verifying'
        ? { label: 'SHA-256 校验中', tone: 'warn' }
        : engineState === 'failed'
          ? { label: '下载失败', tone: 'error' }
          : engineState === 'cancelled'
            ? { label: '已取消', tone: 'idle' }
            : engine && !engine.supported
              ? { label: '需手动提供', tone: 'warn' }
              : engineInstalled
                ? { label: '已就绪', tone: 'ok' }
                : { label: '未安装', tone: 'warn' };

  const detectedPlatformLabel = engine?.platformId || data.hostCapabilities?.platformId || '未识别平台';
  const expectedBinaryName = engine?.expectedBinaryName || 'ais-service';

  return (
    <div>
      {/* Editorial Asymmetric Masthead */}
      <header className="mb-masthead">
        <div className="mb-masthead-copy">
          <div className="mb-eyebrow">
            <span>01</span>
            <span className="mb-eyebrow-sep">//</span>
            <span>根脉枢纽</span>
            <span className="mb-eyebrow-sep">·</span>
            <span className="mb-eyebrow-sub">
              v{data.version} · {data.diagnostics.core_version ? data.diagnostics.core_version.split('/')[0].trim() : isPlugin ? detectedPlatformLabel : '本机环回'}
            </span>
          </div>
          <h1 className="mb-page-title">本机中继枢纽</h1>
          <p className="mb-page-subtitle">
            {isPlugin
              ? '由 SillyTavern 服务端插件托管 127.0.0.1 环回 OpenAI 兼容接口，凭据以 AES-256-GCM 加密保存于本机数据目录。'
              : '在同设备环回地址提供 OpenAI 兼容接口，凭据仅以 Windows DPAPI 加密留存本机。'}
          </p>
        </div>
        <div className="mb-masthead-glyph">
          <BionicGlyph id="overview" size={96} gleamKey={gleamKey} statusColor={nodeColor} />
        </div>
      </header>

      {/* Engine Onboarding Card (ST Server Plugin Mode) */}
      {showEngineCard && (
        <section className="mb-section" aria-label="原生核心引擎引导">
          <div className="mb-section-head">
            <div className="mb-section-title-group">
              <span className="mb-section-code">01.0</span>
              <h2 className="mb-section-title">原生核心引擎管理</h2>
            </div>
            <span className="mb-section-note">
              {data.hostCapabilities?.osLabel || detectedPlatformLabel}
            </span>
          </div>

          <div className="mb-control-bench">
            <div className="mb-bench-left" style={{ gap: 8 }}>
              <div className="mb-bench-title-row">
                <StatusBadge label={engineBadgeMeta.label} tone={engineBadgeMeta.tone} />
                <span className="mb-bench-headline">
                  {engineState === 'downloading'
                    ? '正在下载原生核心引擎…'
                    : engineState === 'verifying'
                      ? '正在校验 SHA-256 并解压引擎…'
                      : engineState === 'failed'
                        ? '原生核心引擎下载失败'
                        : '需要安装原生核心引擎后方可启动服务'}
                </span>
              </div>

              <div className="mb-row" style={{ gap: 6 }}>
                <span className="mb-tag mb-tag--brand">平台 {detectedPlatformLabel}</span>
                <span className="mb-tag">文件名 {expectedBinaryName}</span>
                {engine?.version && <span className="mb-tag">v{engine.version}</span>}
              </div>

              <div className="mb-bench-desc">
                {engine && !engine.supported
                  ? '当前系统架构暂不在预编译发行清单中，请手动放置自行编译的核心二进制文件或设置 AIS_SERVICE_BINARY 环境变量后点击重新扫描。'
                  : '点击一键下载将经当前插件代理拉取官方发行包，并强制执行 SHA-256 完整性校验与原子落盘。'}
              </div>

              {engineDownloading && (
                <div className="mb-col" style={{ gap: 5, marginTop: 2 }}>
                  <div className="mb-row-between" style={{ fontSize: 11.5 }}>
                    <span className="mb-muted">
                      {engineState === 'verifying'
                        ? 'SHA-256 完整性校验与解压中…'
                        : engine?.totalBytes && engine.totalBytes > 0
                          ? `已下载 ${formatBytes(engine.bytesDownloaded)} / ${formatBytes(engine.totalBytes)}`
                          : engine?.bytesDownloaded && engine.bytesDownloaded > 0
                            ? `已下载 ${formatBytes(engine.bytesDownloaded)}`
                            : '正在连接发行源并校验清单…'}
                    </span>
                    <span className="mb-mono mb-muted">
                      {engineState === 'verifying' ? '100%' : `${engine?.progressPercent ?? 0}%`}
                    </span>
                  </div>
                  <div className="mb-progress-track" aria-label="引擎下载进度">
                    <div
                      className="mb-progress-fill"
                      style={{
                        width: `${engineState === 'verifying' ? 100 : (engine?.progressPercent ?? 0)}%`,
                      }}
                    />
                  </div>
                </div>
              )}
            </div>

            <div className="mb-bench-actions">
              {engineDownloading ? (
                <button
                  type="button"
                  className="mb-btn mb-btn--danger"
                  onClick={() => void handleCancelEngineDownload()}
                >
                  取消下载
                </button>
              ) : (
                <>
                  <button
                    type="button"
                    className="mb-btn mb-btn--primary"
                    disabled={engineBusy || !engine?.supported}
                    onClick={() => void handleDownloadEngine()}
                  >
                    <IconDownload size={14} />
                    <span>{engineState === 'failed' ? '重试下载原生引擎' : '下载原生引擎'}</span>
                  </button>
                  <button
                    type="button"
                    className="mb-btn mb-btn--ghost"
                    disabled={engineBusy}
                    onClick={() => void handleRescanEngine()}
                  >
                    <IconRefresh size={14} />
                    <span>重新扫描</span>
                  </button>
                </>
              )}
            </div>
          </div>

          {(engineState === 'failed' || (engineState !== 'cancelled' && Boolean(engine?.error))) &&
            !engine?.installed && (
            <div className="mb-banner mb-banner--error" style={{ marginTop: 12 }}>
              <div>
                <strong>{engine?.errorCode ? `错误 (${engine.errorCode})：` : '下载异常：'}</strong>
                {engine?.error || '未能完成核心引擎下载或校验。'}
              </div>
              <button
                type="button"
                className="mb-btn mb-btn--ghost mb-btn--sm"
                onClick={() => onNavigate('network')}
              >
                检查代理
              </button>
            </div>
          )}

          {engine?.manualBinDir && (
            <div className="mb-col" style={{ gap: 6, marginTop: 12 }}>
              <div className="mb-label">
                <span>离线手动放置路径</span>
                <span className="mb-label-hint">预期文件名：{expectedBinaryName}</span>
              </div>
              <div className="mb-slot">
                <span className="mb-slot-code" title={engine.manualBinDir}>
                  {engine.manualBinDir}
                </span>
                <button
                  type="button"
                  className="mb-btn mb-btn--ghost mb-btn--sm"
                  disabled={engineBusy || engineDownloading}
                  onClick={() => void handleRescanEngine()}
                >
                  <IconRefresh size={12} />
                  <span>重新扫描</span>
                </button>
              </div>
              <span className="mb-muted" style={{ fontSize: 12 }}>
                可将对应平台的 <span className="mb-mono">{expectedBinaryName}</span> 手动放入上方目录（或通过环境变量 <span className="mb-mono">AIS_SERVICE_BINARY</span> 指定路径）后点击「重新扫描」。
              </span>
            </div>
          )}
        </section>
      )}

      {/* Primary Service Control Bench */}
      <section className="mb-section">
        <div className={`mb-control-bench ${gleamKey > 0 ? 'mb-gleam-active' : ''}`} key={`bench-${gleamKey}`}>
          <div className="mb-bench-left">
            <div className="mb-bench-title-row">
              <StatusBadge label={meta.label} tone={meta.tone} />
              <span className="mb-bench-headline">
                {svcState === 'running'
                  ? `环回服务在线 · ${endpoint}`
                  : svcState === 'reauth_required'
                    ? '活动账户需要重新认证'
                    : meta.label}
              </span>
            </div>
            <div className="mb-bench-desc">
              {isPlugin && !engineInstalled
                ? `尚未安装适用于 ${detectedPlatformLabel} 的原生核心引擎，请先在上方点击「下载原生引擎」或手动放置 ${expectedBinaryName} 后再启动服务。`
                : data.serviceStatus.sleeping
                  ? '核心引擎当前已进入空闲休眠以释放内存；开启请求自动懒唤醒后，酒馆发来新请求会自动唤醒。'
                  : meta.detail}
            </div>
          </div>

          <div className="mb-bench-actions">
            {!isRunningLike ? (
              <button
                type="button"
                className="mb-btn mb-btn--primary mb-btn--lg"
                disabled={isTransitioning || actionBusy || busy || (isPlugin && !engineInstalled)}
                title={isPlugin && !engineInstalled ? '请先安装当前平台的原生核心引擎' : undefined}
                onClick={handleStart}
              >
                <IconPlay size={14} />
                <span>启动服务</span>
              </button>
            ) : (
              <button
                type="button"
                className="mb-btn mb-btn--lg"
                disabled={isTransitioning || actionBusy || busy}
                onClick={handleStop}
              >
                <IconStop size={13} />
                <span>停止服务</span>
              </button>
            )}

            {(svcState === 'network_recovering' || svcState === 'runtime_recovering' || svcState === 'fatal_error') && (
              <button
                type="button"
                className="mb-btn mb-btn--ghost"
                disabled={actionBusy}
                onClick={handleRecover}
              >
                <IconRefresh size={14} />
                <span>立即恢复</span>
              </button>
            )}

            {svcState === 'reauth_required' && (
              <button
                type="button"
                className="mb-btn mb-btn--primary"
                onClick={() => onNavigate('accounts')}
              >
                <IconKey size={14} />
                <span>重新导入凭据</span>
              </button>
            )}
          </div>
        </div>

        {/* 4-Column Precision Telemetry Strip */}
        <div className="mb-grid-4" style={{ marginTop: 18 }}>
          <div className="mb-metric">
            <div className="mb-metric-label">活动账户</div>
            <div className="mb-metric-value" style={{ fontFamily: 'var(--mb-font-body)' }}>
              {activeAccount ? activeAccount.displayName : '未导入'}
            </div>
            <div className="mb-metric-sub">
              {acctMeta.label} · {modelCount} 个模型
            </div>
          </div>

          <div className="mb-metric">
            <div className="mb-metric-label">
              <IconGlobe size={12} />
              <span>出口环境</span>
            </div>
            <div className="mb-metric-value">
              {env?.timezone || '待探测'}
            </div>
            <div className="mb-metric-sub">
              {env?.locale ? `${env.locale} · ${envSourceLabel(env.timezone_source)}` : '启动并验证账户后自动匹配'}
            </div>
          </div>

          <div className="mb-metric">
            <div className="mb-metric-label">FIFO 调度队列</div>
            <div className="mb-metric-value">
              {queue ? `${queue.running} 执行 / ${queue.queued}/${queue.max_queue_size} 排队` : '0 执行 / 0 排队'}
            </div>
            <div className="mb-metric-sub">
              {queue?.current_model ? `在途: ${queue.current_model}` : `累计成功 ${data.diagnostics.successful ?? 0} 次`}
            </div>
          </div>

          <div className="mb-metric">
            <div className="mb-metric-label">连续运行 / 代理</div>
            <div className="mb-metric-value">
              {isRunningLike ? formatDurationMs(data.serviceStatus.uptime_ms ?? data.diagnostics.uptime_ms) : '—'}
            </div>
            <div className="mb-metric-sub">
              代理模式：{data.proxy.mode || 'system'}
            </div>
          </div>
        </div>

        {gatewayError && (
          <div className="mb-banner mb-banner--error" style={{ marginTop: 14 }}>
            <div>
              <strong>本地环回网关未监听（{gatewayError.code}）：</strong>
              {gatewayError.message || '当前配置的 127.0.0.1 监听端口已被占用，请在网络设置中更换可用端口。'}
            </div>
            <button
              type="button"
              className="mb-btn mb-btn--ghost mb-btn--sm"
              onClick={() => onNavigate('network')}
            >
              修改端口
            </button>
          </div>
        )}

        {deviceBound && (
          <div className="mb-banner mb-banner--warn" style={{ marginTop: 14 }}>
            <div>
              <strong>设备绑定会话提醒（__Secure-1PSIDRTS）：</strong>
              当前活动凭据绑定原浏览器设备，通常约 2 小时后可能失效，失效后重新导出导入即可；如需更长有效期，建议改用 Firefox 或无痕窗口重新登录 AI Studio 后导出。
            </div>
            <button
              type="button"
              className="mb-btn mb-btn--ghost mb-btn--sm"
              onClick={() => onNavigate('accounts')}
            >
              管理账户
            </button>
          </div>
        )}

        {queue && queue.running > 0 && (
          <div className="mb-banner mb-banner--brand" style={{ marginTop: 12 }}>
            <div>
              正在执行生成请求 <span className="mb-mono">{queue.current_model || 'active'}</span>
              {queue.queued > 0 ? `，另有 ${queue.queued} 条请求排队等待。` : '。'}
            </div>
            <button type="button" className="mb-btn mb-btn--danger mb-btn--sm" onClick={handleCancelActive}>
              中止当前生成
            </button>
          </div>
        )}
      </section>

      {/* Loopback Connection & Pairing Bench */}
      <section className="mb-section">
        <div className="mb-section-head">
          <div className="mb-section-title-group">
            <span className="mb-section-code">01.A</span>
            <h2 className="mb-section-title">连接酒馆（SillyTavern / TauriTavern）</h2>
          </div>
          <span className="mb-section-note">Custom (OpenAI-compatible) · 仅监听 127.0.0.1</span>
        </div>

        <div className="mb-grid-2">
          <div className="mb-cell mb-col">
            <div className="mb-label">
              <span>本地 API 端点</span>
              <span className="mb-label-hint">端口 {data.serviceStatus.listen_port || data.appSettings.listenPort}</span>
            </div>
            <div className="mb-slot">
              <span className="mb-slot-code">{endpoint}</span>
              <button type="button" className="mb-btn mb-btn--sm" onClick={handleCopyEndpoint}>
                {endpointCopied ? <IconCheck size={13} /> : <IconCopy size={13} />}
                <span>{endpointCopied ? '已复制' : '复制端点'}</span>
              </button>
            </div>
            <div className="mb-row-between">
              <span className="mb-muted" style={{ fontSize: 12 }}>
                在酒馆选择 Custom 源并开启流式输出。
              </span>
              <button
                type="button"
                className="mb-btn mb-btn--ghost mb-btn--sm"
                onClick={() => onNavigate('network')}
              >
                修改端口
              </button>
            </div>
          </div>

          <div className="mb-cell mb-col">
            <div className="mb-label">
              <span>本机配对密钥（API Key）</span>
              <span className="mb-label-hint">
                {clipSeconds > 0
                  ? `剪贴板 ${clipSeconds}s 后清空`
                  : isPlugin
                    ? 'AES-256-GCM 加密保存'
                    : 'DPAPI 加密保存'}
              </span>
            </div>
            <div className="mb-slot">
              <span className={`mb-slot-code ${!pairingVisible ? 'mb-slot-code--muted' : ''}`}>
                {pairingVisible ? pairingSecret : '••••••••••••••••••••••••••••••••••••••••••'}
              </span>
              <button
                type="button"
                className="mb-btn mb-btn--ghost mb-btn--sm"
                aria-label={pairingVisible ? '隐藏配对密钥' : '显示配对密钥'}
                onClick={handleToggleReveal}
              >
                {pairingVisible ? <IconEyeOff size={13} /> : <IconEye size={13} />}
              </button>
              <button type="button" className="mb-btn mb-btn--primary mb-btn--sm" onClick={handleCopyPairing}>
                <IconCopy size={13} />
                <span>复制配对密钥</span>
              </button>
            </div>
            {clipSeconds > 0 && (
              <div className="mb-progress-track" aria-label="剪贴板清理倒计时">
                <div className="mb-progress-fill" style={{ width: `${(clipSeconds / 60) * 100}%` }} />
              </div>
            )}
            <div className="mb-row-between">
              <span className="mb-muted" style={{ fontSize: 12 }}>
                填入酒馆 API Key（非 Cookie）。
              </span>
              <button
                type="button"
                className="mb-btn mb-btn--danger mb-btn--sm"
                onClick={() => setConfirmForget(true)}
              >
                <IconTrash size={12} />
                <span>删除密钥并停止</span>
              </button>
            </div>
          </div>
        </div>
      </section>

      {/* Collapsible Recessed Offline Connectivity Self-Test */}
      <section className="mb-section">
        <div className="mb-accordion">
          <button
            type="button"
            className="mb-accordion-trigger"
            aria-expanded={offlineOpen}
            onClick={() => setOfflineOpen((v) => !v)}
          >
            <div className="mb-row">
              <span className="mb-section-code">01.B</span>
              <span>离线连通性自检（内置测试账户 ais-session-fixture）</span>
              <StatusBadge
                label={data.offlineSession.state === 'valid' ? '测试会话有效' : '未启用'}
                tone={data.offlineSession.state === 'valid' ? 'brand' : 'idle'}
              />
            </div>
            <IconChevron open={offlineOpen} size={14} />
          </button>
          {offlineOpen && (
            <div className="mb-accordion-body">
              <p className="mb-muted" style={{ margin: '12px 0', fontSize: 12.5 }}>
                {offlineStateText[data.offlineSession.state] || offlineStateText.cleared}
              </p>
              <div className="mb-row">
                <button
                  type="button"
                  className="mb-btn mb-btn--sm"
                  onClick={() => handleOfflineAction('sign_in')}
                >
                  创建测试会话
                </button>
                <button
                  type="button"
                  className="mb-btn mb-btn--ghost mb-btn--sm"
                  onClick={() => handleOfflineAction('sign_out')}
                >
                  退出测试账户
                </button>
                <button
                  type="button"
                  className="mb-btn mb-btn--danger mb-btn--sm"
                  onClick={() => handleOfflineAction('clear')}
                >
                  清除账户数据
                </button>
              </div>
            </div>
          )}
        </div>
      </section>

      <Modal
        open={confirmForget}
        title="撤销现有配对密钥并停止服务？"
        onClose={() => setConfirmForget(false)}
        footer={
          <>
            <button type="button" className="mb-btn mb-btn--ghost" onClick={() => setConfirmForget(false)}>
              取消
            </button>
            <button type="button" className="mb-btn mb-btn--danger" onClick={handleForgetPairing}>
              确认删除并停止
            </button>
          </>
        }
      >
        <p style={{ margin: 0, color: 'var(--mb-ink-secondary)', fontSize: 13 }}>
          {isPlugin
            ? '将立即停止本地服务、轮换并清除本机加密配对密钥。下次连接酒馆时需复制新生成的配对密钥。'
            : '将立即停止本地服务、清除剪贴板中的配对密钥并删除本机 DPAPI 配对记录。下次连接酒馆时需复制新生成的配对密钥。'}
        </p>
      </Modal>
    </div>
  );
};
