export type ServiceState =
  | 'not_started'
  | 'starting'
  | 'running'
  | 'network_recovering'
  | 'runtime_recovering'
  | 'stopping'
  | 'stopped'
  | 'reauth_required'
  | 'fatal_error'
  | 'failed';

export type PageId = 'overview' | 'accounts' | 'models' | 'network' | 'diagnostics';

export interface ErrorExplanation {
  code: string;
  http_status?: number;
  category?: string;
  title: string;
  message: string;
  suggestion: string;
}

export interface AccountEnvironment {
  locale: string;
  timezone: string;
  locale_source: string;
  timezone_source: string;
}

export interface AccountSnapshot {
  account_id?: string;
  display_name?: string;
  state: string;
  device_bound?: boolean;
  session_risk_hint?: string;
  model_count?: number;
  online?: boolean;
  last_error?: string;
}

export interface AccountRecord {
  id: string;
  displayName: string;
  createdAtMs: number;
  lastUsedAtMs: number;
  lastVerifiedAtMs: number;
  state: string;
  deviceBound: boolean;
  lastError: string;
  modelCount: number;
  active: boolean;
}

export interface ModelCapabilities {
  streaming?: boolean;
  tools?: boolean;
  vision?: boolean;
  thinking?: boolean;
  structured_output?: boolean;
  json_mode?: boolean;
}

export interface ModelRecord {
  id: string;
  display_name: string;
  owned_by?: string;
  account_id?: string;
  capabilities?: ModelCapabilities;
  status: string;
  last_refreshed_ms?: number;
  last_success_ms?: number;
  last_error?: string;
  hidden: boolean;
  cooldown_until_ms?: number;
}

export interface QueueSnapshot {
  running: number;
  queued: number;
  max_queue_size: number;
  queue_timeout_ms: number;
  current_request_id?: string;
  current_model?: string;
  current_account_id?: string;
  current_started_ms?: number;
  completed?: number;
  cancelled?: number;
  timed_out?: number;
  rejected_full?: number;
}

export interface RedactedProxyConfig {
  mode: string;
  scheme?: string;
  host?: string;
  port?: number;
  has_auth?: boolean;
}

export interface RecoverySnapshot {
  state?: string;
  in_progress?: boolean;
  network_available?: boolean;
  reason?: string;
  attempt?: number;
  max_attempts?: number;
  last_started_ms?: number;
  last_completed_ms?: number;
  last_outcome?: string;
  last_error?: string;
  effective_proxy?: string;
  rebuild_recommended?: boolean;
  consecutive_failures?: number;
}

export interface HealthSnapshot {
  service_state: string;
  local_listener: string;
  go_core: string;
  control_channel: string;
  upstream_network: string;
  active_account_auth: string;
  generation_runtime: string;
  upstream_verified_live: boolean;
  network_available: boolean;
  uptime_ms: number;
  checked_at_ms: number;
  detail?: string;
}

export interface RetryTelemetry {
  raw_error_category?: string;
  retried?: boolean;
  attempts?: number;
  recovery_outcome?: string;
  final_error_code?: string;
}

export interface RequestHistoryEntry {
  request_id: string;
  timestamp_ms: number;
  model_id: string;
  account_id?: string;
  request_type: string;
  queue_wait_ms: number;
  first_byte_ms: number;
  total_ms: number;
  status: string;
  finish_reason?: string;
  error_code?: string;
  raw_error_category?: string;
  retried?: boolean;
  attempts?: number;
  recovery_outcome?: string;
  usage_source?: string;
  prompt_tokens?: number;
  completion_tokens?: number;
  total_tokens?: number;
  reasoning_tokens?: number;
  cached_tokens?: number;
}

export interface UpdateInfo {
  current_version: string;
  latest_version: string;
  release_tag?: string;
  prerelease?: boolean;
  published_at?: string;
  release_notes?: string;
  platform?: string;
  asset_name?: string;
  asset_url?: string;
  asset_size?: number;
  asset_sha256?: string;
  update_available: boolean;
  publisher_auth_required?: boolean;
}

export interface UpdateStatusSnapshot {
  state: string;
  channel: string;
  auto_check_enabled: boolean;
  check_interval_hours: number;
  current_version: string;
  last_checked_ms?: number;
  bytes_downloaded?: number;
  total_bytes?: number;
  progress_percent?: number;
  downloaded_path?: string;
  verified_sha256?: string;
  busy_generation_deferred?: boolean;
  error_code?: string;
  error?: string;
  info?: UpdateInfo | null;
}

