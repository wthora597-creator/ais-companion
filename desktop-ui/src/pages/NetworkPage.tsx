import React, { useEffect, useState } from 'react';
import { host } from '../bridge/host';
import type { BootstrapPayload, PluginKeepaliveSettings } from '../bridge/types';
import { BionicGlyph } from '../components/BionicGlyph';
import { IconCheck, IconGlobe, IconRefresh } from '../components/Icons';
import { MechanicalSwitch, StatusBadge } from '../components/Primitives';

interface NetworkPageProps {
  data: BootstrapPayload;
  gleamKey: number;
  onRefreshAll: () => Promise<void>;
  onNotify: (msg: string, tone?: 'brand' | 'ok' | 'error') => void;
  onGleam: () => void;
}

const PROXY_MODES: { value: string; label: string }[] = [
  { value: 'system', label: '跟随系统' },
  { value: 'direct', label: '直连' },
  { value: 'http', label: 'HTTP / HTTPS' },
  { value: 'socks5', label: 'SOCKS5' },
];

const IDLE_SLEEP_OPTIONS: { value: number; label: string }[] = [
  { value: 0, label: '关闭 (0)' },
  { value: 15, label: '15 分钟' },
  { value: 30, label: '30 分钟' },
  { value: 60, label: '60 分钟' },
];

const WAKELOCK_MODE_OPTIONS: { value: 'auto' | 'always' | 'off'; label: string }[] = [
  { value: 'auto', label: '自动按需 (auto)' },
  { value: 'always', label: '常驻 (always)' },
  { value: 'off', label: '关闭 (off)' },
];

