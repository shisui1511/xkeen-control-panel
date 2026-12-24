// e2e-pages: config/groups config/rules
// router-area: routing
import { test, expect, type Page } from '@playwright/test';
import { axeSevere } from './lib/axe';
import { attachConsoleGuard } from './lib/console';
import { T } from './lib/env';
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
import { switchThemeInPlace } from './lib/pages';

// Вкладки «Группы» и «Правила» раздела «Конфигурация» на настоящей панели (фаза 146,
// план 17): маршруты #/config/groups и #/config/rules, общая полоса черновика, состояния
// загрузки и пустые состояния, полоса вкладок на 390 px в обеих темах и проход axe.
// Ответы сети не подменяются. Черновик сбрасывается до и после прогона. Ядро не читается и
// не меняется. В вывод не попадают имена узлов и групп.

test.describe.configure({ mode: 'serial' });

test.beforeAll(async ({ browser }) => {
  await withPanel(browser, (page) => resetDraft(page));
});

test.afterAll(async ({ browser }) => {
  await withPanel(browser, async (page) => {
    await waitApplyIdle(page, 'перед сбросом черновика');
    await resetDraft(page);
  });
});

async function openConfig(page: Page, hash: string): Promise<void> {
  await page.goto(`/${hash}`, { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.page });
}

