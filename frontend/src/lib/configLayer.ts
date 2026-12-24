// Клиент слоя «Конфигурация»: типы контракта API, стор состояния с одним
// SSE-соединением на вкладку, редьюсер событий и клиент маршрутов /api/configlayer/*.
// Состояние (черновик, файлы, применение) живёт на сервере; здесь — только его
// отражение. Номер ревизии черновика пользователю не показывается (D-05).

import { writable, derived, get, type Readable } from 'svelte/store';
import { apiFetchJSON, type ApiFetchOptions } from './api';
import { showToast } from '../stores';
import { t } from '../i18n';

// --- Типы контракта (144-09) ---

export type FileState =
  | 'ok'
  | 'pending'
  | 'drift_modified'
  | 'drift_missing'
  | 'drift_renamed'
  | 'drift_empty'
  | 'released';

export interface LayerFile {
  key: string;
  kernel: 'xray' | 'mihomo';
  path: string;
  owner: 'panel' | 'manual';
  state: FileState;
  obsolete_name?: string;
  /** Другие пути, разрешающиеся в этот файл (config.yaml — симлинк на профиль панели). */
  alias_paths?: string[];
}

export interface LayerKernel {
  name: 'xkeen' | 'xray' | 'mihomo';
  installed: boolean;
  version: string;
  status: 'ok' | 'below_min' | 'undetermined' | 'not_installed';
  min_version: string;
}

export type StepId = 'build' | 'validate_xray' | 'validate_mihomo' | 'write' | 'restart';
export type StepState = 'pending' | 'running' | 'done' | 'failed' | 'skipped' | 'deferred';

const LAYER_TRIGGERS = [
  'user',
  'rebuild',
  'kernel_installed',
  'startup',
  'source_refresh',
  'select',
  'dat_refresh',
  'routing_reclaim',
  'access_log',
  'dns_takeover',
  'dns_restore',
  'limit_tail'
] as const;

export type LayerTrigger = (typeof LAYER_TRIGGERS)[number];

/**
 * Причина запуска из снимка или события. В журналах прошлых версий могут лежать снятые
 * причины (например, включение и выключение прежнего флага слоя): незнакомая строка не
 * ошибка, а «причина не указана».
 */
function asTrigger(raw: unknown): LayerTrigger | undefined {
  return typeof raw === 'string' && (LAYER_TRIGGERS as readonly string[]).includes(raw)
    ? (raw as LayerTrigger)
    : undefined;
}

export interface LayerStep {
  id: StepId;
  state: StepState;
  note_code?: string;
  message?: string;
  trigger?: LayerTrigger;
}

export interface LayerRestart {
  kernel: 'xray' | 'mihomo';
  outcome:
    | 'restarted'
    | 'hot_reloaded'
    | 'restarted_after_reload_failed'
    | 'deferred'
    | 'untouched_inactive'
    | 'untouched_conflict'
    | 'failed_rolled_back'
    | 'failed_rollback_failed'
    | 'failed_kernel_down'
    | 'interrupted'
    | 'no_runtime_effect';
  /** Способ перезапуска Mihomo: full_restart_tun | full_restart_port | full_restart_profile — полный перезапуск вместо горячей перезагрузки. */
  note_code?: string;
}

export interface LayerIssue {
  key: string;
  code: string;
  detail?: string;
  /** Параметры текста проблемы групп и правил: group, file, tag, rule. */
  params?: Record<string, string>;
}

export interface LayerResult {
  ok: boolean;
  code: string;
  kernel?: string;
  message?: string;
  hint_code?: string;
  written: number;
  orphans_removed?: string[];
  rolled_back?: boolean;
  issues?: LayerIssue[];
}

export interface LayerApply {
  running: boolean;
  trigger?: LayerTrigger;
  steps: LayerStep[];
  restart?: LayerRestart[];
  result?: LayerResult;
}

export interface LayerNotice {
  id: string;
  kind: 'warning' | 'error' | 'info';
  kernel?: string;
  reason?: string;
  params?: Record<string, string>;
}

/** Проблема проверки черновика (пустая группа, висячая ссылка): блокирует «Применить». */
export interface BuildIssue {
  key: string;
  code: string;
  detail?: string;
  params?: Record<string, string>;
}

/** Владение маршрутизацией одного ядра: взято ли панелью, что перенесено и оставлено, дрейф. */
export interface RoutingKernelView {
  taken: boolean;
  moved: string[];
  left: string[];
  drift: string[];
  prev_profile?: string;
}

/** Раздел routing снимка: желаемое владение и фактическое по ядрам (null — ядро не установлено). */
export interface RoutingSnapshot {
  /** Панель держит хотя бы одно ядро. */
  desired: boolean;
  desired_xray: boolean;
  desired_mihomo: boolean;
  /** Имя активного своего профиля Mihomo, пусто при профиле панели, без файла или при взятом Mihomo. */
  mihomo_active: string;
  /** Значения секций Mihomo сохранены в черновике (переживают отпускание). */
  mihomo_saved: boolean;
  xray: RoutingKernelView | null;
  mihomo: RoutingKernelView | null;
}