export const NetworkPage: React.FC<NetworkPageProps> = ({
  data,
  gleamKey,
  onRefreshAll,
  onNotify,
  onGleam,
}) => {
  const [port, setPort] = useState(String(data.appSettings.listenPort));
  const [queueMax, setQueueMax] = useState(String(data.appSettings.queueMaxSize));
  const [queueTimeout, setQueueTimeout] = useState(String(data.appSettings.queueTimeoutSec));

  const [proxyMode, setProxyMode] = useState(data.proxy.mode || 'system');
  const [proxyScheme, setProxyScheme] = useState(data.proxy.scheme || 'http');
  const [proxyHost, setProxyHost] = useState(data.proxy.host || '');
  const [proxyPort, setProxyPort] = useState(data.proxy.port && data.proxy.port > 0 ? String(data.proxy.port) : '');
  const [proxyUser, setProxyUser] = useState('');
  const [proxyPass, setProxyPass] = useState('');
  const [authEdited, setAuthEdited] = useState(false);

  const isPlugin = data.hostCapabilities?.kind === 'st-server-plugin';
  const supportsTray = data.hostCapabilities ? data.hostCapabilities.supportsTray : true;
  const keepalive = data.hostCapabilities?.keepalive ?? null;
  const wakeLockStatus = keepalive?.wakeLockStatus;
  const wakeLockSupported = Boolean(
    wakeLockStatus?.supported ?? data.hostCapabilities?.wakeLockSupported
  );
  const isTermux = Boolean(data.hostCapabilities?.isTermux);

  const [minTray, setMinTray] = useState(data.appSettings.minimizeToTray);
  const [closeTray, setCloseTray] = useState(data.appSettings.closeToTray);
  const [autoStart, setAutoStart] = useState(data.appSettings.autoStartEnabled);
  const [autoService, setAutoService] = useState(
    keepalive?.autoStartService ?? data.appSettings.autoStartService
  );
  const [lazyWake, setLazyWake] = useState(keepalive?.lazyWakeEnabled ?? true);
  const [idleSleep, setIdleSleep] = useState(keepalive?.idleSleepMinutes ?? 0);
  const [wakeLockMode, setWakeLockMode] = useState(keepalive?.wakeLockMode || 'auto');

  const [testingProxy, setTestingProxy] = useState(false);
  const [proxyTestMsg, setProxyTestMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setPort(String(data.appSettings.listenPort));
    setQueueMax(String(data.appSettings.queueMaxSize));
    setQueueTimeout(String(data.appSettings.queueTimeoutSec));
    setMinTray(data.appSettings.minimizeToTray);
    setCloseTray(data.appSettings.closeToTray);
    setAutoStart(data.appSettings.autoStartEnabled);
    setAutoService(data.hostCapabilities?.keepalive?.autoStartService ?? data.appSettings.autoStartService);
  }, [data.appSettings, data.hostCapabilities?.keepalive?.autoStartService]);

  useEffect(() => {
    if (!keepalive) return;
    setAutoService(Boolean(keepalive.autoStartService));
    setLazyWake(Boolean(keepalive.lazyWakeEnabled));
    setIdleSleep(Number(keepalive.idleSleepMinutes ?? 0));
    setWakeLockMode(keepalive.wakeLockMode || 'auto');
  }, [keepalive]);

  useEffect(() => {
    setProxyMode(data.proxy.mode || 'system');
    setProxyScheme(data.proxy.scheme || (data.proxy.mode === 'socks5' ? 'socks5' : 'http'));
    setProxyHost(data.proxy.host || '');
    setProxyPort(data.proxy.port && data.proxy.port > 0 ? String(data.proxy.port) : '');
    setProxyUser('');
    setProxyPass('');
    setAuthEdited(false);
  }, [data.proxy]);

  const isCustomProxy = proxyMode === 'http' || proxyMode === 'socks5';

  const buildProxyPayload = () => ({
    mode: proxyMode,
    scheme: proxyMode === 'socks5' ? 'socks5' : proxyScheme || 'http',
    host: proxyHost.trim(),
    port: Number.parseInt(proxyPort.trim(), 10) || 0,
    username: proxyUser,
    password: proxyPass,
    preserveExistingCredentials: !authEdited && Boolean(data.proxy.has_auth),
  });

  const handleSaveServiceAndQueue = async () => {
    const nextPort = Number.parseInt(port.trim(), 10);
    const nextQueue = Number.parseInt(queueMax.trim(), 10);
    const nextTimeout = Number.parseInt(queueTimeout.trim(), 10);
    if (!Number.isInteger(nextPort) || nextPort < 1024 || nextPort > 65535) {
      onNotify('监听端口必须是 1024 到 65535 之间的整数。', 'error');
      return;
    }
    if (!Number.isInteger(nextQueue) || nextQueue < 0 || nextQueue > 32) {
      onNotify('队列容量必须在 0 到 32 之间。', 'error');
      return;
    }
    if (!Number.isInteger(nextTimeout) || nextTimeout < 1 || nextTimeout > 300) {
      onNotify('排队超时必须在 1 到 300 秒之间。', 'error');
      return;
    }

    setSaving(true);
    if (nextPort !== data.appSettings.listenPort) {
      const pRes = await host.updateListenPort(nextPort);
      if (!pRes.ok) {
        setSaving(false);
        onNotify(pRes.error || '端口切换失败（可能已被占用），已保留原端口。', 'error');
        return;
      }
      onNotify(`本地端点已热切换为 http://127.0.0.1:${nextPort}/v1，请在酒馆同步更新地址。`, 'ok');
    }
    const qRes = await host.updateScheduler(nextQueue, nextTimeout);
    setSaving(false);
    if (!qRes.ok) {
      onNotify(qRes.error || '保存调度队列配置失败。', 'error');
      return;
    }
    onGleam();
    onNotify('本地监听与 FIFO 队列配置已生效。', 'ok');
    await onRefreshAll();
  };

  const handleTestProxy = async () => {
    setTestingProxy(true);
    setProxyTestMsg(null);
    const res = await host.testProxy(buildProxyPayload());
    setTestingProxy(false);
    if (res.ok) {
      const msg = res.result?.message || '代理连通性测试通过。';
      setProxyTestMsg({ ok: res.result?.ok !== false, text: msg });
      onGleam();
    } else {
      setProxyTestMsg({ ok: false, text: res.error || '请先启动本地服务后再测试代理连接。' });
    }
  };

  const handleSaveProxy = async () => {
    setSaving(true);
    const res = await host.updateProxy(buildProxyPayload(), false);
    setSaving(false);
    if (!res.ok) {
      onNotify(res.error || '代理配置无效或无法应用。', 'error');
      return;
    }
    setAuthEdited(false);
    setProxyPass('');
    onGleam();
    onNotify('上游代理配置已加密保存并应用。', 'ok');
    await onRefreshAll();
  };

  const handleResetProxy = async () => {
    setSaving(true);
    const res = await host.resetProxy();
    setSaving(false);
    if (res.ok) {
      setProxyTestMsg(null);
      onGleam();
      onNotify('已恢复为默认跟随系统代理模式。', 'ok');
      await onRefreshAll();
    } else {
      onNotify(res.error || '恢复默认代理失败。', 'error');
    }
  };

  const handleToggleBg = async (
    patch: Partial<{ minimizeToTray: boolean; closeToTray: boolean; autoStartEnabled: boolean; autoStartService: boolean }>
  ) => {
    const next = {
      minimizeToTray: patch.minimizeToTray ?? minTray,
      closeToTray: patch.closeToTray ?? closeTray,
      autoStartEnabled: patch.autoStartEnabled ?? autoStart,
      autoStartService: patch.autoStartService ?? autoService,
    };
    setMinTray(next.minimizeToTray);
    setCloseTray(next.closeToTray);
    setAutoStart(next.autoStartEnabled);
    setAutoService(next.autoStartService);
    const res = await host.updateBackground(next);
    if (!res.ok) {
      onNotify(res.error || '更新桌面后台设置失败。', 'error');
      await onRefreshAll();
    } else {
      onGleam();
      onNotify('桌面托盘与自启设置已保存。', 'ok');
    }
  };

  const handleUpdateKeepalive = async (patch: Partial<PluginKeepaliveSettings>) => {
    if (patch.autoStartService !== undefined) setAutoService(patch.autoStartService);
    if (patch.lazyWakeEnabled !== undefined) setLazyWake(patch.lazyWakeEnabled);
    if (patch.idleSleepMinutes !== undefined) setIdleSleep(patch.idleSleepMinutes);
    if (patch.wakeLockMode !== undefined) setWakeLockMode(patch.wakeLockMode);

    const res = await host.updatePluginKeepalive(patch);
    if (!res.ok) {
      onNotify(res.error || '更新服务托管与保活设置失败。', 'error');
      await onRefreshAll();
      return;
    }
    if (res.result) {
      setAutoService(Boolean(res.result.autoStartService));
      setLazyWake(Boolean(res.result.lazyWakeEnabled));
      setIdleSleep(Number(res.result.idleSleepMinutes ?? 0));
      setWakeLockMode(res.result.wakeLockMode || 'auto');
    }
    onGleam();
    onNotify('服务托管与移动端保活设置已保存。', 'ok');
    await onRefreshAll();
  };

  return (
    <div>
      <header className="mb-masthead">
        <div className="mb-masthead-copy">
          <div className="mb-eyebrow">
            <span>04</span>
            <span className="mb-eyebrow-sep">//</span>
            <span>导管拓扑</span>
            <span className="mb-eyebrow-sep">·</span>
            <span className="mb-eyebrow-sub">
              {supportsTray ? '环回监听 · 代理 · 调度队列' : '环回监听 · 代理 · 托管与保活'}
            </span>
          </div>
          <h1 className="mb-page-title">{supportsTray ? '网络与桌面设置' : '网络与保活设置'}</h1>
          <p className="mb-page-subtitle">
            {supportsTray
              ? '配置严格环回监听端口、有界 FIFO 调度队列、加密上游代理以及 Windows 托盘与开机自启行为。'
              : '配置严格环回监听端口、有界 FIFO 调度队列、AES-256-GCM 加密上游代理以及服务托管与移动端保活策略。'}
          </p>
        </div>
        <div className="mb-masthead-glyph">
          <BionicGlyph id="network" size={96} gleamKey={gleamKey} />
        </div>
      </header>

      {/* Section 1: Loopback Port & FIFO Queue */}
      <section className="mb-section">
        <div className="mb-section-head">
          <div className="mb-section-title-group">
            <span className="mb-section-code">04.A</span>
            <h2 className="mb-section-title">环回监听与请求队列</h2>
          </div>
          <button
            type="button"
            className="mb-btn mb-btn--primary mb-btn--sm"
            disabled={saving}
            onClick={() => void handleSaveServiceAndQueue()}
          >
            <IconCheck size={13} />
            <span>应用监听与队列</span>
          </button>
        </div>

        <div className="mb-grid-3">
          <div className="mb-cell mb-field">
            <label className="mb-label" htmlFor="cfg-port">
              <span>本地监听端口</span>
              <span className="mb-label-hint">1024–65535</span>
            </label>
            <input
              id="cfg-port"
              type="number"
              min={1024}
              max={65535}
              className="mb-input mb-input--mono"
              value={port}
              onChange={(e) => setPort(e.target.value)}
            />
            <span className="mb-muted" style={{ fontSize: 11.5 }}>
              仅绑定 127.0.0.1，支持运行中热切换与失败回滚。
            </span>
          </div>

          <div className="mb-cell mb-field">
            <label className="mb-label" htmlFor="cfg-queue-max">
              <span>FIFO 排队容量</span>
              <span className="mb-label-hint">0–32</span>
            </label>
            <input
              id="cfg-queue-max"
              type="number"
              min={0}
              max={32}
              className="mb-input mb-input--mono"
              value={queueMax}
              onChange={(e) => setQueueMax(e.target.value)}
            />
            <span className="mb-muted" style={{ fontSize: 11.5 }}>
              超出容量的并发请求将快速返回 429 queue_full。
            </span>
          </div>

          <div className="mb-cell mb-field">
            <label className="mb-label" htmlFor="cfg-queue-timeout">
              <span>排队等待超时（秒）</span>
              <span className="mb-label-hint">1–300s</span>
            </label>
            <input
              id="cfg-queue-timeout"
              type="number"
              min={1}
              max={300}
              className="mb-input mb-input--mono"
              value={queueTimeout}
              onChange={(e) => setQueueTimeout(e.target.value)}
            />
            <span className="mb-muted" style={{ fontSize: 11.5 }}>
              防止酒馆长等待卡死，超时自动返回 504。
            </span>
          </div>
        </div>
      </section>

      {/* Section 2: Upstream Proxy */}
      <section className="mb-section">
        <div className="mb-section-head">
          <div className="mb-section-title-group">
            <span className="mb-section-code">04.B</span>
            <h2 className="mb-section-title">上游代理配置</h2>
          </div>
          <div className="mb-row">
            <button
              type="button"
              className="mb-btn mb-btn--ghost mb-btn--sm"
              disabled={testingProxy || saving}
              onClick={() => void handleTestProxy()}
            >
              <IconGlobe size={13} />
              <span>{testingProxy ? '探测中…' : '测试代理'}</span>
            </button>
            <button
              type="button"
              className="mb-btn mb-btn--ghost mb-btn--sm"
              disabled={saving}
              onClick={() => void handleResetProxy()}
            >
              <IconRefresh size={13} />
              <span>恢复默认</span>
            </button>
            <button
              type="button"
              className="mb-btn mb-btn--primary mb-btn--sm"
              disabled={saving}
              onClick={() => void handleSaveProxy()}
            >
              <IconCheck size={13} />
              <span>保存代理</span>
            </button>
          </div>
        </div>

        <div className="mb-col" style={{ gap: 14 }}>
          <div className="mb-field">
            <span className="mb-label">代理模式</span>
            <div className="mb-segment" role="group" aria-label="代理模式">
              {PROXY_MODES.map((m) => (
                <button
                  key={m.value}
                  type="button"
                  className="mb-segment-btn"
                  aria-pressed={proxyMode === m.value}
                  onClick={() => {
                    setProxyMode(m.value);
                    if (m.value === 'socks5') setProxyScheme('socks5');
                    else if (m.value === 'http' && proxyScheme === 'socks5') setProxyScheme('http');
                  }}
                >
                  {m.label}
                </button>
              ))}
            </div>
          </div>

          {isCustomProxy ? (
            <div className="mb-grid-2">
              <div className="mb-cell mb-field">
                <label className="mb-label" htmlFor="cfg-proxy-scheme">代理协议</label>
                <select
                  id="cfg-proxy-scheme"
                  className="mb-select mb-input--mono"
                  value={proxyMode === 'socks5' ? 'socks5' : proxyScheme}
                  disabled={proxyMode === 'socks5'}
                  onChange={(e) => setProxyScheme(e.target.value)}
                >
                  <option value="http">http</option>
                  <option value="https">https</option>
                  <option value="socks5">socks5</option>
                </select>
              </div>

              <div className="mb-cell mb-field">
                <label className="mb-label" htmlFor="cfg-proxy-host">主机与端口</label>
                <div className="mb-row" style={{ flexWrap: 'nowrap' }}>
                  <input
                    id="cfg-proxy-host"
                    className="mb-input mb-input--mono"
                    placeholder="127.0.0.1"
                    value={proxyHost}
                    onChange={(e) => setProxyHost(e.target.value)}
                  />
                  <input
                    aria-label="代理端口"
                    type="number"
                    min={1}
                    max={65535}
                    className="mb-input mb-input--mono"
                    style={{ width: 108, flexShrink: 0 }}
                    placeholder="7890"
                    value={proxyPort}
                    onChange={(e) => setProxyPort(e.target.value)}
                  />
                </div>
              </div>

              <div className="mb-cell mb-field">
                <label className="mb-label" htmlFor="cfg-proxy-user">
                  <span>代理用户名（可选）</span>
                  {data.proxy.has_auth && !authEdited && (
                    <span className="mb-label-hint">已加密留存</span>
                  )}
                </label>
                <input
                  id="cfg-proxy-user"
                  className="mb-input"
                  placeholder={data.proxy.has_auth && !authEdited ? '留空保持已保存凭据' : '无认证可留空'}
                  value={proxyUser}
                  onChange={(e) => {
                    setProxyUser(e.target.value);
                    setAuthEdited(true);
                  }}
                />
              </div>

              <div className="mb-cell mb-field">
                <label className="mb-label" htmlFor="cfg-proxy-pass">
                  {isPlugin ? '代理密码（AES-256-GCM 加密）' : '代理密码（DPAPI 加密）'}
                </label>
                <input
                  id="cfg-proxy-pass"
                  type="password"
                  className="mb-input"
                  placeholder={data.proxy.has_auth && !authEdited ? '••••••••（留空不变）' : '无认证可留空'}
                  value={proxyPass}
                  onChange={(e) => {
                    setProxyPass(e.target.value);
                    setAuthEdited(true);
                  }}
                />
              </div>
            </div>
          ) : (
            <div className="mb-banner">
              {isPlugin
                ? proxyMode === 'system'
                  ? '当前自动读取系统/环境变量代理（TUN 模式直通，支持代理软件切换与出口地区自愈）。'
                  : '当前使用直连模式，忽略系统/环境变量代理设置。'
                : proxyMode === 'system'
                  ? '当前自动读取 Windows 系统代理（支持 TUN 与代理软件切换，出口地区变化时自动自愈）。'
                  : '当前使用直连模式，忽略 Windows 系统代理设置。'}
            </div>
          )}

          {proxyTestMsg && (
            <div className={`mb-banner ${proxyTestMsg.ok ? 'mb-banner--ok' : 'mb-banner--error'}`}>
              {proxyTestMsg.text}
            </div>
          )}
        </div>
      </section>

      {/* Section 3: Windows Desktop Tray & Autostart OR ST Plugin Keepalive */}
      {supportsTray ? (
        <section className="mb-section">
          <div className="mb-section-head">
            <div className="mb-section-title-group">
              <span className="mb-section-code">04.C</span>
              <h2 className="mb-section-title">Windows 系统托盘与启动行为</h2>
            </div>
          </div>

          <div>
            <div className="mb-switch-row">
              <div className="mb-switch-copy">
                <span className="mb-switch-title">最小化时隐藏到系统托盘</span>
                <span className="mb-switch-desc">点击最小化按钮后收起到通知区域，双击托盘图标可恢复主窗口。</span>
              </div>
              <MechanicalSwitch
                checked={minTray}
                label="最小化时隐藏到系统托盘"
                onChange={(v) => void handleToggleBg({ minimizeToTray: v })}
              />
            </div>

            <div className="mb-switch-row">
              <div className="mb-switch-copy">
                <span className="mb-switch-title">关闭窗口时保持后台服务运行</span>
                <span className="mb-switch-desc">点击窗口关闭按钮仅隐藏到托盘，不影响酒馆长时聊天；右键托盘可完全退出。</span>
              </div>
              <MechanicalSwitch
                checked={closeTray}
                label="关闭窗口时保持后台服务运行"
                onChange={(v) => void handleToggleBg({ closeToTray: v })}
              />
            </div>

            <div className="mb-switch-row">
              <div className="mb-switch-copy">
                <span className="mb-switch-title">登录 Windows 时自动启动（当前用户）</span>
                <span className="mb-switch-desc">写入当前用户 HKCU 启动项，无需管理员权限。</span>
              </div>
              <MechanicalSwitch
                checked={autoStart}
                label="开机自动启动"
                onChange={(v) => void handleToggleBg({ autoStartEnabled: v })}
              />
            </div>

            <div className="mb-switch-row">
              <div className="mb-switch-copy">
                <span className="mb-switch-title">开机自启后自动运行本地服务</span>
                <span className="mb-switch-desc">随系统自启拉起后立即自动启动 127.0.0.1 环回服务并恢复活动账户。</span>
              </div>
              <MechanicalSwitch
                checked={autoService}
                label="开机启动后自动运行本地服务"
                onChange={(v) => void handleToggleBg({ autoStartService: v })}
              />
            </div>
          </div>
        </section>
      ) : (
        <section className="mb-section">
          <div className="mb-section-head">
            <div className="mb-section-title-group">
              <span className="mb-section-code">04.C</span>
              <h2 className="mb-section-title">服务托管与移动端保活</h2>
            </div>
            <StatusBadge
              label={
                wakeLockSupported
                  ? wakeLockStatus?.held
                    ? 'WakeLock 已持有'
                    : '已检测到 termux-wake-lock'
                  : '未检测到 termux-wake-lock'
              }
              tone={wakeLockSupported ? (wakeLockStatus?.held ? 'ok' : 'brand') : 'idle'}
            />
          </div>

          <div className="mb-col" style={{ gap: 14 }}>
            <div>
              <div className="mb-switch-row">
                <div className="mb-switch-copy">
                  <span className="mb-switch-title">随 SillyTavern 启动自动运行服务</span>
                  <span className="mb-switch-desc">
                    SillyTavern 启动并加载插件后在后台非阻塞拉起核心引擎（需已安装对应平台引擎）。
                  </span>
                </div>
                <MechanicalSwitch
                  checked={autoService}
                  label="随 SillyTavern 启动自动运行服务"
                  onChange={(v) => void handleUpdateKeepalive({ autoStartService: v })}
                />
              </div>

              <div className="mb-switch-row">
                <div className="mb-switch-copy">
                  <span className="mb-switch-title">请求自动懒唤醒（防后台被杀断联）</span>
                  <span className="mb-switch-desc">
                    当核心引擎休眠或被手机系统回收退出后，酒馆发来已认证请求时自动唤醒并无缝转发。
                  </span>
                </div>
                <MechanicalSwitch
                  checked={lazyWake}
                  label="请求自动懒唤醒（防后台被杀断联）"
                  onChange={(v) => void handleUpdateKeepalive({ lazyWakeEnabled: v })}
                />
              </div>
            </div>

            <div className="mb-grid-2">
              <div className="mb-cell mb-field">
                <div className="mb-label">
                  <span>空闲自动休眠释放内存</span>
                  <span className="mb-label-hint">{idleSleep > 0 ? `${idleSleep} 分钟` : '已关闭'}</span>
                </div>
                <div className="mb-segment" role="group" aria-label="空闲自动休眠释放内存">
                  {IDLE_SLEEP_OPTIONS.map((opt) => (
                    <button
                      key={opt.value}
                      type="button"
                      className="mb-segment-btn"
                      aria-pressed={idleSleep === opt.value}
                      onClick={() => void handleUpdateKeepalive({ idleSleepMinutes: opt.value })}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
                <span className="mb-muted" style={{ fontSize: 11.5 }}>
                  无活跃请求超过设定时长后自动停止核心进程释放内存，仅保留轻量环回网关监听。
                </span>
              </div>

              <div className="mb-cell mb-field">
                <div className="mb-label">
                  <span>Termux WakeLock 策略</span>
                  <span className="mb-label-hint">
                    {wakeLockSupported ? 'termux-wake-lock 可用' : '仅 Termux 生效'}
                  </span>
                </div>
                <div className="mb-segment" role="group" aria-label="Termux WakeLock 策略">
                  {WAKELOCK_MODE_OPTIONS.map((opt) => (
                    <button
                      key={opt.value}
                      type="button"
                      className="mb-segment-btn"
                      aria-pressed={wakeLockMode === opt.value}
                      onClick={() => void handleUpdateKeepalive({ wakeLockMode: opt.value })}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
                <span className="mb-muted" style={{ fontSize: 11.5 }}>
                  {wakeLockSupported
                    ? `已检测到 termux-wake-lock${wakeLockStatus?.held ? `（当前已持有，活跃请求 ${wakeLockStatus.activeRequests}）` : '（当前空闲未持有）'}。`
                    : isTermux
                      ? '当前为 Termux 环境，但未检测到 termux-wake-lock 命令（安装 termux-api 后生效，当前保存不会报错）。'
                      : `当前平台（${data.hostCapabilities?.osLabel || data.hostCapabilities?.platformId || '非 Termux'}）未检测到 termux-wake-lock，仅在 Android Termux 生效（当前为只读兼容提示，不影响运行）。`}
                </span>
              </div>
            </div>
          </div>
        </section>
      )}
    </div>
  );
};
