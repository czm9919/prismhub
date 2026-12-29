/* PrismHub 用户控制台 - 纯前端演示骨架（hash 路由 + mock 数据） */
(function () {
  'use strict';

  /* ---------------- Mock 数据 ---------------- */
  var MOCK = {
    stats: [
      { label: 'License 数', value: '12', sub: '较上月 <span class="up">+2</span>', icon: 'license', tone: '' },
      { label: '活跃节点', value: '8 / 10', sub: '在线率 80%', icon: 'node', tone: 'cyan' },
      { label: '已装插件', value: '6', sub: '已启用 5 个', icon: 'plugin', tone: 'violet' },
      { label: '订单数', value: '6', sub: '账户累计订单 · 演示数据', icon: 'pulse', tone: 'amber' }
    ],
    events: [
      { dot: 'ok', text: 'License <span class="mono">LIC-2026-0A31</span> 成功续期 12 个月', meta: '授权中心 · 自动续期', time: '09:42' },
      { dot: 'cyan', text: '节点 <span class="mono">node-sh-02</span> 心跳恢复，已重新接入路由', meta: '节点监控 · 上海', time: '09:15' },
      { dot: '', text: '插件「智能缓存 v2.3.1」已启用', meta: '插件系统 · 林哲', time: '昨天 22:08' },
      { dot: 'warn', text: '检测到异常调用峰值，已自动触发限流策略', meta: '风控 · 网关自动处置', time: '昨天 18:30' },
      { dot: '', text: '新成员 陈思远（开发者）加入团队', meta: '团队与权限 · 林哲', time: '12-19 14:12' }
    ],
    licenses: [
      { id: 'LIC-2026-0A31', sku: 'Pro 年度版', nodes: 10, expire: '2027-12-20', status: '有效', cls: 'ok' },
      { id: 'LIC-2026-0B17', sku: 'Team 专业版', nodes: 30, expire: '2027-06-15', status: '有效', cls: 'ok' },
      { id: 'LIC-2026-0C08', sku: '基础版', nodes: 3, expire: '2026-12-28', status: '即将到期', cls: 'warn' },
      { id: 'LIC-2026-0D55', sku: '企业版', nodes: 100, expire: '2028-03-10', status: '有效', cls: 'ok' },
      { id: 'LIC-2026-0E90', sku: '试用版', nodes: 1, expire: '2026-12-25', status: '已冻结', cls: 'off' },
      { id: 'LIC-2025-1F42', sku: 'Pro 年度版', nodes: 10, expire: '2026-11-30', status: '已过期', cls: 'danger' }
    ],
    nodes: [
      { id: 'node-sh-02', region: '上海 · 华东', online: true, version: 'v1.4.2', beat: '12 秒前', latency: '24 ms' },
      { id: 'node-bj-01', region: '北京 · 华北', online: true, version: 'v1.4.2', beat: '8 秒前', latency: '18 ms' },
      { id: 'node-gz-03', region: '广州 · 华南', online: true, version: 'v1.4.1', beat: '15 秒前', latency: '31 ms' },
      { id: 'node-hk-01', region: '中国香港 · 边缘', online: true, version: 'v1.4.2', beat: '11 秒前', latency: '42 ms' },
      { id: 'node-sg-02', region: '新加坡 · 亚太', online: true, version: 'v1.4.0', beat: '20 秒前', latency: '68 ms' },
      { id: 'node-cd-01', region: '成都 · 西南', online: false, version: 'v1.3.9', beat: '2 小时前', latency: '—' }
    ],
    plugins: [
      { name: '智能缓存', icon: '缓', version: 'v2.3.1', on: true, meta: '命中率 38.6%', desc: '按请求指纹缓存模型响应，降低重复调用成本。' },
      { name: '请求审计', icon: '审', version: 'v1.8.0', on: true, meta: '今日记录 12,840 条', desc: '记录完整请求与响应摘要，支持合规回溯。' },
      { name: '流量整形', icon: '流', version: 'v1.2.4', on: true, meta: '限流规则 5 条', desc: '按租户与模型维度做平滑限流与优先级调度。' },
      { name: '成本看板', icon: '本', version: 'v1.5.2', on: true, meta: '本月节省 ¥2,140', desc: '聚合多渠道调用成本，可视化展示节省明细。' },
      { name: '密钥轮换助手', icon: '钥', version: 'v1.0.3', on: true, meta: '上次轮换 30 天前', desc: '定期轮换上游密钥并同步到所有活跃节点。' },
      { name: '多模型 Fallback', icon: '备', version: 'v0.9.7', on: false, meta: '备用通道 3 条', desc: '主模型不可用时自动切换备用通道，保障可用率。' }
    ],
    orders: [
      { id: 'PO-20261220-0183', item: 'Pro 年度版', amount: '¥699.00', pay: '支付宝', date: '2026-12-20', status: '已支付', cls: 'ok' },
      { id: 'PO-20261218-0161', item: '节点扩容包（+10）', amount: '¥299.00', pay: '微信支付', date: '2026-12-18', status: '已支付', cls: 'ok' },
      { id: 'PO-20261215-0142', item: 'Team 专业版', amount: '¥1,899.00', pay: '对公转账', date: '2026-12-15', status: '退款中', cls: 'warn' },
      { id: 'PO-20261202-0110', item: '插件包（缓存 + 审计）', amount: '¥158.00', pay: '支付宝', date: '2026-12-02', status: '已支付', cls: 'ok' },
      { id: 'PO-20261128-0096', item: '基础版', amount: '¥99.00', pay: '微信支付', date: '2026-11-28', status: '已支付', cls: 'ok' },
      { id: 'PO-20261120-0077', item: '企业版', amount: '¥4,999.00', pay: '对公转账', date: '2026-11-20', status: '已支付', cls: 'ok' }
    ],
    members: [
      { id: 'owner-demo', name: '林哲', email: 'linzhe@prismhub.cn', role: '管理员', joined: '2026-01-12', status: '正常', cls: 'ok', owner: true },
      { id: 'm1', name: '陈思远', email: 'chensiyuan@prismhub.cn', role: '开发者', joined: '2026-12-19', status: '正常', cls: 'ok' },
      { id: 'm2', name: '苏晓', email: 'suxiao@prismhub.cn', role: '运营', joined: '2026-05-08', status: '正常', cls: 'ok' },
      { id: 'm3', name: '周敏', email: 'zhoumin@prismhub.cn', role: '只读', joined: '2026-08-21', status: '正常', cls: 'ok' },
      { id: 'm4', name: '吴桐', email: 'wutong@prismhub.cn', role: '开发者', joined: '2026-10-03', status: '已停用', cls: 'off' }
    ],
    notify: { email_enabled: false, email_addr: '', webhook_enabled: false, webhook_url: '', qq_enabled: false, qq_group: '' },
    settings: { api_base: '', log_level: 'info', timeout: '60' },
    publicKey: 'MFwwDQYJKoZIhvcNAQEBBQADSwAwSAJBAK7mQ2xF4tP9sN1vYhR8dU3cL6jW0aZ\n' +
      'B5eKpTgXnM2rS7yHqF4dC9vL1uJ8wE3oN6aRtYsQ0mP5bK2xH7fUcDw1vZo=\n' +
      '----- PrismHub License Public Key / DEMO -----'
  };

  /* ---------------- 图标 ---------------- */
  var ICONS = {
    license: '<rect x="4" y="4" width="16" height="16" rx="2"/><path d="M8 9h8M8 13h5"/>',
    node: '<rect x="3" y="4" width="18" height="6" rx="2"/><rect x="3" y="14" width="18" height="6" rx="2"/><path d="M7 7h.01M7 17h.01"/>',
    plugin: '<path d="M10 3v4M14 3v4M8 7h8v5a4 4 0 0 1-8 0z"/><path d="M12 16v5"/>',
    pulse: '<path d="M3 12h4l3-7 4 14 3-7h4"/>',
    bell: '<path d="M18 8a6 6 0 0 0-12 0c0 7-3 7-3 9h18c0-2-3-2-3-9"/><path d="M10 21h4"/>',
    plus: '<path d="M12 5v14M5 12h14"/>',
    refresh: '<path d="M20 11a8 8 0 1 0-2 6M20 5v6h-6"/>'
  };
  function icon(name) { return '<svg viewBox="0 0 24 24" aria-hidden="true">' + (ICONS[name] || ICONS.node) + '</svg>'; }

  /* ---------------- 路由表 ---------------- */
  var ROUTES = [
    { id: 'dashboard', title: '仪表盘', render: viewDashboard },
    { id: 'licenses', title: 'License 管理', render: viewLicenses },
    { id: 'nodes', title: '节点管理', render: viewNodes },
    { id: 'plugins', title: '插件管理', render: viewPlugins },
    { id: 'orders', title: '订单与支付', render: viewOrders },
    { id: 'team', title: '团队与权限', render: viewTeam },
    { id: 'notifications', title: '通知设置', render: viewNotifications },
    { id: 'settings', title: '系统设置', render: viewSettings }
  ];

  function esc(s) { return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;'); }
  function head(title, desc, actions) {
    return '<div class="view-head"><div><h2>' + title + '</h2><p>' + desc + '</p></div>' +
      (actions ? '<div class="view-actions">' + actions + '</div>' : '') + '</div>';
  }
  function badge(text, cls) { return '<span class="badge ' + (cls || '') + '"><span class="dot"></span>' + text + '</span>'; }

  /* ---------------- 视图模板 ---------------- */
  function viewDashboard() {
    var stats = MOCK.stats.map(function (s) {
      return '<div class="stat-card ' + s.tone + '"><div class="stat-icon">' + icon(s.icon) + '</div>' +
        '<div class="stat-label">' + s.label + '</div><div class="stat-value">' + s.value + '</div>' +
        '<div class="stat-sub">' + s.sub + '</div></div>';
    }).join('');
    var events = liveMode
      ? (liveEvents === null ? '<div class="panel-desc">事件加载失败，请检查连接后刷新。</div>' : (liveEvents.length ? liveEvents.map(function (e) {
          return '<div class="event-item"><span class="event-dot"></span><div class="event-main"><div class="event-text">' + esc(e.action) + ' · ' + esc(e.target) + '</div>' +
            '<div class="event-meta">' + esc(e.detail || '授权中心事件') + '</div></div><div class="event-time">' + esc(e.time ? new Date(e.time * 1000).toLocaleString('zh-CN') : '—') + '</div></div>';
        }).join('') : '<div class="panel-desc">暂无可展示的账户事件。</div>'))
      : MOCK.events.map(function (e) {
          return '<div class="event-item"><span class="event-dot ' + (e.dot || '') + '"></span>' +
            '<div class="event-main"><div class="event-text">' + e.text + '</div>' +
            '<div class="event-meta">' + e.meta + '</div></div><div class="event-time">' + e.time + '</div></div>';
        }).join('');
    return head('仪表盘', liveMode ? (liveDataPartial ? '概览你的授权与订单情况 · 部分数据不可用' : '概览你的授权与订单情况 · 已连接授权中心') : '概览你的授权、节点与调用情况 · 数据为演示用模拟数据',
      '<button class="btn btn-primary" data-toast="演示环境，操作已记录">导出概览' + icon('plus') + '</button>') +
      '<div class="stat-grid">' + stats + '</div>' +
      '<div class="grid grid-2" style="margin-top:20px">' +
        '<div class="panel"><div class="panel-head"><h3 class="panel-title">最近事件</h3>' +
          '<span class="badge info">实时</span></div><div class="panel-body"><div class="event-list">' + events + '</div></div></div>' +
        '<div class="panel"><div class="panel-head"><h3 class="panel-title">网关运行状态</h3></div>' +
          '<div class="panel-body"><div class="panel-desc">授权中心接口不提供网关运行指标；延迟、成功率、请求量和路由可用数均无法在此验证，请到网关运行监控查看。</div></div></div>' +
      '</div>';
  }

  function liveListNotice(key, label) {
    if (!liveMode || liveListState[key] === null) return liveMode ? '<div class="panel-desc">' + label + '加载失败，请检查连接后刷新。</div>' : '';
    return liveListState[key].length ? '' : '<div class="panel-desc">暂无' + label + '。</div>';
  }

  function viewLicenses() {
    var rows = MOCK.licenses.map(function (l) {
      var frozen = l.status === '已冻结';
      var actions = '<button class="btn btn-sm ' + (frozen ? 'btn-ghost' : 'btn-danger') + '" data-toast="演示环境，操作已记录">' +
        (frozen ? '解冻' : '冻结') + '</button>' +
        '<button class="btn btn-sm btn-ghost" data-toast="演示环境，操作已记录">续期</button>' +
        '<button class="btn btn-sm btn-link" data-offline="' + l.id + '">离线激活</button>';
      return '<tr><td class="mono">' + l.id + '</td><td>' + l.sku + '</td><td class="mono">' + l.nodes + ' 个</td>' +
        '<td class="mono">' + l.expire + '</td><td>' + badge(l.status, l.cls) + '</td>' +
        '<td><div class="row-actions">' + actions + '</div></td></tr>';
    }).join('');
    return head('License 管理', '管理授权凭证、节点配额与到期时间',
      '<button class="btn btn-primary" data-toast="演示环境，操作已记录">' + icon('plus') + '新建 License</button>') +
      liveListNotice('licenses', '授权') +
      '<div class="panel"><div class="panel-head"><h3 class="panel-title">授权列表</h3><span class="badge">共 ' + MOCK.licenses.length + ' 条</span></div>' +
      '<div class="table-wrap"><table class="data-table"><thead><tr><th>lic_id</th><th>SKU</th><th>节点数</th><th>到期</th><th>状态</th><th>操作</th></tr></thead>' +
      '<tbody>' + (rows || '<tr><td colspan="6">暂无授权记录</td></tr>') + '</tbody></table></div></div>';
  }

  function viewNodes() {
    var cards = MOCK.nodes.map(function (n) {
      return '<div class="node-card"><div class="card-top"><div><div class="card-name">' +
        badge(n.online === null ? '已绑定（在线状态未知）' : (n.online ? '在线' : '离线'), n.online === null ? 'info' : (n.online ? 'ok' : 'off')) + esc(n.id) + '</div>' +
        '<div class="card-id">' + esc(n.region) + '</div></div>' + icon('node') + '</div>' +
        '<div class="card-meta"><div class="row"><span class="k">版本</span><span class="v">' + esc(n.version) + '</span></div>' +
        '<div class="row"><span class="k">最后心跳</span><span class="v">' + esc(n.beat) + '</span></div>' +
        '<div class="row"><span class="k">平均延迟</span><span class="v">' + esc(n.latency) + '</span></div></div>' +
        '<div class="card-actions"><button class="btn btn-sm btn-ghost" data-toast="演示环境，操作已记录">详情</button>' +
        '<button class="btn btn-sm btn-ghost" data-toast="演示环境，操作已记录">重启</button>' +
        '<button class="btn btn-sm btn-danger" data-toast="演示环境，操作已记录">移除</button></div></div>';
    }).join('');
    if (!cards) cards = '<div class="panel-desc">暂无已绑定设备。</div>';
    return head('节点管理', '部署在各区域的边缘节点与运行时状态',
      '<button class="btn btn-primary" data-toast="演示环境，操作已记录">' + icon('plus') + '添加节点</button>') +
      liveListNotice('devices', '设备') + '<div class="grid grid-3">' + cards + '</div>';
  }

  function viewPlugins() {
    if (liveMode) {
      var cards = (livePluginManifest || []).map(function (p) {
        var ok = p.allowed !== false && p.compatible !== false;
        var denyMsg = p.message || (p.compatible === false ? '核心版本低于插件要求，请升级网关' : '当前套餐不含该插件，请升级');
        var size = p.size ? (p.size >= 1048576 ? (p.size / 1048576).toFixed(1) + ' MB' : Math.round(p.size / 1024) + ' KB') : '—';
        var gray = p.rollout_hit ? ('灰度命中 · ' + p.target_version) : (p.stable_version ? '稳定版' : '候选版');
        return '<div class="plugin-card"><div class="card-top"><div style="display:flex;gap:12px;align-items:center">' +
          '<div class="plugin-icon">' + esc((p.name || 'P').slice(0, 1).toUpperCase()) + '</div><div><div class="card-name">' + esc(p.display_name || p.name) + '</div>' +
          '<div class="card-id">' + esc(p.version) + ' · ' + esc(p.required_sku || '免费') + '</div></div></div>' +
          badge(ok ? '已授权 · 已签名' : (p.compatible === false ? '核心版本偏低' : '套餐不含'), ok ? 'ok' : 'warn') + '</div>' +
          '<p class="plugin-desc">' + esc(p.description || '由授权中心签名分发的独立进程插件') + '</p>' +
          '<div class="card-meta" style="font-size:12px;color:var(--muted);display:grid;gap:4px;margin-bottom:12px">' +
          '<div>SHA256 · ' + esc((p.sha256 || '').slice(0, 16)) + '…　大小 · ' + esc(size) + '</div>' +
          '<div>发布 · ' + esc(gray) + '　签名 · ' + esc(p.kid || 'k1') + '</div></div>' +
          '<div class="card-actions">' +
          (ok ? '<a class="btn btn-sm btn-primary" href="' + esc(p.url) + '" target="_blank" rel="noopener">下载签名包</a>' : '<span class="badge warn">' + esc(denyMsg) + '</span>') +
          '<button class="btn btn-sm btn-ghost" style="margin-left:auto" data-toast="插件由网关验签后以独立进程加载">加载说明</button>' +
          '</div></div>';
      }).join('');
      return head('插件管理', '授权中心签名分发 · SKU 门控 · 灰度版本（实时）',
        '<button class="btn btn-ghost" data-refresh-plugins>' + icon('refresh') + '检查更新</button>' +
        '<button class="btn btn-primary" data-refresh-plugins>' + icon('plus') + '刷新插件清单</button>') +
        (livePluginManifestState !== 'ok'
          ? '<div class="panel-desc">' + (livePluginManifestState === 'failed' ? '插件清单加载失败，请检查连接后刷新。' : '当前账号没有可用于查询插件清单的 License SKU。') + '</div>'
          : (livePluginManifest.length ? '<div class="grid grid-3">' + cards + '</div>' : '<div class="panel-desc">当前没有可用插件发行包。</div>'));
    }
    var cards = MOCK.plugins.map(function (p, i) {
      return '<div class="plugin-card"><div class="card-top"><div style="display:flex;gap:12px;align-items:center">' +
        '<div class="plugin-icon">' + esc(p.icon) + '</div><div><div class="card-name">' + esc(p.name) + '</div>' +
        '<div class="card-id">' + esc(p.version) + ' · ' + esc(p.meta) + '</div></div></div>' +
        badge(p.on ? '已启用' : '已停用', p.on ? 'ok' : 'off') + '</div>' +
        '<p class="plugin-desc">' + esc(p.desc) + '</p><div class="card-actions">' +
        '<label class="switch"><input type="checkbox" data-plugin-toggle="' + i + '" ' + (p.on ? 'checked' : '') + '><span class="switch-track"></span></label>' +
        '<span class="badge">' + (p.on ? '启用' : '停用') + '</span>' +
        '<button class="btn btn-sm btn-ghost" style="margin-left:auto" data-toast="演示环境，操作已记录">回滚到上一版本</button></div></div>';
    }).join('');
    return head('插件管理', '已安装插件的版本、启用状态与回滚操作',
      '<button class="btn btn-ghost" data-toast="演示环境，操作已记录">' + icon('refresh') + '检查更新</button>' +
      '<button class="btn btn-primary" data-toast="演示环境，操作已记录">' + icon('plus') + '安装插件</button>') +
      '<div class="grid grid-3">' + cards + '</div>';
  }

  function viewOrders() {
    var rows = MOCK.orders.map(function (o) {
      return '<tr><td class="mono">' + o.id + '</td><td>' + o.item + '</td><td class="mono">' + o.amount + '</td>' +
        '<td>' + o.pay + '</td><td class="mono">' + o.date + '</td><td>' + badge(o.status, o.cls) + '</td>' +
        '<td><button class="btn btn-sm btn-link" data-toast="演示环境，操作已记录">查看详情</button></td></tr>';
    }).join('');
    if (!rows) rows = '<tr><td colspan="7">暂无订单记录</td></tr>';
    return head('订单与支付', '历史订单、支付方式与退款状态',
      '<button class="btn btn-ghost" data-toast="演示环境，操作已记录">申请发票</button>') +
      liveListNotice('orders', '订单') +
      '<div class="panel"><div class="panel-head"><h3 class="panel-title">订单记录</h3><span class="badge">共 ' + MOCK.orders.length + ' 条</span></div>' +
      '<div class="table-wrap"><table class="data-table"><thead><tr><th>订单号</th><th>商品</th><th>金额</th><th>支付方式</th><th>日期</th><th>状态</th><th>操作</th></tr></thead>' +
      '<tbody>' + rows + '</tbody></table></div></div>';
  }

  function viewTeam() {
    var roles = ['管理员', '开发者', '运营', '只读'];
    var members = MOCK.members || [];
    var rows = members.map(function (m) {
      var opts = roles.map(function (r) { return '<option value="' + r + '" ' + (m.role === r ? 'selected' : '') + '>' + r + '</option>'; }).join('');
      var roleCell = m.owner
        ? '<span class="badge info">' + esc(m.role) + '</span>'
        : '<select data-role-change="' + esc(m.id || '') + '" class="field-select" style="background:var(--bg);border:1px solid var(--border);color:var(--text);border-radius:8px;padding:6px 10px;font-size:12px;outline:none">' + opts + '</select>';
      var statusCls = (m.status || '正常') === '正常' ? 'ok' : 'off';
      var actionCell = m.owner
        ? '<span class="badge info">所有者</span>'
        : '<button class="btn btn-sm btn-link" data-team-remove="' + esc(m.id || '') + '">移除</button>';
      return '<tr><td>' + esc(m.name) + '</td><td class="mono">' + esc(m.email || '—') + '</td>' +
        '<td>' + roleCell + '</td><td class="mono">' + esc(m.joined || '—') + '</td>' +
        '<td>' + badge(m.status || '正常', statusCls) + '</td><td>' + actionCell + '</td></tr>';
    }).join('');
    var roleOpts = roles.map(function (r) { return '<option value="' + r + '" ' + (r === '只读' ? 'selected' : '') + '>' + r + '</option>'; }).join('');
    var inviteForm = '<div class="panel" style="margin-top:18px"><div class="panel-head"><h3 class="panel-title">邀请成员</h3><span class="badge info">保存至授权中心</span></div>' +
      '<div class="panel-body"><div class="form-grid">' +
        '<div class="field"><label>姓名 <span class="required">*</span></label><input id="teamName" type="text" placeholder="成员姓名" autocomplete="off"></div>' +
        '<div class="field"><label>邮箱 <span class="required">*</span></label><input id="teamEmail" type="email" placeholder="name@example.com" autocomplete="off"></div>' +
        '<div class="field"><label>角色</label><select id="teamRole">' + roleOpts + '</select></div>' +
      '</div><div class="form-actions"><button class="btn btn-primary" data-team-add>' + icon('plus') + '邀请成员</button></div></div></div>';
    return head('团队与权限', '成员管理、角色分配与访问控制（按账号隔离）', '') +
      '<div class="panel"><div class="panel-head"><h3 class="panel-title">团队成员</h3><span class="badge">共 ' + members.length + ' 人</span></div>' +
      '<div class="table-wrap"><table class="data-table"><thead><tr><th>姓名</th><th>邮箱</th><th>角色</th><th>加入时间</th><th>状态</th><th>操作</th></tr></thead>' +
      '<tbody>' + (rows || '<tr><td colspan="6">暂无成员</td></tr>') + '</tbody></table></div></div>' + inviteForm;
  }

  function viewNotifications() {
    var n = MOCK.notify || {};
    var rows = [
      { key: 'email', title: '邮件通知', desc: '接收告警与账单提醒', on: !!n.email_enabled, field: 'email_addr', val: n.email_addr || '', label: '接收邮箱', ph: 'ops@example.com' },
      { key: 'webhook', title: 'Webhook 回调', desc: '向自定义地址推送 JSON 通知（支持钉钉 / 企业微信机器人）', on: !!n.webhook_enabled, field: 'webhook_url', val: n.webhook_url || '', label: 'Webhook 地址', ph: 'https://example.com/hook' },
      { key: 'qq', title: 'QQ 机器人', desc: '通过网关侧机器人推送告警与日报', on: !!n.qq_enabled, field: 'qq_group', val: n.qq_group || '', label: '通知群组', ph: '群组名称或编号' }
    ].map(function (r) {
      return '<div class="setting-row"><div class="setting-info"><h4>' + r.title + '</h4><p>' + r.desc + '</p></div>' +
        '<label class="switch"><input type="checkbox" data-notify-toggle="' + r.key + '" ' + (r.on ? 'checked' : '') + '><span class="switch-track"></span></label></div>' +
        '<div class="field" style="padding:12px 0 4px"><label>' + r.label + '</label><input type="text" value="' + esc(r.val) + '" placeholder="' + esc(r.ph) + '" data-notify-field="' + r.field + '"></div>';
    }).join('');
    return head('通知设置', '配置告警与提醒的投递渠道（保存后由授权中心持久化）',
      '<button class="btn btn-primary" data-notify-save>保存设置</button>') +
      '<div class="panel"><div class="panel-head"><h3 class="panel-title">通知渠道</h3><span class="badge info">3 个渠道</span></div>' +
      '<div class="panel-body">' + rows + '<div class="form-actions"><button class="btn btn-ghost" data-notify-test>发送测试通知</button>' +
      '<button class="btn btn-primary" data-notify-save>保存设置</button></div></div></div>';
  }

  function viewSettings() {
    var st = MOCK.settings || {};
    var apiBase = st.api_base || '';
    var logLevel = st.log_level || 'info';
    var timeout = st.timeout || '60';
    var levels = ['info', 'warn', 'error', 'debug'].map(function (l) { return '<option value="' + l + '" ' + (logLevel === l ? 'selected' : '') + '>' + l + '</option>'; }).join('');
    var kid = String(MOCK.publicKey || '').split(' ')[0] || '—';
    return head('系统设置', '网关接入信息、公钥与密钥安全策略',
      '<button class="btn btn-primary" data-user-settings-save>保存设置</button>') +
      '<div class="grid grid-2">' +
        '<div class="panel"><div class="panel-head"><h3 class="panel-title">接入信息</h3><span class="badge info">个人设置</span></div><div class="panel-body">' +
          '<div class="field"><label>API 地址</label><input type="text" value="' + esc(apiBase) + '" placeholder="https://api.prismhub.cn/v1" data-setting="api_base"></div>' +
          '<div class="field"><label>日志级别</label><select data-setting="log_level">' + levels + '</select></div>' +
          '<div class="field"><label>请求超时（秒）</label><input type="number" value="' + esc(timeout) + '" min="5" max="600" data-setting="timeout"></div>' +
          '<div class="form-actions"><button class="btn btn-primary" data-user-settings-save>保存设置</button></div>' +
        '</div></div>' +
        '<div class="panel"><div class="panel-head"><h3 class="panel-title">License 公钥</h3><span class="badge ' + (liveMode && !MOCK.publicKey ? 'warn' : 'cyan') + '">' + (liveMode && !MOCK.publicKey ? '暂不可用' : '已部署') + '</span></div><div class="panel-body">' +
          (liveMode && !MOCK.publicKey ? '<div class="panel-desc">公钥加载失败或响应格式异常，请检查授权中心连接后刷新。</div>' : '') +
          '<div class="code" id="pubkeyText">' + esc(MOCK.publicKey || '—') + '</div>' +
          '<div class="panel-desc" style="margin-top:14px">用于离线校验授权签名，请勿泄露私钥部分；公钥由授权中心实时下发。</div>' +
        '</div></div>' +
      '</div>' +
      '<div class="panel" style="margin-top:20px"><div class="panel-head"><h3 class="panel-title">密钥安全</h3>' + badge('由授权中心统一管理', 'info') + '</div>' +
      '<div class="panel-body"><div class="kv"><div class="k">签名算法</div><div class="v">Ed25519</div>' +
      '<div class="k">密钥标识</div><div class="v mono">' + esc(kid) + '</div><div class="k">轮换策略</div><div class="v">在运营后台统一轮换并同步网关</div></div>' +
      '</div></div>' +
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
            '<input type="password" id="cPwOld" autocomplete="current-password" placeholder="请输入当前密码"></div>' +
          '<div class="form-grid">' +
            '<div class="field"><label>新密码 <span class="required">*</span></label>' +
              '<input type="password" id="cPwNew" autocomplete="new-password" placeholder="至少 8 位"></div>' +
            '<div class="field"><label>确认新密码 <span class="required">*</span></label>' +
              '<input type="password" id="cPwNew2" autocomplete="new-password" placeholder="再次输入新密码"></div>' +
          '</div>' +
          '<p class="panel-desc">修改成功后当前会话保持有效；忘记密码需联系管理员在授权中心重置。</p>' +
          '<div class="form-actions"><button class="btn btn-primary" data-pw-change>修改密码</button></div>' +
        '</div></div>' +
      '<div class="panel"><div class="panel-head"><h3 class="panel-title">访问控制</h3>' + badge('已登录', 'ok') + '</div>' +
        '<div class="panel-body"><div class="kv">' +
          '<div class="k">账号角色</div><div class="v">' + esc((A && A.getRole && A.getRole()) || '—') + '</div>' +
          '<div class="k">会话有效期</div><div class="v">24 小时</div>' +
          '<div class="k">登录保护</div><div class="v">连续失败 5 次暂停尝试</div></div>' +
          '<p class="panel-desc">所有接口请求均携带 Bearer 会话令牌，登录失败会按指数退避临时锁定。</p>' +
        '</div></div>' +
      '</div>';
  }

  function submitPasswordChange() {
    var A = window.PHAPI;
    var oldEl = document.getElementById('cPwOld');
    var newEl = document.getElementById('cPwNew');
    var new2El = document.getElementById('cPwNew2');
    var oldPw = oldEl ? oldEl.value : '';
    var newPw = newEl ? newEl.value : '';
    var new2 = new2El ? new2El.value : '';
    if (!oldPw || !newPw) { toast('请填写完整', '当前密码与新密码均为必填项'); return; }
    if (newPw.length < 8) { toast('新密码过短', '新密码至少 8 个字符'); return; }
    if (newPw !== new2) { toast('两次输入不一致', '请重新确认新密码'); return; }
    if (oldPw === newPw) { toast('新密码未变更', '新密码不能与当前密码相同'); return; }
    if (!A || !A.changePassword) { toast('无法修改密码', 'API 客户端未加载'); return; }
    if (A.isDemoMode && A.isDemoMode()) { toast('演示环境不支持修改密码', '请登录真实账号后再试'); return; }
    A.changePassword(oldPw, newPw).then(function () {
      if (oldEl) oldEl.value = '';
      if (newEl) newEl.value = '';
      if (new2El) new2El.value = '';
      toast('密码已修改', '下次登录请使用新密码');
    }).catch(function (e) {
      toast('修改失败', (e && e.message) || '请确认当前密码是否正确');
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
    document.title = route.title + ' · PrismHub';
    navItems.forEach(function (a) { a.classList.toggle('active', a.getAttribute('data-route') === route.id); });
    viewEl.innerHTML = route.render();
    document.getElementById('sidebar').classList.remove('nav-open');
    window.scrollTo(0, 0);
  }

  function toast(title, desc) {
    var stack = document.getElementById('toastStack');
    var el = document.createElement('div');
    el.className = 'toast';
    el.innerHTML = '<div class="t-title">' + esc(title) + '</div>' + (desc ? '<div class="t-desc">' + esc(desc) + '</div>' : '');
    stack.appendChild(el);
    setTimeout(function () {
      el.style.opacity = '0'; el.style.transform = 'translateY(6px)'; el.style.transition = 'opacity .25s, transform .25s';
      setTimeout(function () { if (el.parentNode) el.parentNode.removeChild(el); }, 260);
    }, 2600);
  }

  function openModal(opts) {
    document.getElementById('modalTitle').textContent = opts.title;
    document.getElementById('modalBody').innerHTML = opts.body || '';
    document.getElementById('modalFoot').innerHTML = opts.foot ||
      '<button class="btn btn-ghost" data-modal-close>取消</button><button class="btn btn-primary" data-modal-confirm>确认</button>';
    document.getElementById('modalMask').classList.remove('hidden');
  }
  function closeModal() { document.getElementById('modalMask').classList.add('hidden'); }

  function openOfflineModal(licId) {
    openModal({
      title: '离线激活 · ' + licId,
      body: '<div class="field"><label>License ID</label><input type="text" value="' + esc(licId) + '" readonly></div>' +
        '<div class="field"><label>机器码</label><input type="text" placeholder="请输入待激活设备的机器码" data-offline-machine></div>' +
        '<div class="field"><label>激活码</label><textarea readonly>PH-OFF-DEMO-8F3A-2C19-7B4E-0051\n（演示环境：激活码由授权中心签发）</textarea></div>' +
        '<div class="panel-desc">将机器码提交至授权中心获取激活码，导入后即可在无网络环境激活。</div>',
      foot: '<button class="btn btn-ghost" data-modal-close>取消</button><button class="btn btn-primary" data-modal-confirm>确认激活</button>'
    });
  }

  document.addEventListener('click', function (e) {
    var t = e.target;
    if (t.closest('[data-pw-change]')) { submitPasswordChange(); return; }
    var offline = t.closest('[data-offline]');
    if (offline) { openOfflineModal(offline.getAttribute('data-offline')); return; }
    if (t.closest('[data-toast]')) { toast('演示环境，操作已记录', '该操作已写入演示日志'); return; }
    if (t.closest('#modalClose') || t.closest('[data-modal-close]') || t.id === 'modalMask') { closeModal(); return; }
    if (t.closest('[data-modal-confirm]')) { closeModal(); toast('演示环境，操作已记录', '离线激活请求已记录'); return; }
    if (t.closest('[data-team-add]')) { submitTeamAdd(); return; }
    if (t.closest('[data-team-remove]')) { removeTeamMember(t.closest('[data-team-remove]').getAttribute('data-team-remove')); return; }
    if (t.closest('[data-notify-save]')) { saveNotify(); return; }
    if (t.closest('[data-notify-test]')) { testNotify(); return; }
    if (t.closest('[data-user-settings-save]')) { saveUserSettings(); return; }
    if (t.closest('#bellBtn')) { toast('演示环境，操作已记录', '暂无新通知'); return; }
    if (t.closest('#userBtn')) { toast('演示环境，操作已记录', '账号菜单在演示环境不可用'); return; }
    if (t.closest('#menuToggle')) { document.getElementById('sidebar').classList.toggle('nav-open'); return; }
  });

  document.addEventListener('change', function (e) {
    var t = e.target;
    if (t.closest('[data-refresh-plugins]')) { toast('正在刷新插件清单', '从授权中心重新拉取签名包与灰度规则'); applyLiveData(); return; }
    if (t.hasAttribute('data-plugin-toggle')) { toast('演示环境，操作已记录', '插件启用状态变化已记录'); return; }
    if (t.hasAttribute('data-notify-toggle')) { return; } // 开关状态在点击保存时统一提交
    if (t.hasAttribute('data-role-change')) { changeMemberRole(t.getAttribute('data-role-change'), t.value); return; }
  });

  document.addEventListener('keydown', function (e) { if (e.key === 'Escape') closeModal(); });
  window.addEventListener('hashchange', render);

  if (!window.location.hash) { window.location.hash = '#/dashboard'; }

  /* ===== API 桥接：登录后拉取真实数据覆盖 MOCK，失败保持演示数据 ===== */
  var API = window.PHAPI;
  var liveMode = false;
  var livePluginManifest = null;
  var livePluginManifestState = 'unavailable';
  var liveEvents = null;
  var liveListState = { licenses: null, orders: null, devices: null, plugins: null };
  var liveDataPartial = false;
  function applyLiveData() {
    if (!API) return Promise.resolve(false);
    return Promise.all([
      API.getSummary().catch(function () { return null; }),
      API.getLicenses().catch(function () { return null; }),
      API.getOrders().catch(function () { return null; }),
      API.getDevices().catch(function () { return null; }),
      API.getEvents ? API.getEvents().catch(function () { return null; }) : Promise.resolve(null),
      API.getPlugins().catch(function () { return null; }),
      API.getPublicKey().catch(function () { return null; }),
      API.getTeam ? API.getTeam().catch(function () { return null; }) : Promise.resolve(null),
      API.getNotifyPrefs ? API.getNotifyPrefs().catch(function () { return null; }) : Promise.resolve(null),
      API.getUserSettings ? API.getUserSettings().catch(function () { return null; }) : Promise.resolve(null)
    ]).then(function (r) {
      var sum = r[0], lics = r[1], orders = r[2], devs = r[3], events = r[4], plugs = r[5], pub = r[6];
      var team = r[7], notify = r[8], uset = r[9];
      liveMode = true;
      liveEvents = Array.isArray(events) ? events : null;
      liveListState.licenses = Array.isArray(lics) ? lics : null;
      liveListState.orders = Array.isArray(orders) ? orders : null;
      liveListState.devices = Array.isArray(devs) ? devs : null;
      liveListState.plugins = Array.isArray(plugs) ? plugs : null;
      var summaryValid = !!(sum && typeof sum.licenses === 'number' && isFinite(sum.licenses) &&
        typeof sum.devices === 'number' && isFinite(sum.devices) &&
        typeof sum.orders === 'number' && isFinite(sum.orders));
      liveDataPartial = !summaryValid || !Array.isArray(lics) || !Array.isArray(orders) || !Array.isArray(devs) || !Array.isArray(events) || !Array.isArray(plugs) ||
        !(pub && typeof pub.public_key === 'string') || !(Array.isArray(team)) || !(notify && typeof notify === 'object') || !(uset && typeof uset === 'object');
      if (!Array.isArray(lics)) MOCK.licenses = [];
      if (!Array.isArray(orders)) MOCK.orders = [];
      if (!Array.isArray(devs)) MOCK.nodes = [];
      if (!Array.isArray(plugs)) MOCK.plugins = [];
      if (!summaryValid) MOCK.stats = MOCK.stats.map(function (s) { return { label: s.label, value: '—', sub: '统计加载失败或响应格式异常', icon: s.icon, tone: s.tone }; });
      if (!(pub && typeof pub.public_key === 'string')) MOCK.publicKey = '';
      if (Array.isArray(team)) applyTeam(team); else MOCK.members = [];
      if (notify && typeof notify === 'object' && !Array.isArray(notify)) MOCK.notify = notify;
      else MOCK.notify = { email_enabled: false, email_addr: '', webhook_enabled: false, webhook_url: '', qq_enabled: false, qq_group: '' };
      if (uset && typeof uset === 'object' && !Array.isArray(uset)) MOCK.settings = uset;
      else MOCK.settings = { api_base: '', log_level: 'info', timeout: '60' };
      if (summaryValid) {
        MOCK.stats[0].value = String(sum.licenses);
        MOCK.stats[1].value = String(sum.devices);
        MOCK.stats[2].value = String(Array.isArray(plugs) ? plugs.length : '—');
        MOCK.stats[3].value = String(sum.orders);
      }
      if (Array.isArray(lics)) {
        MOCK.licenses = lics.map(function (l) {
          return { id: l.lic_id, sku: l.sku, nodes: l.node_limit, expire: (l.expires_at ? new Date(l.expires_at * 1000).toISOString().slice(0, 10) : '—'),
            status: l.status === 'active' ? '有效' : l.status === 'revoked' ? '已撤销' : l.status === 'frozen' ? '已冻结' : l.status === 'grace' ? '宽限期' : '已过期',
            cls: l.status === 'active' ? 'ok' : l.status === 'grace' ? 'warn' : 'off' };
        });
      }
      if (Array.isArray(devs)) {
        MOCK.nodes = devs.map(function (d) {
          return { id: d.machine_id, region: d.sku || '已绑定设备', online: null, version: '—', beat: d.last_heartbeat_at ? new Date(d.last_heartbeat_at * 1000).toLocaleString('zh-CN') : '从未', latency: '—', licenseStatus: d.status };
        });
      }
      if (Array.isArray(orders)) {
        MOCK.orders = orders.map(function (o) {
          return { id: o.order_id, item: o.sku || '—', amount: '¥' + (o.amount || 0),
            pay: '在线支付', date: o.created_at ? new Date(o.created_at * 1000).toISOString().slice(0, 10) : '—',
            status: o.paid ? '已支付' : '待支付', cls: o.paid ? 'ok' : 'warn' };
        });
      }
      if (Array.isArray(plugs)) {
        MOCK.plugins = plugs.map(function (x) {
          return { name: x.display_name || x.name, icon: (x.name || 'P').slice(0, 1).toUpperCase(), version: x.version || '—', on: true,
            meta: x.required_sku || '免费', desc: x.description || '' };
        });
      }
      if (pub) {
        MOCK.publicKey = (pub.kid ? pub.kid + ' · ' : '') + (pub.public_key || '');
        var st = document.getElementById('pubkeyText');
        if (st) st.textContent = MOCK.publicKey;
      }
      // 按当前账号首个有效 License 的 SKU 拉取实时插件清单（含门控与灰度命中）。
      var userSku = '';
      if (lics && lics.length) {
        for (var i = 0; i < lics.length; i++) {
          if (lics[i].status === 'active' && lics[i].sku) { userSku = lics[i].sku; break; }
        }
        if (!userSku) userSku = lics[0].sku || '';
      }
      var manifestAvailable = !!(API.getPluginManifest && userSku);
      var mfPromise = manifestAvailable
        ? API.getPluginManifest(userSku).catch(function () { return null; })
        : Promise.resolve(null);
      return mfPromise.then(function (mf) {
        livePluginManifestState = !Array.isArray(lics) ? 'failed' :
          (!API.getPluginManifest || !userSku ? 'unavailable' :
            (mf && Array.isArray(mf.plugins) ? 'ok' : 'failed'));
        livePluginManifest = livePluginManifestState === 'ok' ? mf.plugins : null;
        if (livePluginManifest !== null) {
          MOCK.plugins = livePluginManifest.map(function (x) {
            return { name: x.display_name || x.name, icon: (x.name || 'P').slice(0, 1).toUpperCase(),
              version: x.version || '—', on: x.allowed !== false, meta: x.required_sku || '免费',
              desc: x.description || '' };
          });
        } else {
          MOCK.plugins = [];
        }
        liveDataPartial = liveDataPartial || livePluginManifestState !== 'ok';
        updateChrome();
        render();
        return true;
      });
    });
  }
  /* ----- 团队 / 通知 / 个人设置：真实调用授权中心接口 ----- */
  function applyTeam(list) {
    MOCK.members = (list || []).map(function (m) {
      var status = m.status || '正常';
      return {
        id: m.id, name: m.name, email: m.email || '—', role: m.role, owner: !!m.owner,
        joined: m.joined_at ? new Date(m.joined_at * 1000).toISOString().slice(0, 10) : '—',
        status: status, cls: status === '正常' ? 'ok' : 'off'
      };
    });
  }
  function submitTeamAdd() {
    var nameEl = document.getElementById('teamName');
    var emailEl = document.getElementById('teamEmail');
    var roleEl = document.getElementById('teamRole');
    var payload = {
      name: (nameEl && nameEl.value ? nameEl.value : '').trim(),
      email: (emailEl && emailEl.value ? emailEl.value : '').trim(),
      role: (roleEl && roleEl.value) || '只读'
    };
    if (!payload.name || !payload.email) { toast('请填写完整', '姓名与邮箱均为必填项', 'warn'); return; }
    if (!API || !liveMode) { toast('演示环境，操作已记录', '成员邀请已记录'); return; }
    API.addTeamMember(payload).then(function () {
      toast('已邀请', payload.email + ' 已加入团队（' + payload.role + '）');
      return API.getTeam();
    }).then(function (list) { applyTeam(list); render(); })
      .catch(function (e) { toast('邀请失败', (e && e.message) || '请稍后重试', 'warn'); });
  }
  function changeMemberRole(id, role) {
    if (!API || !liveMode) { toast('演示环境，操作已记录', '成员角色变更已记录'); return; }
    API.updateTeamMember(id, { role: role }).then(function () {
      toast('角色已更新', '成员角色已变更为 ' + role);
      return API.getTeam();
    }).then(function (list) { applyTeam(list); render(); })
      .catch(function (e) { toast('更新失败', (e && e.message) || '请稍后重试', 'warn'); });
  }
  function removeTeamMember(id) {
    if (!API || !liveMode) { toast('演示环境，操作已记录', '移除成员已记录'); return; }
    API.removeTeamMember(id).then(function () {
      toast('已移除', '成员已从团队移除');
      return API.getTeam();
    }).then(function (list) { applyTeam(list); render(); })
      .catch(function (e) { toast('移除失败', (e && e.message) || '请稍后重试', 'warn'); });
  }
  function collectNotifyForm() {
    var field = function (name) {
      var el = document.querySelector('[data-notify-field="' + name + '"]');
      return el ? String(el.value || '').trim() : '';
    };
    var checked = function (key) {
      var el = document.querySelector('[data-notify-toggle="' + key + '"]');
      return !!(el && el.checked);
    };
    return {
      email_enabled: checked('email'), email_addr: field('email_addr'),
      webhook_enabled: checked('webhook'), webhook_url: field('webhook_url'),
      qq_enabled: checked('qq'), qq_group: field('qq_group')
    };
  }
  function saveNotify() {
    var prefs = collectNotifyForm();
    if (!API || !liveMode) { toast('演示环境，操作已记录', '通知设置仅保存在当前页面'); return; }
    API.saveNotifyPrefs(prefs).then(function (saved) {
      MOCK.notify = saved || prefs; toast('已保存', '通知设置已持久化到授权中心'); render();
    }).catch(function (e) { toast('保存失败', (e && e.message) || '请检查填写内容', 'warn'); });
  }
  function testNotify() {
    if (!API || !liveMode) { toast('演示环境，操作已记录', '测试通知已记录'); return; }
    API.saveNotifyPrefs(collectNotifyForm()).then(function (saved) {
      MOCK.notify = saved || collectNotifyForm();
      return API.testNotify();
    }).then(function (res) {
      var done = !!(res && res.delivered);
      toast(done ? '测试通知已发送' : '已记录测试通知', (res && res.detail) || '', done ? '' : 'warn');
    }).catch(function (e) { toast('测试失败', (e && e.message) || '请检查通知配置', 'warn'); });
  }
  function saveUserSettings() {
    var val = function (key) {
      var el = document.querySelector('[data-setting="' + key + '"]');
      return el ? String(el.value || '').trim() : '';
    };
    var payload = { api_base: val('api_base'), log_level: val('log_level') || 'info', timeout: val('timeout') || '60' };
    if (!API || !liveMode) { toast('演示环境，操作已记录', '系统设置仅保存在当前页面'); return; }
    API.saveUserSettings(payload).then(function (saved) {
      MOCK.settings = saved || payload; toast('已保存', '个人设置已持久化到授权中心'); render();
    }).catch(function (e) { toast('保存失败', (e && e.message) || '请检查填写内容', 'warn'); });
  }

  function updateChrome() {
    var badge = document.getElementById('connBadge');
    if (badge) {
      badge.textContent = liveMode ? (liveDataPartial ? '部分连接' : '已连接') : '演示模式';
      badge.className = liveMode ? (liveDataPartial ? 'badge warn' : 'badge ok') : 'badge warn';
      badge.title = liveMode && liveDataPartial ? '部分数据接口失败或返回格式异常，相关列表不会显示演示数据。' : '';
    }
    var envTag = document.getElementById('envTag');
    if (envTag) envTag.textContent = liveMode ? '测试环境' : '演示环境';
    var name = (API && API.getUsername && API.getUsername()) || '演示用户';
    var role = (API && API.getRole && API.getRole && API.getRole()) || '';
    var u = document.getElementById('userName');
    var r = document.getElementById('userRole');
    var av = document.getElementById('userAvatar');
    if (u) u.textContent = name;
    if (r) r.textContent = role === 'demo' ? '演示模式' : (role || '管理员');
    if (av) av.textContent = name.slice(0, 1) || 'P';
  }
  updateChrome();
  if (API && API.isLoggedIn && API.isLoggedIn()) { applyLiveData(); }
  render();
})();
