// e2e-pages: config/groups
// router-area: routing
import { test, expect, type Locator, type Page } from '@playwright/test';
import { axeSevere } from './lib/axe';
import { attachConsoleGuard } from './lib/console';
import { RT, T } from './lib/env';
import { knownFailure, ONE_CORE_ANNOTATION, ONE_CORE_TAG, SLOW_ANNOTATION } from './lib/known';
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
import { switchThemeInPlace } from './lib/pages';
import {
  draftChanges,
  myEntryIds,
  restoreRouting,
  routingInfo,
  takeAndApply
} from './lib/routing-api';

// Вкладка «Группы» раздела «Конфигурация» на настоящей панели (фаза 146, план 19): карточки
// групп со сводкой по ядрам, группы по умолчанию после первого источника, строка «Сейчас» ручной
// группы со ссылкой на «Прокси», где участник выбирается плиткой без черновика и диалога (D-12,
// фаза 150), и диалог группы. Ответы сети не подменяются. Черновик сбрасывается до и после
// прогона, взятая маршрутизация возвращается. В вывод не попадают имена узлов.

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

async function startPage(page: Page): Promise<void> {
  await page.goto('/', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await page.locator('.main-content').first().waitFor({ state: 'visible', timeout: T.page });
}

async function openGroups(page: Page, width = 1440): Promise<void> {
  await page.setViewportSize({ width, height: width > 600 ? 900 : 844 });
  await page.goto('/#/config/groups', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.page });
  const tab = page.getByTestId('groups-tab');
  await expect(tab).toBeVisible({ timeout: T.action });
  await expect(tab.locator('.skeleton')).toHaveCount(0, { timeout: T.action });
}

test(
  'groups: группы по умолчанию — «Авто» и «Прокси» после первого источника, чип режима и сводка по ядрам',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'UI и черновик групп маршрутизации не зависят от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await resetDraft(page);
    const before = await routingInfo(page);
    // группы по умолчанию создаются один раз и только с первым источником (D-09, D-37)
    test.skip(
      before.defaultsDone || before.hasSources,
      'на стенде уже есть источники или группы по умолчанию создавались'
    );
    const inst = await installedKernels(page);
    const port = randomPort();
    try {
      await addToDraft(
        page,
        [nodeLink('vless_ws.txt', port, 'GrpA'), nodeLink('socks.txt', port + 1, 'GrpB')].join('\n')
      );
      const after = await routingInfo(page);
      const auto = after.groups.find((g) => g.name === 'Авто');
      const proxy = after.groups.find((g) => g.name === 'Прокси');
      expect(auto?.mode, 'группа «Авто»').toBe('auto');
      expect(proxy?.mode, 'группа «Прокси»').toBe('manual');

      await openGroups(page);
      await expect(page.getByTestId('groups-count')).toContainText('2');
      const autoCard = page.getByTestId(`group-card-${auto!.id}`);
      const proxyCard = page.getByTestId(`group-card-${proxy!.id}`);
      await expect(autoCard).toBeVisible({ timeout: T.action });
      await expect(proxyCard).toBeVisible();
      await expect(page.getByTestId(`group-mode-${auto!.id}`)).toHaveText(/Авто|Auto/);
      await expect(page.getByTestId(`group-mode-${proxy!.id}`)).toHaveText(/Вручную|Manual/);

      // сводка называет только установленные ядра и содержит числа
      for (const id of [auto!.id, proxy!.id]) {
        const summary = page.getByTestId(`group-summary-${id}`);
        await expect(summary).toContainText(/\d/);
        if (inst.xray && inst.mihomo) {
          await expect(summary).toContainText('Xray');
          await expect(summary).toContainText('Mihomo');
        } else {
          await expect(summary).not.toContainText('Xray:');
          await expect(summary).not.toContainText('Mihomo:');
        }
      }
      // сегмент ядра — только при двух установленных ядрах
      await expect(page.getByTestId('groups-kernel-segment')).toHaveCount(
        inst.xray && inst.mihomo ? 1 : 0
      );
      // «Авто» не имеет строки «Сейчас» и ссылки на «Прокси», ручная «Прокси» — имеет (D-12)
      await expect(page.getByTestId(`group-select-link-${auto!.id}`)).toHaveCount(0);
      await expect(page.getByTestId(`group-select-link-${proxy!.id}`)).toHaveCount(1);
      await guard.assertClean();
    } finally {
      await resetDraft(page);
    }
  }
);

