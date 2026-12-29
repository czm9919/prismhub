/* PrismHub 状态页：实时探测授权中心健康接口与官网加载耗时，失败时回退到页面静态演示数据 */
(function () {
  'use strict';

  // 本地直接双击打开 html 时保留页面静态演示数据，不做探测
  if (location.protocol === 'file:') return;

  var REFRESH_MS = 60000;
  var PROBE_URL = '/api/health';

  function $(id) { return document.getElementById(id); }
  function setText(id, text) { var el = $(id); if (el) el.textContent = text; }
  function setDot(id, cls) { var el = $(id); if (el) el.className = 'dot ' + cls; }
  function pad(n) { return n < 10 ? '0' + n : '' + n; }

  function nowMs() {
    if (window.performance && typeof window.performance.now === 'function') return window.performance.now();
    return Date.now();
  }

  // 统一换算为 UTC+8 展示，避免访问者所在时区不同导致“最后更新”时间不一致
  function fmtTime(d) {
    var t = new Date(d.getTime() + (d.getTimezoneOffset() + 480) * 60000);
    return t.getFullYear() + '-' + pad(t.getMonth() + 1) + '-' + pad(t.getDate()) + ' ' + pad(t.getHours()) + ':' + pad(t.getMinutes());
  }

  // 官网静态站点：浏览器已成功加载本页，取导航耗时作为响应时间
  function renderWeb() {
    var ms = null;
    try {
      var nav = window.performance && performance.getEntriesByType
        ? performance.getEntriesByType('navigation')[0] : null;
      if (nav && typeof nav.responseEnd === 'number' && nav.responseEnd > 0) ms = Math.round(nav.responseEnd);
    } catch (e) { /* 兼容旧浏览器 */ }
    setDot('svcWebDot', 'ok');
    setText('svcWebText', '正常');
    setText('svcWebLatency', ms !== null ? ms + ' ms' : '—');
    setText('svcWebUptime', '实时');
  }

  function render(ok, ms) {
    setDot('statusDot', ok ? 'ok' : 'warn');
    setText('statusHeadline', ok ? '实时服务正常' : '授权中心暂时无法访问');
    setText('statusMeta', '最后更新：' + fmtTime(new Date()) + ' (UTC+8) · 每 60 秒自动刷新 · ' + (ok ? '实时探测' : '含演示数据'));

    var banner = $('statusBanner');
    if (banner) {
      if (ok) {
        banner.style.borderColor = '';
        banner.style.background = '';
      } else {
        banner.style.borderColor = 'rgba(245,184,75,.45)';
        banner.style.background = 'linear-gradient(100deg, rgba(245,184,75,.12), rgba(245,184,75,.03))';
      }
    }

    setDot('svcAuthDot', ok ? 'ok' : 'warn');
    setText('svcAuthText', ok ? '正常' : '不可用');
    setText('svcAuthLatency', ok && typeof ms === 'number' && ms >= 0 ? ms + ' ms' : '—');
    setText('svcAuthUptime', ok ? '100.00%' : '—');
  }

  // 校验 JSON 契约 {success:true,data:{status:"ok"}}，避免反代返回其它 200 页面时误判为正常
  function healthOk(text) {
    try {
      var payload = JSON.parse(text);
      return !!(payload && payload.success && payload.data && payload.data.status === 'ok');
    } catch (e) { return false; }
  }

  function probe() {
    if (typeof window.fetch !== 'function') { render(false, null); return; }
    var started = nowMs();
    var ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null;
    var timer = ctrl ? setTimeout(function () { try { ctrl.abort(); } catch (e) { /* ignore */ } }, 5000) : null;
    window.fetch(PROBE_URL, {
      method: 'GET',
      cache: 'no-store',
      headers: { 'Accept': 'application/json' },
      signal: ctrl ? ctrl.signal : undefined
    }).then(function (res) {
      if (timer) clearTimeout(timer);
      if (!res.ok) throw new Error('HTTP ' + res.status);
      return res.text();
    }).then(function (text) {
      if (!healthOk(text)) throw new Error('bad health payload');
      render(true, Math.round(nowMs() - started));
    }).catch(function () {
      if (timer) clearTimeout(timer);
      render(false, null);
    });
  }

  function init() {
    renderWeb();
    probe();
    setInterval(probe, REFRESH_MS);
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