/** Состояние секции Xray в снимке слоя (поле cores.xray). Ключи — как CoreSectionSnap контракта секций. */
export interface LayerCoreSectionSnap {
  desired: boolean;
  taken: boolean;
  file: string;
  moved: string[];
  left: string[];
  drift: string[];
}

/** Объявление о способе перезапуска: ядро и причина. Ключи — как RestartNote контракта секций. */
export interface LayerRestartNote {
  kernel: string;
  reason: 'port' | 'tun' | 'profile';
}

/**
 * Секции ядер в снимке слоя. Ключи совпадают с CoresSnapshot контракта секций (сверяет
 * scripts/check-config-ui.js); клиент секций (configCores.ts) слой не импортирует в обратную
 * сторону, поэтому типы объявлены здесь.
 */
export interface LayerCoresSnapshot {
  xray: Record<string, LayerCoreSectionSnap>;
  restart: LayerRestartNote[];
}

/**
 * Несекретная сводка окна чистого старта (фаза 151, D-06): ждёт ли окно закрытия, путь
 * архива старых данных и доступен ли список адресов. Сами адреса в снимок не входят: их
 * отдаёт только GET /api/configlayer/legacy (lib/configLegacy.ts).
 */
export interface LegacySummary {
  pending: boolean;
  archive_path?: string;
  urls_available: boolean;
}

export interface LayerSnapshot {
  dev_mode: boolean;
  draft_revision: number;
  draft_changes: number;
  drift_count: number;
  files: LayerFile[];
  kernels: LayerKernel[];
  features: Record<string, 'available' | 'unavailable' | 'undetermined'>;
  apply: LayerApply;
  notices: LayerNotice[];
  /** Блокирующие проблемы проверки черновика; пока список не пуст, «Применить» отказывает. */
  checks: BuildIssue[];
  /** Владение маршрутизацией по ядрам. */
  routing: RoutingSnapshot;
  /** Секции ядер: состояние секций Xray и объявления о перезапусках. */
  cores: LayerCoresSnapshot;
  /** Кто держит общий замок (менеджер geodata); пусто — замок свободен или его держит «Применить». */
  busy_holder?: string;
  /** Окно чистого старта: только признак и путь архива, без адресов подписок. */
  legacy: LegacySummary;
}

export interface LayerDiff {
  key: string;
  expected: string;
  actual: string;
  missing: boolean;
  truncated: boolean;
}

// --- Сторы ---

export const layerSnapshot = writable<LayerSnapshot | null>(null);
export const layerStatus = writable<'idle' | 'loading' | 'ready' | 'error'>('idle');
export const layerConnection = writable<'connecting' | 'open' | 'lost'>('connecting');
/** Применение запущено из этой вкладки (отличает «эта вкладка» от «другая», D-16). */
export const applyStartedHere = writable(false);
/**
 * Держатель замка менеджера geodata (обновление баз, установка jq, уборка записи): из
 * снимка слоя (busy_holder) и события geodata. Пусто — менеджер замок не держит.
 */
export const geodataHolder = writable('');

export const draftChanges: Readable<number> = derived(layerSnapshot, (s) => s?.draft_changes ?? 0);
export const driftCount: Readable<number> = derived(layerSnapshot, (s) => s?.drift_count ?? 0);
export const applyRunning: Readable<boolean> = derived(
  layerSnapshot,
  (s) => s?.apply.running ?? false
);
/** Последнее применение завершилось с ошибкой (оставляет DraftBar на экране). */
export const applyFailed: Readable<boolean> = derived(layerSnapshot, (s) => {
  const a = s?.apply;
  if (!a || a.running) return false;
  if (a.result && a.result.ok === false) return true;
  if (a.steps.some((st) => st.state === 'failed')) return true;
  return (a.restart ?? []).some((r) => r.outcome.startsWith('failed_'));
});

/** Подпись бейджа меню: '' (скрыт) | '1'…'99' | '99+'. */
export function formatBadgeCount(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '';
  return n > 99 ? '99+' : String(Math.floor(n));
}

/** Известные виды уведомлений слоя: точные идентификаторы и префиксы (id вида `вид:<источник>:<ядро>`). */
const NOTICE_IDS = [
  'schema_reset',
  'recovered_from_journal',
  'journal_recovery_failed',
  'geodata_cron_two',
  // Следы старой панели в файлах ядер и сбой их однократной уборки на старте (фаза 151, D-04)
  'legacy_leftovers',
  'legacy_cleanup_failed',
  // Сбой архивации прежних данных при запуске: данные остались на месте нетронутыми
  'legacy_archive_failed'
];
const NOTICE_PREFIXES = [
  'build_failed',
  'source_rejected:',
  'source_deferred:',
  'source_kernel_refused:',
  'source_network:',
  'routing_auto_taken:',
  'routing_reconcile:',
  'routing_select:',
  'routing_repick:',
  'routing_list_missing:',
  'routing_schedule:',
  'geodata_update:',
  'geodata_cleanup:',
  'geodata_include:',
  'geodata_delete:',
  'dns_'
];