test(
  'groups: «Сейчас» — ссылка «Выбрать на «Прокси»» и выбор плиткой без черновика',
  {
    tag: ONE_CORE_TAG,
    annotation: [
      {
        type: SLOW_ANNOTATION,
        description: 'выбор участника группы «Сейчас» с перезапуском Xray и ожиданием живого ядра'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'переход из карточки группы на «Прокси» и выбор плиткой не зависят от активного ядра; covered-by: routing: взятие и отпускание'
      }
    ]
  },
  async ({ page }) => {
    test.setTimeout(T.save * 10);
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await resetDraft(page);
    const beforeInfo = await routingInfo(page);
    const stand = {
      groupIds: [] as string[],
      groupsBefore: beforeInfo.groups.map((g) => g.id),
      myBefore: await myEntryIds(page),
      wasManaged: beforeInfo.desired
    };
    const port = randomPort();
    try {
      await addToDraft(page, nodeLink('vless_ws.txt', port, 'GrpCur'));
      // собственная ручная группа: участники DIRECT и REJECT дают два заведомо допустимых выбора
      const saved = await api(page, 'POST', '/api/configlayer/routing/groups/save', {
        revision: (await routingInfo(page)).revision,
        group: {
          id: '',
          name: 'RT Сейчас',
          mode: 'manual',
          sources: { all: true, ids: [] },
          include: [],
          exclude: [],
          regex: false,
          picks: [],
          members: [{ kind: 'direct' }, { kind: 'reject' }],
          reserve: ''
        }
      });
      expect(saved.status, 'сохранение группы').toBe(200);
      const groupId = String((saved.data?.group as { id?: string } | undefined)?.id ?? '');
      expect(groupId, 'идентификатор группы').not.toBe('');
      stand.groupIds = [groupId];
      // группа есть только в черновике: выбор её отвергнет, пока она не применена
      const draftOnly = (await routingInfo(page)).groups.find((g) => g.id === groupId);
      expect(draftOnly?.applied, 'группа черновика не отмечена применённой').toBe(false);
      await takeAndApply(page);
      const appliedGroup = (await routingInfo(page)).groups.find((g) => g.id === groupId);
      expect(appliedGroup?.applied, 'применённая группа отмечена применённой').toBe(true);

      // на «Группах» — строка «Сейчас» и ссылка на «Прокси» вместо Select (D-12)
      await openGroups(page);
      await expect(page.getByTestId(`group-now-${groupId}`)).toBeVisible({ timeout: T.action });
      await expect(page.getByTestId(`group-now-${groupId}`)).toContainText(/Сейчас|Now/);
      const link = page.getByTestId(`group-select-link-${groupId}`);
      await expect(link).toHaveAttribute('href', `#/proxies?group=${groupId}`);
      await link.click();
      await expect(page.getByTestId('proxies-layer-page')).toBeVisible({ timeout: T.page });
      const card = page.getByTestId(`proxy-group-${groupId}`);
      await expect(card.locator('.pc-toggle').first()).toHaveAttribute('aria-expanded', 'true', {
        timeout: T.page
      });

      // ссылка «Прокси» → «Конфигурация» (D-23): адрес ?group= раскрывает карточку группы
      // и ставит фокус на её кнопку раскрытия; во второй вкладке, чтобы уход с «Прокси» не
      // обрывал опрос «Сейчас» в охраняемой консоли
      const second = await page.context().newPage();
      try {
        await second.setViewportSize({ width: 1440, height: 900 });
        await second.goto(`/#/config/groups?group=${groupId}`, {
          timeout: T.page,
          waitUntil: 'domcontentloaded'
        });
        const toggle = second.getByTestId(`group-toggle-${groupId}`);
        await expect(toggle).toHaveAttribute('aria-expanded', 'true', { timeout: T.page });
        await expect(toggle).toBeFocused({ timeout: T.action });
      } finally {
        await second.close();
      }

      // цель — DIRECT или REJECT, который сейчас не выбран; плитка по индексу в составе
      const view = await api(page, 'GET', '/api/configlayer/proxies');
      expect(view.status, 'GET /api/configlayer/proxies').toBe(200);
      const rg = (
        (view.data?.groups ?? []) as {
          id: string;
          current?: string;
          members?: { member: string; kind: string }[];
        }[]
      ).find((g) => g.id === groupId);
      const members = rg?.members ?? [];
      const currentKind = members.find((m) => m.member === rg?.current)?.kind;
      const targetKind = currentKind === 'direct' ? 'reject' : 'direct';
      const idx = members.findIndex((m) => m.kind === targetKind);
      expect(idx, `участник ${targetKind} в составе группы`).toBeGreaterThanOrEqual(0);
      const target = members[idx].member;
      const tile = page.getByTestId(`proxy-node-${groupId}-${idx}`);
      await expect(tile).toHaveAttribute('aria-pressed', 'false', { timeout: T.action });

      const draftBefore = await draftChanges(page);
      await tile.click();
      await expect(
        page
          .locator('.toast--success')
          .filter({ hasText: /Выбрано|Selected|Узел выбран|Node selected/ })
      ).toBeVisible({ timeout: T.save });
      await expect(page.getByRole('dialog')).toHaveCount(0);
      // выбор не попал в черновик
      expect(await draftChanges(page), 'выбор не создаёт изменений черновика').toBe(draftBefore);
      await expect(tile).toHaveAttribute('aria-pressed', 'true', { timeout: T.action });

      // после перечитывания «Групп» строка «Сейчас» называет выбранного участника
      await openGroups(page);
      await expect(page.getByTestId(`group-now-${groupId}`)).toContainText(
        targetKind === 'direct' ? /DIRECT/i : /REJECT/i,
        { timeout: T.action }
      );
      const now = (await routingInfo(page)).groups.find((g) => g.id === groupId);
      expect(now?.current, `выбор (${RT.core || 'ядро'}) сохранён`).toBe(target);
      await guard.assertClean();
    } finally {
      // возврат стенда: своя группа удаляется, маршрутизация отпускается, если не была взята
      await restoreRouting(page, stand);
    }
  }
);

