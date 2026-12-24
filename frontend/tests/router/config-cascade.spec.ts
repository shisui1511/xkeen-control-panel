// e2e-pages: config/groups
// router-area: configlayer
import { test, expect, type Page } from '@playwright/test';
import { axeSevere } from './lib/axe';
import { attachConsoleGuard } from './lib/console';
import { T } from './lib/env';
import { ONE_CORE_ANNOTATION, ONE_CORE_TAG } from './lib/known';
import {
  addToDraft,
  api,
  installedKernels,
  nodeLink,
  randomPort,
  resetDraft,
  waitApplyIdle,
  withPanel
} from './lib/nodes-api';
import { openConfigTab, switchThemeInPlace } from './lib/pages';

// Каскад удаления на настоящей панели (фаза 146, план 21): удаление группы со ссылками
// (сводка, зависимости, перенаправление, последствия по ядрам), группы без ссылок и источника
// или узла, после которых группа остаётся пустой. Ответы сети не подменяются. Черновик
// сбрасывается до и после прогона; ядро не читается и не меняется. В вывод не попадают имена
// узлов.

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

const AUTO_NAME = 'RT Каскад Авто';
const TARGET_NAME = 'RT Каскад Цель';

async function startPage(page: Page): Promise<void> {
  await page.goto('/', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await page.locator('.main-content').first().waitFor({ state: 'visible', timeout: T.page });
}

async function openGroups(page: Page, width = 1440): Promise<void> {
  await openConfigTab(page, 'groups', width);
}

interface RoutingInfo {
  revision: number;
  groups: { id: string; name: string; members: { kind: string; id?: string }[] }[];
  rules: { id: string; target: { kind: string; id?: string } }[];
  final: { kind: string; id?: string };
  issues: { code: string; params?: Record<string, string> }[];
}

async function routingInfo(page: Page): Promise<RoutingInfo> {
  const view = await api(page, 'GET', '/api/configlayer/routing');
  expect(view.status, 'GET /api/configlayer/routing').toBe(200);
  const d = view.data ?? {};
  return {
    revision: Number(d.revision ?? 0),
    groups: (d.groups ?? []) as RoutingInfo['groups'],
    rules: (d.rules ?? []) as RoutingInfo['rules'],
    final: (d.final ?? { kind: 'direct' }) as RoutingInfo['final'],
    issues: (d.issues ?? []) as RoutingInfo['issues']
  };
}

/** Создаёт группу настоящим маршрутом сохранения и возвращает её идентификатор. */
async function createGroup(
  page: Page,
  group: {
    name: string;
    mode: string;
    members?: { kind: string; id?: string }[];
    sources?: { all: boolean; ids: string[] };
    include?: string[];
  }
): Promise<string> {
  const res = await api(page, 'POST', '/api/configlayer/routing/groups/save', {
    revision: (await routingInfo(page)).revision,
    group: {
      id: '',
      sources: { all: true, ids: [] },
      include: [],
      exclude: [],
      regex: false,
      picks: [],
      members: [],
      reserve: '',
      ...group
    }
  });
  expect(res.status, 'сохранение группы через API').toBe(200);
  const id = String((res.data?.group as { id?: string } | undefined)?.id ?? '');
  expect(id, 'идентификатор группы').not.toBe('');
  return id;
}

interface Seeded {
  autoId: string;
  targetId: string;
  ruleId: string;
}

/**
 * Группа «Авто» (все источники) со ссылками: ручная группа-цель с ней в составе, правило с
 * целью на неё и «Всё остальное» на неё. Узел «Моих узлов» даёт Xray-балансиру состав.
 */
async function seedReferenced(page: Page, tag: string): Promise<Seeded> {
  await addToDraft(page, nodeLink('vless_ws.txt', randomPort(), `Cas${tag}`));
  const autoId = await createGroup(page, { name: AUTO_NAME, mode: 'auto' });
  const targetId = await createGroup(page, {
    name: TARGET_NAME,
    mode: 'manual',
    members: [{ kind: 'group', id: autoId }, { kind: 'direct' }]
  });
  const rule = await api(page, 'POST', '/api/configlayer/routing/rules/save', {
    revision: (await routingInfo(page)).revision,
    rule: {
      id: '',
      enabled: true,
      origin: '',
      conds: [{ type: 'domain', values: ['rt-cascade.example'], lists: [] }],
      target: { kind: 'group', id: autoId },
      raw: null
    }
  });
  expect(rule.status, 'rules/save').toBe(200);
  const ruleId = String((rule.data?.rule as { id?: string } | undefined)?.id ?? '');
  expect(ruleId, 'идентификатор правила').not.toBe('');
  const fin = await api(page, 'POST', '/api/configlayer/routing/final', {
    revision: (await routingInfo(page)).revision,
    target: { kind: 'group', id: autoId }
  });
  expect(fin.status, 'routing/final').toBe(200);
  return { autoId, targetId, ruleId };
}

test(
  'cascade: группа со ссылками — зависимости, последствия, перенаправление без висячих ссылок',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'каскад удаления группы со ссылками в черновике не зависит от активного ядра; covered-by: config-setup start-failure vp:1280'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 4);
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await resetDraft(page);
    const inst = await installedKernels(page);
    try {
      const { autoId, targetId, ruleId } = await seedReferenced(page, 'A');

      await openGroups(page);
      // CFG2-02: на 1440×900 свёрнутые карточки групп раскладываются в 2 колонки
      const groupCards = page.locator('[data-testid="groups-list"] > [data-testid^="group-card-"]');
      const card0 = await groupCards.nth(0).boundingBox();
      const card1 = await groupCards.nth(1).boundingBox();
      if (card0 && card1) {
        expect(card1.x, 'на 1440px вторая карточка группы во второй колонке').toBeGreaterThan(
          card0.x + 100
        );
      }
      // Проверка декомпозированного GroupEditModal (GroupFilterFields + GroupPreviewPane)
      await page.getByTestId(`group-edit-${autoId}`).click();
      const editModal = page.getByTestId('group-modal');
      await expect(editModal).toBeVisible({ timeout: T.action });
      await expect(editModal.getByTestId('group-sources-all')).toBeVisible();
      await expect(editModal.getByTestId('group-include')).toBeVisible();
      await expect(editModal.getByTestId('group-preview')).toBeVisible();
      await page.keyboard.press('Escape');
      await expect(editModal).toHaveCount(0, { timeout: T.action });

      await page.getByTestId(`group-delete-${autoId}`).click();
      const modal = page.getByTestId('group-delete-modal');
      await expect(modal).toBeVisible({ timeout: T.action });
      await expect(modal.getByTestId('group-delete-summary')).toContainText(/\d/);
      // строка правила и строка группы-участника
      const deps = modal.getByTestId('group-delete-deps');
      await expect(deps.locator('li')).toHaveCount(2);
      await expect(deps).toContainText('rt-cascade.example');
      await expect(deps).toContainText(TARGET_NAME);
      // «Всё остальное» ссылается на группу: «Удалить эти правила» неактивно, замена обязательна
      await expect(modal.getByTestId('group-delete-drop')).toBeDisabled();
      await expect(modal.getByTestId('group-delete-final-required')).toBeVisible();
      await expect(modal.getByTestId('group-delete-redirect')).toBeChecked();
      // последствия по ядрам
      // (без установленных ядер последствий по ядрам нет)
      if (inst.xray || inst.mihomo) {
        await expect(modal.getByTestId('group-delete-effects')).toBeVisible();
        await expect(modal.getByTestId('group-delete-effects')).toContainText(AUTO_NAME);
      }
      if (inst.xray) {
        await expect(modal.getByTestId('group-delete-effects')).toContainText('Xray');
      }

      // перенаправление на группу-цель: правило и «Остальное» уходят на неё
      // замена по умолчанию — группа, в состав которой входила удаляемая (в наборе по умолчанию «Прокси»)
      await expect(modal.getByTestId('group-delete-target')).toHaveValue(`group:${targetId}`);
      await modal.getByTestId('group-delete-target').selectOption({ label: TARGET_NAME });
      await modal.getByTestId('group-delete-confirm').click();
      await expect(modal).toHaveCount(0, { timeout: T.action });
      await expect(
        page.locator('.toast--success').filter({ hasText: /удален|deleted/i })
      ).toBeVisible({ timeout: T.action });

      const after = await routingInfo(page);
      expect(
        after.groups.some((g) => g.id === autoId),
        'группа удалена'
      ).toBe(false);
      expect(after.rules.find((r) => r.id === ruleId)?.target, 'цель правила').toEqual({
        kind: 'group',
        id: targetId
      });
      expect(after.final, 'цель «Всё остальное»').toEqual({ kind: 'group', id: targetId });
      const target = after.groups.find((g) => g.id === targetId);
      expect(
        target?.members.some((m) => m.kind === 'group' && m.id === autoId),
        'в составе цели нет удалённой группы'
      ).toBe(false);
      expect(
        after.issues.some((i) => i.code === 'target_missing'),
        'висячих ссылок на цель нет'
      ).toBe(false);

      await guard.assertClean();
    } finally {
      await resetDraft(page);
    }
  }
);

