import React, { useEffect } from 'react';
import { IconClose } from './Icons';

export type StatusTone = 'ok' | 'warn' | 'error' | 'idle' | 'brand';

export function serviceStateMeta(state: string): { label: string; tone: StatusTone; detail: string } {
  switch (state) {
    case 'running':
      return { label: '运行正常', tone: 'ok', detail: '环回端点在线，正在接受同设备酒馆请求。' };
    case 'starting':
      return { label: '启动中', tone: 'warn', detail: '正在初始化 Go 核心与 SpiderMonkey WAA 运行时…' };
    case 'network_recovering':
      return { label: '网络恢复中', tone: 'warn', detail: '检测到网络或代理变动，正在执行去抖动连接恢复。' };
    case 'runtime_recovering':
      return { label: '核心恢复中', tone: 'warn', detail: '工作进程正在退避重建，可随时点击停止取消。' };
    case 'stopping':
      return { label: '停止中', tone: 'warn', detail: '正在排空在途请求并安全回收引擎资源…' };
    case 'reauth_required':
      return { label: '需要重认证', tone: 'error', detail: '上游会话过期或受限，已暂停重试。请重新导入 Cookie 或切换账户。' };
    case 'fatal_error':
    case 'failed':
      return { label: '启动故障', tone: 'error', detail: '发生不可自动恢复的异常，请查看诊断并处理端口或配置问题。' };
    case 'stopped':
      return { label: '已停止', tone: 'idle', detail: '本地服务已停止，点击启动服务即可恢复连接。' };
    default:
      return { label: '未启动', tone: 'idle', detail: '导入本人 Google AI Studio 凭据后启动服务即可接入酒馆。' };
  }
}

export function accountStateMeta(state: string): { label: string; tone: StatusTone } {
  switch (state) {
    case 'online_ready':
      return { label: '在线就绪', tone: 'ok' };
    case 'mock_ready':
      return { label: '虚拟就绪', tone: 'brand' };
    case 'verifying':
      return { label: '验证中', tone: 'warn' };
    case 'saved':
    case 'stored_offline':
    case 'unverified':
      return { label: '已加密保存', tone: 'idle' };
    case 'expired':
      return { label: '会话失效', tone: 'error' };
    case 'restricted':
      return { label: '访问受限', tone: 'error' };
    case 'rate_limited':
      return { label: '上游限流', tone: 'warn' };
    case 'network_error':
      return { label: '网络异常', tone: 'warn' };
    case 'runtime_error':
    case 'index_unreadable':
    case 'clear_failed':
    case 'unsynced':
      return { label: '状态异常', tone: 'error' };
    default:
      return { label: '未配置', tone: 'idle' };
  }
}

export function healthValueMeta(val: string): { label: string; tone: StatusTone } {
  const v = (val || '').toLowerCase();
  if (v === 'ok' || v === 'healthy' || v === 'online_ready' || v === 'ready') {
    return { label: v === 'online_ready' ? '在线就绪' : '正常', tone: 'ok' };
  }
  if (v === 'assumed_ready') return { label: '假定就绪', tone: 'brand' };
  if (v.includes('recover') || v === 'verifying' || v === 'degraded' || v === 'rate_limited' || v === 'saved') {
    return { label: v === 'saved' ? '待验证' : '恢复/验证中', tone: 'warn' };
  }
  if (v === 'stopped' || v === 'not_started' || v === 'empty' || v === 'idle' || v === '') {
    return { label: '未激活', tone: 'idle' };
  }
  return { label: val, tone: 'error' };
}

export function envSourceLabel(source: string): string {
  switch (source) {
    case 'egress': return '出口探测';
    case 'host': return '宿主透传';
    case 'os': return '系统地区';
    case 'fallback': return '安全兜底';
    default: return source || '未知';
  }
}

export function formatDurationMs(ms?: number): string {
  if (!ms || ms <= 0) return '—';
  const totalSec = Math.floor(ms / 1000);
  const h = Math.floor(totalSec / 3600);
  const m = Math.floor((totalSec % 3600) / 60);
  const s = totalSec % 60;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${s}s`;
  return `${s}s`;
}

export function formatTime(ts?: number): string {
  if (!ts || ts <= 0) return '—';
  const d = new Date(ts);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

export function formatBytes(bytes?: number): string {
  if (!bytes || bytes <= 0) return '0 B';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MiB`;
}

export const StatusBadge: React.FC<{ label: string; tone: StatusTone; title?: string }> = ({
  label,
  tone,
  title,
}) => (
  <span className={`mb-status mb-status--${tone}`} title={title}>
    <span className="mb-status-dot" aria-hidden="true" />
    <span>{label}</span>
  </span>
);

export const MechanicalSwitch: React.FC<{
  checked: boolean;
  disabled?: boolean;
  label: string;
  onChange: (next: boolean) => void;
}> = ({ checked, disabled, label, onChange }) => (
  <button
    type="button"
    role="switch"
    aria-checked={checked}
    aria-label={label}
    disabled={disabled}
    className="mb-switch"
    onClick={() => onChange(!checked)}
  />
);

export const Modal: React.FC<{
  open: boolean;
  title: string;
  onClose: () => void;
  footer?: React.ReactNode;
  children: React.ReactNode;
}> = ({ open, title, onClose, footer, children }) => {
  useEffect(() => {
    if (!open) return;
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  if (!open) return null;
  return (
    <div className="mb-modal-backdrop" role="presentation" onClick={onClose}>
      <div
        className="mb-modal"
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="mb-modal-head">
          <h3 className="mb-modal-title">{title}</h3>
          <button
            type="button"
            className="mb-btn mb-btn--ghost mb-btn--sm"
            aria-label="关闭对话框"
            onClick={onClose}
          >
            <IconClose size={13} />
          </button>
        </div>
        <div className="mb-modal-body">{children}</div>
        {footer && <div className="mb-modal-foot">{footer}</div>}
      </div>
    </div>
  );
};