// --- Диалог группы ---

const addGroupButton = (page: Page): Locator =>
  page.getByRole('button', { name: /^(Добавить группу|Add group)$/ }).first();

const modalOf = (page: Page): Locator => page.getByTestId('group-modal');

/** Открывает диалог новой группы и ждёт его появления. */
async function openNewGroup(page: Page): Promise<Locator> {
  await addGroupButton(page).click();
  const modal = modalOf(page);
  await expect(modal).toBeVisible({ timeout: T.action });
  return modal;
}

/** Числа строки предпросмотра по ядрам после того, как расчёт закончился. */
async function previewCounts(page: Page): Promise<number[]> {
  await expect(page.getByTestId('group-preview-busy')).toHaveCount(0, { timeout: T.action });
  const line = page.getByTestId('group-preview-line');
  await expect(line).toBeVisible({ timeout: T.action });
  return ((await line.innerText()).match(/\d+/g) ?? []).map(Number);
}

/** Сохраняет группу через API панели (в черновик); возвращает её идентификатор. */
async function saveGroupApi(page: Page, group: Record<string, unknown>): Promise<string> {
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
  return String((res.data?.group as { id?: string } | undefined)?.id ?? '');
}

interface GroupFull {
  id: string;
  name: string;
  mode: string;
  exclude: string[];
  reserve: string;
  members: { kind: string; id?: string }[];
}

async function groupsFull(page: Page): Promise<GroupFull[]> {
  const view = await api(page, 'GET', '/api/configlayer/routing');
  expect(view.status, 'GET /api/configlayer/routing').toBe(200);
  return (view.data?.groups ?? []) as GroupFull[];
}

test(
  'groups: диалог группы — пустое имя блокирует сохранение, дубль имени, «Авто» с исключением по подстроке в другом регистре',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'валидация диалога группы в черновике не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await resetDraft(page);
    const inst = await installedKernels(page);
    const port = randomPort();
    try {
      await addToDraft(
        page,
        [
          nodeLink('vless_ws.txt', port, 'DlgAlpha'),
          nodeLink('vless_ws.txt', port + 1, 'DlgBeta')
        ].join('\n')
      );
      await openGroups(page);
      const modal = await openNewGroup(page);
      const nameField = modal.getByRole('textbox', { name: /^(Имя|Name)$/ });
      const save = page.getByTestId('group-save');

      // пустое имя: ошибка под полем, «Сохранить в черновик» неактивна
      await expect(save).toBeDisabled();
      await expect(modal.locator('.error-text').first()).toContainText(
        /Введите имя группы|Enter a group name/
      );
      await expect(nameField).toHaveAttribute('aria-describedby', /-error$/);

      // дубль имени существующей группы (регистр не важен)
      const existing = (await routingInfo(page)).groups[0];
      if (existing) {
        await nameField.fill(existing.name.toUpperCase());
        await expect(modal.locator('.error-text').first()).toContainText(/уже есть|already/);
        await expect(save).toBeDisabled();
      }

      // режим «Авто»: предпросмотр считает состав по каждому установленному ядру
      const name = `RT Авто ${port}`;
      await nameField.fill(name);
      await expect(modal.locator('.error-text')).toHaveCount(0);
      await expect(save).toBeEnabled();
      await modal
        .getByTestId('group-mode')
        .getByRole('button', { name: /^(Авто|Auto)$/ })
        .click();
      const before = await previewCounts(page);
      expect(before.length, 'по числу на каждое установленное ядро').toBe(
        Number(inst.xray) + Number(inst.mihomo)
      );
      expect(
        before.every((n) => n >= 2),
        'оба узла попали в предпросмотр'
      ).toBe(true);

      // исключение по подстроке без учёта регистра уменьшает состав в каждом ядре
      await modal.getByTestId('group-exclude').fill('dlgbeta');
      await expect
        .poll(async () => (await previewCounts(page)).every((n, i) => n === before[i] - 1), {
          timeout: T.action
        })
        .toBe(true);

      await save.click();
      await expect(modal).toHaveCount(0, { timeout: T.action });
      const card = page.locator('article[data-testid^="group-card-"]').filter({ hasText: name });
      await expect(card).toBeVisible({ timeout: T.action });
      await expect(card.locator('[data-testid^="group-mode-"]')).toHaveText(/Авто|Auto/);

      // в черновике лежит то, что показал диалог
      const saved = (await groupsFull(page)).find((g) => g.name === name);
      expect(saved?.mode).toBe('auto');
      expect(saved?.exclude).toEqual(['dlgbeta']);
      await guard.assertClean();
    } finally {
      await resetDraft(page);
    }
  }
);

