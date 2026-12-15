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
  var ACCENTS = { indigo: true, steel: true, graphite: true };

  function matchesMedia(query) {
    return typeof window.matchMedia === 'function' && window.matchMedia(query).matches;
  }

  function readSaved() {
    try {
      return {
        theme: localStorage.getItem('theme') || '',
        accent: localStorage.getItem('accent') || '',
        animations: localStorage.getItem('animations') || '',
        density: localStorage.getItem('theme_density') || ''
      };
    } catch {
      // localStorage недоступен (приватный режим, заблокированные cookies) — системная тема и плотность
      return { theme: '', accent: '', animations: '', density: '' };
    }
  }

  function resolveTheme(raw) {
    var theme = raw === 'fog' ? 'light' : raw; // устаревший id «Тумана»
    if (Object.prototype.hasOwnProperty.call(THEMES, theme)) return theme;
    return matchesMedia('(prefers-color-scheme: dark)') ? 'charcoal' : 'light'; // AUTO_THEMES
  }

  function resolveDensity(raw) {
    if (raw === 'comfortable' || raw === 'compact') return raw;
    return matchesMedia('(max-width: 1024px)') ? 'compact' : 'comfortable';
  }

  function applyEarlyTheme(saved) {
    var theme = resolveTheme(saved.theme);
    var root = document.documentElement;
    root.setAttribute('data-theme', theme);
    root.setAttribute('data-scheme', THEMES[theme][0]);
    var meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.setAttribute('content', THEMES[theme][1]);
    if (Object.prototype.hasOwnProperty.call(ACCENTS, saved.accent)) {
      root.setAttribute('data-accent', saved.accent);
    }
    root.setAttribute('data-density', resolveDensity(saved.density));
    if (saved.animations === 'false') root.setAttribute('data-motion', 'reduced');
  }

  applyEarlyTheme(readSaved());
})();