/** Страница, на которой API панели доступно из браузера (сессия и токен CSRF). */
async function startPage(page: Page): Promise<void> {
  await page.goto('/', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await page.locator('.main-content').first().waitFor({ state: 'visible', timeout: T.page });
}

/** Вкладка загружена: она видна и скелетона больше нет. */
async function tabReady(page: Page, testId: string): Promise<void> {
  const tab = page.getByTestId(testId);
  await expect(tab).toBeVisible({ timeout: T.page });
  await expect(tab.locator('.skeleton')).toHaveCount(0, { timeout: T.page });
}

interface RoutingProbe {
  groups: number;
  rules: number;
  hasSources: boolean;
}

async function routingProbe(page: Page): Promise<RoutingProbe> {
  const view = await api(page, 'GET', '/api/configlayer/routing');
  expect(view.status, 'GET /api/configlayer/routing').toBe(200);
  const groups = view.data?.groups;
  const rules = view.data?.rules;
  return {
    groups: Array.isArray(groups) ? groups.length : 0,
    rules: Array.isArray(rules) ? rules.length : 0,
    hasSources: view.data?.has_sources === true
  };
}

test(
  'routing: вкладки открываются кликом и по маршруту, полоса черновика общая',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'навигация по вкладкам маршрутизации и общая полоса черновика не зависят от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await resetDraft(page);

    await openConfig(page, '#/config/nodes');
    await expect(page.getByTestId('config-tab-nodes')).toHaveAttribute('aria-selected', 'true');
    await tabReady(page, 'nodes-tab');
    // CFG2-01: в чистом состоянии полоса черновика скрыта и не занимает sticky-высоты
    await expect(page.getByTestId('config-draftbar')).toHaveCount(0);

    await page.getByTestId('config-tab-groups').click();
    await expect(page).toHaveURL(/#\/config\/groups$/);
    await expect(page.getByTestId('config-tab-groups')).toHaveAttribute('aria-selected', 'true');
    await tabReady(page, 'groups-tab');
    await expect(page.getByTestId('nodes-tab')).toHaveCount(0);
    await expect(page.getByTestId('config-draftbar')).toHaveCount(0);

    await page.getByTestId('config-tab-rules').click();
    await expect(page).toHaveURL(/#\/config\/rules$/);
    await expect(page.getByTestId('config-tab-rules')).toHaveAttribute('aria-selected', 'true');
    await tabReady(page, 'rules-tab');
    await expect(page.getByTestId('groups-tab')).toHaveCount(0);
    await expect(page.getByTestId('config-draftbar')).toHaveCount(0);

    await page.getByTestId('config-tab-files').click();
    await expect(page).toHaveURL(/#\/config\/files$/);
    await expect(page.getByTestId('files-tab')).toBeVisible({ timeout: T.action });
    await expect(page.getByTestId('rules-tab')).toHaveCount(0);
    await expect(page.getByTestId('config-draftbar')).toHaveCount(0);

    // порядок вкладок: Узлы, Группы, Правила, Списки, Xray │ Mihomo, Файлы
    const order = await page
      .locator('[data-testid="config-tabs"] [role="tab"]')
      .evaluateAll((els) => els.map((e) => e.getAttribute('data-testid')));
    expect(order).toEqual([
      'config-tab-nodes',
      'config-tab-groups',
      'config-tab-rules',
      'config-tab-lists',
      'config-tab-cores',
      'config-tab-files'
    ]);

    // прямой переход и перезагрузка открывают ту же вкладку
    for (const [hash, tab, other] of [
      ['#/config/groups', 'groups-tab', 'rules-tab'],
      ['#/config/rules', 'rules-tab', 'groups-tab']
    ] as const) {
      await openConfig(page, hash);
      await tabReady(page, tab);
      await page.waitForLoadState('networkidle', { timeout: T.network }).catch(() => {});
      await page.reload({ timeout: T.page, waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.page });
      await tabReady(page, tab);
      await expect(page.getByTestId(other)).toHaveCount(0);
    }

    await guard.assertClean();
  }
);

test(
  'routing: пустые состояния и список по данным настоящего представления',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'отображение пустых состояний маршрутизации не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await resetDraft(page);
    const probe = await routingProbe(page);

    await openConfig(page, '#/config/groups');
    await tabReady(page, 'groups-tab');
    const groupsTab = page.getByTestId('groups-tab');
    if (probe.groups > 0) {
      await expect(groupsTab.locator('[data-testid^="group-row-"]')).toHaveCount(probe.groups);
      await expect(page.getByTestId('groups-count')).toBeVisible();
    } else if (!probe.hasSources) {
      // источников нет: группы по умолчанию ещё не созданы (D-09)
      await expect(
        groupsTab.getByRole('heading', { name: /Групп пока нет|No groups yet/ })
      ).toBeVisible();
      await groupsTab.getByRole('button', { name: /Перейти к узлам|Go to nodes/ }).click();
      await expect(page).toHaveURL(/#\/config\/nodes$/);
      await expect(page.getByTestId('nodes-tab')).toBeVisible({ timeout: T.action });
    } else {
      await expect(groupsTab.getByRole('heading', { name: /Групп нет|No groups/ })).toBeVisible();
    }

    await openConfig(page, '#/config/rules');
    await tabReady(page, 'rules-tab');
    const rulesTab = page.getByTestId('rules-tab');
    if (probe.rules === 0) {
      await expect(
        rulesTab.getByRole('heading', { name: /Правил пока нет|No rules yet/ })
      ).toBeVisible();
    } else {
      await expect(rulesTab.locator('[data-testid^="rule-row-"]')).toHaveCount(probe.rules);
      await expect(page.getByTestId('rules-fallback')).toBeVisible();
    }

    await guard.assertClean();
  }
);

test(
  'routing: 390 px, темы dark и light — без горизонтальной прокрутки, полоса вкладок прокручивается внутри себя',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'вёрстка вкладок маршрутизации на 390 px не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.addInitScript(() => localStorage.setItem('theme', 'dark'));
    await page.setViewportSize({ width: 390, height: 844 });
    await startPage(page);

    for (const [hash, tab] of [
      ['#/config/groups', 'groups-tab'],
      ['#/config/rules', 'rules-tab']
    ] as const) {
      await openConfig(page, hash);
      await tabReady(page, tab);
      for (const theme of ['dark', 'light'] as const) {
        await switchThemeInPlace(page, theme);
        expect(
          await page.evaluate(() => document.documentElement.getAttribute('data-theme')),
          `${hash} ${theme}: применена тема`
        ).toBe(theme);

        const metrics = await page.evaluate(() => {
          const strip = document.querySelector(
            '[data-testid="config-tabs"] .tabs'
          ) as HTMLElement | null;
          const root = document.documentElement;
          return {
            overflowX: strip ? getComputedStyle(strip).overflowX : '',
            wrap: strip ? getComputedStyle(strip).flexWrap : '',
            pageScroll: root.scrollWidth - root.clientWidth
          };
        });
        expect(metrics.overflowX, `${hash} ${theme}: прокрутка полосы`).toBe('auto');
        expect(metrics.wrap, `${hash} ${theme}: вкладки не переносятся`).toBe('nowrap');
        expect(
          metrics.pageScroll,
          `${hash} ${theme}: горизонтальная прокрутка страницы`
        ).toBeLessThanOrEqual(0);
      }
    }

    await guard.assertClean();
  }
);

test(
  'routing axe: вкладки, темы dark и light',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'проверка axe вкладок маршрутизации не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.addInitScript(() => localStorage.setItem('theme', 'dark'));
    await page.setViewportSize({ width: 1280, height: 900 });
    await startPage(page);
    await resetDraft(page);

    const problems: string[] = [];
    for (const [hash, tab] of [
      ['#/config/groups', 'groups-tab'],
      ['#/config/rules', 'rules-tab']
    ] as const) {
      await openConfig(page, hash);
      await tabReady(page, tab);

      for (const width of [1280, 390]) {
        await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
        // области должны быть видимы: include без совпадений axe считает ошибкой
        await expect(page.locator('[role="tablist"]').first()).toBeVisible({ timeout: T.action });
        await expect(page.getByTestId(tab)).toBeVisible({ timeout: T.action });
        for (const theme of ['dark', 'light'] as const) {
          await switchThemeInPlace(page, theme);
          const applied = await page.evaluate(() =>
            document.documentElement.getAttribute('data-theme')
          );
          if (applied !== theme)
            problems.push(
              `${hash} ${width}px ${theme}: тема применена ${applied}, ожидалась ${theme}`
            );
          for (const v of await axeSevere(page, ['[role="tablist"]', `[data-testid="${tab}"]`])) {
            problems.push(`${hash} ${width}px ${theme}: axe ${v}`);
          }
        }
      }
    }
    expect(problems, problems.join('\n')).toEqual([]);

    await guard.assertClean();
  }
);

// --- Владение маршрутизацией (фаза 146, план 18) ---

interface OwnerSnap {
  taken: boolean;
  desired: boolean;
  xray: boolean;
  mihomo: boolean;
  mihomoOwn: boolean;
  checks: number;
  revision: number;
  changes: number;
  running: boolean;
}

/** Снимок слоя: кто владеет маршрутизацией, какие ядра установлены, проблемы проверки. */
async function ownerSnap(page: Page): Promise<OwnerSnap> {
  const st = await api(page, 'GET', '/api/configlayer/state');
  expect(st.status, 'GET /api/configlayer/state').toBe(200);
  const routing = (st.data?.routing ?? {}) as {
    desired?: boolean;
    desired_mihomo?: boolean;
    mihomo_active?: string;
    xray?: { taken?: boolean } | null;
    mihomo?: { taken?: boolean } | null;
  };
  const apply = (st.data?.apply ?? {}) as { running?: boolean };
  const active = String(routing.mihomo_active ?? '');
  return {
    taken: routing.xray?.taken === true || routing.mihomo?.taken === true,
    desired: routing.desired === true,
    xray: !!routing.xray,
    mihomo: !!routing.mihomo,
    mihomoOwn: active !== '' && active !== 'config.yaml' && routing.desired_mihomo !== true,
    checks: Array.isArray(st.data?.checks) ? st.data.checks.length : 0,
    revision: Number(st.data?.draft_revision ?? 0),
    changes: Number(st.data?.draft_changes ?? 0),
    running: apply.running === true
  };
}

/** Запускает «Применить» и ждёт конца: применение не идёт, в черновике нет изменений. */
async function applyAndWait(page: Page): Promise<void> {
  const start = await api(page, 'POST', '/api/configlayer/apply', {});
  expect(start.status, 'запуск применения').toBe(200);
  await expect
    .poll(
      async () => {
        const s = await ownerSnap(page);
        return !s.running && s.changes === 0;
      },
      { timeout: T.save * 4, intervals: [2000] }
    )
    .toBe(true);
}

/** Берёт или возвращает маршрутизацию настоящими маршрутами и применяет. */
async function setOwnership(page: Page, take: boolean): Promise<void> {
  const s = await ownerSnap(page);
  if (s.taken === take && s.desired === take) return;
  const res = await api(page, 'POST', `/api/configlayer/routing/${take ? 'take' : 'release'}`, {
    revision: s.revision
  });
  expect(res.status, take ? 'взятие через API' : 'возврат через API').toBe(200);
  await applyAndWait(page);
}

const DEFAULT_GROUP_NAMES = new Set(['Авто', 'Прокси']);

async function routingGroups(page: Page): Promise<{ id: string; name: string }[]> {
  const res = await api(page, 'GET', '/api/configlayer/routing');
  if (res.status !== 200) return [];
  return ((res.data?.groups ?? []) as { id?: string; name?: string }[])
    .map((g) => ({ id: String(g.id ?? ''), name: String(g.name ?? '') }))
    .filter((g) => g.id !== '');
}

async function deleteAddedRoutingGroups(
  page: Page,
  beforeIds: Set<string>,
  keepDefaults: boolean
): Promise<void> {
  const cascade = { mode: 'redirect', to: { kind: 'direct' } };
  const added = (await routingGroups(page)).filter(
    (g) => !beforeIds.has(g.id) && (!keepDefaults || !DEFAULT_GROUP_NAMES.has(g.name))
  );
  for (const g of [...added].reverse()) {
    const cur = await ownerSnap(page);
    await api(page, 'POST', '/api/configlayer/routing/groups/delete', {
      revision: cur.revision,
      id: g.id,
      cascade
    });
  }
}

/**
 * Приводит стенд к состоянию «маршрутизацией управляет XKeen» и возвращает функцию
 * отката: сбрасывает черновик, убирает добавленные узлы и авто-группы, возвращает прежнего владельца.
 */
async function prepareXKeen(page: Page): Promise<() => Promise<void>> {
  await resetDraft(page);
  const before = await ownerSnap(page);
  const groupsBefore = new Set((await routingGroups(page)).map((g) => g.id));
  if (before.taken) await setOwnership(page, false);
  return async () => {
    await resetDraft(page);
    // Один черновик уборки: возврат владения (без управления маршрутизацией пустая группа
    // не блокирует Apply по GRP-05) + удаление узлов и авто-групп теста → один Apply вместо двух.
    const s0 = await ownerSnap(page);
    if (s0.taken || s0.desired) {
      const rel = await api(page, 'POST', '/api/configlayer/routing/release', {
        revision: s0.revision
      });
      expect(rel.status, 'возврат через API').toBe(200);
    }
    // узлы теста могли быть применены: убираем их в том же черновике и применяем один раз
    const view = await api(page, 'GET', '/api/configlayer/sources');
    const mine = (
      (view.data?.sources ?? []) as { id: string; nodes?: { name: string; entry_id?: string }[] }[]
    ).find((x) => x.id === 'my');
    for (const n of mine?.nodes ?? []) {
      if (!n.name.startsWith('RtOwn') || !n.entry_id) continue;
      const cur = await ownerSnap(page);
      const del = await api(page, 'POST', '/api/configlayer/sources/nodes/delete', {
        revision: cur.revision,
        entry_id: n.entry_id
      });
      expect(del.status, 'удаление узла теста').toBe(200);
    }
    await deleteAddedRoutingGroups(page, groupsBefore, !before.taken);
    const after = await ownerSnap(page);
    if (after.changes > 0) await applyAndWait(page);
    if (before.taken) await setOwnership(page, true);
  };
}

test(
  'routing: взятие и отпускание',
  {
    tag: CORE_TAG,
    annotation: {
      type: SLOW_ANNOTATION,
      description:
        'взятие и отпускание маршрутизации: «Применить» с перезапуском ядра на каждом шаге'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 10);
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    const snap = await ownerSnap(page);
    test.skip(!snap.xray && !snap.mihomo, 'на стенде нет установленных ядер');
    const restore = await prepareXKeen(page);
    try {
      await addToDraft(page, nodeLink('vless_ws.txt', randomPort(), 'RtOwnA'));
      await openConfig(page, '#/config/rules');
      await tabReady(page, 'rules-tab');

      // управляет XKeen: плашка и кнопка взятия
      const notice = page.getByTestId('routing-notice');
      await expect(notice).toHaveAttribute('data-owner', 'xkeen', { timeout: T.action });
      await page.getByTestId('routing-take').click();

      // диалог показывает последствия до любого запроса записи
      const modal = page.getByTestId('take-routing-modal');
      await expect(modal).toBeVisible({ timeout: T.action });
      await expect(modal.getByTestId('take-routing-consequence')).toBeVisible({
        timeout: T.action
      });
      if (snap.xray) {
        await expect(
          modal.getByTestId('take-routing-move').or(modal.getByTestId('take-routing-none'))
        ).toBeVisible();
      }
      const curSnap = await ownerSnap(page);
      if (curSnap.mihomo && !curSnap.mihomoOwn) {
        await expect(modal.getByTestId('take-routing-mihomo')).toBeVisible();
      } else {
        await expect(modal.getByTestId('take-routing-mihomo')).toHaveCount(0);
      }

      // «Взять» пишет желание в черновик: файлы меняются при «Применить»
      const noRules = (await routingProbe(page)).rules === 0;
      await modal.getByTestId('take-routing-confirm').click();
      if (noRules) {
        // список правил пуст: взятие идёт через диалог пресета; закрытие без выбора
        // оставляет маршрутизацию взятой в черновике с пустым списком правил (D-04)
        const preset = page.getByTestId('preset-modal');
        await expect(preset).toBeVisible({ timeout: T.action });
        await preset.getByTestId('preset-cancel').click();
      }
      await expect(modal).toHaveCount(0, { timeout: T.action });
      await expect(notice).toHaveAttribute('data-owner', 'pending', { timeout: T.action });
      await expect(page.getByTestId('routing-take-pending')).toBeVisible();

      await page.getByTestId('config-apply').click();
      const applyModal = page.getByTestId('apply-preview-modal');
      await expect(applyModal).toBeVisible({ timeout: T.action });
      await applyModal.getByTestId('apply-preview-confirm').click();
      await expect(applyModal).toHaveCount(0, { timeout: T.save * 2 });
      await expect(notice).toHaveAttribute('data-owner', 'panel', { timeout: T.save * 3 });
      await expect(
        page
          .locator('.toast--success')
          .filter({ hasText: /Маршрутизацию взяла панель|managed by the panel/ })
      ).toBeVisible({ timeout: T.action });

      // «Отпустить»: подтверждение, затем окно изменений и применение
      await page.getByTestId('routing-release').click();
      const confirm = page.getByRole('dialog');
      await expect(confirm).toBeVisible({ timeout: T.action });
      await confirm.getByRole('button', { name: /^(Отпустить|Release)$/ }).click();
      const releaseModal = page.getByTestId('apply-preview-modal');
      await expect(releaseModal).toBeVisible({ timeout: T.action });
      await releaseModal.getByTestId('apply-preview-confirm').click();
      await expect(releaseModal).toHaveCount(0, { timeout: T.save * 2 });
      await expect(notice).toHaveAttribute('data-owner', 'xkeen', { timeout: T.save * 3 });
      await expect(
        page
          .locator('.toast--success')
          .filter({ hasText: /Маршрутизацию вернули XKeen|returned to XKeen/ })
      ).toBeVisible({ timeout: T.action });

      await guard.assertClean();
    } finally {
      await restore();
    }
  }
);

/** Узел и группа, пустая для всех ядер: проверка черновика отказывает «Применить» (GRP-05). */
async function seedBlockedDraft(page: Page): Promise<void> {
  await addToDraft(page, nodeLink('vless_ws.txt', randomPort(), 'RtOwnB'));
  const s = await ownerSnap(page);
  const take = await api(page, 'POST', '/api/configlayer/routing/take', { revision: s.revision });
  expect(take.status, 'желание «взять» через API').toBe(200);
  const rev = await ownerSnap(page);
  const save = await api(page, 'POST', '/api/configlayer/routing/groups/save', {
    revision: rev.revision,
    group: {
      name: 'RtEmpty',
      mode: 'auto',
      sources: { all: true, ids: [] },
      include: [`rtnone${randomPort()}`],
      exclude: [],
      regex: false,
      picks: [],
      members: [],
      reserve: ''
    }
  });
  expect(save.status, 'группа без узлов через API').toBe(200);
  await expect
    .poll(async () => (await ownerSnap(page)).checks, { timeout: T.action })
    .toBeGreaterThan(0);
}

test(
  'routing: блок «Применить»',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'блокировка кнопки «Применить» в черновике маршрутизации не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 6);
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    const snap = await ownerSnap(page);
    test.skip(!snap.xray && !snap.mihomo, 'на стенде нет установленных ядер');
    const restore = await prepareXKeen(page);
    try {
      await seedBlockedDraft(page);
      await openConfig(page, '#/config/rules');
      await tabReady(page, 'rules-tab');

      // CFG2-01 + CFG2-03: плотный glass-фон DraftBar без .card, z-index >= 40, единый
      // экземпляр полосы между вкладками и ограничение ширины чтения RulesTab <= 880px
      const bar = page.getByTestId('config-draftbar');
      await expect(bar).toBeVisible({ timeout: T.action });
      const barStyle = await bar.evaluate((el) => {
        const cs = getComputedStyle(el);
        return {
          hasCard: el.classList.contains('card'),
          bg: cs.backgroundColor,
          zIndex: Number(cs.zIndex) || 0,
          backdrop: cs.backdropFilter
        };
      });
      expect(barStyle.hasCard, 'DraftBar без класса .card').toBe(false);
      expect(barStyle.bg, 'DraftBar имеет плотный фон').not.toBe('rgba(0, 0, 0, 0)');
      expect(
        barStyle.zIndex,
        'DraftBar z-index >= 40 (выше --z-sticky: 20)'
      ).toBeGreaterThanOrEqual(40);
      const rulesWidth = await page
        .getByTestId('rules-tab')
        .evaluate((el) => el.getBoundingClientRect().width);
      expect(rulesWidth, 'RulesTab ограничен --form-max-w (<= 880px)').toBeLessThanOrEqual(881);

      // Метка на элементе полосы: при переходе между вкладками DraftBar не пересоздаётся
      await bar.evaluate((el) => {
        (el as HTMLElement & { __kept?: boolean }).__kept = true;
      });
      await page.getByTestId('config-tab-groups').click();
      await tabReady(page, 'groups-tab');
      expect(
        await bar.evaluate((el) => (el as HTMLElement & { __kept?: boolean }).__kept === true),
        'DraftBar сохраняет экземпляр при смене вкладки'
      ).toBe(true);
      await page.getByTestId('config-tab-rules').click();
      await tabReady(page, 'rules-tab');
      expect(
        await bar.evaluate((el) => (el as HTMLElement & { __kept?: boolean }).__kept === true),
        'DraftBar сохраняет экземпляр при возврате на вкладку правил'
      ).toBe(true);

      const blocked = page.getByTestId('config-apply-blocked');
      await expect(blocked).toBeVisible({ timeout: T.action });
      await expect(blocked).toContainText(
        /Применить недоступно|Apply (is )?unavailable|Исправьте \d+ ошиб|Fix \d+ error/
      );
      expect(await blocked.getAttribute('title'), 'в подсказке причины').toBeTruthy();
      const apply = page.getByTestId('config-apply');
      await expect(apply).toBeDisabled();
      expect(await apply.getAttribute('title'), 'кнопка объясняет отказ').toBeTruthy();
      // отказ не даёт открыть диалог взятия: «Применить» неактивно
      await expect(page.getByTestId('take-routing-modal')).toHaveCount(0);

      await guard.assertClean();
    } finally {
      await restore();
    }
  }
);

