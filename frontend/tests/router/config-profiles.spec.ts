// e2e-pages: config/cores, config/rules, services
// router-area: profiles
import { test, expect, type Page } from '@playwright/test';
import { axeSevere } from './lib/axe';
import { attachConsoleGuard } from './lib/console';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { RT, T } from './lib/env';
import { CORE_TAG, ONE_CORE_ANNOTATION, ONE_CORE_TAG, SLOW_ANNOTATION } from './lib/known';
import {
  addToDraft,
  api,
  nodeLink,
  randomPort,
  resetDraft,
  waitApplyIdle,
  withPanel
} from './lib/nodes-api';
import { switchAccentInPlace, switchThemeInPlace } from './lib/pages';

// Карточка «Профили» во вкладке Mihomo (фаза 147.1, план 21): список с владельцем, «Сделать
// активным» панель → свой профиль и обратно, блокировка открытым черновиком, цель возврата,
// имена, удаление, профиль без API Mihomo, доступность и 390 px. Ответы сети не подменяются.
// Сценарии изменяющие: они создают профили rt-ui-* настоящим API, переводят Mihomo между
// панелью и своими профилями и после каждого теста возвращают прежнее владение и убирают
// свои профили. Черновик сбрасывается до и после прогона. Если Mihomo был обычным файлом
// config.yaml (профили не включены), сценарии с переходом пропускаются: усыновление этого
// файла необратимо.

const PREFIX = 'rt-ui-';

const LOCALES = ['ru', 'en'].map((lang) =>
  fileURLToPath(new URL(`../../src/locales/${lang}.json`, import.meta.url))
);

/** Тексты ключа на обоих языках интерфейса: язык панели стенда заранее неизвестен. */
function texts(key: string): string[] {
  return LOCALES.map(
    (file) => (JSON.parse(readFileSync(file, 'utf8')) as Record<string, string>)[key]
  );
}

const escapeRe = (s: string): string => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

/** Начало текста ключа до первой подстановки: так находится абзац с именем профиля внутри. */
function startOf(key: string, len = 28): RegExp {
  return new RegExp(
    texts(key)
      .map((s) => escapeRe(s.split('{')[0].trim().slice(0, len)))
      .join('|')
  );
}

/** Текст кнопки целиком, на любом языке интерфейса. */
function exactOf(key: string): RegExp {
  return new RegExp(`^(${texts(key).map(escapeRe).join('|')})$`);
}

// --- Состояние стенда ---

interface Stand {
  /** Mihomo ведёт панель (профиль xcp-main). */
  taken: boolean;
  /** Значения секций Mihomo сохранены при прошлом отпускании. */
  saved: boolean;
  changes: number;
  running: boolean;
  revision: number;
  /** Активный профиль при включённых профилях, иначе пусто. */
  active: string;
  /** config.yaml — обычный файл XKeen. */
  plain: boolean;
  returnTarget: string;
}

async function standState(page: Page): Promise<Stand> {
  const st = await api(page, 'GET', '/api/configlayer/state');
  expect(st.status, 'GET /api/configlayer/state').toBe(200);
  const routing = (st.data?.routing ?? {}) as {
    mihomo_saved?: boolean;
    mihomo?: { taken?: boolean } | null;
  };
  const apply = (st.data?.apply ?? {}) as { running?: boolean };
  const list = await api(page, 'GET', '/api/mihomo/profiles');
  expect(list.status, 'GET /api/mihomo/profiles').toBe(200);
  const p = (list.data ?? {}) as {
    managed?: boolean;
    active?: string;
    plain_config?: unknown;
    return_target?: string;
  };
  return {
    taken: routing.mihomo?.taken === true,
    saved: routing.mihomo_saved === true,
    changes: Number(st.data?.draft_changes ?? 0),
    running: apply.running === true,
    revision: Number(st.data?.draft_revision ?? 0),
    active: p.managed === true ? (p.active ?? '') : '',
    plain: p.plain_config != null,
    returnTarget: p.return_target ?? ''
  };
}

/** Ждёт простоя конвейера (включая busy_holder) и два последовательных снимка без черновика. */
async function settled(page: Page): Promise<void> {
  await waitApplyIdle(page, 'применение профиля');
  let streak = 0;
  await expect
    .poll(
      async () => {
        const s = await standState(page);
        const clean = !s.running && s.changes === 0;
        streak = clean ? streak + 1 : 0;
        return streak >= 2;
      },
      { message: 'два снимка простоя и пустого черновика', timeout: T.save * 4, intervals: [1500] }
    )
    .toBe(true);
}

/** Результат перехода Mihomo без ошибки: запрос принят и ядро запустилось (или не требовалось). */
function expectSwitched(
  res: { status: number; data: Record<string, unknown> | null },
  what: string
) {
  expect(res.status, `${what}: код ${String(res.data?.code ?? '')}`).toBe(200);
  expect(res.data?.error, `${what}: ошибка в ответе`).toBeUndefined();
}

let standTouched = false;
let profilesCreated = false;

async function createProfile(
  page: Page,
  name: string,
  how: 'template' | 'empty' = 'template'
): Promise<void> {
  profilesCreated = true;
  const res = await api(
    page,
    'POST',
    '/api/mihomo/profiles/create',
    how === 'template' ? { name, template: 'rule-based.yaml' } : { name, empty: true }
  );
  expect(res.status, `создание профиля ${name}`).toBe(200);
}