/** Показывается ли уведомление: незнакомые идентификаторы не рисуются и в бейдж не попадают. */
export function isKnownNoticeId(id: string): boolean {
  return NOTICE_IDS.includes(id) || NOTICE_PREFIXES.some((p) => id.startsWith(p));
}

/**
 * Классы причины отказа фонового прохода выбора (params.reason уведомления выбора). Снятый
 * класс прежних версий читается как незнакомый и показывается как 'failed'.
 */
const SELECT_BG_REASONS = ['rejected', 'busy', 'stopped', 'failed'] as const;
export type SelectBgReason = (typeof SELECT_BG_REASONS)[number];

/** Класс причины из параметров уведомления: незнакомый или пустой — 'failed'. */
export function selectBgReason(raw: string | undefined): SelectBgReason {
  return (SELECT_BG_REASONS as readonly string[]).includes(raw ?? '')
    ? (raw as SelectBgReason)
    : 'failed';
}

/** Уведомления, которые видит пользователь (в том же порядке, что в снимке). */
export const visibleNotices: Readable<LayerNotice[]> = derived(layerSnapshot, (s) =>
  (s?.notices ?? []).filter((n) => isKnownNoticeId(n.id))
);

/**
 * Префиксы парных уведомлений ядер: сервер ведёт по одному на ядро, а текст ядра не
 * упоминает — совпадающие по виду, источнику и параметрам записи сливаются в одну группу.
 */
export const TWIN_PREFIXES = ['source_network:', 'source_rejected:'] as const;

export interface MergedNoticeGroup {
  notice: LayerNotice;
  ids: string[];
}

const DEVICE_REJECTED_CODES = ['all_stubs', 'http_auth'] as const;

/** Календарная дата ДД.ММ.ГГГГ в локальном часовом поясе (как formatDate в nodesView.ts). */
function formatNoticeDay(value: string | undefined): string {
  if (!value) return '';
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return '';
  const dd = String(d.getDate()).padStart(2, '0');
  const mm = String(d.getMonth() + 1).padStart(2, '0');
  return `${dd}.${mm}.${d.getFullYear()}`;
}

/** Нормализованная ссылка кабинета (только http/https). */
function normalizedCabinetUrl(raw: string | undefined): string {
  if (!raw) return '';
  try {
    const u = new URL(raw);
    return u.protocol === 'http:' || u.protocol === 'https:' ? u.href : '';
  } catch {
    return '';
  }
}

function twinRejectedSignature(
  prefix: string,
  sourceId: string,
  name: string,
  day: string,
  p: Record<string, string | undefined>
): string {
  const code = p.code ?? '';
  const isDeviceRejected = (DEVICE_REJECTED_CODES as readonly string[]).includes(code);
  return JSON.stringify([
    prefix,
    sourceId,
    name,
    isDeviceRejected ? 'device_rejected' : 'code',
    isDeviceRejected ? '' : code,
    day,
    normalizedCabinetUrl(p.web_url)
  ]);
}

function twinSignature(prefix: (typeof TWIN_PREFIXES)[number], n: LayerNotice): string {
  const sourceId = n.id.split(':')[1] ?? '';
  const p = n.params ?? {};
  const name = p.name ?? '';
  const day = p.date ? formatNoticeDay(p.date) || p.date : '';
  if (prefix === 'source_rejected:') {
    return twinRejectedSignature(prefix, sourceId, name, day, p);
  }
  const networkKind = p.code === 'server_error' ? 'server_error' : 'network';
  const hasValidRetryAt = Boolean(p.retry_at && Number.isFinite(Date.parse(p.retry_at)));
  const retryKey = hasValidRetryAt ? p.retry_at : (p.in ?? '');
  return JSON.stringify([
    prefix,
    sourceId,
    name,
    networkKind,
    day,
    p.no_retry ? 'no_retry' : 'retry',
    p.no_retry ? '' : retryKey
  ]);
}

/**
 * Сливает парные уведомления ядер с префиксами TWIN_PREFIXES, если совпадают вид,
 * идентификатор источника и нормализованная сигнатура параметров. Порядок первых
 * вхождений сохраняется.
 */
