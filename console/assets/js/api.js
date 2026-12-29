/* PrismHub 用户控制台 · 授权中心 API 客户端
 * 纯原生 fetch 封装，无任何外部依赖；可 file:// 直接打开，通过 CORS 访问授权中心。
 * 暴露 window.PHAPI（见文件末尾），所有请求统一 6 秒超时、统一错误对象。
 */
(function (global) {
  'use strict';

  var DEFAULT_BASE = 'http://127.0.0.1:8080';
  var DEFAULT_TIMEOUT = 6000;
  var KEYS = {
    api: 'prismhub_api',
    token: 'prismhub_token',
    role: 'prismhub_role',
    username: 'prismhub_username'
  };

  /* ---------------- 存储封装（localStorage 不可用时退回内存） ---------------- */
  var mem = {};
  var store = {
    get: function (k) {
      try {
        var v = global.localStorage.getItem(k);
        if (v !== null && v !== undefined) return v;
      } catch (e) { /* 隐私模式 / 存储被禁用 */ }
      return Object.prototype.hasOwnProperty.call(mem, k) ? mem[k] : null;
    },
    set: function (k, v) {
      mem[k] = String(v);
      try { global.localStorage.setItem(k, String(v)); } catch (e) { /* ignore */ }
    },
    remove: function (k) {
      delete mem[k];
      try { global.localStorage.removeItem(k); } catch (e) { /* ignore */ }
    }
  };

  /* ---------------- URL 查询参数（仅用于联调，例如 ?api=http://127.0.0.1:8080&demo=1） ---------------- */
  function queryParam(name) {
    try {
      var m = new RegExp('[?&]' + name + '=([^&#]*)').exec(global.location.search || '');
      return m ? decodeURIComponent(m[1].replace(/\+/g, ' ')) : '';
    } catch (e) { return ''; }
  }
  // 仅当地址栏明确带 ?api= 时才启用查询参数基址；否则为空，避免覆盖用户保存的地址。
  var rawQueryBase = '';
  try { rawQueryBase = queryParam('api'); } catch (e) { rawQueryBase = ''; }
  var queryBase = rawQueryBase ? normalizeBase(rawQueryBase) : '';

  /* ---------------- API 基址 ---------------- */
  // 部署在同源反代（/admin/、/console/）下时优先使用当前站点源，避免默认 127.0.0.1:8080 在远端不可达。
  function deployedOrigin() {
    try {
      var loc = global.location;
      if (loc && /^https?:$/i.test(loc.protocol) && loc.origin && loc.origin !== 'null' &&
          /^\/(admin|console)(\/|$)/i.test(loc.pathname || '')) {
        return loc.origin;
      }
    } catch (e) { /* 忽略 */ }
    return '';
  }
  function defaultBase() { return deployedOrigin() || DEFAULT_BASE; }
  function normalizeBase(raw) {
    var s = String(raw === null || raw === undefined ? '' : raw).trim();
    if (!s) return defaultBase();
    if (!/^https?:\/\//i.test(s)) s = 'http://' + s;
    s = s.replace(/\/+$/, '');
    s = s.replace(/\/api$/i, ''); // 容忍误填 .../api 后缀
    return s || defaultBase();
  }

  function getApiBase() {
    if (queryBase) return queryBase; // 地址栏 ?api= 优先，不写入 localStorage
    return normalizeBase(store.get(KEYS.api) || defaultBase());
  }

  function setApiBase(raw) {
    var s = String(raw === null || raw === undefined ? '' : raw).trim();
    if (!s) { store.remove(KEYS.api); return getApiBase(); }
    var normalized = normalizeBase(s);
    if (normalized === defaultBase()) store.remove(KEYS.api); else store.set(KEYS.api, normalized);
    return normalized;
  }

  function getApiSource() {
    if (queryBase) return 'query';
    return store.get(KEYS.api) ? 'storage' : 'default';
  }

  /* ---------------- 会话（token / 角色 / 用户名） ---------------- */
  function getToken() { return store.get(KEYS.token) || ''; }
  function getUsername() { return store.get(KEYS.username) || ''; }
  function getRole() { return store.get(KEYS.role) || ''; }
  function setSession(s) {
    s = s || {};
    if (s.token) store.set(KEYS.token, s.token);
    if (s.username) store.set(KEYS.username, s.username);
    if (s.role !== undefined && s.role !== null && s.role !== '') store.set(KEYS.role, s.role);
  }
  function setIdentity(username, role) {
    if (username) store.set(KEYS.username, username);
    if (role !== undefined && role !== null && role !== '') store.set(KEYS.role, role);
  }
  function clearSession() {
    store.remove(KEYS.token);
    store.remove(KEYS.role);
    store.remove(KEYS.username);
  }
  function isLoggedIn() { return !!getToken(); }

  /* ---------------- 演示模式状态（由 console.js 维护，API 层只保存） ---------------- */
  var demoState = { active: false, reason: '' };
  function setDemoState(active, reason) {
    demoState.active = !!active;
    demoState.reason = reason || '';
  }
  function isDemoMode() { return demoState.active; }

  /* ---------------- 统一错误对象 ---------------- */
  function apiError(message, extra) {
    var e = new Error(message || '请求失败');
    e.name = 'ApiError';
    e.isApiError = true;
    if (extra) {
      for (var k in extra) {
        if (Object.prototype.hasOwnProperty.call(extra, k)) e[k] = extra[k];
      }
    }
    return e;
  }

  /* ---------------- 核心请求 ---------------- */
  /**
   * apiFetch(path, opts)
   *   path    : 以 / 开头的接口路径，或完整 URL
   *   opts    : { method, body, token, timeout, base, headers }
   *             token 不传则自动带当前会话 token；显式传 token:'' 可匿名请求。
   * 成功返回响应体中的 data 字段；失败抛出 ApiError（status / offline / timeout）。
   */
  // 统一响应包元信息（CLOUD-BRIDGE §2.4/§8）
  var lastMeta = { code: 0, request_id: '' };
  function getLastMeta() { return { code: lastMeta.code, request_id: lastMeta.request_id }; }
  function recordMeta(json, status) {
    if (!json || typeof json !== 'object') { lastMeta = { code: 0, request_id: '' }; return; }
    lastMeta = {
      code: typeof json.code === 'number' ? json.code : (status >= 200 && status < 300 ? 0 : status * 100 + 1),
      request_id: String(json.request_id || '')
    };
  }

  function apiFetch(path, opts) {
    opts = opts || {};
    var method = String(opts.method || 'GET').toUpperCase();
    var base = opts.base ? normalizeBase(opts.base) : getApiBase();
    var url = /^https?:\/\//i.test(path) ? path : base + (String(path).charAt(0) === '/' ? path : '/' + path);
    var timeout = typeof opts.timeout === 'number' ? opts.timeout : DEFAULT_TIMEOUT;
    var token = opts.token !== undefined ? opts.token : getToken();
    var headers = { 'Accept': 'application/json' };
    for (var hk in (opts.headers || {})) {
      if (Object.prototype.hasOwnProperty.call(opts.headers, hk)) headers[hk] = opts.headers[hk];
    }
    var init = { method: method, headers: headers, cache: 'no-store', credentials: 'omit' };
    if (method !== 'GET' && method !== 'HEAD') {
      headers['Content-Type'] = 'application/json';
      if (opts.body !== undefined && opts.body !== null) {
        init.body = typeof opts.body === 'string' ? opts.body : JSON.stringify(opts.body);
      }
    }
    if (token) headers['Authorization'] = 'Bearer ' + token;

    var ctrl = typeof global.AbortController !== 'undefined' ? new global.AbortController() : null;
    var timer = null;
    if (ctrl) {
      init.signal = ctrl.signal;
      timer = setTimeout(function () { try { ctrl.abort(); } catch (e) { /* ignore */ } }, timeout);
    }

    var doFetch;
    try {
      if (typeof global.fetch !== 'function') throw new Error('fetch unsupported');
      doFetch = global.fetch(url, init);
    } catch (e) {
      if (timer) clearTimeout(timer);
      return Promise.reject(apiError('当前浏览器不支持 fetch，无法连接授权中心 ' + base, { status: 0, offline: true, url: url }));
    }

    return doFetch.then(function (res) {
      if (timer) clearTimeout(timer);
      return res.text().then(function (text) {
        var json = null;
        if (text) { try { json = JSON.parse(text); } catch (e) { json = null; } }
        recordMeta(json, res.status);
        if (!res.ok || (json && json.success === false)) {
          var msg = (json && (json.message || json.error || json.msg)) || ('请求失败（HTTP ' + res.status + '）');
          throw apiError(msg, {
            status: res.status, offline: false, url: url, body: json, method: method,
            code: json && typeof json.code === 'number' ? json.code : undefined,
            requestId: lastMeta.request_id
          });
        }
        if (json && Object.prototype.hasOwnProperty.call(json, 'data')) return json.data;
        return json;
      });
    }, function (err) {
      if (timer) clearTimeout(timer);
      if (err && (err.name === 'AbortError' || err.code === 20)) {
        throw apiError('请求超时（' + Math.round(timeout / 1000) + ' 秒），授权中心 ' + base + ' 未响应', { status: 0, timeout: true, offline: true, url: url });
      }
      if (err && err.isApiError) throw err;
      throw apiError('无法连接授权中心 ' + base + '，请确认服务已启动', { status: 0, offline: true, url: url, cause: err });
    });
  }

  /* ---------------- 响应归一化（宽松兼容数组 / map / items 三种形态） ---------------- */
  function shallowCopy(o) {
    var c = {};
    for (var k in o) { if (Object.prototype.hasOwnProperty.call(o, k)) c[k] = o[k]; }
    return c;
  }

  function pickItems(data) {
    if (Array.isArray(data)) return data;
    if (!data || typeof data !== 'object') return null;
    if (Array.isArray(data.items)) return data.items;
    if (Array.isArray(data.list)) return data.list;
    if (data.items && typeof data.items === 'object') {
      return Object.keys(data.items).map(function (k) {
        var v = data.items[k];
        return (v && typeof v === 'object') ? v : null;
      }).filter(Boolean);
    }
    return null;
  }

  /** /api/skus → { code: {code,name,node_limit,days,plugins,price} } */
  function normalizeSkus(data) {
    var raw = (data && typeof data === 'object' && data.skus !== undefined) ? data.skus : data;
    var map = {};
    if (Array.isArray(raw)) {
      raw.forEach(function (s) {
        if (!s || typeof s !== 'object') return;
        var code = s.code || s.Code || s.sku || '';
        if (!code) return;
        var copy = shallowCopy(s);
        copy.code = code;
        map[code] = copy;
      });
    } else if (raw && typeof raw === 'object') {
      Object.keys(raw).forEach(function (k) {
        var s = raw[k];
        if (!s || typeof s !== 'object') return;
        var copy = shallowCopy(s);
        if (!copy.code) copy.code = k;
        map[copy.code] = copy;
      });
    } else {
      return null;
    }
    return map;
  }

  /** /api/plugins/list → 数组 [{name,version,sku,sha256,url}]，兼容数组或 map */
  function normalizePlugins(data) {
    var raw = (data && typeof data === 'object' && data.plugins !== undefined) ? data.plugins : data;
    var list = [];
    if (Array.isArray(raw)) {
      raw.forEach(function (p) { if (p && typeof p === 'object') list.push(p); });
      return list;
    }
    if (!raw || typeof raw !== 'object') return null;
    Object.keys(raw).forEach(function (k) {
      var p = raw[k];
      if (!p || typeof p !== 'object') return;
      if (!p.name) { p = shallowCopy(p); p.name = k; }
      list.push(p);
    });
    return list;
  }

  /** /api/license/revoke-list → 字符串数组，宽松解析 data 为数组 / {items} / {revoked} / map */
  function normalizeRevokeList(data) {
    if (!data) return [];
    var raw = data;
    if (!Array.isArray(raw)) {
      if (raw.revoked !== undefined) raw = raw.revoked;
      else if (raw.items !== undefined) raw = raw.items;
      else if (raw.lic_ids !== undefined) raw = raw.lic_ids;
      else if (raw.licenses !== undefined) raw = raw.licenses;
    }
    var out = [];
    if (Array.isArray(raw)) {
      raw.forEach(function (x) {
        if (typeof x === 'string') out.push(x);
        else if (x && typeof x === 'object') out.push(String(x.lic_id || x.id || x.LicID || JSON.stringify(x)));
      });
    } else if (raw && typeof raw === 'object') {
      Object.keys(raw).forEach(function (k) { out.push(k); });
    }
    return out;
  }

  function toCount(v) {
    if (typeof v === 'number' && isFinite(v)) return v;
    if (Array.isArray(v)) return v.length;
    if (v && typeof v === 'object') {
      if (typeof v.count === 'number') return v.count;
      if (typeof v.total === 'number') return v.total;
      var keys = Object.keys(v);
      if (keys.length && keys.every(function (k) { return v[k] && typeof v[k] === 'object'; })) return keys.length;
      return null;
    }
    if (typeof v === 'string' && /^\d+$/.test(v)) return parseInt(v, 10);
    return null;
  }

  /** /api/me/summary → {licenses, devices, orders}（数字；缺省为 null） */
  function normalizeSummary(data) {
    data = data || {};
    return {
      licenses: toCount(data.licenses),
      devices: toCount(data.devices),
      orders: toCount(data.orders),
      raw: data
    };
  }

  /* ---------------- 认证接口 ---------------- */
  function login(username, password) {
    return apiFetch('/api/auth/login', {
      method: 'POST',
      token: '',
      body: { username: username, password: password }
    }).then(function (d) {
      d = d || {};
      if (!d.token) throw apiError('登录响应缺少 token，请检查授权中心版本', { status: 0, offline: false });
      setSession({ token: d.token, role: d.role || '', username: d.username || username });
      return d;
    });
  }

  function register(username, password) {
    return apiFetch('/api/auth/register', {
      method: 'POST',
      token: '',
      body: { username: username, password: password }
    });
  }

  /** 拉取当前账号资料并同步本地用户名 / 角色；401 时调用方负责清除会话 */
  function me() {
    return apiFetch('/api/auth/me').then(function (d) {
      d = d || {};
      setIdentity(d.username, d.role);
      return d;
    });
  }

  function logout() {
    clearSession();
  }

  /* ---------------- 资源接口 ---------------- */
  function health() {
    return apiFetch('/api/health', { token: '' });
  }

  function getPublicKey() {
    return apiFetch('/public-key', { token: '' });
  }

  function getSummary() {
    return apiFetch('/api/me/summary').then(normalizeSummary);
  }

  function getLicenses() {
    return apiFetch('/api/me/licenses').then(function (d) {
      return pickItems(d);
    });
  }

  function getOrders() {
    return apiFetch('/api/me/orders').then(function (d) {
      return pickItems(d);
    });
  }

  function getDevices() {
    return apiFetch('/api/me/devices').then(function (d) {
      return pickItems(d);
    });
  }

  function getEvents() {
    return apiFetch('/api/me/events').then(function (d) {
      return pickItems(d);
    });
  }

  function getSkus() {
    return apiFetch('/api/skus', { token: '' }).then(normalizeSkus);
  }

  function getPlugins(sku) {
    var q = sku ? ('?sku=' + encodeURIComponent(sku)) : '';
    return apiFetch('/api/plugins/list' + q, { token: '' }).then(normalizePlugins);
  }

  // 拉取按 SKU 门控与灰度规则选版的插件清单（顶层签名信封，见 PLUGIN-DISTRIBUTION.md）。
  function getPluginManifest(sku, tags, coreVersion) {
    var q = [];
    if (sku) q.push('sku=' + encodeURIComponent(sku));
    if (tags) q.push('tags=' + encodeURIComponent(tags));
    if (coreVersion) q.push('core_version=' + encodeURIComponent(coreVersion));
    return apiFetch('/api/cloud/plugin/manifest' + (q.length ? '?' + q.join('&') : ''), { token: '' })
      .then(function (d) {
        return (d && d.payload) ? d.payload : d;
      });
  }

  function getRevokeList() {
    return apiFetch('/api/license/revoke-list', { token: '' }).then(normalizeRevokeList);
  }

  function offlineActivate(licId, machineId) {
    return apiFetch('/api/license/offline-activate', {
      method: 'POST',
      body: { lic_id: licId, machine_id: machineId }
    });
  }

  function heartbeat(licId, machineId) {
    return apiFetch('/api/license/heartbeat', {
      method: 'POST',
      body: { lic_id: licId, machine_id: machineId }
    });
  }

  /** 修改当前登录账号密码（POST /api/auth/change-password） */
  function changePassword(oldPassword, newPassword) {
    return apiFetch('/api/auth/change-password', {
      method: 'POST',
      body: {
        old_password: String(oldPassword == null ? '' : oldPassword),
        new_password: String(newPassword == null ? '' : newPassword)
      }
    }).then(function (data) {
      // 改密后旧会话立即失效，授权中心会返回新令牌，这里同步刷新本地会话
      if (data && data.token) {
        setSession({
          token: data.token,
          role: data.role || getRole() || '',
          username: data.username || getUsername() || ''
        });
      }
      return data;
    });
  }

  /* ---------------- 控制台自助：团队 / 通知偏好 / 个人设置 ---------------- */
  function getTeam() {
    return apiFetch('/api/me/team').then(function (d) {
      return (d && Array.isArray(d.members)) ? d.members : [];
    });
  }
  function addTeamMember(member) {
    member = member || {};
    return apiFetch('/api/me/team', {
      method: 'POST',
      body: { name: String(member.name || ''), email: String(member.email || ''), role: String(member.role || '只读') }
    });
  }
  function updateTeamMember(id, patch) {
    patch = patch || {};
    return apiFetch('/api/me/team/' + encodeURIComponent(String(id || '')), { method: 'PATCH', body: patch });
  }
  function removeTeamMember(id) {
    return apiFetch('/api/me/team/' + encodeURIComponent(String(id || '')), { method: 'DELETE' });
  }
  function getNotifyPrefs() {
    return apiFetch('/api/me/notifications').then(function (d) { return d || {}; });
  }
  function saveNotifyPrefs(prefs) {
    prefs = prefs || {};
    return apiFetch('/api/me/notifications', {
      method: 'PUT',
      body: {
        email_enabled: !!prefs.email_enabled, email_addr: String(prefs.email_addr || ''),
        webhook_enabled: !!prefs.webhook_enabled, webhook_url: String(prefs.webhook_url || ''),
        qq_enabled: !!prefs.qq_enabled, qq_group: String(prefs.qq_group || '')
      }
    });
  }
  function testNotify() {
    return apiFetch('/api/me/notifications/test', { method: 'POST', body: {} });
  }
  function getUserSettings() {
    return apiFetch('/api/me/settings').then(function (d) { return d || {}; });
  }
  function saveUserSettings(settings) {
    return apiFetch('/api/me/settings', { method: 'PUT', body: settings || {} });
  }

  /* ---------------- 导出 ---------------- */
  global.PHAPI = {
    DEFAULT_BASE: DEFAULT_BASE,
    DEFAULT_TIMEOUT: DEFAULT_TIMEOUT,
    KEYS: KEYS,
    // 配置
    getApiBase: getApiBase,
    setApiBase: setApiBase,
    getApiSource: getApiSource,
    normalizeBase: normalizeBase,
    // 会话
    getToken: getToken,
    getUsername: getUsername,
    getRole: getRole,
    setSession: setSession,
    clearSession: clearSession,
    isLoggedIn: isLoggedIn,
    // 演示状态
    setDemoState: setDemoState,
    isDemoMode: isDemoMode,
    // 请求
    apiFetch: apiFetch,
    getLastMeta: getLastMeta,
    // 认证
    login: login,
    register: register,
    me: me,
    logout: logout,
    // 资源
    health: health,
    getPublicKey: getPublicKey,
    getSummary: getSummary,
    getLicenses: getLicenses,
    getOrders: getOrders,
    getDevices: getDevices,
    getEvents: getEvents,
    getSkus: getSkus,
    getPlugins: getPlugins,
    getPluginManifest: getPluginManifest,
    getRevokeList: getRevokeList,
    offlineActivate: offlineActivate,
    heartbeat: heartbeat,
    changePassword: changePassword,
    // 控制台自助
    getTeam: getTeam,
    addTeamMember: addTeamMember,
    updateTeamMember: updateTeamMember,
    removeTeamMember: removeTeamMember,
    getNotifyPrefs: getNotifyPrefs,
    saveNotifyPrefs: saveNotifyPrefs,
    testNotify: testNotify,
    getUserSettings: getUserSettings,
    saveUserSettings: saveUserSettings,
    // 归一化（便于单测 / 复用）
    normalizeSkus: normalizeSkus,
    normalizePlugins: normalizePlugins,
    normalizeRevokeList: normalizeRevokeList,
    normalizeSummary: normalizeSummary,
    pickItems: pickItems
  };
})(typeof window !== 'undefined' ? window : this);