test(
  'cascade: группа без ссылок — простое подтверждение и тост',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'удаление группы без ссылок в черновике не зависит от активного ядра; covered-by: config-setup start-failure vp:1280'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await resetDraft(page);
    try {
      const id = await createGroup(page, {
        name: 'RT Без ссылок',
        mode: 'manual',
        members: [{ kind: 'direct' }]
      });

      await openGroups(page);
      await page.getByTestId(`group-delete-${id}`).click();
      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible({ timeout: T.action });
      await expect(page.getByTestId('group-delete-modal')).toHaveCount(0);
      await expect(dialog).toContainText(/Ссылок на неё нет|Nothing refers to it/);

      // отмена: группа остаётся
      await dialog.getByRole('button', { name: /Отмена|Cancel/ }).click();
      await expect(dialog).toHaveCount(0, { timeout: T.action });
      expect((await routingInfo(page)).groups.some((g) => g.id === id)).toBe(true);

      await page.getByTestId(`group-delete-${id}`).click();
      await expect(dialog).toBeVisible({ timeout: T.action });
      await dialog.locator('.btn-danger').click();
      await expect(dialog).toHaveCount(0, { timeout: T.action });
      await expect(
        page.locator('.toast--success').filter({ hasText: /удален|deleted/i })
      ).toBeVisible({ timeout: T.action });
      expect((await routingInfo(page)).groups.some((g) => g.id === id)).toBe(false);
      await expect(page.getByTestId(`group-card-${id}`)).toHaveCount(0);

      await guard.assertClean();
    } finally {
      await resetDraft(page);
    }
  }
);

