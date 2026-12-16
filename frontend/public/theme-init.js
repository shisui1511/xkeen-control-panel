// Блокирующий скрипт первого кадра: ставит data-theme, data-scheme, data-accent,
// data-density, data-motion и lang до отрисовки (без CLS).
// Внешний файл, потому что CSP запрещает inline-скрипты (script-src 'self').
// Списки тем и акцентов совпадают с THEMES/ACCENTS в src/lib/theme.ts и styles/themes.css.
(function () {
  // id -> [схема, цвет строки браузера]
  var THEMES = {
    dark: ['dark', '#07182a'],
    charcoal: ['dark', '#000000'],
    dusk: ['dark', '#171b21'],
    amber: ['dark', '#0a0704'],
    light: ['light', '#22303d'] // «Туман»
  };
  var ACCENTS = ['blue', 'indigo', 'steel', 'graphite'];

  function readLS(key) {
    try {
      return localStorage.getItem(key) || '';
    } catch (e) {
      return '';
    }
  }

  function matchesMedia(query) {
    try {
      return typeof window.matchMedia === 'function' && window.matchMedia(query).matches;
    } catch (e) {
      return false;
    }
  }

  function resolveTheme(raw) {
    var id = raw === 'fog' ? 'light' : raw;
    if (Object.prototype.hasOwnProperty.call(THEMES, id)) return id;
    return matchesMedia('(prefers-color-scheme: dark)') ? 'charcoal' : 'light';
  }

  function resolveAccent(raw) {
    if (raw && raw !== 'blue' && ACCENTS.indexOf(raw) !== -1) return raw;
    return '';
  }

  function resolveDensity(raw) {
    if (raw === 'comfortable' || raw === 'compact') return raw;
    return matchesMedia('(max-width: 1024px)') ? 'compact' : 'comfortable';
  }

  function readBrowserLang() {
    try {
      var lang = navigator.language;
      return lang ? lang.split('-')[0] : '';
    } catch (e) {
      return '';
    }
  }

  function resolveLang(raw) {
    if (raw === 'ru' || raw === 'en') return raw;
    return readBrowserLang() === 'ru' ? 'ru' : 'en';
  }

  function applyRootAttrs(root, cfg) {
    var info = THEMES[cfg.theme];
    root.setAttribute('data-theme', cfg.theme);
    root.setAttribute('data-scheme', info[0]);
    root.setAttribute('data-density', cfg.density);
    root.lang = cfg.lang;
    if (cfg.accent) root.setAttribute('data-accent', cfg.accent);
    if (cfg.reducedMotion) root.setAttribute('data-motion', 'reduced');
    var meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.setAttribute('content', info[1]);
  }

  try {
    applyRootAttrs(document.documentElement, {
      theme: resolveTheme(readLS('theme')),
      accent: resolveAccent(readLS('accent')),
      density: resolveDensity(readLS('theme_density')),
      lang: resolveLang(readLS('lang')),
      reducedMotion: readLS('animations') === 'false'
    });
  } catch (e) {
    // тихий фолбэк при недоступном DOM или хранилище
  }
})();
