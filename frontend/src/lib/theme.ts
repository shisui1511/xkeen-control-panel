import { writable } from 'svelte/store';
import { syncDensityFromStorage } from '../stores';
import { initMotion } from './motion.svelte';
import { syncLangFromStorage } from '../i18n';

// Темы оформления. `id` пишется в localStorage('theme') и в data-theme на <html>;
// `scheme` — в data-scheme: по нему CSS выбирает светлые/тёмные варианты акцентов
// и прочие правила «для светлой темы», не перечисляя каждую палитру.
// Список дублируется в public/theme-init.js (CSP запрещает inline-скрипты) —
// при добавлении темы правьте оба места и блок токенов в styles/themes.css.
export type ThemeScheme = 'light' | 'dark';
export type ThemeId = 'dark' | 'charcoal' | 'dusk' | 'amber' | 'light';
export type ThemeChoice = ThemeId | 'auto';

export const ACCENTS = ['blue', 'indigo', 'steel', 'graphite'] as const;
export type AccentId = (typeof ACCENTS)[number];

export interface ThemeInfo {
  id: ThemeId;
  scheme: ThemeScheme;
  /** Цвет строки браузера на телефоне — фон мобильной шапки (--bg-deep). */
  themeColor: string;
  labelKey: string;
  /** Цвета мини-превью в настройках: фон, карточка, акцент, текст. */
  preview: { bg: string; card: string; accent: string; text: string };
}

export const THEMES: readonly ThemeInfo[] = [
  {
    id: 'dark',
    scheme: 'dark',
    themeColor: '#07182a',
    labelKey: 'settings.theme_dark_btn',
    preview: { bg: '#0c2237', card: '#102a44', accent: '#39caf5', text: '#d9e7f4' }
  },
  {
    id: 'charcoal',
    scheme: 'dark',
    themeColor: '#000000',
    labelKey: 'settings.theme_charcoal_btn',
    preview: { bg: '#121416', card: '#181b1e', accent: '#39caf5', text: '#e3e6e9' }
  },
  {
    id: 'dusk',
    scheme: 'dark',
    themeColor: '#171b21',
    labelKey: 'settings.theme_dusk_btn',
    preview: { bg: '#1f242c', card: '#272d36', accent: '#88c8e6', text: '#ced8e3' }
  },
  {
    id: 'amber',
    scheme: 'dark',
    themeColor: '#0a0704',
    labelKey: 'settings.theme_amber_btn',
    preview: { bg: '#110d07', card: '#18120a', accent: '#ffbe55', text: '#f1c47e' }
  },
  // «Туман». id остаётся 'light': так его уже сохранили пользователи прежней
  // «Светлой» и на него опираются роутерные тесты.
  {
    id: 'light',
    scheme: 'light',
    themeColor: '#22303d',
    labelKey: 'settings.theme_fog_btn',
    preview: { bg: '#e2e7ec', card: '#eef1f4', accent: '#0f5675', text: '#1c2834' }
  }
];

/** Тёмная и светлая темы, которые включает «Авто» по настройке системы. */
export const AUTO_THEMES: Record<ThemeScheme, ThemeId> = { dark: 'charcoal', light: 'light' };

/** Устаревшие id: 'fog' был отдельной темой, пока «Светлая» не стала «Туманом». */
const LEGACY_IDS: Record<string, ThemeId> = { fog: 'light' };

const PREV_KEY = 'theme_prev';

export function isThemeId(v: unknown): v is ThemeId {
  return typeof v === 'string' && THEMES.some((th) => th.id === v);
}

export function themeInfo(id: ThemeId): ThemeInfo {
  return THEMES.find((th) => th.id === id) ?? THEMES[0];
}

export function schemeOf(id: ThemeId): ThemeScheme {
  return themeInfo(id).scheme;
}

function systemPrefersDark(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-color-scheme: dark)').matches
  );
}

function storageGet(key: string): string {
  try {
    return localStorage.getItem(key) || '';
  } catch {
    // localStorage недоступен (приватный режим, заблокированные cookies)
    return '';
  }
}

function storageSet(key: string, value: string | null) {
  try {
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
  } catch {
    // см. storageGet
  }
}

/** Сохранённый выбор пользователя; всё, чего нет в списке, — «авто». */
export function readThemeChoice(): ThemeChoice {
  const raw = storageGet('theme');
  const saved = LEGACY_IDS[raw] ?? raw;
  return isThemeId(saved) ? saved : 'auto';
}

export function resolveTheme(choice: ThemeChoice): ThemeId {
  if (choice !== 'auto') return choice;
  return AUTO_THEMES[systemPrefersDark() ? 'dark' : 'light'];
}

function readAppliedTheme(): ThemeId {
  if (typeof document === 'undefined') return 'dark';
  const attr = document.documentElement.getAttribute('data-theme');
  return isThemeId(attr) ? attr : resolveTheme(readThemeChoice());
}

/** Тема, применённая к документу сейчас. */
export const currentTheme = writable<ThemeId>(readAppliedTheme());

/** Выбранный пользователем режим темы ('auto' или конкретная палитра). */
export const currentThemeChoice = writable<ThemeChoice>(readThemeChoice());

let switchFrame = 0;

/**
 * На время смены темы (и акцента, плотности) снимает CSS-переходы: иначе каждый элемент с
 * `transition: background/color` перекрашивается со своей скоростью и экран
 * на долю секунды пестрит смесью двух палитр. Атрибут уходит через два кадра,
 * когда новые цвета уже отрисованы.
 */