test(
  'cascade axe: диалог удаления, темы dark и light',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'проверка axe диалога каскадного удаления не зависит от активного ядра; covered-by: config-setup start-failure vp:1280'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 4);
    const guard = attachConsoleGuard(page);
    await page.addInitScript(() => localStorage.setItem('theme', 'dark'));
    await page.setViewportSize({ width: 1280, height: 900 });
    await startPage(page);
    await resetDraft(page);
    const inst = await installedKernels(page);
    const problems: string[] = [];
    try {
      const { autoId } = await seedReferenced(page, 'X');

      for (const width of [1280, 390]) {
        await openGroups(page, width);
        const at = `${width}px`;

        await page.getByTestId(`group-delete-${autoId}`).click();
        const modal = page.getByTestId('group-delete-modal');
        await expect(modal).toBeVisible({ timeout: T.action });
        await expect(modal.getByTestId('group-delete-drop')).toBeDisabled();
        if (inst.xray || inst.mihomo) {
          await expect(modal.getByTestId('group-delete-effects')).toBeVisible();
        }
        for (const theme of ['dark', 'light'] as const) {
          await switchThemeInPlace(page, theme);
          const applied = await page.evaluate(() =>
            document.documentElement.getAttribute('data-theme')
          );
          if (applied !== theme)
            problems.push(`${at} ${theme}: тема применена ${applied}, ожидалась ${theme}`);
          for (const v of await axeSevere(page, ['[data-testid="group-delete-modal"]'])) {
            problems.push(`диалог удаления ${at} ${theme}: axe ${v}`);
          }
        }

        // «Отмена»: группа остаётся, черновик не меняется
        await modal.getByTestId('group-delete-cancel').click();
        await expect(modal).toHaveCount(0, { timeout: T.action });
        expect((await routingInfo(page)).groups.some((g) => g.id === autoId)).toBe(true);
      }
      expect(problems, problems.join('\n')).toEqual([]);

      await guard.assertClean();
    } finally {
      await resetDraft(page);
    }
  }
);

