/* 插件市场筛选 */
(function () {
  'use strict';
  var filters = document.querySelectorAll('.filter');
  if (!filters.length) return;
  filters.forEach(function (f) {
    f.addEventListener('click', function () {
      filters.forEach(function (x) { x.classList.remove('active'); });
      f.classList.add('active');
      var k = f.getAttribute('data-filter');
      document.querySelectorAll('.plugin').forEach(function (p) {
        var show = k === 'all' || p.getAttribute('data-cat') === k;
        p.classList.toggle('hidden', !show);
      });
    });
  });
})();