async function activateViaApi(page: Page, name: string, restoring = false): Promise<void> {
  standTouched = true;
  // Сразу после отпускания ядро ещё занято перезапуском, слой — применением, а желание
  // взятия в черновике сходит не мгновенно: эти 409 проходят. Для draft_open это верно
  // только при возврате стенда; в сценариях ответ draft_open значит открытый черновик.
  const transient = restoring
    ? ['kernel_op_in_progress', 'apply_busy', 'draft_open']
    : ['kernel_op_in_progress', 'apply_busy'];
  let res = await api(page, 'POST', '/api/mihomo/profiles/activate', { name });
  const busy = (r: typeof res) =>
    r.status === 409 && transient.includes(String(r.data?.code ?? ''));
  for (let i = 0; i < 30 && busy(res); i++) {
    if (restoring && res.status === 409 && String(res.data?.code ?? '') === 'draft_open') {
      await resetDraft(page);
    }
    await page.waitForTimeout(2000);
    res = await api(page, 'POST', '/api/mihomo/profiles/activate', { name });
  }
  expectSwitched(res, `активация профиля ${name}`);
}

interface SavedOrphanGroup {
  oldId: string;
  name: string;
  mode: string;
  sources: { all: boolean; ids: string[] };
  include: string[];
  exclude: string[];
  regex: boolean;
  picks: string[];
  members: { kind: string; id?: string }[];
  reserve: string;
}

let savedOrphanGroups: SavedOrphanGroup[] = [];

const strList = (v: unknown): string[] => (Array.isArray(v) ? v.map(String) : []);

function toSavedOrphanGroup(raw: Record<string, unknown>): SavedOrphanGroup | null {
  const oldId = String(raw.id ?? '');
  const name = String(raw.name ?? '');
  if (!oldId || !name) return null;
  const src = (raw.sources ?? {}) as { all?: unknown; ids?: unknown };
  const membersRaw = Array.isArray(raw.members)
    ? (raw.members as { kind?: unknown; id?: unknown }[])
    : [];
  return {
    oldId,
    name,
    mode: String(raw.mode ?? 'auto'),
    sources: { all: src.all === true, ids: strList(src.ids) },
    include: strList(raw.include),
    exclude: strList(raw.exclude),
    regex: raw.regex === true,
    picks: strList(raw.picks),
    members: membersRaw.map((m) =>
      m.id ? { kind: String(m.kind ?? ''), id: String(m.id) } : { kind: String(m.kind ?? '') }
    ),
    reserve: String(raw.reserve ?? '')
  };
}

function rememberOrphanGroups(rawGroups: Record<string, unknown>[]): void {
  const seen = new Set(savedOrphanGroups.map((g) => g.name));
  const parsed = rawGroups
    .map(toSavedOrphanGroup)
    .filter((g): g is SavedOrphanGroup => g !== null && !seen.has(g.name));
  if (parsed.length === 0) return;
  const hasGroupRef = (g: SavedOrphanGroup) => g.members.some((m) => m.kind === 'group');
  savedOrphanGroups = [...savedOrphanGroups, ...parsed].sort(
    (a, b) => Number(hasGroupRef(a)) - Number(hasGroupRef(b))
  );
}

/** Убирает осиротевшие пустые группы от чужого сценария, когда в слое нет источников и узлов. */
async function dropOrphanEmptyGroups(page: Page): Promise<void> {
  const srcRes = await api(page, 'GET', '/api/configlayer/sources');
  if (srcRes.status !== 200) return;
  const sources = (srcRes.data?.sources ?? []) as { id?: string; nodes?: unknown[] }[];
  const hasNodes = sources.some((s) => s.id !== 'my' || (s.nodes ?? []).length > 0);
  if (hasNodes) return;
  const rtRes = await api(page, 'GET', '/api/configlayer/routing');
  if (rtRes.status !== 200) return;
  const rawGroups = (rtRes.data?.groups ?? []) as Record<string, unknown>[];
  const groups = rawGroups.map((g) => String(g.id ?? '')).filter((id) => id !== '');
  if (groups.length === 0) return;
  rememberOrphanGroups(rawGroups);
  const cascade = { mode: 'redirect', to: { kind: 'direct' } };
  for (const id of [...groups].reverse()) {
    const rev = (await standState(page)).revision;
    await api(page, 'POST', '/api/configlayer/routing/groups/delete', {
      revision: rev,
      id,
      cascade
    });
  }
  const st = await standState(page);
  if (st.changes > 0) {
    const apply = await api(page, 'POST', '/api/configlayer/apply', {});
    expect(apply.status, 'очистка осиротевших пустых групп').toBe(200);
    await settled(page);
  }
}

async function saveRestoredOrphanGroup(
  page: Page,
  g: SavedOrphanGroup,
  idMap: Map<string, string>
): Promise<void> {
  const members = g.members.map((m) =>
    m.kind === 'group' && m.id ? { kind: m.kind, id: idMap.get(m.id) ?? m.id } : m
  );
  const rev = (await standState(page)).revision;
  const saved = await api(page, 'POST', '/api/configlayer/routing/groups/save', {
    revision: rev,
    group: {
      id: '',
      name: g.name,
      mode: g.mode,
      sources: g.sources,
      include: g.include,
      exclude: g.exclude,
      regex: g.regex,
      picks: g.picks,
      members,
      reserve: g.reserve
    }
  });
  expect(saved.status, `возврат группы ${g.name}`).toBe(200);
  const newId = String(((saved.data?.group ?? {}) as { id?: string }).id ?? '');
  if (newId) idMap.set(g.oldId, newId);
}

/** Возвращает временно удалённые пустые группы (например стандартные «Авто» и «Прокси»). */
async function restoreOrphanGroups(page: Page): Promise<void> {
  if (savedOrphanGroups.length === 0) return;
  const toRestore = savedOrphanGroups;
  savedOrphanGroups = [];
  await waitApplyIdle(page, 'перед возвратом удалённых групп');
  await resetDraft(page);
  const rtRes = await api(page, 'GET', '/api/configlayer/routing');
  if (rtRes.status !== 200) return;
  if (rtRes.data?.desired === true) {
    const rev = (await standState(page)).revision;
    await api(page, 'POST', '/api/configlayer/routing/release', { revision: rev });
  }
  const existing = new Map<string, string>();
  for (const g of (rtRes.data?.groups ?? []) as { id?: string; name?: string }[]) {
    if (g.name && g.id) existing.set(g.name, g.id);
  }
  const idMap = new Map<string, string>();
  for (const g of toRestore) {
    const keptId = existing.get(g.name);
    if (keptId) {
      idMap.set(g.oldId, keptId);
      continue;
    }
    await saveRestoredOrphanGroup(page, g, idMap);
  }
  const st = await standState(page);
  if (st.changes > 0) {
    const apply = await api(page, 'POST', '/api/configlayer/apply', {});
    expect(apply.status, 'применение возврата удалённых групп').toBe(200);
    await settled(page);
  }
}