test(
  'groups: диалог группы — «Вручную» с участниками DIRECT и вложенной «Авто», цикл при вложении группы, уже содержащей текущую',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'настройка ручной группы и проверка циклов в черновике не зависят от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await resetDraft(page);
    const port = randomPort();
    try {
      await addToDraft(page, nodeLink('vless_ws.txt', port, 'DlgMember'));
      const autoId = await saveGroupApi(page, { name: `RT Вложенная ${port}`, mode: 'auto' });
      await openGroups(page);

      // «Вручную» (режим по умолчанию): участники DIRECT и вложенная группа, порядок кнопками
      const modal = await openNewGroup(page);
      const name = `RT Ручная ${port}`;
      await modal.getByRole('textbox', { name: /^(Имя|Name)$/ }).fill(name);
      const add = modal.getByTestId('group-member-add');
      await add.selectOption('direct');
      await add.selectOption(`group:${autoId}`);
      const members = modal.getByTestId('group-members').locator('li');
      await expect(members).toHaveCount(2);
      await expect(members.first()).toContainText('DIRECT');
      // «Вниз» у первого участника меняет порядок
      await members
        .first()
        .getByRole('button', { name: /Опустить участника|Move member .* down/ })
        .click();
      await expect(members.last()).toContainText('DIRECT');
      await page.getByTestId('group-save').click();
      await expect(modal).toHaveCount(0, { timeout: T.action });
      const manual = (await groupsFull(page)).find((g) => g.name === name);
      expect(
        manual?.members.map((m) => m.kind),
        'порядок участников'
      ).toEqual(['group', 'direct']);
      const manualId = manual?.id ?? '';

      // цикл: вторая ручная группа вкладывает первую; вложить вторую в первую нельзя
      const outerId = await saveGroupApi(page, {
        name: `RT Внешняя ${port}`,
        mode: 'manual',
        members: [{ kind: 'group', id: manualId }]
      });
      await expect(page.getByTestId(`group-card-${outerId}`)).toBeVisible({ timeout: T.action });
      await page.getByTestId(`group-edit-${manualId}`).click();
      const edit = modalOf(page);
      await expect(edit).toBeVisible({ timeout: T.action });
      await expect(edit.getByRole('textbox', { name: /^(Имя|Name)$/ })).toHaveValue(name);
      await edit.getByTestId('group-member-add').selectOption(`group:${outerId}`);
      await page.getByTestId('group-save').click();
      const cycle = edit.getByTestId('group-cycle-error');
      await expect(cycle).toBeVisible({ timeout: T.action });
      // диалог остался открытым с введённым, отмена закрывает без записи; закрытие
      // отменяет идущий предпросмотр, поэтому сначала ждём конца расчёта
      await expect(edit).toBeVisible();
      await expect(edit.getByTestId('group-preview-busy')).toHaveCount(0, { timeout: T.action });
      await page.getByTestId('group-cancel').click();
      await expect(edit).toHaveCount(0, { timeout: T.action });
      await guard.assertClean();
    } finally {
      await resetDraft(page);
    }
  }
);