test(
  'routing: 390 px — «Применить недоступно» переносится, кнопки полосы не обрезаны',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'вёрстка полосы черновика при блокировке «Применить» на 390 px не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 6);
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 390, height: 844 });
    await startPage(page);
    const snap = await ownerSnap(page);
    test.skip(!snap.xray && !snap.mihomo, 'на стенде нет установленных ядер');
    const restore = await prepareXKeen(page);
    try {
      await seedBlockedDraft(page);
      await openConfig(page, '#/config/rules');
      await tabReady(page, 'rules-tab');
      await expect(page.getByTestId('config-apply-blocked')).toBeVisible({ timeout: T.action });

      const m = await page.evaluate(() => {
        const bar = document.querySelector('[data-testid="config-draftbar"]') as HTMLElement;
        const sub = bar.querySelector('[data-testid="config-apply-blocked"]') as HTMLElement;
        const root = document.documentElement;
        const btns = Array.from(bar.querySelectorAll('button')).map((b) => {
          const r = b.getBoundingClientRect();
          return { left: r.left, right: r.right, clipped: b.scrollWidth > b.clientWidth + 1 };
        });
        return {
          subClipped: sub.scrollWidth > sub.clientWidth + 1,
          subRight: sub.getBoundingClientRect().right,
          btns,
          pageScroll: root.scrollWidth - root.clientWidth
        };
      });
      expect(m.subClipped, 'текст не обрезан, а переносится').toBe(false);
      expect(m.subRight, 'текст в пределах экрана').toBeLessThanOrEqual(390);
      expect(m.btns.length, 'в полосе две кнопки').toBe(2);
      for (const b of m.btns) {
        expect(b.left, 'кнопка не уходит влево').toBeGreaterThanOrEqual(0);
        expect(b.right, 'кнопка не уходит вправо').toBeLessThanOrEqual(390);
        expect(b.clipped, 'подпись кнопки не обрезана').toBe(false);
      }
      expect(m.pageScroll, 'горизонтальная прокрутка страницы').toBeLessThanOrEqual(0);

      await guard.assertClean();
    } finally {
      await restore();
    }
  }
);

