'use strict';

const runtimeApi = (globalThis.browser ?? globalThis.chrome).runtime;

const els = {
  browserLabel: document.getElementById('browserLabel'),
  versionPill: document.getElementById('versionPill'),
  serviceBadge: document.getElementById('serviceBadge'),
  serviceText: document.getElementById('serviceText'),
  authBadge: document.getElementById('authBadge'),
  authText: document.getElementById('authText'),
  scheduleText: document.getElementById('scheduleText'),
  lastSyncTime: document.getElementById('lastSyncTime'),
  syncSummary: document.getElementById('syncSummary'),
  feedbackBanner: document.getElementById('feedbackBanner'),
  btnImportStores: document.getElementById('btnImportStores'),
  btnRenewSync: document.getElementById('btnRenewSync'),
  portSummaryText: document.getElementById('portSummaryText'),
  portInput: document.getElementById('portInput'),
  btnSavePort: document.getElementById('btnSavePort'),
};

function sendCommand(type, extra = {}) {
  if (globalThis.browser?.runtime?.sendMessage) {
    return globalThis.browser.runtime.sendMessage({ type, ...extra });
  }
  return new Promise((resolve, reject) => {
    runtimeApi.sendMessage({ type, ...extra }, (resp) => {
      const lastErr = globalThis.chrome?.runtime?.lastError;
      if (lastErr) {
        reject(new Error(lastErr.message || String(lastErr)));
        return;
      }
      resolve(resp);
    });
  });
}

function formatTimestamp(ts) {
  if (!ts || !Number.isFinite(ts) || ts <= 0) return '尚未同步';
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1_000));
  if (diffSec < 10) return '刚刚';
  if (diffSec < 60) return `${diffSec} 秒前`;
  if (diffSec < 3_600) return `${Math.floor(diffSec / 60)} 分钟前`;
  const dt = new Date(ts);
  return `${String(dt.getHours()).padStart(2, '0')}:${String(dt.getMinutes()).padStart(2, '0')}`;
}

function showFeedback(text, kind = 'info') {
  if (!text) {
    els.feedbackBanner.className = 'feedback';
    els.feedbackBanner.textContent = '';
    return;
  }
  els.feedbackBanner.textContent = text;
  els.feedbackBanner.className = `feedback visible ${kind}`;
}

function setBusy(busy) {
  els.btnImportStores.disabled = busy;
  els.btnRenewSync.disabled = busy;
  els.btnSavePort.disabled = busy;
}

function renderState(snap) {
  if (!snap || typeof snap !== 'object') return;

  const port = snap.port || 41891;
  els.versionPill.textContent = `v${snap.version || '1.3.0'}`;
  els.browserLabel.textContent = snap.browserLabel || '浏览器会话保活';
  els.portSummaryText.textContent = `127.0.0.1:${port}`;
  if (document.activeElement !== els.portInput) {
    els.portInput.value = String(port);
  }

  if (snap.connected) {
    els.serviceBadge.className = 'badge ok';
    els.serviceText.textContent = '已连接';
  } else {
    els.serviceBadge.className = 'badge warn';
    els.serviceText.textContent = '未启动';
  }

  if (snap.googleLoggedIn) {
    els.authBadge.className = 'badge ok';
    const extraStores = Number(snap.storeCount || 1) > 1 ? ` (${snap.storeCount} 容器)` : '';
    els.authText.textContent = `已登录${extraStores}`;
  } else {
    els.authBadge.className = 'badge warn';
    els.authText.textContent = '未登录';
  }

  els.scheduleText.textContent = snap.enabled === false
    ? '桌面端已暂停'
    : `每 ${snap.intervalMinutes || 30} 分钟无感续期`;

  els.lastSyncTime.textContent = formatTimestamp(snap.lastSyncAt);

  if (snap.lastSyncSummary) {
    els.syncSummary.textContent = snap.lastSyncSummary;
  } else if (!snap.connected) {
    els.syncSummary.textContent = '请先在 AIS 本地伴侣桌面端「首页」启动本地服务。';
  } else if (!snap.googleLoggedIn) {
    els.syncSummary.textContent = '请先在当前浏览器登录 Google AI Studio。';
  } else {
    els.syncSummary.textContent = '已连接桌面端，正在后台免开网页自动守护会话。';
  }
}

async function runAction(progressMsg, commandType, extra = {}) {
  setBusy(true);
  showFeedback(progressMsg, 'info');
  try {
    const res = await sendCommand(commandType, extra);
    if (res?.state) renderState(res.state);
    if (res?.ok) {
      showFeedback(res.message || '操作已完成', 'ok');
    } else {
      showFeedback(res?.error || res?.message || '操作未完成，请检查桌面端状态', 'err');
    }
  } catch (err) {
    showFeedback(String(err?.message || err), 'err');
  } finally {
    setBusy(false);
  }
}

els.btnImportStores.addEventListener('click', () => {
  void runAction('正在探测并拆分导入浏览器账号...', 'companion:importStores');
});

els.btnRenewSync.addEventListener('click', () => {
  void runAction('正在免开网页静默续期并同步...', 'companion:renewAndSync');
});

els.btnSavePort.addEventListener('click', () => {
  void runAction('正在切换本地伴侣端口...', 'companion:setPort', {
    port: els.portInput.value,
  });
});

els.portInput.addEventListener('keydown', (evt) => {
  if (evt.key === 'Enter') {
    evt.preventDefault();
    els.btnSavePort.click();
  }
});

void (async () => {
  try {
    renderState(await sendCommand('companion:getState'));
  } catch (err) {
    showFeedback(`无法读取扩展后台状态：${String(err?.message || err)}`, 'err');
  }
})();