test(
  'groups: диалог группы — «Резерв» без резервного узла: ошибка под полем и неактивное сохранение',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'валидация резервной группы в черновике не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await resetDraft(page);
    const port = randomPort();
    try {
      await addToDraft(page, nodeLink('vless_ws.txt', port, 'DlgReserve'));
      await openGroups(page);
      const modal = await openNewGroup(page);
      const name = `RT Резерв ${port}`;
      await modal.getByRole('textbox', { name: /^(Имя|Name)$/ }).fill(name);
      await modal
        .getByTestId('group-mode')
        .getByRole('button', { name: /^(Резерв|Fallback)$/ })
        .click();

      const error = modal.getByTestId('group-reserve-error');
      await expect(error).toBeVisible({ timeout: T.action });
      await expect(page.getByTestId('group-save')).toBeDisabled();

      // выбор резервного узла снимает ошибку; сохранение пишет в черновик режим и узел
      await modal.getByTestId('group-reserve').selectOption({ index: 1 });
      await expect(error).toHaveCount(0);
      await expect(page.getByTestId('group-save')).toBeEnabled();
      await page.getByTestId('group-save').click();
      await expect(modal).toHaveCount(0, { timeout: T.action });
      const saved = (await groupsFull(page)).find((g) => g.name === name);
      expect(saved?.mode).toBe('fallback');
      expect(saved?.reserve, 'резервный узел записан').not.toBe('');
      await guard.assertClean();
    } finally {
      await resetDraft(page);
    }
  }
);

// --- Проверка доступности узлов (фаза 146, план 28) ---

interface ProbeInfo {
  revision: number;
  url: string;
  interval: number;
  timeout: number;
}

async function probeInfo(page: Page): Promise<ProbeInfo> {
  const view = await api(page, 'GET', '/api/configlayer/routing');
  expect(view.status, 'GET /api/configlayer/routing').toBe(200);
  const probe = (view.data?.probe ?? {}) as {
    url?: string;
    interval_s?: number;
    timeout_s?: number;
  };
  return {
    revision: Number(view.data?.revision ?? 0),
    url: String(probe.url ?? ''),
    interval: Number(probe.interval_s ?? 0),
    timeout: Number(probe.timeout_s ?? 0)
  };
}

/** Раскрывает карточку проверки и возвращает поле по имени. */
async function openProbe(page: Page): Promise<(name: 'url' | 'interval' | 'timeout') => Locator> {
  await expect(page.getByTestId('probe-card')).toBeVisible({ timeout: T.action });
  const toggle = page.getByTestId('probe-toggle');
  if ((await toggle.getAttribute('aria-expanded')) !== 'true') await toggle.click();
  await expect(page.getByTestId('probe-body')).toBeVisible({ timeout: T.action });
  return (name) => page.getByTestId(`probe-${name}`).locator('input');
}

test(
  'groups: проверка доступности — недопустимое значение в черновик не пишется, допустимое пишется',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'валидация параметров проверки доступности в черновике не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await resetDraft(page);
    const port = randomPort();
    try {
      await addToDraft(page, nodeLink('vless_ws.txt', port, 'PrbNode'));
      await saveGroupApi(page, { name: `RT Проба ${port}`, mode: 'auto' });
      await openGroups(page);

      // карточка под списком групп, свёрнута по умолчанию
      const list = page.getByTestId('groups-list');
      const card = page.getByTestId('probe-card');
      await expect(card).toBeVisible({ timeout: T.action });
      await expect(page.getByTestId('probe-toggle')).toHaveAttribute('aria-expanded', 'false');
      await expect(page.getByTestId('probe-body')).toHaveCount(0);
      const listBox = await list.boundingBox();
      const cardBox = await card.boundingBox();
      expect(cardBox!.y, 'карточка проверки ниже списка групп').toBeGreaterThan(listBox!.y);

      const field = await openProbe(page);
      const start = await probeInfo(page);
      // поля заполнены записанными значениями (по умолчанию — D-12)
      await expect(field('url')).toHaveValue(start.url);
      await expect(field('interval')).toHaveValue(String(start.interval));
      await expect(field('timeout')).toHaveValue(String(start.timeout));

      // таймаут не меньше интервала: ошибка под полем через aria-describedby, в черновик не записано
      await field('timeout').fill(String(start.interval + 5));
      await field('timeout').press('Tab');
      const timeoutError = page.getByTestId('probe-timeout').locator('.error-text');
      await expect(timeoutError).toContainText(/Таймаут должен быть меньше|timeout must be less/);
      await expect(field('timeout')).toHaveAttribute('aria-describedby', /-error$/);
      const afterBad = await probeInfo(page);
      expect(afterBad.revision, 'ревизия черновика не изменилась').toBe(start.revision);
      expect(afterBad.timeout, 'таймаут в черновике прежний').toBe(start.timeout);

      // очищенное поле адреса: ошибка, ничего не записано
      await field('url').fill('');
      await field('url').press('Tab');
      const urlError = page.getByTestId('probe-url').locator('.error-text');
      await expect(urlError).toContainText(/Введите адрес http или https|Enter an http or https/);
      expect((await probeInfo(page)).url, 'адрес в черновике прежний').toBe(start.url);

      // недопустимое поле не мешает записи остальных: таймаут возвращён, интервал записан
      await field('timeout').fill(String(start.timeout));
      await field('timeout').press('Tab');
      await expect(timeoutError).toHaveCount(0);
      await field('interval').fill(String(start.interval + 20));
      await field('interval').press('Tab');
      await expect
        .poll(async () => (await probeInfo(page)).interval, { timeout: T.action })
        .toBe(start.interval + 20);
      const written = await probeInfo(page);
      expect(written.revision, 'запись создала ревизию').toBeGreaterThan(start.revision);
      expect(written.url, 'ошибочный адрес не записан').toBe(start.url);
      expect(written.timeout).toBe(start.timeout);
      await expect(urlError).toHaveCount(1);

      // интервал — не целое число: ошибка, в черновике прежний
      await field('interval').fill('abc');
      await field('interval').press('Tab');
      await expect(page.getByTestId('probe-interval').locator('.error-text')).toContainText(
        /Интервал: целое число секунд|Interval: a whole number/
      );
      expect((await probeInfo(page)).interval, 'интервал в черновике прежний').toBe(
        start.interval + 20
      );

      // длинный допустимый адрес прокручивается внутри поля, ширина карточки не меняется
      const widthBefore = (await card.boundingBox())!.width;
      await field('url').fill(`https://probe.example.test/${'a'.repeat(300)}`);
      await field('url').press('Tab');
      expect((await card.boundingBox())!.width, 'ширина карточки').toBe(widthBefore);
      await expect(urlError).toHaveCount(0);
      await expect
        .poll(async () => (await probeInfo(page)).url.length, { timeout: T.action })
        .toBeGreaterThan(300);
      await guard.assertClean();
    } finally {
      await resetDraft(page);
    }
  }
);

