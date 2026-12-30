/* PrismHub 运营管理后台 - 纯前端演示骨架（hash 路由 + mock 数据） */
(function () {
  'use strict';

  /* ---------------- Mock 数据 ---------------- */
  var MOCK = {
    stats: [
      { label: '今日签发', value: '38', sub: '较昨日 <span class="up">+6</span>', icon: 'license', tone: '' },
      { label: '活跃 License', value: '1,284', sub: '有效 1,196 · 宽限 88', icon: 'pulse', tone: 'green' },
      { label: '到期预警', value: '23', sub: '未来 7 天内到期 <span class="down">需关注</span>', icon: 'bell', tone: 'amber' },
      { label: '今日订单数', value: '—', sub: '订单笔数', icon: 'order', tone: 'cyan' }
    ],
    licenses: [
      { id: 'LIC-2026-0A31', customer: '星澜科技', sku: 'Pro 年度版', nodes: 10, expire: '2027-12-20', status: 'active' },
      { id: 'LIC-2026-0B17', customer: '云图智能', sku: 'Team 专业版', nodes: 30, expire: '2027-06-15', status: 'active' },
      { id: 'LIC-2026-0C08', customer: '蓝鲸数据', sku: '基础版', nodes: 3, expire: '2026-12-28', status: 'grace' },
      { id: 'LIC-2026-0D55', customer: '远见实验室', sku: '企业版', nodes: 100, expire: '2028-03-10', status: 'active' },
      { id: 'LIC-2026-0E90', customer: '木星网络', sku: '试用版', nodes: 1, expire: '2026-12-25', status: 'expired' },
      { id: 'LIC-2025-1F42', customer: '智行传媒', sku: 'Pro 年度版', nodes: 10, expire: '2026-11-30', status: 'revoked' }
    ],
    skus: [
      { code: 'sku-pro-year', name: 'Pro 年度版', nodes: 10, plugins: '缓存 · 审计', price: '699', period: '12 个月' },
      { code: 'sku-team-pro', name: 'Team 专业版', nodes: 30, plugins: '缓存 · 审计 · 流量整形', price: '1,899', period: '12 个月' },
      { code: 'sku-basic', name: '基础版', nodes: 3, plugins: '缓存', price: '99', period: '12 个月' },
      { code: 'sku-enterprise', name: '企业版', nodes: 100, plugins: '全部插件', price: '4,999', period: '24 个月' },
      { code: 'sku-trial', name: '试用版', nodes: 1, plugins: '—', price: '0', period: '1 个月' }
    ],
    orders: [
      { id: 'PO-20261220-0183', customer: '星澜科技', item: 'Pro 年度版', amount: '¥699.00', pay: '支付宝', date: '2026-12-20', status: '已支付', cls: 'ok' },
      { id: 'PO-20261218-0161', customer: '云图智能', item: '节点扩容包（+10）', amount: '¥299.00', pay: '微信支付', date: '2026-12-18', status: '已支付', cls: 'ok' },
      { id: 'PO-20261215-0142', customer: '蓝鲸数据', item: 'Team 专业版', amount: '¥1,899.00', pay: '对公转账', date: '2026-12-15', status: '待支付', cls: 'warn' },
      { id: 'PO-20261202-0110', customer: '远见实验室', item: '企业版', amount: '¥4,999.00', pay: '对公转账', date: '2026-12-02', status: '已支付', cls: 'ok' },
      { id: 'PO-20261128-0096', customer: '木星网络', item: '基础版', amount: '¥99.00', pay: '微信支付', date: '2026-11-28', status: '已退款', cls: 'off' },
      { id: 'PO-20261120-0077', customer: '智行传媒', item: 'Pro 年度版', amount: '¥699.00', pay: '支付宝', date: '2026-11-20', status: '已支付', cls: 'ok' }
    ],
    devices: [
      { mid: 'MCH-8F3A-2C19-7B4E', lic: 'LIC-2026-0A31', time: '2026-12-20 09:42', ip: '116.62.18.204', region: '上海', status: '在线' },
      { mid: 'MCH-3D71-9A08-4E22', lic: 'LIC-2026-0A31', time: '2026-12-20 10:05', ip: '106.14.72.33', region: '北京', status: '在线' },
      { mid: 'MCH-6B02-5F44-1C89', lic: 'LIC-2026-0B17', time: '2026-12-18 14:31', ip: '120.79.55.17', region: '杭州', status: '在线' },
      { mid: 'MCH-0E55-7C13-8A46', lic: 'LIC-2026-0B17', time: '2026-12-17 08:12', ip: '47.98.23.160', region: '深圳', status: '离线' },
      { mid: 'MCH-9A27-4D60-2B73', lic: 'LIC-2026-0D55', time: '2026-12-02 16:48', ip: '101.37.88.41', region: '中国香港', status: '在线' },
      { mid: 'MCH-1C48-8E35-6F10', lic: 'LIC-2025-1F42', time: '2026-11-21 11:20', ip: '123.56.9.78', region: '广州', status: '已解绑' }
    ],
    plugins: [
      { name: '智能缓存', icon: '缓', version: 'v2.3.1', sku: 'Pro / Team / 企业', sign: '已签名', size: '1.8 MB', gray: false },
      { name: '请求审计', icon: '审', version: 'v1.8.0', sku: '全 SKU', sign: '已签名', size: '2.4 MB', gray: false },
      { name: '流量整形', icon: '流', version: 'v1.2.4', sku: 'Team / 企业', sign: '已签名', size: '960 KB', gray: true },
      { name: '成本看板', icon: '本', version: 'v1.5.2', sku: '企业版', sign: '未签名', size: '3.1 MB', gray: false },
      { name: '密钥轮换助手', icon: '钥', version: 'v1.0.3', sku: '全 SKU', sign: '已签名', size: '640 KB', gray: false },
      { name: '多模型 Fallback', icon: '备', version: 'v0.9.7', sku: 'Pro / 企业', sign: '签名失效', size: '1.2 MB', gray: false }
    ],
    revocations: [
      { id: 'LIC-2025-1F42', customer: '智行传媒', reason: '客户主动申请退款', by: '苏晓', time: '2026-11-30 15:22', scope: '整证撤销' },
      { id: 'LIC-2025-0C19', customer: '木星网络', reason: '密钥疑似泄露，安全处置', by: '林哲', time: '2026-11-12 09:08', scope: '整证撤销' },
      { id: 'LIC-2025-0887', customer: '远见实验室', reason: '设备异常批量激活，风控触发', by: '系统自动', time: '2026-10-28 21:47', scope: '设备级撤销' },
      { id: 'LIC-2025-0640', customer: '蓝鲸数据', reason: '试用期满未续费', by: '苏晓', time: '2026-10-03 10:15', scope: '整证撤销' }
    ],
    audit: [
      { time: '2026-12-21 10:24', op: '林哲', action: '签发 License', obj: 'LIC-2026-0F12', ip: '116.62.18.204', dot: 'ok' },
      { time: '2026-12-21 09:58', op: '苏晓', action: '冻结 License', obj: 'LIC-2026-0E90', ip: '120.79.55.17', dot: 'warn' },
      { time: '2026-12-21 09:31', op: '系统自动', action: '到期预警通知', obj: 'LIC-2026-0C08', ip: '127.0.0.1', dot: 'cyan' },
      { time: '2026-12-20 22:14', op: '林哲', action: '灰度发布插件', obj: '流量整形 v1.2.4', ip: '116.62.18.204', dot: '' },
      { time: '2026-12-20 18:03', op: '陈思远', action: '解绑设备', obj: 'MCH-1C48-8E35-6F10', ip: '106.14.72.33', dot: '' },
      { time: '2026-12-20 15:47', op: '苏晓', action: '调整 SKU 价格', obj: 'sku-team-pro', ip: '120.79.55.17', dot: 'warn' },
      { time: '2026-12-20 11:26', op: '林哲', action: '轮换签名密钥', obj: 'kid-ph-2026-09-a1', ip: '116.62.18.204', dot: 'danger' }
    ],
    accounts: [
      { id: 'acc-demo-admin', username: 'admin', role: 'admin', status: 'active', created_at: 1797000000 },
      { id: 'acc-demo-001', username: '星澜科技', role: 'customer', status: 'active', created_at: 1797200000 },
      { id: 'acc-demo-002', username: '云图智能', role: 'customer', status: 'active', created_at: 1797400000 },
      { id: 'acc-demo-003', username: '木星网络', role: 'customer', status: 'disabled', created_at: 1797600000 }
    ],
    systemSettings: {},
    publicKey: 'MFwwDQYJKoZIhvcNAQEBBQADSwAwSAJBAK7mQ2xF4tP9sN1vYhR8dU3cL6jW0aZ\n' +
      'B5eKpTgXnM2rS7yHqF4dC9vL1uJ8wE3oN6aRtYsQ0mP5bK2xH7fUcDw1vZo=\n' +
      '----- PrismHub License Public Key / DEMO -----'
  };

  /* 状态映射 */
  var STATUS = {
    active: { text: '有效', cls: 'active' },
    grace: { text: '宽限期', cls: 'grace' },
    expired: { text: '已过期', cls: 'expired' },
    revoked: { text: '已撤销', cls: 'revoked' },
    frozen: { text: '已冻结', cls: 'off' }
  };
  function statusBadge(key) {
    var s = STATUS[key] || STATUS.expired;
    return '<span class="badge ' + s.cls + '"><span class="dot"></span>' + s.text + '</span>';
  }

  /* ---------------- 图标 ---------------- */
  var ICONS = {
    license: '<rect x="4" y="4" width="16" height="16" rx="2"/><path d="M8 9h8M8 13h5"/>',
    pulse: '<path d="M3 12h4l3-7 4 14 3-7h4"/>',
    bell: '<path d="M18 8a6 6 0 0 0-12 0c0 7-3 7-3 9h18c0-2-3-2-3-9"/><path d="M10 21h4"/>',
    order: '<path d="M5 4h14v16l-3-2-4 2-4-2-3 2z"/><path d="M9 9h6M9 13h4"/>',
    plus: '<path d="M12 5v14M5 12h14"/>',
    upload: '<path d="M12 16V4M7 9l5-5 5 5"/><path d="M4 16v3h16v-3"/>',
    download: '<path d="M12 4v12M7 11l5 5 5-5"/><path d="M4 20h16"/>',
    refresh: '<path d="M20 11a8 8 0 1 0-2 6M20 5v6h-6"/>',
    search: '<circle cx="11" cy="11" r="7"/><path d="M20 20l-3.5-3.5"/>',
    empty: '<rect x="3" y="5" width="18" height="14" rx="2"/><path d="M3 10h18M8 15h8"/>'
  };
  function icon(name) { return '<svg viewBox="0 0 24 24" aria-hidden="true">' + (ICONS[name] || ICONS.license) + '</svg>'; }

  /* ---------------- 路由表 ---------------- */
  var ROUTES = [
    { id: 'dashboard', title: '仪表盘', render: viewDashboard },
    { id: 'licenses', title: 'License 管理', render: viewLicenses },
    { id: 'skus', title: 'SKU 与定价', render: viewSkus },
    { id: 'orders', title: '订单与支付', render: viewOrders },
    { id: 'devices', title: '激活设备', render: viewDevices },
    { id: 'plugins', title: '插件包管理', render: viewPlugins },
    { id: 'revocations', title: '撤销列表', render: viewRevocations },
    { id: 'accounts', title: '账号管理', render: viewAccounts },
    { id: 'audit', title: '审计日志', render: viewAudit },
    { id: 'settings', title: '系统设置', render: viewSettings }
  ];

  function esc(s) { return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;'); }
  function head(title, desc, actions) {
    return '<div class="view-head"><div><h2>' + title + '</h2><p>' + desc + '</p></div>' +
      (actions ? '<div class="view-actions">' + actions + '</div>' : '') + '</div>';
  }
  function badge(text, cls) { return '<span class="badge ' + (cls || '') + '"><span class="dot"></span>' + text + '</span>'; }
  function signBadge(s) {
    if (s === '已签名') return badge(s, 'ok');
    if (s === '签名失效') return badge(s, 'danger');
    return badge(s, 'warn');
  }
  function emptyState(text) {
    return '<div class="empty-state"><div class="ic">' + icon('empty') + '</div>' +
      '<h3>暂无数据</h3><p>' + esc(text) + '</p></div>';
  }

  /* ---------------- 视图模板 ---------------- */

  // 1. 仪表盘
  function viewDashboard() {
    var stats = MOCK.stats.map(function (s) {
      return '<div class="stat-card ' + s.tone + '"><div class="stat-icon">' + icon(s.icon) + '</div>' +
        '<div class="stat-label">' + s.label + '</div><div class="stat-value">' + s.value + '</div>' +
        '<div class="stat-sub">' + s.sub + '</div></div>';
    }).join('');
    var tl = MOCK.audit.slice(0, 5).map(function (a) {
      return '<div class="tl-item"><div class="tl-rail"><span class="tl-dot ' + (a.dot || '') + '"></span></div>' +
        '<div class="tl-main"><div class="tl-line"><span class="tl-action">' + esc(a.action) + '</span>' +
        '<span class="tl-time">' + esc(a.time) + '</span></div>' +
        '<div class="tl-meta"><span class="op">' + esc(a.op) + '</span><span class="sep">→</span>' +
        '<span class="tl-obj">' + esc(a.obj) + '</span><span class="sep">·</span>IP ' + esc(a.ip) + '</div></div></div>';
    }).join('');
    var sys = [
      { name: '授权中心', val: liveAdmin ? (liveAdminPartial ? '部分数据不可用' : '已连接') : '演示数据', c: liveAdmin ? (liveAdminPartial ? 'warn' : 'ok') : '' },
      { name: '网关服务', val: '未接入监控', c: '' }, { name: '签名服务', val: '未单独监控', c: '' },
      { name: '支付回调', val: '无实时指标', c: '' }, { name: '今日请求', val: '无数据', c: '' }, { name: '成功率', val: '无数据', c: '' }
    ].map(function (x) {
      return '<div class="status-item"><span class="dot ' + (x.c === 'ok' ? 'ok' : x.c === 'warn' ? 'warn' : '') +
        '" style="background:' + (x.c === 'ok' ? 'var(--green)' : x.c === 'warn' ? 'var(--amber)' : 'var(--cyan)') + '"></span>' +
        '<span class="name">' + x.name + '</span><span class="val">' + x.val + '</span></div>';
    }).join('');
    return head('仪表盘', liveAdmin ? (liveAdminPartial ? '运营概览 · 部分数据不可用，请检查连接后刷新' : '运营概览 · 已连接授权中心（实时统计与审计）') : '运营概览 · 数据为演示用模拟数据',
      '<button class="btn btn-ghost" data-toast="演示环境，操作已记录">' + icon('download') + '导出日报</button>' +
      '<button class="btn btn-primary" data-modal="issue">' + icon('plus') + '快速签发</button>') +
      '<div class="stat-grid">' + stats + '</div>' +
      '<div class="grid grid-2" style="margin-top:18px">' +
        '<div class="panel"><div class="panel-head"><h3 class="panel-title">最近审计</h3>' +
          '<button class="btn btn-sm btn-link" data-route-go="audit">查看全部 →</button></div>' +
          '<div class="panel-body">' + (liveAdmin && liveAdminState.audit === null ? liveAdminNotice('audit', '审计日志') :
            (MOCK.audit.length ? '<div class="timeline">' + tl + '</div>' : (liveAdminState.audit === 'empty' ? emptyState('当前没有审计记录') : '<div class="timeline">' + tl + '</div>'))) + '</div></div>' +
        '<div class="panel"><div class="panel-head"><h3 class="panel-title">系统运行状态</h3><span class="badge ' + (liveAdminPartial ? 'warn' : (liveAdmin ? 'ok' : '')) + '">' + (liveAdminPartial ? '部分数据不可用' : (liveAdmin ? '授权中心已连接' : '演示数据')) + '</span></div>' +
          '<div class="panel-body"><div class="status-row" style="display:grid;grid-template-columns:1fr 1fr;gap:12px">' + sys + '</div>' +
          '<p class="panel-desc" style="margin-top:18px">授权中心健康仅表示该服务可应答；网关运行状态、请求量、成功率和路由可用性需接入网关监控后确认。</p></div></div>' +
      '</div>';
  }

  // 2. License 管理
  var licFilter = { sku: '', status: '', q: '' };
  function viewLicenses() {
    var skuOpts = ['', 'Pro 年度版', 'Team 专业版', '基础版', '企业版', '试用版'].map(function (s) {
      return '<option value="' + s + '" ' + (licFilter.sku === s ? 'selected' : '') + '>' + (s || '全部 SKU') + '</option>';
    }).join('');
    var statusOpts = [['', '全部状态'], ['active', '有效'], ['grace', '宽限期'], ['expired', '已过期'], ['revoked', '已撤销'], ['frozen', '已冻结']].map(function (p) {
      return '<option value="' + p[0] + '" ' + (licFilter.status === p[0] ? 'selected' : '') + '>' + p[1] + '</option>';
    }).join('');
    var q = licFilter.q.toLowerCase();
    var list = MOCK.licenses.filter(function (l) {
      if (licFilter.sku && l.sku !== licFilter.sku) return false;
      if (licFilter.status && l.status !== licFilter.status) return false;
      if (q && (l.id + l.customer + l.sku).toLowerCase().indexOf(q) < 0) return false;
      return true;
    });
    var rows = list.length ? list.map(function (l, i) {
      var idx = MOCK.licenses.indexOf(l);
      var frozen = l.status === 'frozen';
      var actions = '<button class="btn btn-sm ' + (frozen ? 'btn-ghost' : 'btn-warn') + '" data-lic-freeze="' + idx + '">' + (frozen ? '解冻' : '冻结') + '</button>' +
        '<button class="btn btn-sm btn-ghost" data-lic-renew="' + idx + '">续期</button>' +
        '<button class="btn btn-sm btn-danger" data-lic-revoke="' + idx + '">撤销</button>';
      return '<tr><td><input type="checkbox" class="chk" data-lic-check="' + idx + '"></td>' +
        '<td class="mono">' + esc(l.id) + '</td><td>' + esc(l.customer) + '</td><td>' + esc(l.sku) + '</td>' +
        '<td class="num">' + l.nodes + ' 个</td><td class="mono">' + esc(l.expire) + '</td>' +
        '<td>' + statusBadge(l.status) + '</td><td><div class="row-actions">' + actions + '</div></td></tr>';
    }).join('') : '';
    var tbody = list.length ? rows : '<tr><td colspan="8">' + (liveAdmin && liveAdminState.licenses === null ? 'License 加载失败或响应格式异常' : emptyState('调整筛选条件，或签发一张新的 License')) + '</td></tr>';
    return head('License 管理', '签发、冻结、撤销与续期授权凭证',
      '<button class="btn btn-ghost" data-toast="演示环境，操作已记录">' + icon('download') + '导出</button>' +
      '<button class="btn btn-primary" data-modal="issue">' + icon('plus') + '签发 License</button>') +
      liveAdminNotice('licenses', 'License') +
      '<div class="filter-bar">' +
        '<div class="fld"><label>SKU</label><select data-filter="sku">' + skuOpts + '</select></div>' +
        '<div class="fld"><label>状态</label><select data-filter="status">' + statusOpts + '</select></div>' +
        '<div class="fld"><label>搜索</label><input class="search" type="text" data-filter="q" placeholder="lic_id / 客户 / SKU" value="' + esc(licFilter.q) + '"></div>' +
        '<div class="spacer"></div><span class="count">共 ' + list.length + ' 条</span>' +
      '</div>' +
      '<div id="batchSlot"></div>' +
      '<div class="panel"><div class="table-wrap"><table class="data-table"><thead><tr>' +
        '<th style="width:36px"><input type="checkbox" class="chk" id="licCheckAll"></th>' +
        '<th>lic_id</th><th>客户</th><th>SKU</th><th>节点数</th><th>到期</th><th>状态</th><th>操作</th>' +
        '</tr></thead><tbody>' + tbody + '</tbody></table></div></div>';
  }

  // 3. SKU 与定价
  function viewSkus() {
    var rows = MOCK.skus.map(function (s, i) {
      return '<tr><td class="mono">' + esc(s.code) + '</td><td>' + esc(s.name) + '</td>' +
        '<td class="num">' + s.nodes + ' 个</td><td>' + esc(s.plugins) + '</td>' +
        '<td class="num" style="color:var(--amber);font-weight:600">¥' + esc(s.price) + '</td>' +
        '<td>' + esc(s.period) + '</td>' +
        '<td><button class="btn btn-sm btn-ghost" data-sku-edit="' + i + '">编辑价格</button></td></tr>';
    }).join('');
    return head('SKU 与定价', '管理套餐规格、节点配额与售卖价格',
      '<button class="btn btn-ghost" data-toast="演示环境，操作已记录">' + icon('refresh') + '同步价格</button>' +
      '<button class="btn btn-primary" data-modal="sku-new">' + icon('plus') + '新建 SKU</button>') +
      liveAdminNotice('skus', 'SKU') +
      '<div class="panel"><div class="panel-head"><h3 class="panel-title">SKU 列表</h3><span class="badge">共 ' + MOCK.skus.length + ' 个</span></div>' +
      '<div class="table-wrap"><table class="data-table"><thead><tr><th>SKU 编码</th><th>名称</th><th>节点数</th><th>插件包</th><th>价格</th><th>期限</th><th>操作</th></tr></thead>' +
      '<tbody>' + (rows || '<tr><td colspan="7">' + (liveAdmin && liveAdminState.skus === null ? 'SKU 加载失败或响应格式异常' : '暂无 SKU') + '</td></tr>') + '</tbody></table></div></div>';
  }

  // 4. 订单与支付
  function viewOrders() {
    var rows = MOCK.orders.map(function (o) {
      return '<tr><td class="mono">' + esc(o.id) + '</td><td>' + esc(o.customer) + '</td><td>' + esc(o.item) + '</td>' +
        '<td class="num">' + esc(o.amount) + '</td><td>' + esc(o.pay) + '</td><td class="mono">' + esc(o.date) + '</td>' +
        '<td>' + badge(o.status, o.cls) + '</td>' +
        '<td><button class="btn btn-sm btn-link" data-toast="演示环境，操作已记录">查看详情</button></td></tr>';
    }).join('');
    return head('订单与支付', '订单流水、支付方式与支付状态',
      '<button class="btn btn-ghost" data-toast="演示环境，操作已记录">' + icon('download') + '导出对账单</button>') +
      liveAdminNotice('orders', '订单') +
      '<div class="filter-bar"><div class="fld"><label>支付状态</label><select data-toast-change="订单状态筛选">' +
        '<option>全部状态</option><option>已支付</option><option>待支付</option><option>已退款</option></select></div>' +
        '<div class="spacer"></div><span class="count">共 ' + MOCK.orders.length + ' 笔</span></div>' +
      '<div class="panel"><div class="table-wrap"><table class="data-table"><thead><tr>' +
        '<th>订单号</th><th>客户</th><th>商品</th><th>金额</th><th>支付方式</th><th>日期</th><th>支付状态</th><th>操作</th>' +
        '</tr></thead><tbody>' + (rows || '<tr><td colspan="8">' + (liveAdmin && liveAdminState.orders === null ? '订单加载失败或响应格式异常' : '暂无订单记录') + '</td></tr>') + '</tbody></table></div></div>';
  }

  // 5. 激活设备
  function viewDevices() {
    var rows = MOCK.devices.map(function (d, i) {
      var st = d.status === '在线' ? 'ok' : d.status === '离线' ? 'off' : 'revoked';
      var unb = d.status === '已解绑' ? '<button class="btn btn-sm btn-ghost" disabled>已解绑</button>' :
        '<button class="btn btn-sm btn-danger" data-dev-unbind="' + i + '">解绑</button>';
      return '<tr><td class="mono">' + esc(d.mid) + '</td><td class="mono">' + esc(d.lic) + '</td>' +
        '<td class="mono">' + esc(d.time) + '</td><td class="mono">' + esc(d.ip) + '</td><td>' + esc(d.region) + '</td>' +
        '<td>' + badge(d.status, st) + '</td><td><div class="row-actions">' + unb + '</div></td></tr>';
    }).join('');
    return head('激活设备', '已激活机器码、关联 License 与在线状态',
      '<button class="btn btn-ghost" data-toast="演示环境，操作已记录">' + icon('download') + '导出设备清单</button>') +
      liveAdminNotice('devices', '设备') +
      '<div class="panel"><div class="panel-head"><h3 class="panel-title">设备列表</h3><span class="badge">共 ' + MOCK.devices.length + ' 台</span></div>' +
      '<div class="table-wrap"><table class="data-table"><thead><tr><th>machine_id</th><th>License</th><th>激活时间</th><th>IP</th><th>地区</th><th>状态</th><th>操作</th></tr></thead>' +
      '<tbody>' + (rows || '<tr><td colspan="7">' + (liveAdmin && liveAdminState.devices === null ? '设备加载失败或响应格式异常' : '暂无设备记录') + '</td></tr>') + '</tbody></table></div></div>';
  }

  // 6. 插件包管理：已连接授权中心时展示真实发行包，演示模式沿用 MOCK
  function viewPlugins() {
    if (liveAdmin) {
      var cards = (livePlugins || []).map(function (p) {
        var ro = p.rollout || {};
        var gray = ro.mode === 'tag' ? '标签灰度 ' + (ro.match_tags || []).join('/') :
          ro.mode === 'percent' ? '比例灰度 ' + ro.percent + '%' : (p.stable ? '稳定版' : '候选版');
        var size = p.size ? (p.size >= 1048576 ? (p.size / 1048576).toFixed(1) + ' MB' : Math.round(p.size / 1024) + ' KB') : '—';
        return '<div class="pkg-card"><div class="card-top"><div style="display:flex;gap:12px;align-items:center">' +
          '<div class="plugin-icon">🧩</div><div><div class="card-name">' + esc(p.display_name || p.name) + '</div>' +
          '<div class="card-id">' + esc(p.name) + ' · ' + esc(p.version) + '</div></div></div>' +
          badge(p.revoked ? '已下架' : '已签名', p.revoked ? 'danger' : 'ok') + '</div>' +
          '<div class="card-meta"><div class="row"><span class="k">适用 SKU</span><span class="v">' + esc(p.required_sku || '免费') + '</span></div>' +
          '<div class="row"><span class="k">文件大小</span><span class="v">' + esc(size) + '</span></div>' +
          '<div class="row"><span class="k">发布策略</span><span class="v">' + esc(gray) + '</span></div>' +
          '<div class="row"><span class="k">SHA256</span><span class="v mono">' + esc((p.sha256 || '').slice(0, 16)) + '…</span></div></div>' +
          '<div class="card-actions">' +
          '<button class="btn btn-sm btn-ghost" data-pkg-revoke="' + esc(p.name) + '|' + esc(p.version) + '" ' + (p.revoked ? 'disabled' : '') + '>' + (p.revoked ? '已下架' : '下架版本') + '</button>' +
          '<button class="btn btn-sm btn-ghost" data-toast="签名清单：' + esc(p.kid || 'k1') + '">签名信息</button>' +
          '</div></div>';
      }).join('');
      return head('插件包管理', '授权中心签名分发 · Ed25519 验签 · 灰度与回滚（实时）',
        '<button class="btn btn-primary" data-modal="pkg-upload">' + icon('upload') + '发布插件包</button>') +
        liveAdminNotice('plugins', '插件发行包') + (cards ? '<div class="grid grid-3">' + cards + '</div>' : emptyState('当前没有已发布的插件发行包'));
    }
    var cards = MOCK.plugins.map(function (p, i) {
      var signCls = p.sign === '已签名' ? 'ok' : p.sign === '签名失效' ? 'danger' : 'warn';
      return '<div class="pkg-card"><div class="card-top"><div style="display:flex;gap:12px;align-items:center">' +
        '<div class="plugin-icon">' + esc(p.icon) + '</div><div><div class="card-name">' + esc(p.name) + '</div>' +
        '<div class="card-id">' + esc(p.version) + ' · ' + esc(p.sku) + '</div></div></div>' + badge(p.sign, signCls) + '</div>' +
        '<div class="card-meta"><div class="row"><span class="k">适用 SKU</span><span class="v">' + esc(p.sku) + '</span></div>' +
        '<div class="row"><span class="k">文件大小</span><span class="v">' + esc(p.size) + '</span></div>' +
        '<div class="row"><span class="k">灰度发布</span><span class="v">' + (p.gray ? '灰度中 10%' : '未启用') + '</span></div></div>' +
        '<div class="card-actions">' +
          '<button class="btn btn-sm ' + (p.gray ? 'btn-warn' : 'btn-ghost') + '" data-pkg-gray="' + i + '">' + (p.gray ? '扩大灰度' : '灰度发布') + '</button>' +
          '<button class="btn btn-sm btn-ghost" data-toast="演示环境，操作已记录">版本记录</button>' +
        '</div></div>';
    }).join('');
    return head('插件包管理', '上传、签名校验、版本管理与灰度发布',
      '<button class="btn btn-primary" data-modal="pkg-upload">' + icon('upload') + '上传插件包</button>') +
      '<div class="grid grid-3">' + cards + '</div>';
  }

  // 7. 撤销列表
  function viewRevocations() {
    var rows = MOCK.revocations.map(function (r) {
      return '<tr><td class="mono">' + esc(r.id) + '</td><td>' + esc(r.customer) + '</td>' +
        '<td>' + esc(r.reason) + '</td><td>' + badge(r.scope, 'off') + '</td>' +
        '<td>' + esc(r.by) + '</td><td class="mono">' + esc(r.time) + '</td></tr>';
    }).join('');
    return head('撤销列表', '已撤销授权的记录与原因追溯',
      '<button class="btn btn-ghost" data-toast="演示环境，操作已记录">' + icon('download') + '导出记录</button>') +
      liveAdminNotice('licenses', 'License') +
      '<div class="panel"><div class="table-wrap"><table class="data-table"><thead><tr>' +
        '<th>lic_id</th><th>客户</th><th>撤销原因</th><th>范围</th><th>操作人</th><th>时间</th>' +
        '</tr></thead><tbody>' + (rows || '<tr><td colspan="6">' + (liveAdmin && liveAdminState.licenses === null ? 'License 加载失败或响应格式异常' : '暂无撤销记录') + '</td></tr>') + '</tbody></table></div></div>';
  }

  // 8. 审计日志
  function viewAudit() {
    var rows = MOCK.audit.map(function (a) {
      return '<div class="tl-item"><div class="tl-rail"><span class="tl-dot ' + (a.dot || '') + '"></span></div>' +
        '<div class="tl-main"><div class="tl-line"><span class="tl-action">' + esc(a.action) + '</span>' +
        '<span class="tl-time">' + esc(a.time) + '</span></div>' +
        '<div class="tl-meta"><span class="op">' + esc(a.op) + '</span><span class="sep">→</span>' +
        '<span class="tl-obj">' + esc(a.obj) + '</span><span class="sep">·</span>IP ' + esc(a.ip) + '</div></div></div>';
    }).join('');
    return head('审计日志', '运营操作留痕 · 时间 / 操作人 / 动作 / 对象 / IP',
      '<button class="btn btn-ghost" data-toast="演示环境，操作已记录">' + icon('download') + '导出日志</button>' +
      '<button class="btn btn-primary" data-toast="演示环境，操作已记录">' + icon('refresh') + '刷新</button>') +
      '<div class="filter-bar"><div class="fld"><label>操作类型</label><select data-toast-change="审计筛选">' +
        '<option>全部操作</option><option>签发 License</option><option>冻结 License</option><option>撤销 License</option><option>调整价格</option></select></div>' +
        '<div class="fld"><label>操作人</label><select data-toast-change="操作人筛选"><option>全部人员</option><option>林哲</option><option>苏晓</option><option>系统自动</option></select></div>' +
        '<div class="spacer"></div><span class="count">' + MOCK.audit.length + ' 条记录</span></div>' +
      liveAdminNotice('audit', '审计日志') +
      '<div class="panel"><div class="panel-body">' + (liveAdmin && liveAdminState.audit === null ? '' : '<div class="timeline">' + (rows || emptyState('当前没有审计记录')) + '</div>') + '</div></div>';
  }

  // 9. 账号管理：开通 / 禁用 / 恢复
  // 为什么需要这一页：PRISMHUB_REGISTER_OPEN=0 关掉自助注册后，如果后台不能建号，
  // 运营者就再也开不出客户账号（原来只有 seedAdmin 与公开注册两条写入路径）。
  function accountTime(ts) {
    if (!ts) return '—';
    return new Date(ts * 1000).toLocaleString('zh-CN');
  }
  function viewAccounts() {
    var list = MOCK.accounts || [];
    // 当前登录账号不允许在这里禁用（后端同样拒绝），UI 预先换成不可点标记，
    // 避免用户点下去才收到 400「不能禁用当前登录账号」。
    var me = (API && API.getUsername) ? API.getUsername() : '';
    var rows = list.map(function (a, i) {
      var isAdmin = a.role === 'admin';
      var disabled = a.status === 'disabled';
      var isSelf = !!me && a.username === me && !API.isDemoSession();
      var act;
      if (isSelf) {
        act = '<span class="count" title="不能禁用当前登录账号">当前账号</span>';
      } else if (disabled) {
        act = '<button class="btn btn-sm btn-ghost" data-acc-enable="' + i + '">恢复</button>';
      } else {
        act = '<button class="btn btn-sm btn-danger" data-acc-disable="' + i + '">禁用</button>';
      }
      return '<tr><td class="mono">' + esc(a.username) + '</td>' +
        '<td>' + badge(isAdmin ? '运营管理员' : '客户', isAdmin ? 'info' : '') + '</td>' +
        '<td>' + badge(disabled ? '已禁用' : '正常', disabled ? 'off' : 'ok') + '</td>' +
        '<td class="mono">' + esc(accountTime(a.created_at)) + '</td>' +
        '<td><div class="row-actions">' + act + '</div></td></tr>';
    }).join('');
    var adminCount = list.filter(function (a) { return a.role === 'admin'; }).length;
    var disabledCount = list.filter(function (a) { return a.status === 'disabled'; }).length;
    return head('账号管理', '客户与运营账号的开通、禁用与恢复 · 关闭自助注册后此处是唯一的开通入口',
      '<button class="btn btn-ghost" data-acc-reload>' + icon('refresh') + '刷新</button>' +
      '<button class="btn btn-primary" data-modal="account-new">' + icon('plus') + '新建账号</button>') +
      liveAdminNotice('accounts', '账号') +
      '<div class="filter-bar"><span class="count">共 ' + list.length + ' 个账号 · 管理员 ' +
        adminCount + ' · 已禁用 ' + disabledCount + '</span><div class="spacer"></div>' +
        '<span class="count">限流与上限只约束公开注册，不影响管理员建号</span></div>' +
      '<div class="panel"><div class="table-wrap"><table class="data-table"><thead><tr>' +
        '<th>用户名</th><th>角色</th><th>状态</th><th>创建时间</th><th>操作</th>' +
        '</tr></thead><tbody>' +
        (rows || '<tr><td colspan="5">' + (liveAdmin && liveAdminState.accounts === null
          ? '账号加载失败或响应格式异常，请检查连接后刷新'
          : emptyState('还没有账号，点击右上角「新建账号」开通第一个客户账号')) + '</td></tr>') +
      '</tbody></table></div></div>' +
      '<p class="panel-desc" style="margin-top:14px">禁用会立刻让该账号已签发的会话失效，恢复后需重新登录。' +
        '为保证仍有可用的运营入口，系统禁止禁用当前登录账号。</p>';
  }

  // 10. 系统设置
  function viewSettings() {
    var st = MOCK.systemSettings || {};
    var checked = function (k, dft) {
      if (st[k] === undefined || st[k] === '') return dft ? 'checked' : '';
      return st[k] === 'true' ? 'checked' : '';
    };
    var payRows = [
      { key: 'pay_alipay', title: '支付宝', desc: '当面付 / 电脑网站支付' },
      { key: 'pay_wechat', title: '微信支付', desc: 'JSAPI / Native 支付' },
      { key: 'pay_bank', title: '对公转账', desc: '人工核销 · 需运营确认到账' }
    ].map(function (r) {
      return '<div class="setting-row"><div class="setting-info"><h4>' + r.title + '</h4><p>' + r.desc + '</p></div>' +
        '<label class="switch"><input type="checkbox" data-sys-bool="' + r.key + '" ' + checked(r.key + '_enabled', true) + '><span class="switch-track"></span></label></div>';
    }).join('');
    var notifyRows = [
      { key: 'notify_email', title: '邮件通知', desc: '到期预警与账单提醒' },
      { key: 'notify_gotify', title: 'Gotify 推送', desc: '实时告警推送' },
      { key: 'notify_webhook', title: 'Webhook 回调', desc: '部署与告警事件 JSON 推送' }
    ].map(function (r) {
      return '<div class="setting-row"><div class="setting-info"><h4>' + r.title + '</h4><p>' + r.desc + '</p></div>' +
        '<label class="switch"><input type="checkbox" data-sys-bool="' + r.key + '" ' + checked(r.key + '_enabled', false) + '><span class="switch-track"></span></label></div>';
    }).join('');
    var kid = String(MOCK.publicKey || '').split(' ')[0] || '—';
    return head('系统设置', '站点信息、签名公钥、支付通道与通知配置（持久化到授权中心）',
      '<button class="btn btn-primary" data-sys-save>保存设置</button>') +
      '<div class="grid grid-2">' +
        '<div class="panel"><div class="panel-head"><h3 class="panel-title">站点与默认参数</h3><span class="badge info">真实生效</span></div>' +
          '<div class="panel-body">' +
          '<div class="field"><label>站点名称</label><input type="text" value="' + esc(st.site_name || 'PrismHub') + '" data-sys-field="site_name"></div>' +
          '<div class="field"><label>支持邮箱</label><input type="text" value="' + esc(st.support_email || '') + '" data-sys-field="support_email"></div>' +
          '<div class="field"><label>默认超时（秒）</label><input type="number" min="5" max="600" value="' + esc(st.default_timeout || '60') + '" data-sys-field="default_timeout"></div>' +
          '<div class="setting-row"><div class="setting-info"><h4>维护模式</h4><p>记录站点维护状态，供通知与运营公告引用</p></div>' +
            '<label class="switch"><input type="checkbox" data-sys-bool="maintenance_mode" ' + (st.maintenance_mode === 'true' ? 'checked' : '') + '><span class="switch-track"></span></label></div>' +
          '</div></div>' +
        '<div class="panel"><div class="panel-head"><h3 class="panel-title">License 签名公钥</h3><span class="badge cyan">已部署</span></div>' +
          '<div class="panel-body"><div class="code" id="pubkeyText">' + esc(MOCK.publicKey) + '</div>' +
          '<div class="kv" style="margin-top:16px"><div class="k">密钥 ID</div><div class="v mono">' + esc(kid) + '</div>' +
          '<div class="k">算法</div><div class="v">Ed25519 / Base64</div><div class="k">来源</div><div class="v">授权中心 /public-key 实时下发</div></div>' +
          '<p class="panel-desc" style="margin-top:14px">用于离线校验授权签名，请勿泄露私钥部分。</p></div></div>' +
      '</div>' +
      '<div class="grid grid-2" style="margin-top:18px">' +
        '<div class="panel"><div class="panel-head"><h3 class="panel-title">支付通道</h3><span class="badge info">3 个通道</span></div>' +
          '<div class="panel-body">' + payRows + '</div></div>' +
        '<div class="panel"><div class="panel-head"><h3 class="panel-title">通知渠道</h3><span class="badge info">3 个渠道</span></div>' +
          '<div class="panel-body">' + notifyRows +
          '<div class="field"><label>邮件接收地址</label><input type="text" value="' + esc(st.notify_email_target || '') + '" data-sys-field="notify_email_target"></div>' +
          '<div class="field"><label>Gotify 服务器</label><input type="text" value="' + esc(st.notify_gotify_url || '') + '" placeholder="https://gotify.example.com" data-sys-field="notify_gotify_url"></div>' +
          '<div class="field"><label>Webhook 地址</label><input type="text" value="' + esc(st.notify_webhook_url || '') + '" placeholder="https://example.com/hook" data-sys-field="notify_webhook_url"></div>' +
          '</div></div>' +
      '</div>' +
      accountSecurityPanel();
  }

  // 账号安全：真实调用 POST /api/auth/change-password；演示模式仅提示不发请求
  function accountSecurityPanel() {
    var A = window.PHAPI;
    var name = (A && A.getUsername && A.getUsername()) || '当前账号';
    return '<div class="grid grid-2" style="margin-top:18px">' +
      '<div class="panel"><div class="panel-head"><h3 class="panel-title">账号安全</h3>' + badge(name, 'info') + '</div>' +
        '<div class="panel-body">' +
          '<div class="field"><label>当前密码 <span class="required">*</span></label>' +
            '<input type="password" id="pwOld" autocomplete="current-password" placeholder="请输入当前密码"></div>' +
          '<div class="form-grid">' +
            '<div class="field"><label>新密码 <span class="required">*</span></label>' +
              '<input type="password" id="pwNew" autocomplete="new-password" placeholder="至少 8 位"></div>' +
            '<div class="field"><label>确认新密码 <span class="required">*</span></label>' +
              '<input type="password" id="pwNew2" autocomplete="new-password" placeholder="再次输入新密码"></div>' +
          '</div>' +
          '<p class="panel-desc">修改成功后当前会话保持有效；请妥善保管新密码，忘记密码需在服务器侧重置授权中心账号。</p>' +
          '<div class="form-actions"><button class="btn btn-primary" data-pw-change>修改密码</button></div>' +
        '</div></div>' +
      '<div class="panel"><div class="panel-head"><h3 class="panel-title">访问控制</h3>' + badge('管理员', 'ok') + '</div>' +
        '<div class="panel-body"><div class="kv">' +
          '<div class="k">角色</div><div class="v">运营管理员</div>' +
          '<div class="k">会话有效期</div><div class="v">24 小时</div>' +
          '<div class="k">登录保护</div><div class="v">连续失败 5 次暂停尝试</div></div>' +
          '<p class="panel-desc">运营接口一律需要 Bearer 会话；登录失败按指数退避临时锁定，避免公网入口被在线暴力破解。</p>' +
        '</div></div>' +
      '</div>';
  }

  function submitPasswordChange() {
    var A = window.PHAPI;
    var oldEl = document.getElementById('pwOld');
    var newEl = document.getElementById('pwNew');
    var new2El = document.getElementById('pwNew2');
    var oldPw = oldEl ? oldEl.value : '';
    var newPw = newEl ? newEl.value : '';
    var new2 = new2El ? new2El.value : '';
    if (!oldPw || !newPw) { toast('请填写完整', '当前密码与新密码均为必填项', 'warn'); return; }
    if (newPw.length < 8) { toast('新密码过短', '新密码至少 8 个字符', 'warn'); return; }
    if (newPw !== new2) { toast('两次输入不一致', '请重新确认新密码', 'warn'); return; }
    if (oldPw === newPw) { toast('新密码未变更', '新密码不能与当前密码相同', 'warn'); return; }
    if (!A || !A.changePassword) { demoToast('演示环境不支持修改密码'); return; }
    if (A.isDemoMode && A.isDemoMode()) { demoToast('演示环境不支持修改密码'); return; }
    A.changePassword(oldPw, newPw).then(function () {
      if (oldEl) oldEl.value = '';
      if (newEl) newEl.value = '';
      if (new2El) new2El.value = '';
      toast('密码已修改', '下次登录请使用新密码', 'ok');
    }).catch(function (e) {
      toast('修改失败', (e && e.message) || '请确认当前密码是否正确', 'warn');
    });
  }

  /* ---------------- 弹窗 ---------------- */
  function openIssueModal() {
    var skuOpts = MOCK.skus.map(function (s) { return '<option value="' + esc(s.name) + '">' + esc(s.name) + '</option>'; }).join('');
    openModal({
      title: '签发 License',
      body: '<div class="field"><label>客户名称 <span class="required">*</span></label><input type="text" data-f="customer" placeholder="请输入客户或企业名称"></div>' +
        '<div class="field"><label>SKU <span class="required">*</span></label><select data-f="sku">' + skuOpts + '</select></div>' +
        '<div class="form-grid">' +
          '<div class="field"><label>节点数 <span class="required">*</span></label><input type="number" data-f="nodes" value="10" min="1" max="1000"></div>' +
          '<div class="field"><label>有效天数 <span class="required">*</span></label><input type="number" data-f="days" value="365" min="1" max="3650"></div>' +
        '</div><p class="panel-desc">提交后将由授权中心生成 lic_id 与签名，演示环境仅记录操作。</p>',
      foot: '<button class="btn btn-ghost" data-modal-close>取消</button><button class="btn btn-primary" data-modal-confirm="issue">确认签发</button>'
    });
  }
  function openSkuEditModal(idx) {
    var s = MOCK.skus[idx];
    if (!s) return;
    openModal({
      title: '编辑价格 · ' + s.name,
      body: '<div class="field"><label>SKU 名称</label><input type="text" value="' + esc(s.name) + '" readonly></div>' +
        '<div class="field"><label>售价（元）</label><input type="number" data-f="price" value="' + esc(s.price) + '" min="0"></div>' +
        '<div class="field"><label>期限</label><input type="text" value="' + esc(s.period) + '" readonly></div>',
      foot: '<button class="btn btn-ghost" data-modal-close>取消</button><button class="btn btn-primary" data-modal-confirm="sku-price" data-idx="' + idx + '">保存价格</button>'
    });
  }
  function openSkuNewModal() {
    openModal({
      title: '新建 SKU',
      body: '<div class="field"><label>SKU 名称 <span class="required">*</span></label><input type="text" data-f="newname" placeholder="如：Pro 月度版"></div>' +
        '<div class="field"><label>节点数 <span class="required">*</span></label><input type="number" data-f="newnodes" value="10" min="1"></div>' +
        '<div class="field"><label>售价（元）</label><input type="number" data-f="newprice" value="99" min="0"></div>',
      foot: '<button class="btn btn-ghost" data-modal-close>取消</button><button class="btn btn-primary" data-modal-confirm="sku-new">确认创建</button>'
    });
  }
  function readFileBase64(file) {
    return new Promise(function (resolve, reject) {
      var r = new FileReader();
      r.onload = function () { resolve(String(r.result || '').split(',')[1] || ''); };
      r.onerror = reject;
      r.readAsDataURL(file);
    });
  }
  function readFileText(file) {
    return new Promise(function (resolve, reject) {
      var r = new FileReader();
      r.onload = function () { resolve(String(r.result || '')); };
      r.onerror = reject;
      r.readAsText(file);
    });
  }
  function openUploadModal() {
    if (liveAdmin && API && API.publishPlugin) {
      openModal({
        title: '发布插件包',
        body: '<div class="field"><label>插件包 .zip <span class="required">*</span></label><input type="file" data-f="zipfile" accept=".zip"><div class="hint">根目录需含 manifest.json，且符合 manifest v2 规范</div></div>' +
          '<div class="field"><label>manifest.json <span class="required">*</span></label><input type="file" data-f="manifestfile" accept=".json"><div class="hint">服务端用授权中心 Ed25519 私钥签发，包内清单需与此处逐字节一致</div></div>' +
          '<div class="form-grid"><div class="field"><label>发布通道</label><select data-f="stable"><option value="1">稳定版</option><option value="0">灰度候选版</option></select></div>' +
          '<div class="field"><label>灰度模式</label><select data-f="rollout"><option value="">无灰度</option><option value="tag">按标签 tag</option><option value="percent">按比例 percent</option></select></div></div>' +
          '<div class="form-grid"><div class="field"><label>灰度标签（逗号分隔）</label><input type="text" data-f="tags" placeholder="beta, node-group-a"></div>' +
          '<div class="field"><label>灰度比例（1~100）</label><input type="number" data-f="percent" min="1" max="100" value="20"></div></div>',
        foot: '<button class="btn btn-ghost" data-modal-close>取消</button><button class="btn btn-primary" data-modal-confirm="upload">发布插件包</button>'
      });
      return;
    }
    openModal({
      title: '上传插件包',
      body: '<div class="field"><label>选择插件包文件 <span class="required">*</span></label><input type="file" data-f="file"><div class="hint">支持 .zip 格式，manifest.json 需符合 v2 规范</div></div>' +
        '<div class="field"><label>目标 SKU</label><select data-f="sku"><option>全 SKU</option><option>Pro / Team / 企业</option><option>企业版</option></select></div>' +
        '<div class="form-grid"><div class="field"><label>版本号</label><input type="text" data-f="version" placeholder="v1.0.0"></div>' +
        '<div class="field"><label>签名方式</label><select data-f="sign"><option>授权中心签名</option><option>本地密钥签名</option></select></div></div>',
      foot: '<button class="btn btn-ghost" data-modal-close>取消</button><button class="btn btn-primary" data-modal-confirm="upload">模拟上传</button>'
    });
  }

  function openAccountNewModal() {
    openModal({
      title: '新建账号',
      body: '<div class="field"><label>用户名 <span class="required">*</span></label>' +
          '<input type="text" data-f="accuser" placeholder="至少 3 个字符，登录名" autocomplete="off"></div>' +
        '<div class="field"><label>初始密码 <span class="required">*</span></label>' +
          '<input type="password" data-f="accpass" placeholder="至少 8 个字符" autocomplete="new-password">' +
          // 口令下限写进可见文案而不是只放 placeholder：placeholder 一开始输入就消失，
          // 用户敲了 7 位才被拦会以为系统在挑刺。
          '<div class="hint">初始密码至少 8 个字符；请通过安全渠道交给客户，登录后可在控制台自行修改密码</div></div>' +
        '<div class="field"><label>角色</label>' +
          '<select data-f="accrole"><option value="customer">客户（仅能访问购买/授权相关接口）</option>' +
          '<option value="admin">运营管理员（可进入运营后台）</option></select></div>' +
        '<p class="panel-desc">新建账号不受公开注册的来源限流与账号总数上限约束；该动作会计入审计日志。</p>',
      foot: '<button class="btn btn-ghost" data-modal-close>取消</button>' +
        '<button class="btn btn-primary" data-modal-confirm="account-new">创建账号</button>'
    });
  }

  /* ---------------- 路由与交互 ---------------- */
  var viewEl = document.getElementById('view');
  var titleEl = document.getElementById('pageTitle');
  var navItems = Array.prototype.slice.call(document.querySelectorAll('.side-item'));

  function currentRoute() {
    var hash = (window.location.hash || '').replace(/^#\/?/, '').split('?')[0];
    for (var i = 0; i < ROUTES.length; i++) { if (ROUTES[i].id === hash) return ROUTES[i]; }
    return ROUTES[0];
  }
  function render() {
    var route = currentRoute();
    titleEl.textContent = route.title;
    document.title = route.title + ' · PrismHub 运营后台';
    navItems.forEach(function (a) { a.classList.toggle('active', a.getAttribute('data-route') === route.id); });
    viewEl.innerHTML = route.render();
    document.getElementById('sidebar').classList.remove('nav-open');
    window.scrollTo(0, 0);
  }
  function toast(title, desc, kind) {
    var stack = document.getElementById('toastStack');
    var el = document.createElement('div');
    el.className = 'toast' + (kind ? ' ' + kind : '');
    el.innerHTML = '<div class="t-title">' + esc(title) + '</div>' + (desc ? '<div class="t-desc">' + esc(desc) + '</div>' : '');
    stack.appendChild(el);
    setTimeout(function () {
      el.style.opacity = '0'; el.style.transform = 'translateY(6px)'; el.style.transition = 'opacity .25s, transform .25s';
      setTimeout(function () { if (el.parentNode) el.parentNode.removeChild(el); }, 260);
    }, 2600);
  }
  function demoToast(extra) { toast('演示环境，操作已记录', extra || '该操作已写入演示审计日志', 'ok'); }

  function openModal(opts) {
    document.getElementById('modalTitle').textContent = opts.title;
    document.getElementById('modalBody').innerHTML = opts.body || '';
    document.getElementById('modalFoot').innerHTML = opts.foot ||
      '<button class="btn btn-ghost" data-modal-close>取消</button><button class="btn btn-primary" data-modal-confirm>确认</button>';
    document.getElementById('modalMask').classList.remove('hidden');
  }
  function closeModal() { document.getElementById('modalMask').classList.add('hidden'); }
  function modalVal(name) {
    var el = document.querySelector('[data-f="' + name + '"]');
    return el ? el.value : '';
  }

  // 批量操作条
  function updateBatchBar() {
    var slot = document.getElementById('batchSlot');
    if (!slot) return;
    var boxes = Array.prototype.slice.call(document.querySelectorAll('[data-lic-check]'));
    var checked = boxes.filter(function (b) { return b.checked; });
    if (!checked.length) { slot.innerHTML = ''; return; }
    slot.innerHTML = '<div class="batch-bar"><span class="sel-count">已选择 ' + checked.length + ' 项</span>' +
      '<button class="btn btn-sm btn-warn" data-batch="freeze">批量冻结</button>' +
      '<button class="btn btn-sm btn-danger" data-batch="revoke">批量撤销</button>' +
      '<button class="btn btn-sm btn-ghost" data-batch="export">导出所选</button>' +
      '<span class="spacer"></span><button class="btn btn-sm btn-link" data-batch="clear">取消选择</button></div>';
  }

  function genLicId() {
    var n = Math.floor(Math.random() * 9000 + 1000).toString(16).toUpperCase();
    return 'LIC-2026-' + n;
  }
  function addDays(days) {
    var d = new Date();
    d.setDate(d.getDate() + (parseInt(days, 10) || 30));
    return d.getFullYear() + '-' + ('0' + (d.getMonth() + 1)).slice(-2) + '-' + ('0' + d.getDate()).slice(-2);
  }

  document.addEventListener('click', function (e) {
    var t = e.target;

    // 打开弹窗
    var m = t.closest('[data-modal]');
    if (m) {
      var kind = m.getAttribute('data-modal');
      if (kind === 'issue') openIssueModal();
      else if (kind === 'sku-new') openSkuNewModal();
      else if (kind === 'account-new') openAccountNewModal();
      else if (kind === 'pkg-upload') openUploadModal();
      return;
    }
    // 路由跳转按钮
    var go = t.closest('[data-route-go]');
    if (go) { window.location.hash = '#/' + go.getAttribute('data-route-go'); return; }

    // 弹窗确认
    var confirm = t.closest('[data-modal-confirm]');
    if (confirm) {
      var act = confirm.getAttribute('data-modal-confirm');
      if (act === 'issue') {
        var customer = modalVal('customer').trim();
        var sku = modalVal('sku');
        var nodes = modalVal('nodes') || '1';
        var days = modalVal('days') || '30';
        if (!customer) { toast('请填写客户名称', '客户名称为必填项', 'warn'); return; }
        MOCK.licenses.unshift({ id: genLicId(), customer: customer, sku: sku, nodes: parseInt(nodes, 10) || 1, expire: addDays(days), status: 'active' });
        closeModal();
        demoToast('新 License 已加入列表');
        render();
        return;
      }
      if (act === 'sku-price') {
        var idx = parseInt(confirm.getAttribute('data-idx'), 10);
        var price = modalVal('price');
        if (MOCK.skus[idx]) MOCK.skus[idx].price = price || '0';
        closeModal(); demoToast('价格已更新'); render(); return;
      }
      if (act === 'sku-new') {
        var name = modalVal('newname').trim();
        if (!name) { toast('请填写 SKU 名称', 'SKU 名称为必填项', 'warn'); return; }
        MOCK.skus.unshift({ code: 'sku-custom-' + Math.floor(Math.random() * 900 + 100), name: name, nodes: parseInt(modalVal('newnodes'), 10) || 1, plugins: '—', price: modalVal('newprice') || '0', period: '12 个月' });
        closeModal(); demoToast('新 SKU 已加入列表'); render(); return;
      }
      if (act === 'upload' && liveAdmin && API && API.publishPlugin) {
        var zf = document.querySelector('[data-f="zipfile"]');
        var mf = document.querySelector('[data-f="manifestfile"]');
        if (!zf || !zf.files || !zf.files[0] || !mf || !mf.files || !mf.files[0]) {
          toast('请选择插件包与 manifest.json', '两个文件均为必填项', 'warn'); return;
        }
        var stable = modalVal('stable') !== '0';
        var mode = modalVal('rollout') || '';
        var rollout = {};
        if (mode === 'tag') {
          rollout = { mode: 'tag', match_tags: (modalVal('tags') || '').split(',').map(function (x) { return x.trim(); }).filter(Boolean) };
        } else if (mode === 'percent') {
          rollout = { mode: 'percent', percent: parseInt(modalVal('percent'), 10) || 20 };
        }
        Promise.all([readFileBase64(zf.files[0]), readFileText(mf.files[0])]).then(function (files) {
          return API.publishPlugin({ zip_base64: files[0], manifest: files[1], stable: stable, rollout: rollout });
        }).then(function (d) {
          closeModal();
          var rel = d && d.data && d.data.release;
          toast('插件包发布成功', rel ? rel.name + ' ' + rel.version + '（授权中心已签发）' : '签名已写入授权中心', 'ok');
          applyLiveAdmin();
        }).catch(function (e) {
          toast('插件包发布失败', e && e.message ? e.message : '请检查清单与插件包内容', 'warn');
        });
        return;
      }
      if (act === 'upload') {
        closeModal(); demoToast('插件包上传任务已提交'); return;
      }
      if (act === 'account-new') {
        var accName = modalVal('accuser').replace(/^\s+|\s+$/g, '');
        var accPass = modalVal('accpass');
        var accRole = modalVal('accrole') || 'customer';
        if (accName.length < 3) { toast('用户名过短', '用户名至少 3 个字符', 'warn'); return; }
        if (accPass.length < 8) { toast('密码过短', '初始密码至少 8 个字符', 'warn'); return; }
        if (!liveAdmin || !API || !API.createAccount) {
          MOCK.accounts.unshift({ id: 'acc-demo-' + Date.now(), username: accName, role: accRole, status: 'active', created_at: Math.floor(Date.now() / 1000) });
          closeModal(); demoToast('演示环境：账号仅加入本地列表，未写入授权中心'); render(); return;
        }
        var btn = confirm;
        btn.disabled = true;
        API.createAccount({ username: accName, password: accPass, role: accRole }).then(function (d) {
          closeModal();
          toast('账号已创建', (d && d.username ? d.username : accName) + '（' + (accRole === 'admin' ? '运营管理员' : '客户') + '）', 'ok');
          applyLiveAdmin();
        }).catch(function (e) {
          btn.disabled = false;
          toast('创建失败', (e && e.message) || '请检查用户名是否已存在', 'warn');
        });
        return;
      }
      closeModal(); demoToast(); return;
    }
    if (t.closest('#modalClose') || t.closest('[data-modal-close]') || t.id === 'modalMask') { closeModal(); return; }

    // License 行操作
    var fr = t.closest('[data-lic-freeze]');
    if (fr) {
      var li = parseInt(fr.getAttribute('data-lic-freeze'), 10);
      MOCK.licenses[li].status = MOCK.licenses[li].status === 'frozen' ? 'active' : 'frozen';
      demoToast(MOCK.licenses[li].status === 'frozen' ? 'License 已冻结' : 'License 已解冻'); render(); return;
    }
    var rn = t.closest('[data-lic-renew]');
    if (rn) {
      var ri = parseInt(rn.getAttribute('data-lic-renew'), 10);
      MOCK.licenses[ri].expire = addDays(365);
      MOCK.licenses[ri].status = 'active';
      demoToast('已续期 365 天'); render(); return;
    }
    var rv = t.closest('[data-lic-revoke]');
    if (rv) {
      var vi = parseInt(rv.getAttribute('data-lic-revoke'), 10);
      MOCK.licenses[vi].status = 'revoked';
      demoToast('License 已撤销，已记入撤销列表'); render(); return;
    }

    // SKU 编辑 / 设备解绑 / 插件灰度
    var se = t.closest('[data-sku-edit]');
    if (se) { openSkuEditModal(parseInt(se.getAttribute('data-sku-edit'), 10)); return; }
    var du = t.closest('[data-dev-unbind]');
    if (du) {
      var di = parseInt(du.getAttribute('data-dev-unbind'), 10);
      MOCK.devices[di].status = '已解绑';
      demoToast('设备已解绑'); render(); return;
    }
    var pr = t.closest('[data-pkg-revoke]');
    if (pr && API && API.revokePlugin) {
      var parts = pr.getAttribute('data-pkg-revoke').split('|');
      API.revokePlugin(parts[0], parts[1], '运营后台下架').then(function () {
        toast('插件版本已下架', parts[0] + ' ' + parts[1], 'ok');
        applyLiveAdmin();
      }).catch(function (e) { toast('下架失败', e && e.message ? e.message : '', 'warn'); });
      return;
    }
    var pg = t.closest('[data-pkg-gray]');
    if (pg) {
      var pi = parseInt(pg.getAttribute('data-pkg-gray'), 10);
      MOCK.plugins[pi].gray = !MOCK.plugins[pi].gray;
      demoToast(MOCK.plugins[pi].gray ? '已进入 10% 灰度发布' : '灰度发布已停止'); render(); return;
    }

    // 批量操作
    var b = t.closest('[data-batch]');
    if (b) {
      var act2 = b.getAttribute('data-batch');
      if (act2 === 'clear') {
        Array.prototype.slice.call(document.querySelectorAll('[data-lic-check]')).forEach(function (x) { x.checked = false; });
        var all = document.getElementById('licCheckAll'); if (all) all.checked = false;
        updateBatchBar(); return;
      }
      demoToast('已对所选 ' + document.querySelectorAll('[data-lic-check]:checked').length + ' 项执行操作');
      return;
    }

    if (t.closest('[data-sys-save]')) { saveSystemSettings(); return; }
    if (t.closest('[data-pw-change]')) { submitPasswordChange(); return; }

    // 账号管理：禁用 / 恢复 / 刷新
    var ad = t.closest('[data-acc-disable]');
    if (ad) {
      var ai = parseInt(ad.getAttribute('data-acc-disable'), 10);
      var target = MOCK.accounts[ai];
      if (!target) return;
      if (!liveAdmin || !API || !API.disableAccount) {
        MOCK.accounts[ai].status = 'disabled';
        demoToast('演示环境：账号已标记为禁用'); render(); return;
      }
      target._busy = true;
      API.disableAccount(target.id).then(function () {
        toast('账号已禁用', target.username + ' 的会话已失效', 'ok');
        applyLiveAdmin();
      }).catch(function (e) {
        toast('禁用失败', (e && e.message) || '请稍后重试', 'warn');
      });
      return;
    }
    var ae = t.closest('[data-acc-enable]');
    if (ae) {
      var ei = parseInt(ae.getAttribute('data-acc-enable'), 10);
      var target2 = MOCK.accounts[ei];
      if (!target2) return;
      if (!liveAdmin || !API || !API.enableAccount) {
        MOCK.accounts[ei].status = 'active';
        demoToast('演示环境：账号已恢复'); render(); return;
      }
      API.enableAccount(target2.id).then(function () {
        toast('账号已恢复', target2.username + ' 可以重新登录', 'ok');
        applyLiveAdmin();
      }).catch(function (e) {
        toast('恢复失败', (e && e.message) || '请稍后重试', 'warn');
      });
      return;
    }
    if (t.closest('[data-acc-reload]')) {
      if (liveAdmin && API && API.getAccounts) {
        API.getAccounts().then(function () { applyLiveAdmin(); }).catch(function (e) {
          toast('刷新失败', (e && e.message) || '请检查连接', 'warn');
        });
      } else { demoToast('演示环境使用内置账号列表'); }
      return;
    }
    if (t.closest('[data-toast]')) { demoToast(); return; }
    if (t.closest('#bellBtn')) { demoToast('暂无新通知'); return; }
    if (t.closest('#userBtn')) { demoToast('账号菜单在演示环境不可用'); return; }
    if (t.closest('#menuToggle')) { document.getElementById('sidebar').classList.toggle('nav-open'); return; }
  });

  document.addEventListener('change', function (e) {
    var t = e.target;
    if (t.hasAttribute('data-filter')) {
      var key = t.getAttribute('data-filter');
      licFilter[key] = t.value;
      if (key !== 'q') { render(); }
      else {
        // 搜索：仅重绘表格体，保持输入框焦点
        var q = t.value.toLowerCase();
        var list = MOCK.licenses.filter(function (l) {
          if (licFilter.sku && l.sku !== licFilter.sku) return false;
          if (licFilter.status && l.status !== licFilter.status) return false;
          if (q && (l.id + l.customer + l.sku).toLowerCase().indexOf(q) < 0) return false;
          return true;
        });
        var tb = document.querySelector('.data-table tbody');
        var cnt = document.querySelector('.filter-bar .count');
        if (tb) {
          tb.innerHTML = list.length ? list.map(function (l) {
            var idx = MOCK.licenses.indexOf(l);
            var frozen = l.status === 'frozen';
            return '<tr><td><input type="checkbox" class="chk" data-lic-check="' + idx + '"></td>' +
              '<td class="mono">' + esc(l.id) + '</td><td>' + esc(l.customer) + '</td><td>' + esc(l.sku) + '</td>' +
              '<td class="num">' + l.nodes + ' 个</td><td class="mono">' + esc(l.expire) + '</td>' +
              '<td>' + statusBadge(l.status) + '</td><td><div class="row-actions">' +
              '<button class="btn btn-sm ' + (frozen ? 'btn-ghost' : 'btn-warn') + '" data-lic-freeze="' + idx + '">' + (frozen ? '解冻' : '冻结') + '</button>' +
              '<button class="btn btn-sm btn-ghost" data-lic-renew="' + idx + '">续期</button>' +
              '<button class="btn btn-sm btn-danger" data-lic-revoke="' + idx + '">撤销</button>' +
              '</div></td></tr>';
          }).join('') : '<tr><td colspan="8">' + emptyState('调整筛选条件，或签发一张新的 License') + '</td></tr>';
        }
        if (cnt) cnt.textContent = '共 ' + list.length + ' 条';
      }
      return;
    }
    if (t.id === 'licCheckAll') {
      Array.prototype.slice.call(document.querySelectorAll('[data-lic-check]')).forEach(function (x) { x.checked = t.checked; });
      updateBatchBar(); return;
    }
    if (t.hasAttribute('data-lic-check')) { updateBatchBar(); return; }
    if (t.hasAttribute('data-toggle')) { demoToast('开关状态变化已记录'); return; }
    if (t.hasAttribute('data-toast-change')) { demoToast('筛选条件已记录'); return; }
  });

  document.addEventListener('keydown', function (e) { if (e.key === 'Escape') closeModal(); });
  window.addEventListener('hashchange', render);

  if (!window.location.hash) { window.location.hash = '#/dashboard'; }

  /* ===== API 桥接：管理员登录后拉取真实数据覆盖 MOCK ===== */
  var API = window.PHAPI;
  var liveAdmin = false;
  var livePlugins = null;
  var liveAdminState = { stats: null, licenses: null, orders: null, devices: null, audit: null, skus: null, publicKey: null, plugins: null, settings: null, accounts: null };
  var liveAdminPartial = false;
  function liveAdminNotice(key, label) {
    if (!liveAdmin) return '';
    if (liveAdminState[key] === null) return '<div class="panel-desc">' + label + '加载失败或响应格式异常，请检查连接后刷新。</div>';
    return liveAdminState[key] === 'empty' ? emptyState('当前没有' + label + '记录') : '';
  }
  function listItems(data) {
    if (Array.isArray(data)) return data;
    if (data && Array.isArray(data.items)) return data.items;
    if (data && Array.isArray(data.list)) return data.list;
    return null;
  }
  function saveSystemSettings() {
    var field = function (k) { var el = document.querySelector('[data-sys-field="' + k + '"]'); return el ? String(el.value || '').trim() : ''; };
    var bool = function (k) { var el = document.querySelector('[data-sys-bool="' + k + '"]'); return (el && el.checked) ? 'true' : 'false'; };
    var payload = {
      site_name: field('site_name'), support_email: field('support_email'), default_timeout: field('default_timeout'),
      maintenance_mode: bool('maintenance_mode'),
      pay_alipay_enabled: bool('pay_alipay'), pay_wechat_enabled: bool('pay_wechat'), pay_bank_enabled: bool('pay_bank'),
      notify_email_enabled: bool('notify_email'), notify_gotify_enabled: bool('notify_gotify'), notify_webhook_enabled: bool('notify_webhook'),
      notify_email_target: field('notify_email_target'), notify_gotify_url: field('notify_gotify_url'), notify_webhook_url: field('notify_webhook_url')
    };
    if (!API || !liveAdmin) { demoToast('设置已记录（演示环境）'); return; }
    API.saveSystemSettings(payload).then(function (saved) {
      MOCK.systemSettings = saved || payload;
      demoToast('系统设置已保存到授权中心');
      render();
    }).catch(function (e) { demoToast('保存失败：' + ((e && e.message) || '请检查填写内容')); });
  }
  function applyLiveAdmin() {
    if (!API) return Promise.resolve(false);
    return Promise.all([
      API.getStats().catch(function(){return null;}),
      API.getLicenses().catch(function(){return null;}),
      API.getOrders().catch(function(){return null;}),
      API.getDevices().catch(function(){return null;}),
      API.getAudit().catch(function(){return null;}),
      API.getSkus().catch(function(){return null;}),
      API.getPublicKey().catch(function(){return null;}),
      API.getPluginReleases ? API.getPluginReleases().catch(function(){return null;}) : Promise.resolve(null),
      API.getSystemSettings ? API.getSystemSettings().catch(function(){return null;}) : Promise.resolve(null),
      API.getAccounts ? API.getAccounts().catch(function(){return null;}) : Promise.resolve(null)
    ]).then(function(r){
      var st=r[0], lics=r[1], orders=r[2], devs=r[3], audit=r[4], skus=r[5], pub=r[6], rels=r[7], sysst=r[8], accs=r[9];
      var licItems = listItems(lics), orderItems = listItems(orders), deviceItems = listItems(devs), auditItems = listItems(audit);
      var pluginItems = listItems(rels);
      var skuMap = skus && typeof skus === 'object' && skus.skus !== undefined ? skus.skus : skus;
      var statsValid = st && typeof st === 'object' && ['issued_today', 'active', 'expired', 'grace', 'orders_today'].every(function (k) { return typeof st[k] === 'number'; });
      var skuValid = !!skuMap && typeof skuMap === 'object';
      var publicKeyValid = !!(pub && typeof pub === 'object' && typeof pub.public_key === 'string');
      var settingsValid = !!(sysst && typeof sysst === 'object');
      // 账号列表：授权中心返回 { accounts: [...], count }，与其它列表接口的 items/list 结构不同，单独解析。
      var accItems = accs && Array.isArray(accs.accounts) ? accs.accounts : (Array.isArray(accs) ? accs : null);
      liveAdmin = true;
      liveAdminState.stats = statsValid ? 'ok' : null;
      liveAdminState.licenses = licItems ? (licItems.length ? 'ok' : 'empty') : null;
      liveAdminState.orders = orderItems ? (orderItems.length ? 'ok' : 'empty') : null;
      liveAdminState.devices = deviceItems ? (deviceItems.length ? 'ok' : 'empty') : null;
      liveAdminState.audit = auditItems ? (auditItems.length ? 'ok' : 'empty') : null;
      liveAdminState.skus = skuValid ? (Object.keys(skuMap).length ? 'ok' : 'empty') : null;
      liveAdminState.publicKey = publicKeyValid ? 'ok' : null;
      liveAdminState.plugins = pluginItems ? (pluginItems.length ? 'ok' : 'empty') : null;
      liveAdminState.settings = settingsValid ? 'ok' : null;
      liveAdminState.accounts = accItems ? (accItems.length ? 'ok' : 'empty') : null;
      liveAdminPartial = [liveAdminState.stats, liveAdminState.licenses, liveAdminState.orders, liveAdminState.devices, liveAdminState.audit,
        liveAdminState.skus, liveAdminState.publicKey, liveAdminState.plugins, liveAdminState.settings, liveAdminState.accounts].some(function (x) { return x === null; });
      livePlugins = pluginItems || [];
      if (settingsValid) MOCK.systemSettings = sysst;
      MOCK.licenses = [];
      MOCK.orders = [];
      MOCK.devices = [];
      MOCK.audit = [];
      MOCK.skus = [];
      MOCK.revocations = [];
      MOCK.accounts = [];
      if (accItems) {
        MOCK.accounts = accItems.map(function (a) {
          return { id: a.id, username: a.username, role: a.role || 'customer', status: a.status || 'active', created_at: a.created_at || 0 };
        });
      }
      if (!publicKeyValid) MOCK.publicKey = '';
      if(!statsValid){ MOCK.stats = MOCK.stats.map(function (s) { return { label: s.label, value: '—', sub: '统计加载失败或响应格式异常', icon: s.icon, tone: s.tone }; }); }
      if(statsValid){
        MOCK.stats[0].value=String(st.issued_today||0);
        MOCK.stats[1].value=String(st.active||0);
        MOCK.stats[2].value=String((st.expired||0)+(st.grace||0));
        MOCK.stats[3].value=String(st.orders_today||0);
        MOCK.stats[3].label='今日订单数';
        MOCK.stats[3].sub='订单笔数';
      }
      if(licItems){
        MOCK.licenses=licItems.map(function(l){
          return {id:l.lic_id,customer:l.customer,sku:l.sku,nodes:l.node_limit,
            expire:l.expires_at?new Date(l.expires_at*1000).toISOString().slice(0,10):'—',status:l.status};
        });
        // 撤销列表视图改为真实数据：取授权列表中已撤销的记录（含撤销原因）
        MOCK.revocations=licItems.filter(function(l){return l.revoked||l.status==='revoked';}).map(function(l){
          return {id:l.lic_id,customer:l.customer,reason:l.revoke_reason||'—',scope:l.sku||'—',by:'运营',time:'—'};
        });
      }
      if(orderItems){
        MOCK.orders=orderItems.map(function(o){
          return {id:o.order_id,customer:o.customer||'—',item:o.sku||'—',amount:'¥'+String(o.amount||0),
            pay:'线下/在线支付',date:o.created_at?new Date(o.created_at*1000).toISOString().slice(0,10):'—',
            status:o.paid?'已支付':'待支付',cls:o.paid?'ok':'warn'};
        });
      }
      if(deviceItems){
        MOCK.devices=deviceItems.map(function(d){
          var stt=d.status==='revoked'?'授权已撤销':'已绑定（在线状态未知）';
          return {mid:d.machine_id,lic:d.lic_id,
            time:d.last_heartbeat_at?new Date(d.last_heartbeat_at*1000).toLocaleString('zh-CN'):(d.activated_at?new Date(d.activated_at*1000).toISOString().slice(0,10):'—'),
            ip:'—',region:d.sku||'—',status:stt};
        });
      }
      if(auditItems){
        MOCK.audit=auditItems.map(function(a){
          var m=String(a.detail||'').match(/(?:by|username)=([^\s]+)/);
          var dot=a.action.indexOf('revoke')>=0||a.action.indexOf('freeze')>=0?'warn':(a.action.indexOf('settings')>=0||a.action.indexOf('team')>=0?'cyan':'');
          return {time:new Date(a.time*1000).toLocaleString('zh-CN'),op:m?m[1]:'系统',action:a.action,
            target:a.target,obj:a.target,ip:'—',dot:dot};
        });
      }
      if(skuValid){
        var arr=skuMap;
        MOCK.skus=(Array.isArray(arr)?arr:Object.keys(arr).map(function(k){return arr[k];})).map(function(x){
          return {code:x.code,name:x.name,nodes:x.node_limit,plugins:(x.plugins||[]).join(' · '),price:String(x.price),period:x.days+' 天'};
        });
      }
      if(pub){
        MOCK.publicKey=(pub.kid?pub.kid+' · ':'')+(pub.public_key||'');
        var el=document.getElementById('pubkeyText');
        if(el) el.textContent=MOCK.publicKey;
      }
      updateAdminChrome(); render(); return true;
    });
  }
  function updateAdminChrome(){
    var b=document.getElementById('connBadge');
    if(b){b.textContent=liveAdmin?(liveAdminPartial?'部分连接':'已连接'):'演示模式';b.className=liveAdmin?(liveAdminPartial?'badge warn':'badge ok'):'badge warn';}
    var ct=document.getElementById('connText');
    if(ct) ct.textContent=liveAdmin?(liveAdminPartial?'部分数据不可用':'已连接授权中心'):'演示模式';
    var tag=document.getElementById('connTag');
    if(tag) { tag.className=liveAdmin?(liveAdminPartial?'env-tag is-demo':'env-tag is-live'):'env-tag is-demo'; tag.title=liveAdmin?(liveAdminPartial?'部分接口失败或响应格式异常':'测试环境（授权中心已连接）'):'演示模式'; }
    var u=document.getElementById('userName');
    var r=document.getElementById('userRole');
    var av=document.getElementById('userAvatar');
    if(u&&API) u.textContent=API.getUsername?API.getUsername():'演示管理员';
    if(r&&API&&API.getRole) r.textContent=(API.getRole()==='demo'?'演示模式':'运营管理员');
    if(av) av.textContent=(u&&u.textContent?u.textContent.slice(0,1):'管');
  }
  updateAdminChrome();
  if(API&&API.isLoggedIn&&API.isLoggedIn()){applyLiveAdmin();}
  render();
})();