/** Mihomo у панели: возврат при сохранённых значениях секций, иначе взятие и «Применить». */
async function ensurePanelOwns(page: Page): Promise<void> {
  standTouched = true;
  // Сборка после включения слоя ещё может идти: «Применить» тогда отвечает 409 apply_busy.
  await resetDraft(page);
  await settled(page);
  let s = await standState(page);
  if (s.taken) return;
  await dropOrphanEmptyGroups(page);
  s = await standState(page);
  if (s.taken) return;
  if (s.saved) {
    expectSwitched(
      await api(page, 'POST', '/api/configlayer/routing/mihomo', { action: 'return' }),
      'возврат Mihomo панели'
    );
  } else {
    const take = await api(page, 'POST', '/api/configlayer/routing/take', {
      revision: s.revision,
      scope: 'mihomo'
    });
    expect(take.status, 'желание «взять Mihomo» через API').toBe(200);
    const start = await api(page, 'POST', '/api/configlayer/apply', {});
    expect(start.status, 'применение взятия').toBe(200);
    await settled(page);
  }
  await expect.poll(async () => (await standState(page)).taken, { timeout: T.save }).toBe(true);
}

async function releaseViaApi(page: Page): Promise<void> {
  standTouched = true;
  expectSwitched(
    await api(page, 'POST', '/api/configlayer/routing/mihomo', { action: 'release' }),
    'отпускание Mihomo'
  );
}

async function userProfiles(page: Page): Promise<string[]> {
  const list = await api(page, 'GET', '/api/mihomo/profiles');
  expect(list.status, 'GET /api/mihomo/profiles').toBe(200);
  return ((list.data?.profiles ?? []) as { name: string; owner: string }[])
    .filter((p) => p.owner === 'user')
    .map((p) => p.name);
}

let initial: Stand | null = null;

/**
 * Возвращает прежнее владение Mihomo. Цель возврата не должна остаться на профиле теста:
 * иначе его нельзя удалить. Профиль, на котором стенд стоял до прогона, берётся из цели
 * возврата; не нашёлся — любой профиль пользователя вне rt-ui-*.
 */
async function restoreStand(page: Page, before: Stand): Promise<void> {
  await resetDraft(page);
  let cur = await standState(page);
  if (cur.taken && cur.returnTarget.startsWith(PREFIX)) {
    await releaseViaApi(page);
    await settled(page);
    await resetDraft(page);
    cur = await standState(page);
  }
  const names = await userProfiles(page);
  if (before.taken) {
    if (!cur.taken) {
      const want = before.returnTarget;
      const park = names.includes(want) ? want : (names.find((n) => !n.startsWith(PREFIX)) ?? '');
      if (park !== '' && cur.active !== park) {
        await resetDraft(page);
        await activateViaApi(page, park, true);
      }
      await ensurePanelOwns(page);
    }
    return;
  }
  if (cur.taken) {
    await releaseViaApi(page);
    // слой держит желание взятия, пока не закончилась сборка после отпускания: иначе
    // «Сделать активным» отвечает 409 draft_open
    await settled(page);
    await resetDraft(page);
    cur = await standState(page);
  }
  if (before.active !== '' && !before.plain && cur.active !== before.active) {
    await resetDraft(page);
    await activateViaApi(page, before.active, true);
  }
}

/** Убирает профили теста. */
async function removeTestProfiles(page: Page): Promise<void> {
  for (const name of await userProfiles(page)) {
    if (!name.startsWith(PREFIX)) continue;
    const res = await api(page, 'POST', '/api/mihomo/profiles/delete', { name });
    expect(res.status, `удаление профиля ${name}`).toBe(200);
  }
}

test.describe.configure({ mode: 'serial' });

test.beforeAll(async ({ browser }) => {
  initial = await withPanel(browser, async (page) => {
    await resetDraft(page);
    const view = await api(page, 'GET', '/api/configlayer/cores?kernel=mihomo');
    if (view.status !== 200 || view.data?.installed !== true) return null;
    return standState(page);
  });
});

test.beforeEach(() => {
  standTouched = false;
  profilesCreated = false;
});

test.afterEach(async ({ browser }) => {
  const needStand = standTouched;
  const needProfiles = profilesCreated;
  standTouched = false;
  profilesCreated = false;
  if (initial === null || (!needStand && !needProfiles)) return;
  const before = initial;
  await withPanel(browser, async (page) => {
    if (needStand) await restoreStand(page, before);
    if (needProfiles) await removeTestProfiles(page);
  });
});

test.afterAll(async ({ browser }) => {
  await withPanel(browser, async (page) => {
    if (initial !== null && savedOrphanGroups.length > 0) {
      if (standTouched) await restoreStand(page, initial);
      await restoreOrphanGroups(page);
    }
    await waitApplyIdle(page, 'перед сбросом черновика');
    await resetDraft(page);
  });
});

// --- Страница ---

async function openConfig(page: Page, hash: string): Promise<void> {
  await page.goto(`/${hash}`, { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.page });
}

