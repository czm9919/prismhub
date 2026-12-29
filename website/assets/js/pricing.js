/* 定价计算器 */
(function () {
  'use strict';
  var nodes = document.getElementById('calc-nodes');
  if (!nodes) return;
  var out = document.getElementById('calc-nodes-val');
  
  var total = document.getElementById('calc-total');
  var detail = document.getElementById('calc-detail');

  function calc() {
    var n = parseInt(nodes.value, 10);
    out.textContent = n;
    var sum = 0;
    var parts = [];
    document.querySelectorAll('.chk input:checked').forEach(function (i) {
      var p = parseInt(i.getAttribute('data-price'), 10);
      sum += p * n;
      parts.push(i.getAttribute('data-name') + ' x' + n + ' = ¥' + (p * n));
    });
    total.textContent = '¥' + sum + ' / 月';
    detail.textContent = parts.length ? parts.join('  ·  ') : '未选择插件，仅社区版免费';
  }
  nodes.addEventListener('input', calc);
  document.querySelectorAll('.chk input').forEach(function (i) { i.addEventListener('change', calc); });
  calc();
})();