// --- Расширенные параметры проб Xray (фаза 147, план 10) ---

interface ProbeAdvanced {
  revision: number;
  connectivity: string;
  sampling: number;
  extra: Record<string, unknown> | null;
}

async function probeAdvanced(page: Page): Promise<ProbeAdvanced> {
  const view = await api(page, 'GET', '/api/configlayer/routing');
  expect(view.status, 'GET /api/configlayer/routing').toBe(200);
  const probe = (view.data?.probe ?? {}) as {
    connectivity?: string;
    sampling?: number;
    extra?: Record<string, unknown>;
  };
  return {
    revision: Number(view.data?.revision ?? 0),
    connectivity: String(probe.connectivity ?? ''),
    sampling: Number(probe.sampling ?? 0),
    extra: probe.extra ?? null
  };
}

test(
  'groups: пробы — расширенные параметры Xray',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'форма расширенных параметров проб в черновике не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await resetDraft(page);
    const inst = await installedKernels(page);
    test.skip(!inst.xray, 'Xray не установлен: расширенных параметров проб в интерфейсе нет');
    const port = randomPort();
    try {
      await addToDraft(page, nodeLink('vless_ws.txt', port, 'PrbAdvNode'));
      await saveGroupApi(page, { name: `RT Проба расш ${port}`, mode: 'auto' });
      await openGroups(page);
      await openProbe(page);

      // раскрытие свёрнуто, подпись про Mihomo видна под блоком
      const advanced = page.getByTestId('probe-advanced');
      await expect(advanced).toBeVisible({ timeout: T.action });
      await expect(advanced).not.toHaveAttribute('open', '');
      await advanced.locator('summary').click();
      const sampling = page.getByTestId('probe-sampling').locator('input');
      const connectivity = page.getByTestId('probe-connectivity').locator('input');
      const raw = page.getByTestId('probe-raw');
      await expect(sampling).toBeVisible({ timeout: T.action });
      await expect(advanced).toContainText(/Mihomo/);

      // допустимые значения уходят в черновик по уходу фокуса
      const start = await probeAdvanced(page);
      await sampling.fill('5');
      await sampling.press('Tab');
      await expect
        .poll(async () => (await probeAdvanced(page)).sampling, { timeout: T.action })
        .toBe(5);
      await connectivity.fill('http://127.0.0.1:1/generate_204');
      await connectivity.press('Tab');
      await expect
        .poll(async () => (await probeAdvanced(page)).connectivity, { timeout: T.action })
        .toBe('http://127.0.0.1:1/generate_204');
      await raw.fill('{"httpMethod":"GET"}');
      await raw.press('Tab');
      await expect
        .poll(async () => (await probeAdvanced(page)).extra?.httpMethod, { timeout: T.action })
        .toBe('GET');
      const written = await probeAdvanced(page);
      expect(written.revision, 'запись создала ревизию').toBeGreaterThan(start.revision);
      expect(written.sampling, 'правка extra не стёрла число замеров').toBe(5);

      // зарезервированный ключ отклоняет сервер: текст под блоком, черновик прежний
      await raw.fill('{"interval":"5s"}');
      await raw.press('Tab');
      const rawError = page.getByTestId('probe-raw-error');
      await expect(rawError).toBeVisible({ timeout: T.action });
      await expect(raw).toHaveAttribute('aria-describedby', /-raw-error$/);
      const afterReserved = await probeAdvanced(page);
      expect(afterReserved.revision, 'ревизия черновика не изменилась').toBe(written.revision);
      expect(afterReserved.extra?.httpMethod, 'extra в черновике прежний').toBe('GET');

      // синтаксическая ошибка JSON показывается без записи
      await raw.fill('{"httpMethod":');
      await expect(rawError).toBeVisible({ timeout: T.action });
      await raw.press('Tab');
      expect((await probeAdvanced(page)).revision, 'ревизия не изменилась').toBe(written.revision);

      // число замеров вне 1-100: ошибка под полем, в черновике прежнее
      await sampling.fill('0');
      await sampling.press('Tab');
      await expect(page.getByTestId('probe-sampling').locator('.error-text')).toBeVisible({
        timeout: T.action
      });
      expect((await probeAdvanced(page)).sampling, 'число замеров прежнее').toBe(5);
      await guard.assertClean();
    } finally {
      await resetDraft(page);
    }
  }
);