/** Коды проблем проверки черновика из снимка слоя. */
async function checkCodes(page: Page): Promise<string[]> {
  const st = await api(page, 'GET', '/api/configlayer/state');
  expect(st.status, 'GET /api/configlayer/state').toBe(200);
  const checks = (st.data?.checks ?? []) as { code: string }[];
  return checks.map((c) => c.code);
}

test(
  'cascade: источник опустошает группу — предупреждение в подтверждении, «Применить» недоступно, новый узел снимает блок',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'блокировка «Применить» при опустошении группы в черновике не зависит от активного ядра; covered-by: config-setup start-failure vp:1280'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 4);
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await resetDraft(page);
    const port = randomPort();
    const uniq = `CasEmpty${port}`;
    try {
      // группа только из одного узла «Моих узлов»: фильтр по имени, источник — «Мои узлы».
      // Второй узел держит непустыми группы со всеми источниками (по умолчанию «Авто»):
      // иначе диалог назвал бы первой их, а «RT Пустеет» ушла бы в счётчик остальных
      await addToDraft(page, nodeLink('vless_ws.txt', port + 2, `CasKeep${port}`));
      await addToDraft(page, nodeLink('vless_ws.txt', port, uniq));
      await createGroup(page, {
        name: 'RT Пустеет',
        mode: 'auto',
        sources: { all: false, ids: ['my'] },
        include: [uniq]
      });

      await openConfigTab(page, 'nodes', 1440);
      const toggle = page.getByTestId('nodes-source-my').locator('.sc-expand');
      if ((await toggle.getAttribute('aria-expanded')) !== 'true') await toggle.click();
      await expect(toggle).toHaveAttribute('aria-expanded', 'true');

      const row = page
        .locator('.node-row')
        .filter({ hasText: `:${port}` })
        .first();
      await expect(row).toBeVisible({ timeout: T.action });
      await row.locator('[data-testid^="nodes-delete-"]').click();
      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible({ timeout: T.action });
      await expect(dialog).toContainText('RT Пустеет');
      await expect(dialog).toContainText(/станет пустой|will become empty/);
      await dialog.locator('.btn-danger').click();
      await expect(dialog).toHaveCount(0, { timeout: T.action });
      await expect(page.locator('.node-row').filter({ hasText: `:${port}` })).toHaveCount(0, {
        timeout: T.action
      });

      // пустая группа — проблема проверки; при управлении маршрутизацией панелью она блокирует «Применить»
      const take = await api(page, 'POST', '/api/configlayer/routing/take', {
        revision: (await routingInfo(page)).revision
      });
      expect(take.status, 'взятие маршрутизации в черновике').toBe(200);
      await expect.poll(() => checkCodes(page), { timeout: T.action }).toContain('group_empty');
      await expect(page.getByTestId('config-apply-blocked')).toBeVisible({ timeout: T.action });
      await expect(page.getByTestId('config-apply')).toBeDisabled();

      // новый узел с тем же именем возвращает группе состав и снимает блок
      await addToDraft(page, nodeLink('vless_ws.txt', port + 1, `${uniq}b`));
      await expect.poll(() => checkCodes(page), { timeout: T.action }).not.toContain('group_empty');
      await expect(page.getByTestId('config-apply-blocked')).toHaveCount(0, { timeout: T.action });

      await guard.assertClean();
    } finally {
      await resetDraft(page);
    }
  }
);
