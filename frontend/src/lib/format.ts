import { get } from 'svelte/store';
import { t } from '../i18n';

export type TranslateFn = (key: string, params?: Record<string, string | number>) => string;

const BYTE_UNITS = ['unit.b', 'unit.kb', 'unit.mb', 'unit.gb', 'unit.tb'] as const;
const SPEED_UNITS = [
  'unit.b_per_sec',
  'unit.kb_per_sec',
  'unit.mb_per_sec',
  'unit.gb_per_sec',
  'unit.tb_per_sec'
] as const;

export function formatBytes(bytes: number, decimals = 1, tr: TranslateFn = get(t)): string {
  if (!bytes || bytes <= 0 || Number.isNaN(bytes)) {
    return '0 ' + tr('unit.b');
  }
  const i = Math.max(
    0,
    Math.min(BYTE_UNITS.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)))
  );
  if (i === 0) {
    return Math.round(bytes) + ' ' + tr('unit.b');
  }
  return parseFloat((bytes / Math.pow(1024, i)).toFixed(decimals)) + ' ' + tr(BYTE_UNITS[i]);
}

export function formatSpeed(
  bytesPerSecond: number,
  decimals = 1,
  tr: TranslateFn = get(t)
): string {
  if (!bytesPerSecond || bytesPerSecond <= 0 || Number.isNaN(bytesPerSecond)) {
    return '0 ' + tr('unit.b_per_sec');
  }
  const i = Math.max(
    0,
    Math.min(SPEED_UNITS.length - 1, Math.floor(Math.log(bytesPerSecond) / Math.log(1024)))
  );
  if (i === 0) {
    return Math.round(bytesPerSecond) + ' ' + tr('unit.b_per_sec');
  }
  return (
    parseFloat((bytesPerSecond / Math.pow(1024, i)).toFixed(decimals)) + ' ' + tr(SPEED_UNITS[i])
  );
}

/**
 * Дата из строки YYYY-MM-DD (календарный день в поясе роутера): день и короткий месяц на языке
 * интерфейса. Дата собирается из чисел и показывается как есть, без разбора строки как UTC и
 * без пересчёта в пояс браузера, иначе окно «по времени роутера» и день разошлись бы.
 * Нет строки в этом виде или такого дня в календаре — null.
 */
export function formatRouterDate(ymd: string | undefined, lang: string): string | null {
  const m = typeof ymd === 'string' ? /^(\d{4})-(\d{2})-(\d{2})$/.exec(ymd) : null;
  if (!m) return null;
  const year = Number(m[1]);
  const month = Number(m[2]) - 1;
  const day = Number(m[3]);
  const date = new Date(year, month, day);
  if (date.getFullYear() !== year || date.getMonth() !== month || date.getDate() !== day) {
    return null;
  }
  return date.toLocaleDateString(lang, { day: 'numeric', month: 'short' });
}
