// Уведомления об обновлениях панели: общее состояние фоновой проверки
// (GET /api/update/state) для бейджа в меню, баннера на дашборде и вкладки
// «Обновления», а также «панель обновилась с прошлого визита».
import { writable } from 'svelte/store';
import { apiFetchJSON } from './api';

export interface AutoInstallRecord {
  version: string;
  from: string;
  started_at: number;
  ok: boolean;
  done_at?: number;
}

export interface UpdateCheckState {
  checked_at?: number;
  channel: string;
  current_version: string;
  latest_version?: string;
  has_update: boolean;
  prerelease: boolean;
  error?: string;
  auto_check: boolean;
  auto_install: boolean;
  install_window: string;
  auto_failed_version?: string;
  last_auto_install?: AutoInstallRecord;
  // Факты релиза и расчёт автоустановки; поля может не быть у старой панели
  latest_published_at?: string;
  latest_urgent?: boolean;
  latest_hold?: boolean;
  auto_state?: string;
  auto_install_on?: string;
  // Версия, которую поставит фоновая установка (может быть старше latest_version)
  auto_version?: string;
}

export const updateState = writable<UpdateCheckState | null>(null);

export async function refreshUpdateState(signal?: AbortSignal): Promise<void> {
  try {
    updateState.set(await apiFetchJSON<UpdateCheckState>('/api/update/state', { signal }));
  } catch {
    // Нет связи или сессии — уведомление просто не покажется
  }
}

const DISMISSED_KEY = 'xcp.update.dismissed';
const SEEN_VERSION_KEY = 'xcp.version.seen';

type KV = Pick<Storage, 'getItem' | 'setItem'>;

function storage(): KV | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

function read(store: KV | null, key: string): string | null {
  try {
    return store?.getItem(key) ?? null;
  } catch {
    return null;
  }
}

function write(store: KV | null, key: string, value: string): void {
  try {
    store?.setItem(key, value);
  } catch {
    // приватный режим или запрет хранилища — не критично
  }
}

/** Баннер про версию скрыт пользователем; новая версия покажет его снова. */
export function isUpdateDismissed(version: string, store: KV | null = storage()): boolean {
  return !!version && read(store, DISMISSED_KEY) === version;
}

export function dismissUpdate(version: string, store: KV | null = storage()): void {
  write(store, DISMISSED_KEY, version);
}

function stripBuildMeta(v: string): string {
  return v.trim().replace(/^v/, '').split('+')[0];
}

/** Признак сборки разработки (-alpha / -alpha.N) независимо от build-метаданных +g<sha>. */
export function isAlphaVersion(v: string): boolean {
  const clean = stripBuildMeta(v);
  const dash = clean.indexOf('-');
  if (dash < 0) return false;
  const pre = clean.slice(dash + 1);
  return pre === 'alpha' || pre.startsWith('alpha.');
}

/**
 * Сравнение версий панели по SemVer 2.0: игнорирует префикс v и +build,
 * считает стабильный релиз старше его пре-релизов и сравнивает сегменты
 * пре-релиза численно (если оба числовые) либо лексикографически.
 */
export function comparePanelSemver(a: string, b: string): number {
  const na = stripBuildMeta(a);
  const nb = stripBuildMeta(b);

  const aDash = na.indexOf('-');
  const bDash = nb.indexOf('-');
  const aCore = aDash < 0 ? na : na.slice(0, aDash);
  const bCore = bDash < 0 ? nb : nb.slice(0, bDash);
  const aPre = aDash < 0 ? null : na.slice(aDash + 1);
  const bPre = bDash < 0 ? null : nb.slice(bDash + 1);

  const aNums = aCore.split('.');
  const bNums = bCore.split('.');
  const maxLen = Math.max(aNums.length, bNums.length);
  for (let i = 0; i < maxLen; i++) {
    const an = i < aNums.length ? Number.parseInt(aNums[i], 10) || 0 : 0;
    const bn = i < bNums.length ? Number.parseInt(bNums[i], 10) || 0 : 0;
    if (an !== bn) return an < bn ? -1 : 1;
  }

  if (aPre !== null && bPre === null) return -1;
  if (aPre === null && bPre !== null) return 1;
  if (aPre === null && bPre === null) return 0;

  const aIDs = aPre!.split('.');
  const bIDs = bPre!.split('.');
  const minLen = Math.min(aIDs.length, bIDs.length);
  for (let i = 0; i < minLen; i++) {
    const aNum = /^\d+$/.test(aIDs[i]);
    const bNum = /^\d+$/.test(bIDs[i]);
    if (aNum && bNum) {
      const an = Number(aIDs[i]);
      const bn = Number(bIDs[i]);
      if (an !== bn) return an < bn ? -1 : 1;
    } else if (aNum !== bNum) {
      return aNum ? -1 : 1;
    } else if (aIDs[i] !== bIDs[i]) {
      return aIDs[i] < bIDs[i] ? -1 : 1;
    }
  }
  if (aIDs.length !== bIDs.length) return aIDs.length < bIDs.length ? -1 : 1;
  return 0;
}

/**
 * Запоминает версию панели и возвращает её, если с прошлого визита панель
 * обновилась вверх на стабильный/beta выпуск (исключая ручной/аварийный откат,
 * смену ветки вниз и пересборки -alpha). Первый визит — null.
 */
export function detectPanelUpdate(current: string, store: KV | null = storage()): string | null {
  const version = current.trim().replace(/^v/, '');
  if (!version || version === 'unknown') return null;
  const prev = read(store, SEEN_VERSION_KEY);
  write(store, SEEN_VERSION_KEY, version);
  if (!prev || prev === version) return null;
  if (isAlphaVersion(version)) return null;
  return comparePanelSemver(version, prev) > 0 ? version : null;
}