export interface AppSettings {
  listenPort: number;
  minimizeToTray: boolean;
  closeToTray: boolean;
  autoStartEnabled: boolean;
  autoStartService: boolean;
  queueMaxSize: number;
  queueTimeoutSec: number;
  updateChannel: string;
  autoCheckUpdates: boolean;
  updateCheckIntervalHours: number;
}

export interface OfflineSessionStatus {
  state: string;
  expires_at_ms: number;
}

export interface EngineStatusSnapshot {
  platformId: string | null;
  supported: boolean;
  installed: boolean;
  source: 'env' | 'plugin_bin' | 'data_bin' | 'none' | string;
  binaryPath: string;
  expectedBinaryName: string;
  manualBinDir: string;
  version: string;
  releaseTag?: string;
  assetName?: string;
  downloadState: 'idle' | 'downloading' | 'verifying' | 'ready' | 'failed' | 'cancelled' | string;
  bytesDownloaded?: number;
  totalBytes?: number;
  progressPercent?: number;
  verifiedSha256?: string;
  errorCode?: string;
  error?: string;
}

export interface PluginKeepaliveSettings {
  autoStartService: boolean;
  lazyWakeEnabled: boolean;
  idleSleepMinutes: number;
  wakeLockMode: 'auto' | 'always' | 'off' | string;
  wakeLockStatus?: {
    supported: boolean;
    mode: string;
    held: boolean;
    activeRequests: number;
  };
}

export interface HostCapabilities {
  kind: 'windows-desktop' | 'st-server-plugin';
  platformId?: string | null;
  osLabel?: string;
  isTermux?: boolean;
  wakeLockSupported?: boolean;
  supportsTray: boolean;
  supportsAutoLaunch: boolean;
  supportsAppUpdater: boolean;
  supportsOpenDiagnosticsDir: boolean;
  gatewayListening?: boolean;
  gatewayError?: { code: string; message: string } | null;
  engine?: EngineStatusSnapshot | null;
  keepalive?: PluginKeepaliveSettings | null;
}

export interface DiagnosticReport {
  service?: string;
  version?: string;
  core_version?: string;
  abi?: string;
  engine?: string | EngineStatusSnapshot;
  mode?: string;
  state?: string;
  service_state?: string;
  uptime_ms?: number;
  base_url?: string;
  listen_port?: number;
  spidermonkey?: string;
  request_path?: string;
  successful?: number;
  failed?: number;
  cancelled?: number;
  active?: boolean;
  last_error?: string;
  last_error_explanation?: ErrorExplanation | null;
  last_retry?: RetryTelemetry | null;
  last_usage_source?: string;
  last_schema_mode?: string;
  cleanup?: string;
  fixture_session_active?: boolean;
  account_id?: string;
  account_state?: string;
  account_device_bound?: boolean;
  account_environment?: AccountEnvironment | null;
  session_risk_hint?: string;
  online_models?: number;
  queue?: QueueSnapshot | null;
  proxy?: RedactedProxyConfig | null;
  recovery?: RecoverySnapshot | null;
  health?: HealthSnapshot | null;
  dropped_events?: number;
  history_count?: number;
  memory?: Record<string, number>;
}

export interface BootstrapPayload {
  version: string;
  serviceStatus: {
    state: ServiceState;
    service_state?: ServiceState;
    listen_port: number;
    base_url: string;
    gateway_listening?: boolean;
    sleeping?: boolean;
    mode?: string;
    engine?: string;
    uptime_ms?: number;
    account?: AccountSnapshot;
    queue?: QueueSnapshot;
    proxy?: RedactedProxyConfig;
    recovery?: RecoverySnapshot;
    update?: UpdateStatusSnapshot;
    latest_event_seq?: number;
    dropped_events?: number;
  };
  accounts: AccountRecord[];
  indexUnreadable: boolean;
  migrationError: string;
  appSettings: AppSettings;
  proxy: RedactedProxyConfig;
  offlineSession: OfflineSessionStatus;
  diagnostics: DiagnosticReport;
  hostCapabilities?: HostCapabilities | null;
}

export interface ControlEventMessage {
  seq: number;
  type: string;
  timestamp_ms: number;
  payload: unknown;
}

export interface RpcResult<T = unknown> {
  ok: boolean;
  result?: T;
  error_code?: string;
  error?: string;
  explanation?: ErrorExplanation | null;
}