/** Страница, на которой API панели доступно из браузера (сессия и токен CSRF). */
async function startPage(page: Page): Promise<void> {
  await page.goto('/', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await page.locator('.main-content').first().waitFor({ state: 'visible', timeout: T.page });
}

/** Вкладка Mihomo открыта, карточка «Профили» загрузила список. */
async function openCores(page: Page): Promise<void> {
  await openConfig(page, '#/config/cores');
  const tab = page.getByTestId('cores-tab');
  await expect(tab).toBeVisible({ timeout: T.page });
  await expect(tab.locator('.skeleton')).toHaveCount(0, { timeout: T.page });
  await page.getByTestId('kernel-switch-mihomo').click();
  await expect(page.getByTestId('cores-panel-mihomo')).toBeVisible({ timeout: T.page });
  await expect(page.getByTestId('profiles-card')).toBeVisible({ timeout: T.page });
  await expect(page.getByTestId('profiles-list')).toBeVisible({ timeout: T.page });
}

/** Диалог подтверждения панели (переход, возврат, удаление). */
function confirmDialog(page: Page) {
  return page.getByRole('dialog');
}

test(
  'profiles: активация и возврат',
  {
    tag: CORE_TAG,
    annotation: {
      type: SLOW_ANNOTATION,
      description: 'активация профиля Mihomo и возврат: полный перезапуск Mihomo на каждом шаге'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 16);
    test.skip(initial === null, 'Mihomo не установлен');
    test.skip(initial?.plain === true, 'config.yaml — обычный файл: переход его усыновит');
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await resetDraft(page);
    await createProfile(page, `${PREFIX}a`);
    await ensurePanelOwns(page);

    // Mihomo у панели: строка панели активна, у своего профиля есть «Сделать активным»
    await openCores(page);
    await expect(page.getByTestId('profile-panel-row')).toHaveAttribute('data-active', 'true');
    const row = page.getByTestId(`profile-row-${PREFIX}a`);
    await expect(row).toBeVisible({ timeout: T.page });
    await expect(row).toHaveAttribute('data-owner', 'user');
    await expect(row).toHaveAttribute('data-active', 'false');
    await page.getByTestId(`profile-activate-${PREFIX}a`).click();

    // подтверждение перехода панель → свой профиль называет перезапуск и обрыв соединений
    const dialog = confirmDialog(page);
    await expect(dialog).toBeVisible({ timeout: T.action });
    await expect(dialog).toContainText(startOf('cfg.prof.to_user_body'));
    await dialog.getByRole('button', { name: exactOf('cfg.prof.to_user_confirm') }).click();

    await expect(page.locator('.toast').first()).toBeVisible({ timeout: T.save * 2 });
    await expect(row).toHaveAttribute('data-active', 'true', { timeout: T.save * 2 });
    await expect(page.getByTestId('profile-panel-row')).toHaveAttribute('data-active', 'false');
    await expect(row.getByTestId(`profile-active-${PREFIX}a`)).toBeVisible();

    // «Группы» и «Правила» сообщают, что для профиля пользователя они не действуют
    await openConfig(page, '#/config/rules');
    await expect(page.getByTestId('routing-mihomo-own-profile')).toBeVisible({ timeout: T.page });

    // возврат строкой панели: подтверждение возврата и панель снова активна
    await openCores(page);
    await page.getByTestId('profile-panel-take').click();
    await expect(dialog).toBeVisible({ timeout: T.action });
    await expect(dialog).toContainText(startOf('cfg.prof.to_panel_body'));
    await dialog.getByRole('button', { name: exactOf('cfg.prof.to_panel_confirm') }).click();
    await expect(page.getByTestId('profile-panel-row')).toHaveAttribute('data-active', 'true', {
      timeout: T.save * 2
    });
    await expect(page.getByTestId(`profile-row-${PREFIX}a`)).toHaveAttribute(
      'data-active',
      'false'
    );

    await guard.assertClean();
  }
);

test(
  'profiles: черновик блокирует переход',
  {
    tag: ONE_CORE_TAG,
    annotation: [
      {
        type: SLOW_ANNOTATION,
        description: 'отказы при открытом черновике и активация профиля Mihomo с перезапуском'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'блокировка смены профиля открытым черновиком не зависит от активного ядра; covered-by: profiles: активация и возврат'
      }
    ]
  },
  async ({ page }) => {
    test.setTimeout(T.save * 16);
    test.skip(initial === null, 'Mihomo не установлен');
    test.skip(initial?.plain === true, 'config.yaml — обычный файл: переход его усыновит');
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await resetDraft(page);
    await createProfile(page, `${PREFIX}b`);
    await createProfile(page, `${PREFIX}c`);
    await ensurePanelOwns(page);

    // открытый черновик при управлении панели: переход недоступен, причина написана строкой
    await addToDraft(page, nodeLink('vless_ws.txt', randomPort(), 'RtUiDraft'));
    await openCores(page);
    const hint = page.getByTestId('profiles-draft-hint');
    await expect(hint).toBeVisible({ timeout: T.page });
    const activate = page.getByTestId(`profile-activate-${PREFIX}b`);
    await expect(activate).toBeDisabled();
    await expect(activate).toHaveAttribute('aria-describedby', /.+/);

    // сброс черновика снимает блокировку
    await resetDraft(page);
    await expect(hint).toBeHidden({ timeout: T.page });
    await expect(activate).toBeEnabled();

    // смена своего профиля на другой своего профиля черновика не касается и не блокируется
    await activateViaApi(page, `${PREFIX}b`);
    await addToDraft(page, nodeLink('vless_ws.txt', randomPort(), 'RtUiDraftTwo'));
    await page.reload();
    await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.page });
    await page.getByTestId('kernel-switch-mihomo').click();
    const other = page.getByTestId(`profile-activate-${PREFIX}c`);
    await expect(other).toBeEnabled({ timeout: T.page });
    await resetDraft(page);

    await guard.assertClean();
  }
);