export function mergeTwinNotices(notices: readonly LayerNotice[]): MergedNoticeGroup[] {
  const out: MergedNoticeGroup[] = [];
  const groups = new Map<string, MergedNoticeGroup>();
  for (const n of notices) {
    const prefix = TWIN_PREFIXES.find((p) => n.id.startsWith(p));
    if (!prefix) {
      out.push({ notice: n, ids: [n.id] });
      continue;
    }
    const key = twinSignature(prefix, n);
    const existing = groups.get(key);
    if (existing) {
      if (!existing.ids.includes(n.id)) existing.ids.push(n.id);
    } else {
      const group: MergedNoticeGroup = { notice: n, ids: [n.id] };
      groups.set(key, group);
      out.push(group);
    }
  }
  return out;
}

/** Видимые уведомления слоя после слияния парных уведомлений ядер. */
export const mergedVisibleNotices: Readable<MergedNoticeGroup[]> = derived(
  visibleNotices,
  (notices) => mergeTwinNotices(notices)
);

/** Бейдж меню «Конфигурация»: изменения черновика плюс слитые видимые уведомления слоя (D-29, D084). */
export const badgeTotal: Readable<number> = derived(
  [draftChanges, mergedVisibleNotices],
  ([changes, groups]) => changes + groups.length
);

export const navBadgeCount: Readable<string> = derived(badgeTotal, (n) => formatBadgeCount(n));

export const filesByPath: Readable<Map<string, LayerFile>> = derived(layerSnapshot, (s) => {
  const map = new Map<string, LayerFile>();
  for (const f of s?.files ?? []) {
    map.set(f.path, f);
    // Симлинк на файл панели открывается в Редакторе под своим путём, но защищён так же
    for (const alias of f.alias_paths ?? []) map.set(alias, f);
  }
  return map;
});

// --- Редьюсер событий ---

const STEP_ORDER: StepId[] = ['build', 'validate_xray', 'validate_mihomo', 'write', 'restart'];