// --- Узкие экраны, темы и axe (фаза 146, план 28) ---

const LONG_NAME = 'GroupLongNameGroupLongNameGroupLongNameGroupLongName';
/** Длинная часть имени группы: с префиксом, режимом и портом имя укладывается в 64 символа. */
const LONG_GROUP = LONG_NAME.slice(0, 40);

/** Узел с длинным именем и две группы (автоматическая и ручная) с длинными именами. */
async function prepareGroups(page: Page, port: number): Promise<string[]> {
  await addToDraft(page, nodeLink('vless_ws.txt', port, LONG_NAME));
  const autoId = await saveGroupApi(page, { name: `RT ${LONG_GROUP} Авто ${port}`, mode: 'auto' });
  const manualId = await saveGroupApi(page, {
    name: `RT ${LONG_GROUP} Ручная ${port}`,
    mode: 'manual',
    members: [{ kind: 'direct' }, { kind: 'reject' }]
  });
  return [autoId, manualId];
}

/** Раскрывает состав карточки группы и ждёт, пока он посчитан. */
async function expandGroup(page: Page, id: string): Promise<void> {
  const toggle = page.getByTestId(`group-toggle-${id}`);
  await expect(toggle).toBeVisible({ timeout: T.action });
  if ((await toggle.getAttribute('aria-expanded')) !== 'true') await toggle.click();
  const list = page.getByTestId(`group-list-${id}`);
  await expect(list).toBeVisible({ timeout: T.action });
  await expect(list.locator('.spinner')).toHaveCount(0, { timeout: T.action });
}

test(
  'groups: 390 px, темы dark и light — без горизонтальной прокрутки, шапки переносятся, кнопки не меньше 44×44',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'вёрстка вкладки групп на 390 px не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.addInitScript(() => localStorage.setItem('theme', 'dark'));
    await startPage(page);
    await resetDraft(page);
    const port = randomPort();
    try {
      const ids = await prepareGroups(page, port);
      await openGroups(page, 390);
      for (const id of ids) await expandGroup(page, id);
      await openProbe(page);

      for (const theme of ['dark', 'light'] as const) {
        await switchThemeInPlace(page, theme);
        const metrics = await page.evaluate(() => {
          const root = document.documentElement;
          const rect = (el: Element) => (el as HTMLElement).getBoundingClientRect();
          const buttons = [
            ...document.querySelectorAll(
              '[data-testid="groups-tab"] article.group-card button, [data-testid="probe-card"] button'
            )
          ]
            .map(rect)
            .filter((r) => r.width > 0 && r.height > 0);
          const heads = [...document.querySelectorAll('[data-testid="groups-tab"] .gc-head')];
          return {
            theme: root.getAttribute('data-theme'),
            pageScroll: root.scrollWidth - root.clientWidth,
            buttons: buttons.length,
            small: buttons.filter((r) => r.height < 44 || r.width < 44).length,
            clipped: heads.filter((el) => el.scrollWidth > el.clientWidth + 1).length,
            heads: heads.length
          };
        });
        expect(metrics.theme, `${theme}: применена тема`).toBe(theme);
        expect(
          metrics.pageScroll,
          `${theme}: горизонтальная прокрутка страницы`
        ).toBeLessThanOrEqual(0);
        expect(metrics.heads, `${theme}: шапки карточек групп`).toBeGreaterThanOrEqual(2);
        expect(metrics.clipped, `${theme}: шапки карточек переносятся, а не выходят за край`).toBe(
          0
        );
        expect(metrics.buttons, `${theme}: кнопки карточек на странице`).toBeGreaterThan(0);
        expect(metrics.small, `${theme}: кнопки карточек не меньше 44×44`).toBe(0);
      }
      await guard.assertClean();
    } finally {
      await resetDraft(page);
    }
  }
);