test(
  'profiles: цель возврата',
  {
    tag: ONE_CORE_TAG,
    annotation: [
      {
        type: SLOW_ANNOTATION,
        description: 'активация профиля Mihomo и возврат: полный перезапуск Mihomo на каждом шаге'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'выбор цели возврата при переключении профилей Mihomo не зависит от активного ядра; covered-by: profiles: активация и возврат'
      }
    ]
  },
  async ({ page }) => {
    test.setTimeout(T.save * 16);
    test.skip(initial === null, 'Mihomo не установлен');
    test.skip(initial?.plain === true, 'config.yaml — обычный файл: переход его усыновит');
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await resetDraft(page);

    // профиль, на котором стоял Mihomo перед возвратом панели, становится целью возврата
    await createProfile(page, `${PREFIX}prev`);
    await activateViaApi(page, `${PREFIX}prev`);
    await ensurePanelOwns(page);
    expect((await standState(page)).returnTarget, 'цель возврата').toBe(`${PREFIX}prev`);

    await openCores(page);
    const row = page.getByTestId(`profile-row-${PREFIX}prev`);
    await expect(row).toBeVisible({ timeout: T.page });
    const remove = page.getByTestId(`profile-delete-${PREFIX}prev`);
    await expect(remove).toBeDisabled();
    await expect(remove).toHaveAttribute('aria-describedby', /.+/);
    await expect(page.getByTestId(`profile-prev-target-${PREFIX}prev`)).toBeVisible();

    // переименование цели возврата — отказ под полем; Esc закрывает поле, фокус возвращается
    const rename = page.getByTestId(`profile-rename-${PREFIX}prev`);
    await rename.click();
    const input = page.getByTestId(`profile-rename-input-${PREFIX}prev`);
    await expect(input).toBeFocused();
    await input.fill(`${PREFIX}prev-new`);
    await input.press('Enter');
    const error = page.getByTestId(`profile-rename-error-${PREFIX}prev`);
    await expect(error).toBeVisible({ timeout: T.action });
    await expect(error).toHaveText(startOf('cfg.prof.err_prev_target'));
    await expect(error).toHaveAttribute('role', 'alert');
    await input.press('Escape');
    await expect(input).toBeHidden();
    await expect(rename).toBeFocused();

    await guard.assertClean();
  }
);

test(
  'profiles: имя и удаление',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'валидация имени и удаление неактивного профиля Mihomo не зависят от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 4);
    test.skip(initial === null, 'Mihomo не установлен');
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await createProfile(page, `${PREFIX}del`, 'empty');
    await openCores(page);

    // у профиля панели нет «Переименовать» и «Удалить»
    await expect(page.getByTestId('profile-panel-row')).toBeVisible();
    await expect(page.getByTestId('profile-rename-xcp-main')).toHaveCount(0);
    await expect(page.getByTestId('profile-delete-xcp-main')).toHaveCount(0);

    // префикс xcp- отклоняется
    await page.getByTestId(`profile-rename-${PREFIX}del`).click();
    const input = page.getByTestId(`profile-rename-input-${PREFIX}del`);
    await input.fill('xcp-x');
    await input.press('Enter');
    await expect(page.getByTestId(`profile-rename-error-${PREFIX}del`)).toHaveText(
      startOf('cfg.prof.err_reserved')
    );
    await input.press('Escape');

    // удаление: подтверждение danger, строка исчезает
    await page.getByTestId(`profile-delete-${PREFIX}del`).click();
    const dialog = confirmDialog(page);
    await expect(dialog).toBeVisible({ timeout: T.action });
    await dialog.getByRole('button', { name: exactOf('cfg.prof.delete_confirm') }).click();
    await expect(page.getByTestId(`profile-row-${PREFIX}del`)).toHaveCount(0, { timeout: T.page });
    expect(await userProfiles(page), 'профиль удалён с диска').not.toContain(`${PREFIX}del`);

    await guard.assertClean();
  }
);

test(
  'profiles: профиль без API',
  {
    tag: CORE_TAG,
    annotation: {
      type: SLOW_ANNOTATION,
      description: 'подготовка профилей Mihomo с перезапуском ядра'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 16);
    test.skip(initial === null, 'Mihomo не установлен');
    test.skip(RT.core !== 'mihomo', 'пометка «API не настроен» видна, пока работает ядро Mihomo');
    test.skip(initial?.plain === true, 'config.yaml — обычный файл: переход его усыновит');
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await resetDraft(page);

    // профиль без контроллера: активен, ядро работает, API недоступен
    await createProfile(page, `${PREFIX}noapi`, 'empty');
    await activateViaApi(page, `${PREFIX}noapi`);

    // сам переход уже сделан API; консоль проверяется на странице «Службы»
    const guard = attachConsoleGuard(page);
    await page.goto('/#/services', { timeout: T.page, waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('mihomo-no-api-note')).toBeVisible({ timeout: T.save * 2 });

    await guard.assertClean();
  }
);

// --- Диалоги «Новый профиль» и «Заполнить из профиля» ---

/** «Новый профиль» открыт кнопкой шапки, сводка пришла с сервера. */
async function openNewDialog(page: Page) {
  await page.getByTestId('profiles-new').click();
  const dialog = page.getByTestId('new-profile-modal');
  await expect(dialog).toBeVisible({ timeout: T.action });
  await expect(page.getByTestId('new-profile-summary-loading')).toHaveCount(0, {
    timeout: T.page
  });
  await expect(page.getByTestId('new-profile-summary')).toBeVisible();
  return dialog;
}

test(
  'profiles: новый профиль из шаблона',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'создание неактивного профиля Mihomo из шаблона не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 4);
    test.skip(initial === null, 'Mihomo не установлен');
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await resetDraft(page);
    await openCores(page);
    const before = await standState(page);

    const dialog = await openNewDialog(page);
    // восемь шаблонов, по умолчанию Rule-Based
    await expect(dialog.locator('[data-testid^="new-profile-template-"]')).toHaveCount(8);
    await expect(page.getByTestId('new-profile-template-rule-based')).toBeChecked();
    await page.getByTestId('new-profile-template-zkeen').check();
    await expect(page.getByTestId('new-profile-template-zkeen')).toBeChecked();

    // сводка видна до создания; без имени создание недоступно
    const summary = page.getByTestId('new-profile-summary');
    await expect(summary).toContainText(startOf('cfg.prof.sum_check'));
    await expect(summary).toContainText(startOf('cfg.prof.sum_added'));
    const confirm = page.getByTestId('new-profile-confirm');
    await expect(confirm).toBeDisabled();

    await page.getByTestId('new-profile-name').fill(`${PREFIX}tpl`);
    await expect(confirm).toBeEnabled();
    profilesCreated = true;
    await confirm.click();

    // диалог закрылся, строка в списке под фокусом, профиль не активировался
    await expect(dialog).toBeHidden({ timeout: T.save });
    const row = page.getByTestId(`profile-row-${PREFIX}tpl`);
    await expect(row).toBeVisible({ timeout: T.page });
    await expect(row).toHaveAttribute('data-active', 'false');
    await expect(row).toBeFocused();
    const toast = page.locator('.toast').filter({ hasText: `${PREFIX}tpl` });
    await expect(toast).toBeVisible({ timeout: T.action });
    await expect(toast.getByRole('button', { name: exactOf('cfg.prof.activate') })).toBeVisible();
    const after = await standState(page);
    expect(after.active, 'профиль сам не активируется').toBe(before.active);
    expect(after.taken, 'владелец Mihomo не менялся').toBe(before.taken);

    await guard.assertClean();
  }
);

