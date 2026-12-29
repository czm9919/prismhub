/* PrismHub 官网交互 */
(function () {
  'use strict';

  // 导航高亮
  var links = document.querySelectorAll('.nav-links a');
  var here = location.pathname.split('/').pop() || 'index.html';
  links.forEach(function (a) {
    var f = a.getAttribute('href');
    if (f === here || (here === '' && f === 'index.html')) a.classList.add('active');
  });

  // 复制到剪贴板
  document.addEventListener('click', function (e) {
    var el = e.target.closest('[data-copy]');
    if (!el) return;
    var text = el.getAttribute('data-copy') || el.textContent;
    if (navigator.clipboard) navigator.clipboard.writeText(text);
    var old = el.textContent;
    el.textContent = '已复制';
    setTimeout(function () { el.textContent = old; }, 1400);
  });

  // 沙盒：模拟一次请求经过网关
  var runBtn = document.getElementById('sandbox-run');
  if (runBtn) {
    runBtn.addEventListener('click', function () {
      var prompt = document.getElementById('sb-prompt').value.trim() || '你好，介绍一下你自己';
      var model = document.getElementById('sb-model').value;
      var plugin = document.getElementById('sb-plugin').checked;
      var log = document.getElementById('sb-log');
      var lines = [];
      var step = 0;
      log.innerHTML = '';
      function push(cls, text) {
        var span = document.createElement('span');
        if (cls) span.className = cls;
        span.textContent = text + '\n';
        log.appendChild(span);
      }
      function next() {
        step++;
        if (step === 1) push('', '> 请求进入 PrismHub 网关  [POST /v1/chat/completions]');
        if (step === 2) push('hi', '  [鉴权] API Key 校验通过 · 剩余额度 8,420');
        if (step === 3) push('', '  [路由] 目标模型 → ' + model);
        if (step === 4) push('pk', '  [渠道] 命中渠道 cn-02 · 延迟 184ms · 成本系数 0.72');
        if (step === 5 && plugin) push('pk', '  [插件] 风控插件 hook 通过 · 内容安全检测完成');
        if (step === 5 && !plugin) push('', '  [插件] 未启用插件');
        if (step === 6) push('ok', '  [响应] 200 OK · ' + prompt.slice(0, 20) + (prompt.length > 20 ? '…' : '') + ' · 共用 128 tokens');
        if (step < 6) setTimeout(next, 260);
        else push('', '\n> 完成。本地部署，数据不出你的服务器。');
      }
      push('', '> 运行中…\n');
      setTimeout(next, 120);
    });
  }

  // 架构图交互
  var archNodes = document.querySelectorAll('.arch .node');
  if (archNodes.length) {
    var detail = document.getElementById('arch-detail');
    var texts = {
      gateway: '网关核心：接收 OpenAI 兼容请求，完成鉴权、路由、计费。本地运行，AGPL 开源。',
      router: '路由引擎：按延迟、成本、可用性把请求分发到最优渠道，可云端下发策略。',
      billing: '计费引擎：按模型倍率与用量实时结算，支持额度预警与账单报表。',
      plugin: '插件运行时：独立进程加载商业插件，验签后执行，不链接核心代码。',
      cloud: 'PrismHub Cloud：授权、配置、插件市场、监控。只发策略，不碰你的密钥。',
      node: '节点：你部署的每一个网关实例。断网也能跑，恢复后自动补同步。'
    };
    archNodes.forEach(function (n) {
      n.addEventListener('click', function () {
        var k = n.getAttribute('data-node');
        archNodes.forEach(function (x) { x.style.opacity = x === n ? '1' : '.45'; });
        if (detail) detail.textContent = texts[k] || '';
      });
    });
  }
})();