test(
  'routing: перехват «Применить»',
  {
    tag: ONE_CORE_TAG,
    annotation: [
      {
        type: SLOW_ANNOTATION,
        description: '«Применить» маршрутизации с перезапуском ядра'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'перехват кнопки «Применить» при чужой маршрутизации не зависит от активного ядра; covered-by: routing: взятие и отпускание'
      }
    ]
  },
  async ({ page }) => {
    test.setTimeout(T.save * 10);
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    const snap = await ownerSnap(page);
    test.skip(!snap.xray && !snap.mihomo, 'на стенде нет установленных ядер');
    const restore = await prepareXKeen(page);
    try {
      await addToDraft(page, nodeLink('vless_ws.txt', randomPort(), 'RtOwnC'));
      // группы по умолчанию создаются вместе с первым источником (D-09)
      const probe = await routingProbe(page);
      expect(probe.groups, 'группы по умолчанию в черновике').toBeGreaterThan(0);

      await openConfig(page, '#/config/nodes');
      const apply = page.getByTestId('config-apply');
      await expect(apply).toBeEnabled({ timeout: T.action });
      await apply.click();

      // три исхода: взять, только узлы, отмена
      const modal = page.getByTestId('take-routing-modal');
      await expect(modal).toBeVisible({ timeout: T.action });
      await expect(modal.getByTestId('take-routing-confirm')).toBeEnabled({ timeout: T.action });
      await expect(modal.getByTestId('take-routing-nodes-only')).toBeVisible();
      await expect(modal.getByTestId('take-routing-cancel')).toBeVisible();

      // «Отмена»: ничего не записано и не применено, окно изменений не открылось
      await modal.getByTestId('take-routing-cancel').click();
      await expect(modal).toHaveCount(0, { timeout: T.action });
      await expect(page.getByTestId('apply-preview-modal')).toHaveCount(0);
      const afterCancel = await ownerSnap(page);
      expect(afterCancel.desired, 'отмена не пишет желание «взять»').toBe(false);
      expect(afterCancel.changes, 'отмена не применяет черновик').toBeGreaterThan(0);

      // «Применить только узлы»: применение без взятия через окно изменений, плашка XKeen прежняя
      await apply.click();
      await expect(modal).toBeVisible({ timeout: T.action });
      await modal.getByTestId('take-routing-nodes-only').click();
      await expect(modal).toHaveCount(0, { timeout: T.action });
      const nodesModal = page.getByTestId('apply-preview-modal');
      await expect(nodesModal).toBeVisible({ timeout: T.action });
      await nodesModal.getByTestId('apply-preview-confirm').click();
      await expect(nodesModal).toHaveCount(0, { timeout: T.save * 2 });
      await expect
        .poll(
          async () => {
            const s = await ownerSnap(page);
            return !s.running && s.changes === 0;
          },
          { timeout: T.save * 4, intervals: [2000] }
        )
        .toBe(true);

      await openConfig(page, '#/config/rules');
      await tabReady(page, 'rules-tab');
      await expect(page.getByTestId('routing-notice')).toHaveAttribute('data-owner', 'xkeen', {
        timeout: T.action
      });

      await guard.assertClean();
    } finally {
      await restore();
    }
  }
);