test(
  'profiles: копия профиля панели',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'создание копии профиля панели Mihomo не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 8);
    test.skip(initial === null, 'Mihomo не установлен');
    test.skip(initial?.plain === true, 'config.yaml — обычный файл: переход его усыновит');
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await resetDraft(page);
    await ensurePanelOwns(page);
    await openCores(page);

    // «Копировать» на строке панели: сегмент «Копия профиля», источник — профиль панели
    await page.getByTestId('profile-panel-copy').click();
    const dialog = page.getByTestId('new-profile-modal');
    await expect(dialog).toBeVisible({ timeout: T.action });
    await expect(page.getByTestId('new-profile-mode-copy')).toHaveAttribute('aria-pressed', 'true');
    await expect(page.getByTestId('new-profile-source')).toHaveValue('xcp-main');
    await expect(page.getByTestId('new-profile-summary-loading')).toHaveCount(0, {
      timeout: T.page
    });
    await expect(page.getByTestId('new-profile-summary')).toContainText(
      startOf('cfg.prof.sum_copy_panel')
    );

    await page.getByTestId('new-profile-name').fill(`${PREFIX}copy`);
    profilesCreated = true;
    await page.getByTestId('new-profile-confirm').click();
    await expect(dialog).toBeHidden({ timeout: T.save });
    await expect(page.getByTestId(`profile-row-${PREFIX}copy`)).toBeVisible({ timeout: T.page });

    await guard.assertClean();
  }
);

test(
  'profiles: копия недоступна без файла',
  {
    tag: ONE_CORE_TAG,
    annotation: [
      {
        type: SLOW_ANNOTATION,
        description: 'подготовка профилей Mihomo с перезапуском ядра'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'запрет копирования профиля без файла на диске не зависит от активного ядра; covered-by: profiles: активация и возврат'
      }
    ]
  },
  async ({ page }) => {
    test.setTimeout(T.save * 16);
    test.skip(initial === null, 'Mihomo не установлен');
    test.skip(initial?.plain === true, 'config.yaml — обычный файл: переход его усыновит');
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await resetDraft(page);

    // Mihomo на своём профиле: файла xcp-main.yaml нет
    await createProfile(page, `${PREFIX}own`);
    await activateViaApi(page, `${PREFIX}own`);
    await openCores(page);
    await expect(page.getByTestId('profile-panel-copy')).toBeDisabled();
    await expect(page.getByTestId('profile-panel-copy-off')).toBeVisible();

    // в диалоге пункт «Профиль панели» есть, но недоступен, под полем пояснение
    await page.getByTestId(`profile-copy-${PREFIX}own`).click();
    await expect(page.getByTestId('new-profile-modal')).toBeVisible({ timeout: T.action });
    await expect(page.getByTestId('new-profile-source')).toHaveValue(`${PREFIX}own`);
    const panelOption = page.getByTestId('new-profile-source').locator('option[value="xcp-main"]');
    await expect(panelOption).toBeDisabled();
    await expect(panelOption).toHaveText(exactOf('cfg.prof.copy_panel_opt_off'));
    await expect(page.getByTestId('new-profile-source-hint')).toBeVisible();

    await guard.assertClean();
  }
);

test(
  'profiles: имя',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'проверка имени в диалоге нового профиля не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 4);
    test.skip(initial === null, 'Mihomo не установлен');
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await createProfile(page, `${PREFIX}dup`, 'empty');
    await openCores(page);
    await openNewDialog(page);

    const name = page.getByTestId('new-profile-name');
    const error = page.getByTestId('new-profile-name-error');
    const confirm = page.getByTestId('new-profile-confirm');

    // имя не введено: ошибки нет, создание недоступно
    await expect(error).toHaveCount(0);
    await expect(confirm).toBeDisabled();

    // префикс панели
    await name.fill('xcp-x');
    await expect(error).toHaveText(startOf('cfg.prof.err_reserved'));
    await expect(name).toHaveAttribute('aria-invalid', 'true');
    await expect(name).toHaveAttribute('aria-describedby', /.+/);
    await expect(confirm).toBeDisabled();

    // формат
    await name.fill('a b');
    await expect(error).toHaveText(startOf('profiles.name_rules', 20));
    await expect(confirm).toBeDisabled();

    // занятое имя
    await name.fill(`${PREFIX}dup`);
    await expect(error).toContainText(`${PREFIX}dup`);
    await expect(confirm).toBeDisabled();

    // свободное имя снимает ошибку
    await name.fill(`${PREFIX}free`);
    await expect(error).toHaveCount(0);
    await expect(confirm).toBeEnabled();

    await guard.assertClean();
  }
);

