(() => {
  'use strict';
  const root = document.documentElement;
  const key = 'ztapi.theme';
  function apply(theme) {
    root.dataset.theme = theme;
    const button = document.getElementById('theme-toggle');
    button.setAttribute('aria-label', theme === 'dark' ? '切换到亮色' : '切换到暗色');
    button.title = button.getAttribute('aria-label');
  }
  try { apply(window.localStorage.getItem(key) === 'light' ? 'light' : 'dark'); } catch { apply('dark'); }
  document.getElementById('theme-toggle').addEventListener('click', () => {
    const theme = root.dataset.theme === 'dark' ? 'light' : 'dark';
    apply(theme);
    try { window.localStorage.setItem(key, theme); } catch { /* theme still changes */ }
  });
})();
