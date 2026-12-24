import { apiFetchJSON } from './api';

export const DASHBOARD_WIDGET_IDS = [
  'problems',
  'services',
  'resources',
  'traffic',
  'quick_actions',
  'system_info'
] as const;

export type DashboardWidgetId = (typeof DASHBOARD_WIDGET_IDS)[number];

export const CRITICAL_WIDGET_IDS = new Set<DashboardWidgetId>(['problems', 'services']);

export const LAYOUT_STORAGE_KEY = 'xcp_dashboard_layout';

export interface DashboardLayoutState {
  order: DashboardWidgetId[];
  hidden: DashboardWidgetId[];
}

const VALID_WIDGET_IDS = new Set<string>(DASHBOARD_WIDGET_IDS);
const MAX_LAYOUT_STORAGE_BYTES = 4096;
const MAX_LAYOUT_ARRAY_LEN = 64;

function isDashboardWidgetId(value: unknown): value is DashboardWidgetId {
  return typeof value === 'string' && VALID_WIDGET_IDS.has(value);
}

export function createDefaultDashboardLayout(): DashboardLayoutState {
  return {
    order: [...DASHBOARD_WIDGET_IDS],
    hidden: []
  };
}

export function cloneDashboardLayout(state: DashboardLayoutState): DashboardLayoutState {
  return {
    order: [...state.order],
    hidden: [...state.hidden]
  };
}

function extractValidWidgetIds(raw: unknown, allowCritical: boolean): DashboardWidgetId[] {
  if (!Array.isArray(raw)) return [];
  const result: DashboardWidgetId[] = [];
  const seen = new Set<DashboardWidgetId>();
  const limit = Math.min(raw.length, MAX_LAYOUT_ARRAY_LEN);
  for (let i = 0; i < limit && seen.size < DASHBOARD_WIDGET_IDS.length; i++) {
    const item = raw[i];
    if (!isDashboardWidgetId(item) || seen.has(item)) continue;
    if (!allowCritical && CRITICAL_WIDGET_IDS.has(item)) continue;
    seen.add(item);
    result.push(item);
  }
  return result;
}

/**
 * Идемпотентно приводит произвольное значение к валидной раскладке дашборда:
 * отбрасывает неизвестные ID и дубликаты, дополняет отсутствующие карточки
 * в каноническом порядке и запрещает скрытие критичных карточек.
 */
export function normalizeDashboardLayout(raw: unknown): DashboardLayoutState {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    return createDefaultDashboardLayout();
  }

  const record = raw as Record<string, unknown>;
  const rawOrder = Object.prototype.hasOwnProperty.call(record, 'order') ? record.order : null;
  const order = extractValidWidgetIds(rawOrder, true);
  const seenOrder = new Set<DashboardWidgetId>(order);

  for (const id of DASHBOARD_WIDGET_IDS) {
    if (!seenOrder.has(id)) {
      order.push(id);
    }
  }

  const rawHidden = Object.prototype.hasOwnProperty.call(record, 'hidden') ? record.hidden : null;
  const hidden = extractValidWidgetIds(rawHidden, false);

  return { order, hidden };
}

export function isDefaultDashboardLayout(state: DashboardLayoutState): boolean {
  if (state.hidden.length !== 0) return false;
  if (state.order.length !== DASHBOARD_WIDGET_IDS.length) return false;
  for (let i = 0; i < DASHBOARD_WIDGET_IDS.length; i++) {
    if (state.order[i] !== DASHBOARD_WIDGET_IDS[i]) return false;
  }
  return true;
}

export function layoutsEqual(a: DashboardLayoutState, b: DashboardLayoutState): boolean {
  if (a.order.length !== b.order.length || a.hidden.length !== b.hidden.length) {
    return false;
  }
  for (let i = 0; i < a.order.length; i++) {
    if (a.order[i] !== b.order[i]) return false;
  }
  const bHidden = new Set(b.hidden);
  for (const id of a.hidden) {
    if (!bHidden.has(id)) return false;
  }
  return true;
}

export function readCachedDashboardLayout(): DashboardLayoutState {
  try {
    if (typeof localStorage === 'undefined') {
      return createDefaultDashboardLayout();
    }
    const raw = localStorage.getItem(LAYOUT_STORAGE_KEY);
    if (!raw || raw.length > MAX_LAYOUT_STORAGE_BYTES) {
      return createDefaultDashboardLayout();
    }
    return normalizeDashboardLayout(JSON.parse(raw));
  } catch {
    return createDefaultDashboardLayout();
  }
}

export function writeCachedDashboardLayout(state: DashboardLayoutState | null): void {
  try {
    if (typeof localStorage === 'undefined') return;
    if (state === null) {
      localStorage.removeItem(LAYOUT_STORAGE_KEY);
      return;
    }
    const normalized = normalizeDashboardLayout(state);
    if (isDefaultDashboardLayout(normalized)) {
      localStorage.removeItem(LAYOUT_STORAGE_KEY);
      return;
    }
    localStorage.setItem(
      LAYOUT_STORAGE_KEY,
      JSON.stringify({ order: normalized.order, hidden: normalized.hidden })
    );
  } catch {
    // Приватный режим или переполненный storage — игнорируем без сбоя UI
  }
}

interface SettingsLayoutEnvelope {
  dashboard_layout?: unknown;
}

export async function fetchServerDashboardLayout(): Promise<DashboardLayoutState> {
  const res = await apiFetchJSON<SettingsLayoutEnvelope>('/api/settings');
  return normalizeDashboardLayout(res?.dashboard_layout);
}

export async function saveServerDashboardLayout(
  state: DashboardLayoutState | null
): Promise<DashboardLayoutState> {
  const normalized = state === null ? null : normalizeDashboardLayout(state);
  const payload =
    normalized === null || isDefaultDashboardLayout(normalized)
      ? null
      : { order: normalized.order, hidden: normalized.hidden };

  const res = await apiFetchJSON<SettingsLayoutEnvelope>('/api/settings', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ dashboard_layout: payload })
  });

  const saved = normalizeDashboardLayout(res?.dashboard_layout);
  writeCachedDashboardLayout(saved);
  return saved;
}
