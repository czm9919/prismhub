/* PrismHub 运营管理后台 - 授权中心 API 客户端（纯原生 JS，无框架、无外部依赖）
 *
 * 契约：所有接口返回 { success: true, data: ... } 或 { success: false, message: "中文错误说明" }。
 * 基址默认 http://127.0.0.1:8080，可用 localStorage 键 prismhub_api 覆盖。
 * 会话键：prismhub_token / prismhub_role / prismhub_username。
 * 鉴权头：Authorization: Bearer <token>；请求体：Content-Type: application/json。
 */
(function (global) {
  'use strict';

  var DEFAULT_BASE = 'http://127.0.0.1:8080';
  var TIMEOUT_MS = 6000;
  var K_API = 'prismhub_api';
  var K_TOKEN = 'prismhub_token';
  var K_ROLE = 'prismhub_role';
  var K_USER = 'prismhub_username';

  /* ---------------- localStorage 安全读写（file:// 或隐私模式下容错） ---------------- */
  function read(key) {
    try { return global.localStorage.getItem(key); } catch (e) { return null; }
  }
  function write(key, val) {
    try {
      if (val === null || val === undefined) global.localStorage.removeItem(key);
      else global.localStorage.setItem(key, val);
    } catch (e) { /* 存储不可用时忽略，退化为内存态 */ }
  }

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
  function normalizeBase(input) {
    var v = String(input == null ? '' : input).trim();
    if (!v) return defaultBase();
    if (!/^https?:\/\//i.test(v)) v = 'http://' + v;
    return v.replace(/\/+$/, '');
  }
  function getApiBase() {
    return normalizeBase(read(K_API) || defaultBase());
  }
  // 保存 API 基址；传空字符串恢复默认值。返回生效后的地址。
  function setApiBase(url) {
    var v = String(url == null ? '' : url).trim();
    if (!v) { write(K_API, null); return getApiBase(); }
    var n = normalizeBase(v);
    if (n === defaultBase()) write(K_API, null); else write(K_API, n);
    return n;
  }

  /* ---------------- 会话（Token / 角色 / 用户名） ---------------- */
  function getToken() { return read(K_TOKEN) || ''; }
  function getRole() { return read(K_ROLE) || ''; }
  function getUsername() { return read(K_USER) || ''; }
  function setSession(token, role, username) {
    write(K_TOKEN, token || null);
    write(K_ROLE, role || null);
    write(K_USER, username || null);
  }
  function clearSession() { write(K_TOKEN, null); write(K_ROLE, null); write(K_USER, null); }
  // 离线演示会话：无 token，仅 role=demo，不发任何网络请求
  function isDemoSession() { return !getToken() && getRole() === 'demo'; }
  function isLoggedIn() { return !!getToken() || isDemoSession(); }

  /* ---------------- 连接模式（live=已连接 / demo=演示模式） ---------------- */
  var mode = isDemoSession() ? 'demo' : 'live';
  function getMode() { return mode; }
  function isDemoMode() { return mode === 'demo'; }
  function setMode(next) {
    next = next === 'demo' ? 'demo' : 'live';
    if (next === mode) return;
    mode = next;
    try {
      global.dispatchEvent(new CustomEvent('prismhub:mode', { detail: { mode: mode } }));
    } catch (e) {
      try { global.dispatchEvent(new Event('prismhub:mode')); } catch (e2) { /* 忽略 */ }
    }
  }

  /* ---------------- 统一错误对象 ---------------- */
  function apiError(message, extra) {
    var err = new Error(message || '请求失败');
    if (extra) {
      for (var k in extra) {
        if (Object.prototype.hasOwnProperty.call(extra, k)) err[k] = extra[k];
      }
    }
    return err;
  }
  // 网络层错误（不可达 / 超时）：可安全回退演示数据
  // 统一响应包元信息（CLOUD-BRIDGE §2.4/§8）：保留 success 契约过渡，同步记录 code/request_id
  var lastMeta = { code: 0, request_id: '' };
  function getLastMeta() { return { code: lastMeta.code, request_id: lastMeta.request_id }; }

  function recordMeta(json, status) {
    if (!json || typeof json !== 'object') { lastMeta = { code: 0, request_id: '' }; return; }
    var code = typeof json.code === 'number' ? json.code : (status >= 200 && status < 300 ? 0 : status * 100 + 1);
    lastMeta = { code: code, request_id: String(json.request_id || '') };
  }

  function isNetworkError(err) {
    return !!err && (err.code === 'NETWORK' || err.code === 'TIMEOUT' || err.status === 0);
  }

  /* ---------------- 通用请求：6 秒超时 + Bearer + 统一错误 ---------------- */
  function apiFetch(path, opts) {
    opts = opts || {};
    var method = String(opts.method || 'GET').toUpperCase();
    var timeout = opts.timeout == null ? TIMEOUT_MS : opts.timeout;
    var auth = opts.auth !== false;
    var url = /^https?:\/\//i.test(path) ? path : (getApiBase() + (path.charAt(0) === '/' ? path : '/' + path));
    var hasBody = opts.body !== undefined && opts.body !== null;
    var headers = {};
    if (hasBody) headers['Content-Type'] = 'application/json';
    var token = getToken();
    if (auth && token) headers['Authorization'] = 'Bearer ' + token;

    var fetchOpts = { method: method, headers: headers, cache: 'no-store' };
    if (hasBody) fetchOpts.body = typeof opts.body === 'string' ? opts.body : JSON.stringify(opts.body);
    var controller = null;
    if (typeof global.AbortController === 'function') {
      controller = new global.AbortController();
      fetchOpts.signal = controller.signal;
    }

    return new Promise(function (resolve, reject) {
      var settled = false;
      var timer = null;
      function finish(fn, arg) {
        if (settled) return;
        settled = true;
        if (timer) clearTimeout(timer);
        fn(arg);
      }
      timer = setTimeout(function () {
        if (controller) { try { controller.abort(); } catch (e) { /* 忽略 */ } }
        setMode('demo');
        finish(reject, apiError('请求超时（' + Math.round(timeout / 1000) + ' 秒未响应）', { code: 'TIMEOUT', status: 0 }));
      }, timeout);

      var pending;
      try {
        pending = global.fetch(url, fetchOpts);
      } catch (e) {
        setMode('demo');
        finish(reject, apiError('无法连接授权中心（' + getApiBase() + '），请确认服务已启动', { code: 'NETWORK', status: 0 }));
        return;
      }
      pending.then(function (res) {
        return res.text().then(function (text) {
          var json = null;
          if (text) { try { json = JSON.parse(text); } catch (e) { json = null; } }
          recordMeta(json, res.status);
          if (!res.ok) {
            var msg = (json && (json.message || json.error)) || ('请求失败（HTTP ' + res.status + '）');
            var bizCode = json && typeof json.code === 'number' ? json.code : 'HTTP';
            finish(reject, apiError(msg, { code: bizCode, status: res.status, requestId: lastMeta.request_id }));
            return;
          }
          if (json && typeof json === 'object' && Object.prototype.hasOwnProperty.call(json, 'success')) {
            if (json.success === false) {
              finish(reject, apiError(json.message || '操作失败', {
                code: typeof json.code === 'number' ? json.code : 'API',
                status: res.status, requestId: lastMeta.request_id
              }));
              return;
            }
            // 签名信封响应（payload+sig）：返回合并了业务字段与信封字段的 data，兼容旧调用方
            finish(resolve, json.data === undefined ? null : json.data);
            return;
          }
          finish(resolve, json !== null ? json : text);
        });
      }).catch(function (err) {
        if (settled) return;                                // 超时定时器已处理
        if (err && err.name === 'AbortError') return;       // 主动取消
        setMode('demo');
        finish(reject, apiError('无法连接授权中心（' + getApiBase() + '），请确认服务已启动并已开启 CORS', { code: 'NETWORK', status: 0 }));
      });
    });
  }

  /* ---------------- 登录 / 退出 / 离线演示 ---------------- */
  function login(username, password) {
    var uname = String(username == null ? '' : username).trim();
    return apiFetch('/api/auth/login', {
      method: 'POST',
      auth: false,
      body: { username: uname, password: String(password == null ? '' : password) }
    }).then(function (data) {
      data = data || {};
      if (!data.token) {
        throw apiError('登录响应缺少 token，请确认授权中心已补齐管理员接口', { code: 'API', status: 0 });
      }
      if (data.role && data.role !== 'admin') {
        throw apiError('该账号角色为 ' + data.role + '，不是管理员，无法进入运营后台', { code: 'ROLE', status: 403 });
      }
      var name = data.username || uname;
      setSession(data.token, data.role || 'admin', name);
      setMode('live');
      return { token: data.token, role: data.role || 'admin', username: name };
    });
  }
  function logout() {
    clearSession();
    setMode('live');
  }
  // 进入离线演示模式：不连接任何后端，只使用内置演示数据
  function startDemo(username) {
    setSession('', 'demo', username || '演示管理员');
    setMode('demo');
  }

  /* ---------------- 查询串 ---------------- */
  function qs(params) {
    var parts = [];
    if (!params) return '';
    for (var k in params) {
      if (!Object.prototype.hasOwnProperty.call(params, k)) continue;
      var v = params[k];
      if (v === undefined || v === null || String(v) === '') continue;
      parts.push(encodeURIComponent(k) + '=' + encodeURIComponent(String(v)));
    }
    return parts.length ? '?' + parts.join('&') : '';
  }

  /* ---------------- 账号自助：修改密码 ---------------- */
  // 修改当前登录账号密码；后端要求新密码至少 8 位且与旧密码不同。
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
        setSession(data.token, data.role || getRole() || 'admin', data.username || getUsername() || '');
      }
      return data;
    });
  }

  /* ---------------- 对外暴露 ---------------- */
  global.PHAPI = {
    DEFAULT_BASE: DEFAULT_BASE,
    TIMEOUT_MS: TIMEOUT_MS,
    // 基址与会话
    getApiBase: getApiBase,
    setApiBase: setApiBase,
    getToken: getToken,
    getRole: getRole,
    getUsername: getUsername,
    setSession: setSession,
    clearSession: clearSession,
    isLoggedIn: isLoggedIn,
    isDemoSession: isDemoSession,
    // 连接模式
    getMode: getMode,
    getLastMeta: getLastMeta,
    isDemoMode: isDemoMode,
    setMode: setMode,
    isNetworkError: isNetworkError,
    // 底层请求与鉴权
    apiFetch: apiFetch,
    login: login,
    logout: logout,
    startDemo: startDemo,
    me: function () { return apiFetch('/api/auth/me'); },
    ping: function () { return apiFetch('/api/health', { auth: false, timeout: 3000 }); },
    // 公开接口
    getPublicKey: function () { return apiFetch('/public-key', { auth: false }); },
    getSkus: function () { return apiFetch('/api/skus', { auth: false }); },
    getPlugins: function (sku) { return apiFetch('/api/plugins/list' + qs({ sku: sku }), { auth: false }); },
    // 管理接口（Bearer admin）
    getStats: function () { return apiFetch('/api/admin/stats'); },
    getLicenses: function (filter) {
      filter = filter || {};
      return apiFetch('/api/licenses' + qs({ sku: filter.sku, status: filter.status, q: filter.q }));
    },
    issueLicense: function (body) {
      body = body || {};
      return apiFetch('/api/license/issue', {
        method: 'POST',
        body: { customer: body.customer, sku: body.sku, machine_id: body.machine_id || '' }
      });
    },
    revokeLicense: function (licId, reason) {
      return apiFetch('/api/license/' + encodeURIComponent(licId) + '/revoke', { method: 'POST', body: { reason: reason || '' } });
    },
    freezeLicense: function (licId) {
      return apiFetch('/api/license/' + encodeURIComponent(licId) + '/freeze', { method: 'POST', body: {} });
    },
    unfreezeLicense: function (licId) {
      return apiFetch('/api/license/' + encodeURIComponent(licId) + '/unfreeze', { method: 'POST', body: {} });
    },
    renewLicense: function (licId, days) {
      return apiFetch('/api/license/' + encodeURIComponent(licId) + '/renew', { method: 'POST', body: { days: Number(days) || 0 } });
    },
    getDevices: function () { return apiFetch('/api/devices'); },
    getOrders: function () { return apiFetch('/api/orders'); },
    getAudit: function () { return apiFetch('/api/audit'); },
    getAccounts: function () { return apiFetch('/api/admin/accounts'); },
    // 账号开通/禁用/恢复：关闭自助注册（PRISMHUB_REGISTER_OPEN=0）后，建号只能走这里。
    createAccount: function (body) {
      body = body || {};
      return apiFetch('/api/admin/accounts', {
        method: 'POST',
        body: {
          username: String(body.username == null ? '' : body.username).trim(),
          password: String(body.password == null ? '' : body.password),
          role: body.role || 'customer'
        }
      });
    },
    disableAccount: function (id) {
      return apiFetch('/api/admin/accounts/' + encodeURIComponent(id) + '/disable', { method: 'POST', body: {} });
    },
    enableAccount: function (id) {
      return apiFetch('/api/admin/accounts/' + encodeURIComponent(id) + '/enable', { method: 'POST', body: {} });
    },
    // 插件分发：真实签名包发布、版本列表与下架
    getPluginReleases: function () { return apiFetch('/api/admin/plugins'); },
    publishPlugin: function (body) {
      return apiFetch('/api/admin/plugins/publish', { method: 'POST', body: body, timeout: 60000 });
    },
    revokePlugin: function (name, version, reason) {
      return apiFetch('/api/admin/plugins/' + encodeURIComponent(name) + '/' + encodeURIComponent(version) + '/revoke', {
        method: 'POST', body: { reason: reason || '' }
      });
    },
    changePassword: changePassword,
    // 系统设置（真实持久化）
    getSystemSettings: function () { return apiFetch('/api/admin/settings'); },
    saveSystemSettings: function (settings) {
      return apiFetch('/api/admin/settings', { method: 'PUT', body: settings || {} });
    }
  };
})(window);