export function suppressTransitions(root: HTMLElement = document.documentElement) {
  if (typeof requestAnimationFrame !== 'function') return;
  root.setAttribute('data-theme-switching', '');
  cancelAnimationFrame(switchFrame);
  switchFrame = requestAnimationFrame(() => {
    switchFrame = requestAnimationFrame(() => root.removeAttribute('data-theme-switching'));
  });
}

export function applyTheme(id: ThemeId) {
  const info = themeInfo(id);
  if (typeof document !== 'undefined') {
    const root = document.documentElement;
    const themeChanged = root.getAttribute('data-theme') !== info.id;
    const schemeChanged = root.getAttribute('data-scheme') !== info.scheme;
    if (themeChanged || schemeChanged) {
      suppressTransitions(root);
      if (themeChanged) root.setAttribute('data-theme', info.id);
      if (schemeChanged) root.setAttribute('data-scheme', info.scheme);
    }
    const meta = document.querySelector('meta[name="theme-color"]');
    if (meta && meta.getAttribute('content') !== info.themeColor) {
      meta.setAttribute('content', info.themeColor);
    }
  }
  currentTheme.set(info.id);
}

export function isAccentId(v: unknown): v is AccentId {
  return typeof v === 'string' && (ACCENTS as readonly string[]).includes(v);
}

export function readAccent(): AccentId {
  const saved = storageGet('accent');
  return isAccentId(saved) ? saved : 'blue';
}

function applyAccentAttr(accent: AccentId, suppress: boolean) {
  if (typeof document === 'undefined') return;
  const root = document.documentElement;
  const nextAttr = accent === 'blue' ? null : accent;
  if (root.getAttribute('data-accent') === nextAttr) return;
  if (suppress) suppressTransitions(root);
  if (nextAttr === null) root.removeAttribute('data-accent');
  else root.setAttribute('data-accent', nextAttr);
}

/** Текущий акцент оформления. */
export const currentAccent = writable<AccentId>(readAccent());

export function initAccent() {
  const accent = readAccent();
  applyAccentAttr(accent, false);
  currentAccent.set(accent);
}

/** Сохраняет акцент и применяет его к документу. */
export function setAccent(accent: AccentId) {
  const valid: AccentId = isAccentId(accent) ? accent : 'blue';
  storageSet('accent', valid === 'blue' ? null : valid);
  applyAccentAttr(valid, true);
  currentAccent.set(valid);
}

/** Сохраняет выбор и применяет его. */
export function setThemeChoice(choice: ThemeChoice) {
  const valid: ThemeChoice = choice === 'auto' || isThemeId(choice) ? choice : 'auto';
  const prev = readAppliedTheme();
  const next = resolveTheme(valid);
  storageSet('theme', valid === 'auto' ? null : valid);
  if (next !== prev) storageSet(PREV_KEY, prev);
  currentThemeChoice.set(valid);
  applyTheme(next);
}

/**
 * Быстрый переключатель в меню: светлая ↔ тёмная. Возвращается к последней теме
 * другой схемы (например, «Туман» ↔ «Сумерки»), иначе — к темам режима «Авто».
 */
export function toggleThemeScheme() {
  const cur = readAppliedTheme();
  const prev = storageGet(PREV_KEY);
  const target: ThemeId =
    isThemeId(prev) && schemeOf(prev) !== schemeOf(cur)
      ? prev
      : AUTO_THEMES[schemeOf(cur) === 'dark' ? 'light' : 'dark'];
  setThemeChoice(target);
}

let schemeMql: MediaQueryList | null = null;
let handleSchemeChange: (() => void) | null = null;
let handleStorageSync: ((e: StorageEvent) => void) | null = null;

function isLocalStorageEvent(e: StorageEvent): boolean {
  try {
    return !e.storageArea || e.storageArea === window.localStorage;
  } catch {
    return false;
  }
}

export function initTheme(): () => void {
  const initialChoice = readThemeChoice();
  currentThemeChoice.set(initialChoice);
  applyTheme(resolveTheme(initialChoice));

  if (typeof window !== 'undefined') {
    if (typeof window.matchMedia === 'function' && !schemeMql) {
      schemeMql = window.matchMedia('(prefers-color-scheme: dark)');
      handleSchemeChange = () => {
        if (readThemeChoice() === 'auto') {
          applyTheme(resolveTheme('auto'));
        }
      };
      schemeMql.addEventListener('change', handleSchemeChange);
    }

    if (!handleStorageSync) {
      handleStorageSync = (e: StorageEvent) => {
        if (!isLocalStorageEvent(e)) return;
        const key = e.key;
        if (key === null || key === 'theme') {
          const nextChoice = readThemeChoice();
          currentThemeChoice.set(nextChoice);
          applyTheme(resolveTheme(nextChoice));
        }
        if (key === null || key === 'accent') {
          const next = readAccent();
          applyAccentAttr(next, true);
          currentAccent.set(next);
        }
        if (key === null || key === 'theme_density') {
          syncDensityFromStorage();
        }
        if (key === null || key === 'animations') {
          initMotion();
        }
        if (key === null || key === 'lang') {
          void syncLangFromStorage();
        }
      };
      window.addEventListener('storage', handleStorageSync);
    }
  }

  return () => {
    if (schemeMql && handleSchemeChange) {
      schemeMql.removeEventListener('change', handleSchemeChange);
      schemeMql = null;
      handleSchemeChange = null;
    }
    if (typeof window !== 'undefined' && handleStorageSync) {
      window.removeEventListener('storage', handleStorageSync);
      handleStorageSync = null;
    }
  };
}