test(
  'profiles: нет источников — сводка по источникам',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'сводка по источникам в диалоге нового профиля не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 4);
    test.skip(initial === null, 'Mihomo не установлен');
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    // что подставится, решает сервер: источники читаются тем же предпросмотром, что видит диалог
    const plan = await api(page, 'GET', '/api/mihomo/profiles/preview?template=rule-based.yaml');
    expect(plan.status, 'предпросмотр шаблона').toBe(200);
    const noSources = plan.data?.no_sources === true;
    await openCores(page);
    await openNewDialog(page);

    const warning = page.getByTestId('new-profile-no-sources');
    const nodes = page.getByTestId('new-profile-sum-nodes');
    if (noSources) {
      // источников с узлами нет: предупреждение вместо строки про узлы, создание разрешено
      await expect(warning).toBeVisible();
      await expect(warning).toContainText(startOf('cfg.prof.sum_no_sources', 30));
      await expect(nodes).toHaveCount(0);
      await page.getByTestId('new-profile-name').fill(`${PREFIX}nosrc`);
      await expect(page.getByTestId('new-profile-confirm')).toBeEnabled();
    } else {
      // источники есть: строка про узлы, предупреждения нет
      await expect(nodes).toBeVisible();
      await expect(warning).toHaveCount(0);
    }

    await guard.assertClean();
  }
);

test(
  'profiles: заполнить секции',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'диалог заполнения секций профиля Mihomo не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 8);
    test.skip(initial === null, 'Mihomo не установлен');
    test.skip(initial?.plain === true, 'config.yaml — обычный файл: переход его усыновит');
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await resetDraft(page);
    await ensurePanelOwns(page);
    await openCores(page);

    // «Заполнить из профиля» есть только у панели-владельца
    await page.getByTestId('profile-panel-fill').click();
    const dialog = page.getByTestId('fill-sections-modal');
    await expect(dialog).toBeVisible({ timeout: T.action });
    await expect(page.getByTestId('fill-sections-warning')).toBeVisible();

    // других профилей нет: «Из профиля» недоступен, шаблоны остаются
    if ((await userProfiles(page)).length === 0) {
      await page.getByTestId('fill-sections-mode-profile').click();
      await expect(page.getByTestId('fill-sections-select')).toBeDisabled();
      await expect(page.getByTestId('fill-sections-no-profiles')).toBeVisible();
      await expect(page.getByTestId('fill-sections-confirm')).toBeDisabled();
      await page.getByTestId('fill-sections-mode-template').click();
      await expect(page.getByTestId('fill-sections-select')).toBeEnabled();
    }

    // шаблон zkeen: значения идут в черновик, диалог закрывается, тост называет «Применить»
    await page.getByTestId('fill-sections-select').selectOption('zkeen');
    await page.getByTestId('fill-sections-confirm').click();
    await expect(dialog).toBeHidden({ timeout: T.save });
    await expect(
      page.locator('.toast').filter({ hasText: startOf('cfg.prof.filled_toast') })
    ).toBeVisible({ timeout: T.action });

    const st = await standState(page);
    expect(st.changes, 'значения лежат в черновике, не в файле').toBeGreaterThan(0);
    const view = await api(page, 'GET', '/api/configlayer/cores?kernel=mihomo');
    expect(view.status, 'GET /api/configlayer/cores').toBe(200);
    const sniffer = ((view.data?.sections ?? []) as { id: string }[]).find(
      (x) => x.id === 'sniffer'
    );
    expect(sniffer, 'секция sniffer').toBeDefined();
    expect(JSON.stringify(sniffer), 'ключ шаблона zkeen в секции sniffer').toContain(
      'skip-dst-address'
    );

    // черновик сбрасывается в afterEach (restoreStand)
    await guard.assertClean();
  }
);

test(
  'profiles: 390 px диалог',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'вёрстка диалога нового профиля на 390 px не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 4);
    test.skip(initial === null, 'Mihomo не установлен');
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 390, height: 844 });
    await startPage(page);
    await openCores(page);
    await openNewDialog(page);

    const pageScroll = await page.evaluate(
      () => document.documentElement.scrollWidth - document.documentElement.clientWidth
    );
    expect(pageScroll, 'горизонтальная прокрутка страницы').toBeLessThanOrEqual(0);

    // восемь карточек шаблонов прокручиваются внутри тела, кнопки внизу видны всегда
    const scroll = await page.getByTestId('new-profile-scroll').evaluate((el) => ({
      scrollable: el.scrollHeight > el.clientHeight,
      height: el.clientHeight,
      overflowX: el.scrollWidth - el.clientWidth
    }));
    expect(scroll.scrollable, 'тело диалога прокручивается').toBe(true);
    expect(scroll.height, 'тело не выше половины экрана').toBeLessThanOrEqual(844 * 0.5 + 1);
    expect(scroll.overflowX, 'горизонтальная прокрутка тела').toBeLessThanOrEqual(0);

    // кнопки столбцом, на всю ширину, цели нажатия не меньше 44 px
    const ok = await page.getByTestId('new-profile-confirm').boundingBox();
    const cancel = await page.getByTestId('new-profile-cancel').boundingBox();
    expect(ok, 'кнопка «Создать профиль» видна').not.toBeNull();
    expect(cancel, 'кнопка «Отмена» видна').not.toBeNull();
    expect(cancel!.y, 'кнопки столбцом').toBeGreaterThan(ok!.y + ok!.height - 2);
    expect(Math.abs(cancel!.x - ok!.x), 'кнопки одного края').toBeLessThanOrEqual(2);
    expect(ok!.height, 'высота кнопки создания').toBeGreaterThanOrEqual(44);
    expect(cancel!.height, 'высота кнопки отмены').toBeGreaterThanOrEqual(44);
    expect(cancel!.y + cancel!.height, 'кнопки в пределах экрана').toBeLessThanOrEqual(844);
    expect(ok!.x + ok!.width, 'кнопки в пределах ширины').toBeLessThanOrEqual(390);

    const cards = page.locator('[data-testid^="new-profile-template-"]');
    const total = await cards.count();
    expect(total, 'восемь шаблонов').toBe(8);
    for (let i = 0; i < total; i++) {
      const box = await cards.nth(i).locator('xpath=ancestor::label').boundingBox();
      expect(box, `карточка шаблона ${i} видна`).not.toBeNull();
      expect(box!.height, `высота карточки шаблона ${i}`).toBeGreaterThanOrEqual(44);
    }

    await guard.assertClean();
  }
);

