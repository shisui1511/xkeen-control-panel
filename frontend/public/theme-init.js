// Блокирующий скрипт первого кадра: ставит data-theme, data-scheme, data-accent и data-density до отрисовки.
// Внешний файл, потому что CSP запрещает inline-скрипты (script-src 'self').
// Список тем совпадает с THEMES в src/lib/theme.ts; источник правды
// при монтировании приложения — initTheme()/initAccent() в src/main.ts и initDensity() в src/stores.ts.
// Плотность (theme_density) валидируется по строгому белому списку ('comfortable' | 'compact'),
// в режиме auto вычисляется по (max-width: 1024px) без CLS; data-motion="reduced" — выключенные
// в настройках анимации (src/lib/motion.svelte.ts), чтобы первый кадр не успел ничего проиграть.
(function () {
  // id -> [схема, цвет строки браузера]
  var THEMES = {
    dark: ['dark', '#07182a'],
    charcoal: ['dark', '#000000'],
    dusk: ['dark', '#171b21'],
    amber: ['dark', '#0a0704'],
    light: ['light', '#22303d'] // «Туман»
  };
  var theme = '';
  var accent = '';
  var animations = '';
  var density = '';
  try {
    theme = localStorage.getItem('theme') || '';
    accent = localStorage.getItem('accent') || '';
    animations = localStorage.getItem('animations') || '';
    density = localStorage.getItem('theme_density') || '';
  } catch (e) {
    // localStorage недоступен (приватный режим, заблокированные cookies) — системная тема и плотность
  }
  if (theme === 'fog') theme = 'light'; // устаревший id «Тумана»
  var root = document.documentElement;
  if (!Object.prototype.hasOwnProperty.call(THEMES, theme)) {
    var prefersDark =
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-color-scheme: dark)').matches;
    theme = prefersDark ? 'charcoal' : 'light'; // AUTO_THEMES
  }
  root.setAttribute('data-theme', theme);
  root.setAttribute('data-scheme', THEMES[theme][0]);
  var meta = document.querySelector('meta[name="theme-color"]');
  if (meta) meta.setAttribute('content', THEMES[theme][1]);
  if (accent === 'indigo' || accent === 'steel' || accent === 'graphite') {
    root.setAttribute('data-accent', accent);
  }
  if (density !== 'comfortable' && density !== 'compact') {
    var isCompactViewport =
      typeof window.matchMedia === 'function' && window.matchMedia('(max-width: 1024px)').matches;
    density = isCompactViewport ? 'compact' : 'comfortable';
  }
  root.setAttribute('data-density', density);
  if (animations === 'false') root.setAttribute('data-motion', 'reduced');
})();