test(
  'groups: 768 и 1280 px, темы dark и light — без горизонтальной прокрутки, шапки переносятся',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'вёрстка вкладки групп на 768 и 1280 px не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.addInitScript(() => localStorage.setItem('theme', 'dark'));
    await startPage(page);
    await resetDraft(page);
    const port = randomPort();
    try {
      const ids = await prepareGroups(page, port);
      for (const width of [768, 1280]) {
        await openGroups(page, width);
        for (const id of ids) await expandGroup(page, id);
        await openProbe(page);
        for (const theme of ['dark', 'light'] as const) {
          await switchThemeInPlace(page, theme);
          const metrics = await page.evaluate(() => {
            const root = document.documentElement;
            const heads = [...document.querySelectorAll('[data-testid="groups-tab"] .gc-head')];
            return {
              theme: root.getAttribute('data-theme'),
              pageScroll: root.scrollWidth - root.clientWidth,
              clipped: heads.filter((el) => el.scrollWidth > el.clientWidth + 1).length
            };
          });
          expect(metrics.theme, `${width} px, ${theme}: применена тема`).toBe(theme);
          expect(
            metrics.pageScroll,
            `${width} px, ${theme}: горизонтальная прокрутка страницы`
          ).toBeLessThanOrEqual(0);
          expect(metrics.clipped, `${width} px, ${theme}: шапки карточек`).toBe(0);
        }
      }
      await guard.assertClean();
    } finally {
      await resetDraft(page);
    }
  }
);

for (const theme of ['dark', 'light'] as const) {
  test(
    `groups axe: карточки и диалог, тема ${theme}`,
    {
      tag: ONE_CORE_TAG,
      annotation: {
        type: ONE_CORE_ANNOTATION,
        description:
          'проверка axe карточек и диалога групп не зависит от активного ядра; covered-by: routing: взятие и отпускание'
      }
    },
    async ({ page }) => {
      const guard = attachConsoleGuard(page);
      // Кнопка-переключатель карточки проб под курсором: акцент на подсветке, контраст 4.39
      if (theme === 'light') knownFailure('*', 'secondary-button-hover-text-contrast');
      await page.addInitScript((th) => localStorage.setItem('theme', th), theme);
      await startPage(page);
      await resetDraft(page);
      const port = randomPort();
      const problems: string[] = [];
      try {
        const ids = await prepareGroups(page, port);
        await openGroups(page, 1280);
        const applied = await page.evaluate(() =>
          document.documentElement.getAttribute('data-theme')
        );
        if (applied !== theme) problems.push(`тема применена ${applied}, ожидалась ${theme}`);

        // вкладка: группы, раскрытый состав и раскрытая карточка проверки
        await expandGroup(page, ids[0]);
        await openProbe(page);
        for (const width of [1280, 390]) {
          await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
          // область должна быть видима: include без совпадений axe считает ошибкой
          await expect(page.getByTestId('groups-tab')).toBeVisible({ timeout: T.action });
          for (const v of await axeSevere(page, ['[data-testid="groups-tab"]'])) {
            problems.push(`вкладка ${width}px: axe ${v}`);
          }
        }

        // диалог группы: «Вручную», «Эксперт» включён
        await page.setViewportSize({ width: 1280, height: 900 });
        const modal = await openNewGroup(page);
        await modal
          .getByTestId('group-mode')
          .getByRole('button', { name: /^(Вручную|Manual)$/ })
          .click();
        await modal.locator('.gm-expert .toggle-slider').click();
        await expect(modal.getByTestId('group-expert')).toBeChecked();
        for (const width of [1280, 390]) {
          await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
          await expect(modal).toBeVisible({ timeout: T.action });
          for (const v of await axeSevere(page, ['[data-testid="group-modal"]'])) {
            problems.push(`диалог ${width}px: axe ${v}`);
          }
        }
        await page.keyboard.press('Escape');
        await expect(modal).toHaveCount(0, { timeout: T.action });
        expect(problems, problems.join('\n')).toEqual([]);
        await guard.assertClean();
      } finally {
        await resetDraft(page);
      }
    }
  );
}