test(
  'routing axe: владение и взятие, темы dark и light',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'проверка axe плашек владения и диалога взятия маршрутизации не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 10);
    const guard = attachConsoleGuard(page);
    await page.addInitScript(() => localStorage.setItem('theme', 'dark'));
    await page.setViewportSize({ width: 1280, height: 900 });
    await startPage(page);
    const snap = await ownerSnap(page);
    test.skip(!snap.xray && !snap.mihomo, 'на стенде нет установленных ядер');
    // маршрутизация в тесте не берётся: диалог зависит от установленных ядер, не от активного
    const restore = await prepareXKeen(page);
    const problems: string[] = [];
    try {
      await addToDraft(page, nodeLink('vless_ws.txt', randomPort(), 'RtOwnD'));
      for (const width of [1280, 390]) {
        await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
        const at = `${width}px`;

        // плашка владения на «Группах» и «Правилах»
        for (const [hash, tab] of [
          ['#/config/groups', 'groups-tab'],
          ['#/config/rules', 'rules-tab']
        ] as const) {
          await openConfig(page, hash);
          await tabReady(page, tab);
          await expect(page.getByTestId('routing-notice')).toBeVisible({ timeout: T.action });
          for (const theme of ['dark', 'light'] as const) {
            await switchThemeInPlace(page, theme);
            const applied = await page.evaluate(() =>
              document.documentElement.getAttribute('data-theme')
            );
            if (applied !== theme)
              problems.push(
                `${hash} ${at} ${theme}: тема применена ${applied}, ожидалась ${theme}`
              );
            for (const v of await axeSevere(page, ['[data-testid="routing-notice"]'])) {
              problems.push(`${hash} ${at} ${theme}: плашка, axe ${v}`);
            }
          }
        }

        // диалог взятия, режим take (последняя открытая вкладка — «Правила»)
        await page.getByTestId('routing-take').click();
        const modal = page.getByTestId('take-routing-modal');
        await expect(modal).toBeVisible({ timeout: T.action });
        await expect(modal.getByTestId('take-routing-consequence')).toBeVisible({
          timeout: T.action
        });
        for (const theme of ['dark', 'light'] as const) {
          await switchThemeInPlace(page, theme);
          for (const v of await axeSevere(page, ['[data-testid="take-routing-modal"]'])) {
            problems.push(`диалог take ${at} ${theme}: axe ${v}`);
          }
        }
        await modal.getByTestId('take-routing-cancel').click();
        await expect(modal).toHaveCount(0, { timeout: T.action });

        // диалог «Применить» при группах по умолчанию, режим intercept
        await page.getByTestId('config-apply').click();
        await expect(modal).toBeVisible({ timeout: T.action });
        await expect(modal.getByTestId('take-routing-consequence')).toBeVisible({
          timeout: T.action
        });
        await expect(modal.getByTestId('take-routing-nodes-only')).toBeVisible();
        for (const theme of ['dark', 'light'] as const) {
          await switchThemeInPlace(page, theme);
          for (const v of await axeSevere(page, ['[data-testid="take-routing-modal"]'])) {
            problems.push(`диалог intercept ${at} ${theme}: axe ${v}`);
          }
        }
        await modal.getByTestId('take-routing-cancel').click();
        await expect(modal).toHaveCount(0, { timeout: T.action });
      }
      expect(problems, problems.join('\n')).toEqual([]);

      await guard.assertClean();
    } finally {
      await restore();
    }
  }
);