function isObject(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function asArray<T>(v: unknown): T[] {
  return Array.isArray(v) ? (v as T[]) : [];
}

function normalizeApply(raw: unknown): LayerApply {
  const a = isObject(raw) ? raw : {};
  const apply: LayerApply = {
    running: a.running === true,
    steps: asArray<LayerStep>(a.steps)
  };
  const trigger = asTrigger(a.trigger);
  if (trigger) apply.trigger = trigger;
  if (Array.isArray(a.restart)) apply.restart = a.restart as LayerRestart[];
  if (isObject(a.result)) apply.result = a.result as unknown as LayerResult;
  return apply;
}

function normalizeRoutingKernel(raw: unknown): RoutingKernelView | null {
  if (!isObject(raw)) return null;
  const k: RoutingKernelView = {
    taken: raw.taken === true,
    moved: asArray<string>(raw.moved),
    left: asArray<string>(raw.left),
    drift: asArray<string>(raw.drift)
  };
  if (typeof raw.prev_profile === 'string' && raw.prev_profile !== '') {
    k.prev_profile = raw.prev_profile;
  }
  return k;
}

function normalizeRouting(raw: unknown): RoutingSnapshot {
  const r = isObject(raw) ? raw : {};
  return {
    desired: r.desired === true,
    desired_xray: r.desired_xray === true,
    desired_mihomo: r.desired_mihomo === true,
    mihomo_active: typeof r.mihomo_active === 'string' ? r.mihomo_active : '',
    mihomo_saved: r.mihomo_saved === true,
    xray: normalizeRoutingKernel(r.xray),
    mihomo: normalizeRoutingKernel(r.mihomo)
  };
}

function normalizeCores(raw: unknown): LayerCoresSnapshot {
  const c = isObject(raw) ? raw : {};
  const xray: Record<string, LayerCoreSectionSnap> = {};
  if (isObject(c.xray)) {
    for (const [id, v] of Object.entries(c.xray)) {
      if (!isObject(v)) continue;
      xray[id] = {
        desired: v.desired === true,
        taken: v.taken === true,
        file: typeof v.file === 'string' ? v.file : '',
        moved: asArray<string>(v.moved),
        left: asArray<string>(v.left),
        drift: asArray<string>(v.drift)
      };
    }
  }
  const restart = asArray<unknown>(c.restart).filter(
    (n): n is LayerRestartNote =>
      isObject(n) &&
      typeof n.kernel === 'string' &&
      (n.reason === 'port' || n.reason === 'tun' || n.reason === 'profile')
  );
  return { xray, restart };
}

/** Сводка окна чистого старта: незнакомые поля отбрасываются, адреса сюда не попадают. */
export function normalizeLegacySummary(raw: unknown): LegacySummary {
  const l = isObject(raw) ? raw : {};
  const out: LegacySummary = {
    pending: l.pending === true,
    urls_available: l.urls_available === true
  };
  if (typeof l.archive_path === 'string' && l.archive_path !== '') {
    out.archive_path = l.archive_path;
  }
  return out;
}

/** Приводит данные snapshot к полной форме: null и пропущенные поля становятся пустыми. */
function normalizeSnapshot(raw: Record<string, unknown>): LayerSnapshot {
  return {
    dev_mode: raw.dev_mode === true,
    draft_revision: typeof raw.draft_revision === 'number' ? raw.draft_revision : 0,
    draft_changes: typeof raw.draft_changes === 'number' ? raw.draft_changes : 0,
    drift_count: typeof raw.drift_count === 'number' ? raw.drift_count : 0,
    files: asArray<LayerFile>(raw.files),
    kernels: asArray<LayerKernel>(raw.kernels),
    features: isObject(raw.features) ? (raw.features as LayerSnapshot['features']) : {},
    apply: normalizeApply(raw.apply),
    notices: asArray<LayerNotice>(raw.notices),
    checks: asArray<BuildIssue>(raw.checks),
    routing: normalizeRouting(raw.routing),
    cores: normalizeCores(raw.cores),
    legacy: normalizeLegacySummary(raw.legacy),
    ...(typeof raw.busy_holder === 'string' && raw.busy_holder !== ''
      ? { busy_holder: raw.busy_holder }
      : {})
  };
}

function freshSteps(): LayerStep[] {
  return STEP_ORDER.map((id) => ({ id, state: 'pending' as StepState }));
}

/**
 * Чистый редьюсер события SSE. snapshot заменяет всё; прочие события правят
 * свою часть; неизвестное событие, битые данные или отсутствие состояния
 * (кроме snapshot) оставляют его без изменений.
 */
export function reduceLayerEvent(
  state: LayerSnapshot | null,
  name: string,
  data: unknown
): LayerSnapshot | null {
  if (name === 'snapshot') {
    return isObject(data) ? normalizeSnapshot(data) : state;
  }
  if (!state || !isObject(data)) return state;

  switch (name) {
    case 'draft': {
      if (typeof data.draft_revision !== 'number' || typeof data.draft_changes !== 'number') {
        return state;
      }
      // Устаревшая ревизия (ответ HTTP пришёл позже события из другой вкладки) не
      // откатывает более новую: иначе следующая правка получила бы ложный draft_conflict
      if (data.draft_revision < state.draft_revision) return state;
      return { ...state, draft_revision: data.draft_revision, draft_changes: data.draft_changes };
    }
    case 'files': {
      return {
        ...state,
        files: asArray<LayerFile>(data.files),
        drift_count: typeof data.drift_count === 'number' ? data.drift_count : state.drift_count
      };
    }
    case 'apply_step': {
      if (typeof data.id !== 'string' || typeof data.state !== 'string') return state;
      const step = data as unknown as LayerStep;
      // Шаг после завершённого (или не начатого) запуска — это начало нового
      const base: LayerApply = state.apply.running
        ? state.apply
        : { running: true, trigger: undefined, steps: freshSteps() };
      const steps = base.steps.some((s) => s.id === step.id)
        ? base.steps.map((s) => (s.id === step.id ? { ...s, ...step } : s))
        : [...base.steps, step];
      // Фоновое обновление источника (source_refresh) несёт trigger в данных шага
      const trigger = asTrigger(step.trigger) ?? base.trigger;
      return { ...state, apply: { ...base, running: true, trigger, steps } };
    }
    case 'apply_done': {
      return { ...state, apply: normalizeApply(data) };
    }
    case 'notices': {
      return { ...state, notices: asArray<LayerNotice>(data.notices) };
    }
    default:
      return state;
  }
}

// --- Загрузка состояния и SSE ---

const EVENT_NAMES = [
  'snapshot',
  'draft',
  'files',
  'apply_step',
  'apply_done',
  'notices',
  'sources',
  'routing',
  'geodata',
  'dns',
  'wizard',
  'proxies',
  'legacy'
] as const;
const RETRY_MIN_MS = 3000;
const RETRY_MAX_MS = 30000;

// Обработчики событий sources, routing, geodata, dns, wizard, proxies, legacy и draft: представления
// перечитывают клиенты источников, маршрутизации, менеджера geodata, перехвата DNS и мастера
// первого запуска (обработчики регистрируются при загрузке модулей клиентов; configLayer их
// не импортирует — цикла нет). У каждого имени свой набор.
type HandlerEvent =
  'sources' | 'routing' | 'geodata' | 'dns' | 'wizard' | 'draft' | 'proxies' | 'legacy';
const layerHandlers: Record<HandlerEvent, Set<(data?: unknown) => void>> = {
  sources: new Set(),
  routing: new Set(),
  geodata: new Set(),
  dns: new Set(),
  wizard: new Set(),
  draft: new Set(),
  proxies: new Set(),
  legacy: new Set()
};

/**
 * Подписка на событие SSE `sources`, `routing`, `geodata`, `dns`, `wizard`, `proxies`, `legacy`
 * или `draft`;
 * возвращает функцию отписки. Данные proxies передаются обработчику без изменения снимка.
 * При каждом открытии потока — первом и после обрыва — подписчики geodata, dns, wizard и
 * proxies получают вызов без события: до подписки их события могли пройти мимо.
 */
export function onLayerEvent(name: HandlerEvent, fn: (data?: unknown) => void): () => void {
  const set = layerHandlers[name];
  if (!set) return () => {};
  set.add(fn);
  return () => {
    set.delete(fn);
  };
}

function notifyHandlers(name: HandlerEvent, data?: unknown): void {
  for (const fn of [...layerHandlers[name]]) fn(data);
}

/** Сообщает подписчикам, что представление источников устарело и его нужно перечитать. */
function notifySourcesChanged(): void {
  notifyHandlers('sources');
}

// Проблемы проверки (checks) и раздел routing приходят только в снимке: после события
// draft или routing снимок перечитывается с дебаунсом, иначе «Применить недоступно»
// и плашка владельца показывали бы устаревшее.
const SNAPSHOT_REFRESH_MS = 300;
let snapshotTimer: ReturnType<typeof setTimeout> | null = null;

function refreshSnapshotSoon(): void {
  if (!started || get(layerSnapshot) === null) return;
  if (snapshotTimer !== null) clearTimeout(snapshotTimer);
  snapshotTimer = setTimeout(() => {
    snapshotTimer = null;
    if (started) void refetchLayerState();
  }, SNAPSHOT_REFRESH_MS);
}

let source: EventSource | null = null;
let started = false;
let retryTimer: ReturnType<typeof setTimeout> | null = null;
let retryDelay = RETRY_MIN_MS;
// Растёт с каждым применённым событием SSE: ответ GET, начатый до события, не затирает его
let eventSeq = 0;

/** Флаг «запущено здесь» не переживает снимок, в котором применение не идёт (потерянный apply_done). */
function syncStartedHere(): void {
  if (get(layerSnapshot)?.apply.running === false) applyStartedHere.set(false);
}

function applyEvent(name: string, data: unknown): void {
  if (name === 'proxies') {
    // Событие несёт только счётчик и вид (select, structure, ping, batch); снимок слоя
    // не меняется, данные перечитывает клиент «Прокси».
    notifyHandlers('proxies', isObject(data) ? data : undefined);
    return;
  }
  if (name === 'sources') {
    // Состояния слоя событие не меняет: оно только сообщает, что источники обновились
    notifySourcesChanged();
    return;
  }
  if (name === 'routing') {
    // Владение маршрутизацией изменилось: снимок (раздел routing) и представление
    // маршрутизации перечитываются
    refreshSnapshotSoon();
    notifyHandlers('routing');
    return;
  }
  if (name === 'geodata') {
    // Событие несёт только счётчик и держателя замка: состояния слоя оно не меняет, а
    // снимок менеджера перечитывает клиент менеджера по подписке
    geodataHolder.set(isObject(data) && typeof data.holder === 'string' ? data.holder : '');
    notifyHandlers('geodata');
    return;
  }
  if (name === 'dns') {
    // Событие несёт только счётчик службы перехвата: снимок слоя не меняется, состояние
    // перехвата перечитывает его клиент по подписке
    notifyHandlers('dns');
    return;
  }
  if (name === 'wizard') {
    // Событие несёт только счётчик службы мастера: снимок слоя не меняется, статус шагов
    // перечитывает клиент мастера по подписке
    notifyHandlers('wizard');
    return;
  }
  if (name === 'legacy') {
    // Окно чистого старта закрыто (в этой или другой вкладке): событие несёт только
    // счётчик. Признак pending перечитывается снимком, открытое окно — своим клиентом
    refreshSnapshotSoon();
    notifyHandlers('legacy');
    return;
  }
  eventSeq++;
  layerSnapshot.update((s) => reduceLayerEvent(s, name, data));
  if (name === 'draft') {
    refreshSnapshotSoon();
    notifyHandlers('draft');
  }
  if (name === 'snapshot') {
    layerStatus.set('ready');
    syncStartedHere();
    syncGeodataHolder();
  }
  if (name === 'apply_done') {
    applyStartedHere.set(false);
    // После «Применить» снимки источников становятся применёнными: перечитываем
    // список источников через общий дебаунсированный обработчик, чтобы статусы
    // карточек не оставались на «Изменено в черновике».
    notifySourcesChanged();
  }
}

/** Держатель замка из снимка кладётся в geodataHolder при каждом снимке. */
function syncGeodataHolder(): void {
  geodataHolder.set(get(layerSnapshot)?.busy_holder ?? '');
}

function setSnapshot(raw: unknown): void {
  if (!isObject(raw)) return;
  layerSnapshot.set(normalizeSnapshot(raw));
  layerStatus.set('ready');
  syncStartedHere();
  syncGeodataHolder();
}

/** Читает снимок целиком. Сбой первой загрузки — статус error; позже состояние остаётся прежним. */
export async function refetchLayerState(): Promise<void> {
  if (get(layerSnapshot) === null && get(layerStatus) !== 'loading') layerStatus.set('loading');
  const seq = eventSeq;
  try {
    const data = await apiFetchJSON<Record<string, unknown>>('/api/configlayer/state');
    if (get(layerSnapshot) === null || seq === eventSeq) setSnapshot(data);
    else {
      layerStatus.set('ready');
      // Событие пришло во время чтения: ответ отброшен, а разделы, которых события не
      // несут (routing, checks), остались бы прежними — перечитываем, когда поток стихнет
      refreshSnapshotSoon();
    }
  } catch {
    if (get(layerSnapshot) === null) layerStatus.set('error');
  }
}

function scheduleReconnect(): void {
  if (!started || retryTimer !== null) return;
  retryTimer = setTimeout(() => {
    retryTimer = null;
    if (started) connect();
  }, retryDelay);
  retryDelay = Math.min(retryDelay * 2, RETRY_MAX_MS);
}

function connect(): void {
  if (!started || source) return;
  const es = new EventSource('/api/configlayer/events');
  source = es;
  for (const name of EVENT_NAMES) {
    es.addEventListener(name, (e: Event) => {
      if (source !== es) return;
      try {
        applyEvent(name, JSON.parse((e as MessageEvent).data));
      } catch {
        // битое событие пропускаем: следующий snapshot или GET восстановит состояние
      }
    });
  }
  es.onopen = () => {
    if (source !== es) return;
    const wasLost = get(layerConnection) === 'lost';
    retryDelay = RETRY_MIN_MS;
    layerConnection.set('open');
    // Пока связи не было, события могли пройти мимо — читаем состояние целиком (D-06)
    if (wasLost) void refetchLayerState();
    // События менеджера баз, перехвата DNS, мастера и прокси до подписки не доставляются —
    // ни после обрыва, ни до первого открытия потока: страница, прочитавшая данные раньше
    // (например, пачку пинга, закончившуюся до подписки), перечитывает их
    notifyHandlers('geodata');
    notifyHandlers('dns');
    notifyHandlers('wizard');
    notifyHandlers('proxies');
  };
  es.onerror = () => {
    if (source !== es) return;
    layerConnection.set('lost');
    // Соединение закрыто окончательно (ошибка HTTP) — переподключаемся сами;
    // в состоянии CONNECTING браузер повторяет попытку без нашего участия
    if (es.readyState === 2) {
      es.close();
      source = null;
      scheduleReconnect();
    }
  };
}

/** Запускает загрузку состояния и одно SSE-соединение на вкладку. Повторный вызов ничего не делает. */
export function startConfigLayer(): void {
  if (started) return;
  started = true;
  retryDelay = RETRY_MIN_MS;
  layerStatus.set('loading');
  layerConnection.set('connecting');
  void refetchLayerState().then(() => {
    if (started) connect();
  });
}

/** Закрывает соединение и таймеры, сбрасывает состояние. */
export function stopConfigLayer(): void {
  started = false;
  if (snapshotTimer !== null) {
    clearTimeout(snapshotTimer);
    snapshotTimer = null;
  }
  if (retryTimer !== null) {
    clearTimeout(retryTimer);
    retryTimer = null;
  }
  if (source) {
    source.close();
    source = null;
  }
  retryDelay = RETRY_MIN_MS;
  layerSnapshot.set(null);
  layerStatus.set('idle');
  layerConnection.set('connecting');
  applyStartedHere.set(false);
  geodataHolder.set('');
}

// --- Клиент маршрутов ---

export interface DraftAck {
  draft_revision: number;
  draft_changes: number;
}

/** POST с JSON-телом через общий клиент (токен CSRF и разбор конверта ошибок). */
export function post<T>(path: string, body: unknown, opts: ApiFetchOptions = {}): Promise<T> {
  const headers = new Headers(opts.headers);
  if (!headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  return apiFetchJSON<T>(path, {
    ...opts,
    method: 'POST',
    headers,
    body: JSON.stringify(body)
  });
}

/** Ревизия черновика из снимка слоя. */
export function currentRevision(): number {
  return get(layerSnapshot)?.draft_revision ?? 0;
}

/** Применяет подтверждение правки черновика (ревизия и число изменений) к снимку. */
export function applyDraftAck(ack: DraftAck): void {
  layerSnapshot.update((s) => reduceLayerEvent(s, 'draft', ack));
}

export async function resetDraft(): Promise<void> {
  const ack = await post<DraftAck>('/api/configlayer/draft/reset', {
    revision: currentRevision()
  });
  applyDraftAck(ack);
  // Сброс убирает из черновика источники и узлы: список вкладки «Узлы» перечитывается
  // (обработчик configSources.ts; пока список ни разу не загружался, он ничего не делает)
  notifySourcesChanged();
}

/**
 * Запуск применения. Флаг «запущено здесь» ставится до запроса: итог может
 * прийти по SSE раньше ответа, и тогда apply_done уже сбросил бы флаг.
 */
async function startRun(path: string, body: unknown): Promise<void> {
  applyStartedHere.set(true);
  try {
    await post<{ started: boolean }>(path, body);
  } catch (err) {
    applyStartedHere.set(false);
    throw err;
  }
}

/**
 * Запуск «Применить». revision — ревизия черновика, которую показало окно изменений:
 * если черновик с тех пор изменился, сервер отвечает 409 draft_conflict. Без ревизии
 * сверки нет (прежние вызовы).
 */
export function applyNow(revision?: number): Promise<void> {
  return startRun('/api/configlayer/apply', revision !== undefined ? { revision } : {});
}

export function rebuildFiles(keys: string[] | 'all'): Promise<void> {
  return startRun('/api/configlayer/files/rebuild', keys === 'all' ? { all: true } : { keys });
}

export async function releaseFile(key: string): Promise<void> {
  const res = await post<{ files?: LayerFile[]; drift_count?: number }>(
    '/api/configlayer/files/release',
    { key }
  );
  layerSnapshot.update((s) =>
    reduceLayerEvent(s, 'files', { files: res.files ?? [], drift_count: res.drift_count })
  );
}

export function fetchDiff(key: string): Promise<LayerDiff> {
  return apiFetchJSON<LayerDiff>(`/api/configlayer/files/diff?key=${encodeURIComponent(key)}`);
}

export interface ApplyCopy {
  id: string;
  at: string;
  reason: string;
  size: number;
}

export interface FileApplies {
  key: string;
  path: string;
  applies: ApplyCopy[];
}

export interface ApplyContent {
  id: string;
  content: string;
  truncated: boolean;
}

export function fetchApplies(key: string): Promise<FileApplies> {
  return apiFetchJSON<FileApplies>(`/api/configlayer/files/applies?key=${encodeURIComponent(key)}`);
}

export function fetchApplyContent(key: string, id: string): Promise<ApplyContent> {
  return apiFetchJSON<ApplyContent>(
    `/api/configlayer/files/applies?key=${encodeURIComponent(key)}&id=${encodeURIComponent(id)}`
  );
}

export async function dismissNotice(id: string): Promise<void> {
  const res = await post<{ notices?: LayerNotice[] }>('/api/configlayer/notices/dismiss', { id });
  layerSnapshot.update((s) => reduceLayerEvent(s, 'notices', { notices: res.notices ?? [] }));
}

export async function diagAction(
  action: 'add' | 'add_broken_xray' | 'add_broken_mihomo' | 'remove'
): Promise<void> {
  const ack = await post<DraftAck>('/api/configlayer/diag', {
    revision: currentRevision(),
    action
  });
  applyDraftAck(ack);
}

function formatInvalidRequestToast(
  err: unknown,
  tr: (key: string, params?: Record<string, string>) => string
): string | null {
  if (!isObject(err) && !(err instanceof Error)) return null;
  const params = (err as { params?: Record<string, unknown> }).params;
  const field = typeof params?.field === 'string' ? params.field : '';
  const reason = typeof params?.reason === 'string' ? params.reason : '';
  if (field === '' || reason === '') return null;
  const key = `cfg.nodes.invalid.${field}_${reason}`;
  const limit = typeof params?.limit === 'string' && params.limit !== '' ? params.limit : '?';
  const localized = tr(key, { limit });
  return localized !== key ? localized : null;
}

/**
 * Единый разбор ошибок слоя: draft_conflict — предупреждение и тихое
 * перечитывание (D-05); apply_busy — информационный тост (D-16); прочее —
 * тост с текстом сервера (только текст, без разметки).
 */
export function handleLayerError(err: unknown): void {
  const code = isObject(err) || err instanceof Error ? (err as { code?: unknown }).code : undefined;
  const tr = get(t);
  if (code === 'draft_conflict') {
    showToast('warning', tr('cfg.toast.draft_conflict'), 6000);
    void refetchLayerState();
    return;
  }
  if (code === 'apply_busy') {
    showToast('info', tr('cfg.toast.apply_busy'));
    return;
  }
  if (code === 'file_managed') {
    // Редактор мог показать файл как свободный: перечитываем состояние слоя, и баннер
    // «Отпустить управление» появится
    showToast('warning', err instanceof Error ? err.message : tr('editor.managed_readonly_hint'));
    void refetchLayerState();
    return;
  }
  if (code === 'invalid_request') {
    const localized = formatInvalidRequestToast(err, tr);
    if (localized !== null) {
      showToast('error', localized);
      return;
    }
  }
  showToast('error', err instanceof Error ? err.message : String(err));
}