// --- Доступность и 390 px ---

const AXE_THEMES = ['dark', 'light'] as const;
const AXE_ACCENTS = ['indigo', 'steel', 'graphite'] as const;

test(
  'profiles axe: темы dark и light и акценты',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'проверка axe карточки профилей во всех темах и акцентах не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 4);
    test.skip(initial === null, 'Mihomo не установлен');
    const guard = attachConsoleGuard(page);
    await page.addInitScript(() => {
      localStorage.setItem('theme', 'dark');
      localStorage.setItem('accent', 'indigo');
    });
    await page.setViewportSize({ width: 1280, height: 900 });
    await startPage(page);
    await createProfile(page, `${PREFIX}axe`, 'empty');
    await openCores(page);
    await expect(page.getByTestId(`profile-row-${PREFIX}axe`)).toBeVisible();

    const problems: string[] = [];
    const checkCombos = async (scope: string, label: string) => {
      for (const theme of AXE_THEMES) {
        await switchThemeInPlace(page, theme);
        for (const accent of AXE_ACCENTS) {
          await switchAccentInPlace(page, accent);
          const look = await page.evaluate(() => ({
            theme: document.documentElement.getAttribute('data-theme'),
            accent: document.documentElement.getAttribute('data-accent')
          }));
          if (look.theme !== theme)
            problems.push(`${label} ${theme}/${accent}: тема ${look.theme}, ожидалась ${theme}`);
          if (look.accent !== accent)
            problems.push(`${label} ${theme}/${accent}: акцент ${look.accent}, ожидался ${accent}`);
          for (const v of await axeSevere(page, [scope])) {
            problems.push(`${label} ${theme}/${accent}: axe ${v}`);
          }
        }
      }
    };

    await checkCombos('[data-testid="profiles-card"]', 'карточка');

    // диалог «Новый профиль»: шаблоны, сводка и кнопки
    await openNewDialog(page);
    await checkCombos('[data-testid="new-profile-modal"]', 'диалог «Новый профиль»');
    await page.getByTestId('new-profile-cancel').click();
    await expect(page.getByTestId('new-profile-modal')).toBeHidden();

    // диалог «Заполнить из профиля»: только когда Mihomo ведёт панель
    const fill = page.getByTestId('profile-panel-fill');
    if ((await fill.count()) > 0) {
      await fill.click();
      await expect(page.getByTestId('fill-sections-modal')).toBeVisible({ timeout: T.action });
      await checkCombos('[data-testid="fill-sections-modal"]', 'диалог «Заполнить»');
      await page.getByTestId('fill-sections-cancel').click();
      await expect(page.getByTestId('fill-sections-modal')).toBeHidden();
    }

    expect(problems, problems.join('\n')).toEqual([]);
    await guard.assertClean();
  }
);

test(
  'profiles: 390 px — без горизонтальной прокрутки, кнопки не меньше 44 px',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'вёрстка карточки профилей на 390 px не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 4);
    test.skip(initial === null, 'Mihomo не установлен');
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 390, height: 844 });
    await startPage(page);
    // единицы профилей и имя максимальной длины (63 символа): строки растут вертикально
    const longName = `${PREFIX}${'x'.repeat(63 - PREFIX.length)}`;
    for (const name of [`${PREFIX}m1`, `${PREFIX}m2`, `${PREFIX}m3`, `${PREFIX}m4`, longName]) {
      await createProfile(page, name, 'empty');
    }
    await openCores(page);
    await expect(page.getByTestId(`profile-row-${longName}`)).toBeVisible({ timeout: T.page });

    const pageScroll = await page.evaluate(
      () => document.documentElement.scrollWidth - document.documentElement.clientWidth
    );
    expect(pageScroll, 'горизонтальная прокрутка страницы').toBeLessThanOrEqual(0);

    const buttons = page.getByTestId('profiles-card').getByRole('button');
    const count = await buttons.count();
    expect(count, 'в карточке есть кнопки').toBeGreaterThan(0);
    for (let i = 0; i < count; i++) {
      const box = await buttons.nth(i).boundingBox();
      expect(box, `кнопка ${i} видна`).not.toBeNull();
      expect(box!.height, `высота кнопки ${i}`).toBeGreaterThanOrEqual(44);
      expect(box!.x + box!.width, `кнопка ${i} в пределах экрана`).toBeLessThanOrEqual(390);
    }

    // действия строки идут сеткой в две колонки: «Править» и «Копировать» стоят рядом
    const edit = await page.getByTestId(`profile-edit-${PREFIX}m1`).boundingBox();
    const copy = await page.getByTestId(`profile-copy-${PREFIX}m1`).boundingBox();
    expect(edit, 'кнопка «Править»').not.toBeNull();
    expect(copy, 'кнопка «Копировать»').not.toBeNull();
    expect(Math.abs(edit!.y - copy!.y), 'кнопки в одном ряду').toBeLessThanOrEqual(2);
    expect(copy!.x, 'вторая колонка').toBeGreaterThan(edit!.x);

    await guard.assertClean();
  }
);