test(
  'routing: уведомления',
  {
    tag: ONE_CORE_TAG,
    annotation: [
      {
        type: SLOW_ANNOTATION,
        description: 'серия «Применить» маршрутизации с перезапуском ядра'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'уведомления маршрутизации после применения не зависят от активного ядра; covered-by: routing: взятие и отпускание'
      }
    ]
  },
  async ({ page }) => {
    test.setTimeout(T.save * 10);
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    const snap = await ownerSnap(page);
    test.skip(!snap.xray && !snap.mihomo, 'на стенде нет установленных ядер');
    const restore = await prepareXKeen(page);
    try {
      // уведомления разметки ConfigNotices по снимку стенда без события не вызвать: проверяем
      // обратное — взятие и применение их не порождает, а «Версии» не жалуются на пороги
      await addToDraft(page, nodeLink('vless_ws.txt', randomPort(), 'RtOwnE'));
      await setOwnership(page, true);

      await openConfig(page, '#/config/rules');
      await tabReady(page, 'rules-tab');
      await expect(page.getByTestId('routing-notice')).toHaveAttribute('data-owner', 'panel', {
        timeout: T.action
      });
      const notices = page.getByTestId('config-notices');
      await expect(notices.locator('[data-notice^="routing_auto_taken:"]')).toHaveCount(0);
      await expect(notices.locator('[data-notice^="routing_list_missing:"]')).toHaveCount(0);

      // стенд: Mihomo не ниже 1.19.27, Xray не ниже 1.8.10 — пояснений о порогах нет
      await openConfig(page, '#/config/cores');
      await expect(page.getByTestId('config-kernels')).toBeVisible({ timeout: T.action });
      await expect(page.getByTestId('config-kernels').locator('li').first()).toBeVisible();
      await expect(page.locator('[data-testid^="config-kernel-note-"]')).toHaveCount(0);

      await guard.assertClean();
    } finally {
      await restore();
    }
  }
);
