// e2e-pages: config config/nodes config/groups config/rules config/setup proxies rules connections
// router-area: sources
import AxeBuilder from '@axe-core/playwright';
import { test, expect, type Locator, type Page, type TestInfo } from '@playwright/test';
import { attachConsoleGuard } from './lib/console';
import { RT, T } from './lib/env';
import {
  CORE_TAG,
  FULL_TAG,
  ONE_CORE_ANNOTATION,
  ONE_CORE_TAG,
  TIER_FULL_ANNOTATION
} from './lib/known';
import {
  addToDraft,
  api,
  installedKernels,
  listSources,
  nodeLink,
  randomPort,
  resetDraft,
  waitApplyIdle,
  withPanel
} from './lib/nodes-api';
import { switchThemeInPlace } from './lib/pages';
import {
  applyAndWait,
  draftChanges,
  myEntryIds,
  rebuildReleased,
  routingInfo,
  takeAndApply,
  type RoutingStand
} from './lib/routing-api';

// Модали вкладки «Узлы» настоящей панели (фаза 145, план 15): правка узла «Моих узлов» по
// исходному тексту, настройки подписки, диагностика ответа провайдера по ядрам, удаление с
// подтверждением. Ответы сети не подменяются: черновик наполняют настоящие маршруты
// предпросмотра и добавления (данные — ссылки из internal/nodes/testdata/links, подписка —
// адрес зарезервированной зоны .invalid, провайдера не затрагивает). Черновик сбрасывается
// до и после прогона.
// Исключение — сценарий «notices: отказ провайдера по обоим ядрам»: он берёт настоящую
// подписку стенда (XCP_RT_SUBSCRIPTION_URL из локального конфига целей) и отправляет
// провайдеру фиксированный чужой HWID (решение владельца 15.10.2026), поэтому идёт только на
// одной паре цель/ядро (REJECT_PAIR).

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

async function openNodes(page: Page, width = 1440): Promise<void> {
  await page.setViewportSize({ width, height: width > 600 ? 900 : 844 });
  await page.goto('/#/config/nodes', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.page });
  await expect(page.getByTestId('nodes-tab')).toBeVisible({ timeout: T.action });
  await expect(page.getByTestId('nodes-tab').locator('.skeleton')).toHaveCount(0, {
    timeout: T.action
  });
}

async function startPage(page: Page): Promise<void> {
  await page.goto('/', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await page.locator('.main-content').first().waitFor({ state: 'visible', timeout: T.page });
  await resetDraft(page);
}

async function expandCard(page: Page, id: string): Promise<void> {
  const toggle = page.getByTestId(`nodes-source-${id}`).locator('.sc-expand');
  if ((await toggle.getAttribute('aria-expanded')) !== 'true') await toggle.click();
  await expect(toggle).toHaveAttribute('aria-expanded', 'true');
}

async function openSourceMenuAction(
  page: Page,
  id: string,
  action: 'settings' | 'diag' | 'delete' | 'refresh'
): Promise<void> {
  const trigger = page.getByTestId(`nodes-source-menu-${id}`);
  await expect(trigger).toBeVisible({ timeout: T.action });
  await trigger.click();
  const item = page.getByTestId(`nodes-${action}-${id}`);
  await expect(item).toBeVisible({ timeout: T.action });
  await item.click();
}

async function verifyDiagnosticsCollapsedCounts(
  page: Page,
  id: string,
  kernel: string
): Promise<void> {
  const res = await api(
    page,
    'GET',
    `/api/configlayer/sources/diagnostics?id=${encodeURIComponent(id)}&kernel=${encodeURIComponent(kernel)}`
  );
  expect(res.status, 'GET /api/configlayer/sources/diagnostics').toBe(200);
  const report = (res.data?.report ?? null) as {
    parsed?: number;
    unique?: number;
    collapsed?: number;
  } | null;
  if (!report || res.data?.empty) return;
  expect(typeof report.parsed, 'report.parsed — число').toBe('number');
  expect(typeof report.unique, 'report.unique — число').toBe('number');
  expect(typeof report.collapsed, 'report.collapsed — число').toBe('number');
  expect(report.parsed!, 'report.parsed >= report.unique').toBeGreaterThanOrEqual(report.unique!);
  expect(report.collapsed, 'report.collapsed === parsed - unique').toBe(
    report.parsed! - report.unique!
  );
  const note = page.getByTestId('nodes-diag-collapsed');
  if (report.collapsed! > 0) {
    await expect(note).toBeVisible({ timeout: T.action });
    await expect(note).toContainText(String(report.unique));
    await expect(note).toContainText(String(report.collapsed));
  } else {
    await expect(note).toHaveCount(0);
  }
}

// Адрес в зарезервированной зоне .invalid: имя не разрешается нигде
const BAD_SUB = 'https://sub.invalid/feed';
const LONG_SUB = `https://sub.invalid/${'a'.repeat(180)}`;

/** Идентификатор подписки из черновика (адрес в зоне .invalid). */
async function subId(page: Page): Promise<string> {
  const found = (await listSources(page)).filter((s) => s.host === 'sub.invalid');
  expect(found.length, 'подписка из черновика одна').toBe(1);
  return found[0].id;
}

const isUpdate = (r: { method(): string; url(): string }) =>
  r.method() === 'POST' && r.url().endsWith('/api/configlayer/sources/update');

/** Загрузка диагностики завершена без ошибки: показан либо отчёт, либо пустое состояние. */
async function diagSettled(page: Page): Promise<void> {
  await expect(page.getByTestId('nodes-diag-loading')).toHaveCount(0, { timeout: T.action });
  await expect(page.getByTestId('nodes-diag-error')).toHaveCount(0);
  await expect(
    page.getByTestId('nodes-diag-meta').or(page.getByTestId('nodes-diag-empty'))
  ).toBeVisible({ timeout: T.action });
}

/** Где фокус относительно диалога: открыт ли он, внутри ли фокус и какой элемент активен. */
async function focusState(
  page: Page,
  testid: string
): Promise<{ dialog: boolean; inside: boolean; active: string }> {
  return page.evaluate((sel) => {
    const dlg = document.querySelector(sel);
    const el = document.activeElement as HTMLElement | null;
    const active = el
      ? el.getAttribute('data-testid') || `${el.tagName.toLowerCase()}.${el.className}`
      : 'нет';
    return { dialog: !!dlg, inside: !!dlg && !!el && dlg.contains(el), active };
  }, `[data-testid="${testid}"]`);
}

/** Все вкладки диагностики открываются; пробный запрос без ответа объяснён в отчёте. */
async function checkTabs(page: Page): Promise<void> {
  const hasRecord = await page.getByTestId('nodes-diag-meta').isVisible();
  for (const [tab, section] of [
    ['report', 'nodes-diag-report'],
    ['headers', 'nodes-diag-headers'],
    ['raw', 'nodes-diag-raw']
  ]) {
    await page.getByTestId(`nodes-diag-tab-${tab}`).click();
    await expect(page.getByTestId(section).or(page.getByTestId('nodes-diag-empty'))).toBeVisible({
      timeout: T.action
    });
  }
  await page.getByTestId('nodes-diag-tab-report').click();
  if (hasRecord) {
    // адрес в зоне .invalid не отвечает: вместо «Все строки разобраны» — объяснение
    await expect(page.getByTestId('nodes-diag-no-response')).toBeVisible();
    await expect(page.getByTestId('nodes-diag-all-ok')).toHaveCount(0);
    // дата попытки в том же виде, что в карточке: ДД.ММ.ГГГГ ЧЧ:ММ:СС, без американского формата
    await expect(page.getByTestId('nodes-diag-meta')).toContainText(
      /\d{2}\.\d{2}\.\d{4} \d{2}:\d{2}:\d{2}/
    );
  }
}

const advanced = (modal: Locator): Locator => modal.getByTestId('nodes-settings-advanced');

test(
  'modals: «Изменить» узел — исходный текст целиком, предпросмотр, nodes/save с ревизией',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'редактирование узла в черновике не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    const port = randomPort();
    const port2 = port + 1;
    const link = nodeLink('vless_ws.txt', port, 'EditA');
    await addToDraft(page, link);

    await openNodes(page);
    await expandCard(page, 'my');
    const row = page
      .locator('.node-row')
      .filter({ hasText: `:${port}` })
      .first();
    await expect(row).toBeVisible({ timeout: T.action });
    const edit = row.locator('[data-testid^="nodes-edit-"]');
    await edit.click();

    const modal = page.getByTestId('nodes-edit-modal');
    await expect(modal).toBeVisible({ timeout: T.action });
    // предупреждение над текстом и исходный текст целиком, с учётными данными
    await expect(page.getByTestId('nodes-edit-warning')).toBeVisible();
    const text = page.getByTestId('nodes-edit-text');
    await expect(text).toBeVisible({ timeout: T.action });
    const value = await text.inputValue();
    const secret = /^[a-z]+:\/\/([^@]+)@/.exec(link)?.[1] ?? '';
    expect(secret.length, 'в тестовой ссылке есть учётные данные').toBeGreaterThan(0);
    expect(value, 'в поле исходная ссылка целиком').toContain(secret);
    expect(value).toContain(`:${port}`);
    // предпросмотр единственного узла выполнен тем же распознавателем
    await expect(modal.getByTestId('nodes-preview')).toBeVisible({ timeout: T.action });
    await expect(modal.getByTestId('nodes-preview-my')).toBeVisible({ timeout: T.action });
    await expect(page.getByTestId('nodes-edit-save')).toBeEnabled({ timeout: T.action });

    // правка имени и порта: после паузы набора предпросмотр пересчитывается
    // язык интерфейса на стенде не фиксирован: поле имени — первый input модали
    await modal.locator('input.input').first().fill('EditRenamed');
    await text.fill(value.replace(`:${port}`, `:${port2}`));
    await expect(page.getByTestId('nodes-edit-save')).toBeEnabled({ timeout: T.action });

    const req = page.waitForRequest(
      (r) => r.method() === 'POST' && r.url().endsWith('/api/configlayer/sources/nodes/save')
    );
    await page.getByTestId('nodes-edit-save').click();
    const body = (await req).postDataJSON() as {
      revision?: unknown;
      entry_id?: unknown;
      name?: unknown;
      text?: unknown;
    };
    expect(typeof body.revision, 'в теле save есть ревизия').toBe('number');
    expect(typeof body.entry_id, 'в теле save есть entry_id').toBe('string');
    expect(body.name).toBe('EditRenamed');
    expect(String(body.text)).toContain(`:${port2}`);

    // модаль закрыта, черновик обновлён: строка с новым портом и новым именем
    await expect(modal).toHaveCount(0, { timeout: T.action });
    const updated = page
      .locator('.node-row')
      .filter({ hasText: `:${port2}` })
      .first();
    await expect(updated).toBeVisible({ timeout: T.action });
    await expect(updated.locator('.node-name')).toHaveText('EditRenamed');
    await expect(page.locator('.node-row').filter({ hasText: `:${port}` })).toHaveCount(0);

    // правка записана в черновик на сервере
    const view = await api(page, 'GET', '/api/configlayer/sources');
    const mine = ((view.data?.sources ?? []) as { id: string; nodes: { name: string }[] }[]).find(
      (s) => s.id === 'my'
    );
    expect(
      mine?.nodes.map((n) => n.name),
      'сервер отдаёт узел с новым именем'
    ).toContain('EditRenamed');

    await guard.assertClean();
  }
);

test(
  'modals: настройки — название, фильтр с пустыми строками, интервал 6 ч, HWID: в update только изменённые поля',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'редактирование настроек подписки в черновике не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await addToDraft(page, BAD_SUB);
    const id = await subId(page);

    await openNodes(page);
    await openSourceMenuAction(page, id, 'settings');
    const modal = page.getByTestId('nodes-settings-modal');
    await expect(modal).toBeVisible({ timeout: T.action });
    // без изменений записывать нечего
    await expect(page.getByTestId('nodes-settings-save')).toBeDisabled();

    await modal.locator('input.input').first().fill('Renamed sub');
    await page.getByTestId('nodes-settings-exclude').fill('alpha\n\n   \nbeta\n');
    await page.getByTestId('nodes-settings-interval').selectOption('6');
    const adv = advanced(modal);
    const advSummary = adv.locator('summary.disclosure-summary');
    const advChevron = advSummary.locator('.chevron-turn');
    await expect(advSummary).toBeVisible();
    await expect(advChevron).toBeVisible();
    expect(await adv.getAttribute('open'), 'Disclosure изначально свёрнут').toBeNull();
    expect(
      await advChevron.evaluate((el) => getComputedStyle(el).transform),
      'шеврон Disclosure до раскрытия без поворота'
    ).toBe('none');
    await page.setViewportSize({ width: 390, height: 844 });
    const touchSummaryBox = await advSummary.boundingBox();
    expect(
      touchSummaryBox?.height ?? 0,
      'высота summary.disclosure-summary на 390 px не ниже 44 px'
    ).toBeGreaterThanOrEqual(43.5);
    await page.setViewportSize({ width: 1440, height: 900 });
    await advSummary.click();
    await expect(adv).toHaveAttribute('open', '');
    await expect
      .poll(
        async () =>
          advChevron.evaluate((el) => {
            const tr = getComputedStyle(el).transform;
            if (!tr || tr === 'none') return 0;
            const m = tr.match(/matrix\(([^,]+),\s*([^,]+)/);
            if (!m) return 0;
            return Math.round((Math.atan2(Number(m[2]), Number(m[1])) * 180) / Math.PI);
          }),
        { message: 'поворот .chevron-turn при details[open]', timeout: T.action }
      )
      .toBe(90);
    await modal.locator('input[id$="-hwid"]').fill('HWIDTEST01');

    const req = page.waitForRequest(isUpdate);
    await page.getByTestId('nodes-settings-save').click();
    const body = (await req).postDataJSON() as {
      id?: unknown;
      revision?: unknown;
      patch?: Record<string, unknown>;
    };
    expect(body.id).toBe(id);
    expect(typeof body.revision, 'в теле update есть ревизия').toBe('number');
    expect(Object.keys(body.patch ?? {}).sort(), 'в patch только изменённые поля').toEqual([
      'exclude',
      'hwid',
      'interval',
      'name'
    ]);
    expect(body.patch?.name).toBe('Renamed sub');
    expect(body.patch?.exclude, 'пустые строки фильтра отброшены').toEqual(['alpha', 'beta']);
    expect(body.patch?.interval).toEqual({ mode: 'hours', hours: 6 });
    expect(body.patch?.hwid).toBe('HWIDTEST01');
    await expect(modal).toHaveCount(0, { timeout: T.action });

    // сервер хранит значения; адреса и HWID в представлении нет
    const saved = (await listSources(page)).find((x) => x.id === id);
    expect(saved?.name).toBe('Renamed sub');
    expect(saved?.settings?.exclude).toEqual(['alpha', 'beta']);
    expect(saved?.settings?.interval).toEqual({ mode: 'hours', hours: 6 });
    expect(saved?.settings?.hwid_custom).toBe(true);

    // повторное открытие показывает сохранённое, поле HWID пустое; смена одного поля — один ключ
    await openSourceMenuAction(page, id, 'settings');
    await expect(modal).toBeVisible({ timeout: T.action });
    await expect(modal.locator('input.input').first()).toHaveValue('Renamed sub');
    await expect(page.getByTestId('nodes-settings-exclude')).toHaveValue('alpha\nbeta');
    await expect(page.getByTestId('nodes-settings-interval')).toHaveValue('6');
    await advanced(modal).locator('summary').click();
    await expect(modal.locator('input[id$="-hwid"]')).toHaveValue('');
    await expect(page.getByTestId('nodes-settings-hwid-custom')).toBeVisible();
    await expect(page.getByTestId('nodes-settings-save')).toBeDisabled();
    await page.getByTestId('nodes-settings-interval').selectOption('off');
    const req2 = page.waitForRequest(isUpdate);
    await page.getByTestId('nodes-settings-save').click();
    const body2 = (await req2).postDataJSON() as { patch?: Record<string, unknown> };
    expect(body2.patch, 'меняется только интервал').toEqual({ interval: { mode: 'off' } });
    await expect(modal).toHaveCount(0, { timeout: T.action });

    await guard.assertClean();
  }
);

test(
  'modals: настройки — ссылка редактируема только после «Показать», запись меняет только url',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'правка замаскированной ссылки подписки в черновике не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await addToDraft(page, BAD_SUB);
    const id = await subId(page);

    await openNodes(page);
    await openSourceMenuAction(page, id, 'settings');
    const modal = page.getByTestId('nodes-settings-modal');
    await expect(modal).toBeVisible({ timeout: T.action });
    // до «Показать» ссылка замаскирована, поля правки нет
    await expect(page.getByTestId('nodes-settings-url')).toBeVisible();
    expect(await page.getByTestId('nodes-settings-url').innerText()).not.toBe(BAD_SUB);
    await expect(page.getByTestId('nodes-settings-url-input')).toHaveCount(0);

    await page.getByTestId('nodes-settings-url-reveal').click();
    const input = page.getByTestId('nodes-settings-url-input');
    await expect(input).toBeVisible({ timeout: T.action });
    await expect(input).toHaveValue(BAD_SUB);
    await expect(page.getByTestId('nodes-settings-save')).toBeDisabled();

    const next = `${BAD_SUB}2`;
    await input.fill(next);
    const req = page.waitForRequest(isUpdate);
    await page.getByTestId('nodes-settings-save').click();
    const body = (await req).postDataJSON() as { patch?: Record<string, unknown> };
    expect(body.patch, 'меняется только ссылка').toEqual({ url: next });
    await expect(modal).toHaveCount(0, { timeout: T.action });

    const revealed = await api(page, 'POST', '/api/configlayer/sources/reveal', { id });
    expect(revealed.data?.url, 'сервер хранит новую ссылку').toBe(next);

    await guard.assertClean();
  }
);

test(
  'modals: настройки — ошибка записи показывается алертом в модали, значения не теряются',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'обработка ошибки записи настроек в модали не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await addToDraft(page, BAD_SUB);
    const id = await subId(page);

    await openNodes(page);
    await openSourceMenuAction(page, id, 'settings');
    const modal = page.getByTestId('nodes-settings-modal');
    await expect(modal).toBeVisible({ timeout: T.action });
    await modal.locator('input.input').first().fill('KeepMe');
    await advanced(modal).locator('summary').click();
    // HWID с не-ASCII знаками сервер отклоняет: настоящая ошибка записи в черновик
    await modal.locator('input[id$="-hwid"]').fill('ключ');
    await page.getByTestId('nodes-settings-save').click();

    const alert = page.getByTestId('nodes-settings-error');
    await expect(alert).toBeVisible({ timeout: T.action });
    await expect(alert).toHaveAttribute('role', 'alert');
    await expect(modal).toBeVisible();
    await expect(modal.locator('input.input').first()).toHaveValue('KeepMe');
    await expect(modal.locator('input[id$="-hwid"]')).toHaveValue('ключ');
    // кнопка снова доступна: исправление и повторная запись проходят
    await expect(page.getByTestId('nodes-settings-save')).toBeEnabled();
    await modal.locator('input[id$="-hwid"]').fill('HWIDTEST02');
    const req = page.waitForRequest(isUpdate);
    await page.getByTestId('nodes-settings-save').click();
    await req;
    await expect(modal).toHaveCount(0, { timeout: T.action });

    await guard.assertClean();
  }
);

// Публичный адрес без такого пути отвечает кодом 404: настоящий ответ HTTP с ошибкой (не сбой связи)
const NOT_FOUND_SUB = 'https://github.com/xcp-router-test-no-such-feed';

test(
  'modals: диагностика при ответе провайдера с ошибкой HTTP не говорит «все строки разобраны»',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'диагностика ответа провайдера с ошибкой HTTP не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await addToDraft(page, NOT_FOUND_SUB);
    const found = (await listSources(page)).filter((s) => s.host === 'github.com');
    expect(found.length, 'подписка из черновика одна').toBe(1);

    await openNodes(page);
    await openSourceMenuAction(page, found[0].id, 'diag');
    await expect(page.getByTestId('nodes-diag-modal')).toBeVisible({ timeout: T.action });
    await diagSettled(page);
    await expect(page.getByTestId('nodes-diag-meta')).toContainText(/HTTP 4\d\d/);
    await expect(page.getByTestId('nodes-diag-http-error')).toBeVisible();
    await expect(page.getByTestId('nodes-diag-all-ok')).toHaveCount(0);
    await expect(page.getByTestId('nodes-diag-no-response')).toHaveCount(0);

    await guard.assertClean();
  }
);

test(
  'modals: диагностика — сегмент по установленным ядрам, пустое состояние, запрос с нужным ядром',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'переключение сегмента ядер в модали диагностики не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    const inst = await installedKernels(page);
    await addToDraft(page, BAD_SUB);
    const id = await subId(page);

    await openNodes(page);
    const first = page.waitForRequest(
      (r) => r.url().includes('/sources/diagnostics') && r.url().includes(`id=${id}`)
    );
    await openSourceMenuAction(page, id, 'diag');
    const modal = page.getByTestId('nodes-diag-modal');
    await expect(modal).toBeVisible({ timeout: T.action });
    await first;
    // пробный запрос к адресу в зоне .invalid не дошёл до провайдера: запись диагностики есть
    // (без ответа) или пуста; вкладки показывают разделы либо пустое состояние
    await diagSettled(page);
    await checkTabs(page);
    await verifyDiagnosticsCollapsedCounts(page, id, inst.xray ? 'xray' : 'mihomo');

    const segment = page.getByTestId('nodes-diag-kernel');
    if (inst.xray && inst.mihomo) {
      await expect(segment.getByRole('button', { name: 'Xray' })).toBeVisible();
      await expect(segment.getByRole('button', { name: 'Mihomo' })).toBeVisible();
      for (const kernel of ['Xray', 'Mihomo']) {
        const want = kernel.toLowerCase();
        const req = page.waitForRequest(
          (r) => r.url().includes('/sources/diagnostics') && r.url().includes(`kernel=${want}`)
        );
        // активный сегмент уже выбран: второй клик по нему запроса не даёт, поэтому
        // сначала уводим выбор на другое ядро
        const other = kernel === 'Xray' ? 'Mihomo' : 'Xray';
        const pressed = await segment
          .getByRole('button', { name: kernel })
          .getAttribute('aria-pressed');
        if (pressed === 'true') await segment.getByRole('button', { name: other }).click();
        await segment.getByRole('button', { name: kernel }).click();
        await req;
        await expect(segment.getByRole('button', { name: kernel })).toHaveAttribute(
          'aria-pressed',
          'true'
        );
        await diagSettled(page);
      }
    } else {
      // одно ядро — сегмента нет, есть только его имя
      await expect(segment).toBeVisible();
      await expect(segment.getByRole('button')).toHaveCount(0);
    }

    await guard.assertClean();
  }
);

test(
  'modals: диагностика — ошибка загрузки показывает алерт, «Повторить» загружает снова',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'обработка ошибки загрузки диагностики в модали не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    // Обрыв связи эмулируется на уровне браузера (ответы сети не подменяются). Сборщик
    // консоли не подключается: обрыв порождает ожидаемые ошибки запросов и потока событий.
    await startPage(page);
    await addToDraft(page, BAD_SUB);
    const id = await subId(page);

    await openNodes(page);
    await expect(page.getByTestId(`nodes-source-menu-${id}`)).toBeVisible({ timeout: T.action });
    await page.context().setOffline(true);
    try {
      await openSourceMenuAction(page, id, 'diag');
      const modal = page.getByTestId('nodes-diag-modal');
      await expect(modal).toBeVisible({ timeout: T.action });
      await expect(page.getByTestId('nodes-diag-error')).toBeVisible({ timeout: T.action });
      await expect(page.getByTestId('nodes-diag-error')).toHaveAttribute('role', 'alert');
      // модаль открыта, вкладки доступны
      await expect(page.getByTestId('nodes-diag-tab-report')).toBeEnabled();
    } finally {
      await page.context().setOffline(false);
    }
    const retry = page.waitForRequest((r) => r.url().includes('/sources/diagnostics'));
    await page.getByTestId('nodes-diag-retry').click();
    await retry;
    await diagSettled(page);
    // «Повторить» исчезла вместе с алертом: фокус не теряется и Tab не выводит из диалога
    const st = await focusState(page, 'nodes-diag-modal');
    expect(st.dialog, 'диагностика открыта').toBe(true);
    expect(st.inside, `фокус вне диалога на ${st.active}`).toBe(true);
    await page.keyboard.press('Tab');
    const st2 = await focusState(page, 'nodes-diag-modal');
    expect(st2.inside, `фокус вне диалога на ${st2.active} после Tab`).toBe(true);
  }
);

test(
  'modals: «Изменить» — текст из двух ссылок даёт ошибку, «Сохранить» неактивна',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'валидация редактирования узла в черновике не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    const port = randomPort();
    const link = nodeLink('vless_ws.txt', port, 'EditTwo');
    await addToDraft(page, link);

    await openNodes(page);
    await expandCard(page, 'my');
    const row = page
      .locator('.node-row')
      .filter({ hasText: `:${port}` })
      .first();
    await row.locator('[data-testid^="nodes-edit-"]').click();
    const modal = page.getByTestId('nodes-edit-modal');
    const text = page.getByTestId('nodes-edit-text');
    await expect(text).toBeVisible({ timeout: T.action });
    await expect(page.getByTestId('nodes-edit-save')).toBeEnabled({ timeout: T.action });

    const original = await text.inputValue();
    await text.fill(`${original}\n${nodeLink('tuic.txt', port + 1, 'EditTwoB')}`);
    const err = modal.getByTestId('nodes-preview-error');
    await expect(err).toBeVisible({ timeout: T.action });
    expect(await err.textContent(), 'в подробностях код ошибки').toContain('edit_single_node');
    await expect(page.getByTestId('nodes-edit-save')).toBeDisabled();

    // нераспознанная строка: под общей ошибкой видна причина по строке
    await text.fill(`${original}\nfoo://broken`);
    await expect(err).toBeVisible({ timeout: T.action });
    const lineErr = modal.getByTestId('nodes-preview-line-error');
    await expect(lineErr).toHaveCount(1, { timeout: T.action });
    await expect(lineErr).toContainText('foo://');
    await expect(page.getByTestId('nodes-edit-save')).toBeDisabled();

    // пустой текст: предпросмотр скрыт, запись невозможна
    await text.fill('');
    await expect(modal.getByTestId('nodes-preview')).toHaveCount(0);
    await expect(page.getByTestId('nodes-edit-save')).toBeDisabled();

    // вернули одну ссылку: запись снова доступна
    await text.fill(original);
    await expect(page.getByTestId('nodes-edit-save')).toBeEnabled({ timeout: T.action });

    await guard.assertClean();
  }
);

test(
  'modals: «Изменить» — узел только для Mihomo помечается, сохранение разрешено',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'пометка совместимости узла при редактировании в черновике не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    const port = randomPort();
    // tuic выражается только в Mihomo
    await addToDraft(page, nodeLink('tuic.txt', port, 'EditTuic'));

    await openNodes(page);
    await expandCard(page, 'my');
    const row = page
      .locator('.node-row')
      .filter({ hasText: `:${port}` })
      .first();
    await row.locator('[data-testid^="nodes-edit-"]').click();
    const modal = page.getByTestId('nodes-edit-modal');
    await expect(modal.getByTestId('nodes-preview-nodes')).toBeVisible({ timeout: T.action });
    await expect(modal.locator('.badge-info', { hasText: 'Mihomo' })).toBeVisible();
    await expect(page.getByTestId('nodes-edit-save')).toBeEnabled();

    const req = page.waitForRequest(
      (r) => r.method() === 'POST' && r.url().endsWith('/api/configlayer/sources/nodes/save')
    );
    await page.getByTestId('nodes-edit-save').click();
    await req;
    await expect(modal).toHaveCount(0, { timeout: T.action });

    await guard.assertClean();
  }
);

test(
  'modals: удаление подписки — подтверждение с именем и числом узлов, POST delete с ревизией, отмена ничего не пишет',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'диалог удаления подписки в черновике не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await addToDraft(page, BAD_SUB);
    const id = await subId(page);

    await openNodes(page);
    const card = page.getByTestId(`nodes-source-${id}`);
    await expect(card).toBeVisible({ timeout: T.action });

    // отмена Esc: запроса нет, источник на месте
    let deletes = 0;
    const onRequest = (r: { method(): string; url(): string }) => {
      if (r.method() === 'POST' && r.url().endsWith('/api/configlayer/sources/delete')) deletes++;
    };
    page.on('request', onRequest);
    await openSourceMenuAction(page, id, 'delete');
    const dialog = page.getByRole('dialog');
    await expect(dialog).toBeVisible({ timeout: T.action });
    await expect(dialog.getByRole('heading')).toContainText('sub.invalid');
    await expect(dialog).toContainText('0');
    await page.keyboard.press('Escape');
    await expect(dialog).toHaveCount(0);
    await expect(page.getByTestId(`nodes-source-menu-${id}`)).toBeFocused();
    expect(deletes, 'после отмены запросов delete нет').toBe(0);
    await expect(card).toBeVisible();

    // подтверждение: запрос с ревизией, источник исчезает после ответа сервера
    await openSourceMenuAction(page, id, 'delete');
    await expect(dialog).toBeVisible({ timeout: T.action });
    const req = page.waitForRequest(
      (r) => r.method() === 'POST' && r.url().endsWith('/api/configlayer/sources/delete')
    );
    await dialog.locator('.btn-danger').click();
    const body = (await req).postDataJSON() as { id?: unknown; revision?: unknown };
    page.off('request', onRequest);
    expect(body.id).toBe(id);
    expect(typeof body.revision, 'в теле delete есть ревизия').toBe('number');
    await expect(dialog).toHaveCount(0, { timeout: T.action });
    await expect(card).toHaveCount(0, { timeout: T.action });
    expect((await listSources(page)).some((s) => s.id === id)).toBe(false);

    await guard.assertClean();
  }
);

test(
  'modals: удаление подписки — ошибка записи даёт тост, диалог закрыт',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'обработка ошибки удаления подписки в черновике не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await addToDraft(page, BAD_SUB);
    const id = await subId(page);

    await openNodes(page);
    const card = page.getByTestId(`nodes-source-${id}`);
    await expect(card).toBeVisible({ timeout: T.action });
    await openSourceMenuAction(page, id, 'delete');
    const dialog = page.getByRole('dialog');
    await expect(dialog).toBeVisible({ timeout: T.action });

    // Источник убран из черновика другим путём (настоящий запрос): запись из подтверждения
    // получит отказ сервера «источник не найден» — реальная ошибка записи. Обрыв связи для
    // этого не годится: при недоступной панели тосты ошибок подавляются баннером.
    const view = await api(page, 'GET', '/api/configlayer/sources');
    const gone = await api(page, 'POST', '/api/configlayer/sources/delete', {
      revision: Number(view.data?.draft_revision ?? 0),
      id
    });
    expect(gone.status, 'удаление другим путём').toBe(200);
    await expect(dialog).toBeVisible();

    await dialog.locator('.btn-danger').click();
    // диалог закрывается сразу, итог ошибки — тост
    await expect(dialog).toHaveCount(0, { timeout: T.action });
    await expect(page.locator('.toast--error').first()).toBeVisible({ timeout: T.action });
    // карточка при ошибке записи не убирается: исчезает только после успешного ответа
    await expect(card).toBeVisible();

    await guard.assertClean();
  }
);

test(
  'modals: удаление узла — подтверждение и POST nodes/delete с ревизией и entry_id',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'диалог удаления узла в черновике не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    const port = randomPort();
    await addToDraft(
      page,
      [nodeLink('vless_ws.txt', port, 'DelA'), nodeLink('vless_ws.txt', port + 1, 'DelB')].join(
        '\n'
      )
    );

    await openNodes(page);
    await expandCard(page, 'my');
    const rowA = page
      .locator('.node-row')
      .filter({ hasText: `:${port}` })
      .first();
    const rowB = page
      .locator('.node-row')
      .filter({ hasText: `:${port + 1}` })
      .first();
    await expect(rowA).toBeVisible({ timeout: T.action });
    await expect(rowB).toBeVisible();

    await rowA.locator('[data-testid^="nodes-delete-"]').click();
    const dialog = page.getByRole('dialog');
    await expect(dialog).toBeVisible({ timeout: T.action });
    await expect(dialog.getByRole('heading')).toContainText('DelA');
    const req = page.waitForRequest(
      (r) => r.method() === 'POST' && r.url().endsWith('/api/configlayer/sources/nodes/delete')
    );
    await dialog.locator('.btn-danger').click();
    const body = (await req).postDataJSON() as { revision?: unknown; entry_id?: unknown };
    expect(typeof body.revision, 'в теле delete есть ревизия').toBe('number');
    expect(typeof body.entry_id, 'в теле delete есть entry_id').toBe('string');
    await expect(dialog).toHaveCount(0, { timeout: T.action });
    await expect(page.locator('.node-row').filter({ hasText: `:${port}` })).toHaveCount(0, {
      timeout: T.action
    });
    await expect(page.locator('.node-row').filter({ hasText: `:${port + 1}` })).toHaveCount(1);
    // у узлов подписки кнопок «Изменить» и «Удалить» нет: только у «Моих узлов»
    await expect(
      page.getByTestId('nodes-source-my').locator('[data-testid^="nodes-edit-"]')
    ).toHaveCount(1);

    await guard.assertClean();
  }
);

test(
  'modals: «Сбросить» черновик на вкладке «Узлы» сразу убирает добавленные источник и узел из списка',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'сброс черновика на вкладке узлов не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    const port = randomPort();
    await addToDraft(page, [BAD_SUB, nodeLink('vless_ws.txt', port, 'ResetA')].join('\n'));
    const id = await subId(page);

    await openNodes(page);
    await expect(page.getByTestId(`nodes-source-${id}`)).toBeVisible({ timeout: T.action });
    await expandCard(page, 'my');
    const row = page.locator('.node-row').filter({ hasText: `:${port}` });
    await expect(row).toHaveCount(1, { timeout: T.action });

    // сброс из полосы черновика: подтверждение, затем POST draft/reset
    const req = page.waitForRequest(
      (r) => r.method() === 'POST' && r.url().endsWith('/api/configlayer/draft/reset')
    );
    await page.getByTestId('config-draftbar').locator('.draft-bar-actions button').first().click();
    const dialog = page.getByRole('dialog');
    await expect(dialog).toBeVisible({ timeout: T.action });
    await dialog.locator('.confirm-actions button').last().click();
    await req;
    await expect(dialog).toHaveCount(0, { timeout: T.action });

    // список обновился без перезагрузки страницы: источник и узел черновика исчезли
    await expect(page.getByTestId(`nodes-source-${id}`)).toHaveCount(0, { timeout: T.action });
    await expect(row).toHaveCount(0, { timeout: T.action });
    expect((await listSources(page)).some((s) => s.id === id)).toBe(false);

    await guard.assertClean();
  }
);

/** Идентификаторы уведомлений слоя на сервере с заданным префиксом. */
async function noticeIds(page: Page, prefix: string): Promise<string[]> {
  const st = await api(page, 'GET', '/api/configlayer/state');
  expect(st.status, 'GET /api/configlayer/state').toBe(200);
  const list = (st.data?.notices ?? []) as { id: string }[];
  return list.map((n) => n.id).filter((id) => id.startsWith(prefix));
}

test(
  'notices: сбой связи у нового источника — одно уведомление без упоминания рабочего снимка',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'уведомление о сбое связи у нового источника не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 8);
    const guard = attachConsoleGuard(page);
    await startPage(page);
    await addToDraft(page, BAD_SUB);
    const id = await subId(page);
    try {
      await applyAndWait(page);
      await page.goto('/#/config/nodes', { timeout: T.page, waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.page });
      const notice = page.locator(`[data-notice^="source_network:${id}:"]`);
      // уведомление по ядру приходит с сервера отдельно для каждого установленного ядра,
      // а на экране оно одно: в тексте ядра нет
      await expect(notice).toHaveCount(1, { timeout: T.action });
      // у источника, который ни разу не отвечал, рабочего снимка нет
      await expect(notice).not.toContainText(/снимок|snapshot/i);

      // закрытие слитого уведомления снимает на сервере все уведомления источника, по
      // одному на установленное ядро, и они не возвращаются после перезагрузки страницы
      const kernelCount = Object.values(await installedKernels(page)).filter(Boolean).length;
      expect(
        (await noticeIds(page, `source_network:${id}:`)).length,
        'уведомления на сервере'
      ).toBe(kernelCount);
      await notice.locator('.alert-close-btn').click();
      await expect(notice).toHaveCount(0, { timeout: T.action });
      await expect
        .poll(async () => (await noticeIds(page, `source_network:${id}:`)).length, {
          timeout: T.action
        })
        .toBe(0);
      await page.reload({ timeout: T.page, waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.page });
      await expect(notice).toHaveCount(0, { timeout: T.action });
    } finally {
      // возврат стенда: источник убран из применённого состояния
      const view = await api(page, 'GET', '/api/configlayer/sources');
      await api(page, 'POST', '/api/configlayer/sources/delete', {
        revision: Number(view.data?.draft_revision ?? 0),
        id
      });
      await applyAndWait(page);
    }
    await guard.assertClean();
  }
);

// Сценарий с настоящим отказом провайдера отправляет ему чужой HWID. Решение владельца
// 15.10.2026: не больше одного такого сценария за прогон. Viva (mipsle) исключена из
// прогонов (с 17.10.2026), поэтому он идёт на единственном стенде, на паре arm64/xray;
// пара по-прежнему одна, на остальных парах сценарий пропускается. Остальные инварианты
// (выбор метаданных, закрытие двойников) проверяются без нового отказа: Go-тест
// TestRouterRefreshMetaOnRejection и тест выше.
const REJECT_PAIR = 'arm64/xray';

// D-06: HWID, которого нет у провайдера. Если лимит устройств исчерпан, провайдер отвечает
// заглушками. Если не исчерпан, он регистрирует HWID как новое устройство (принятый риск —
// один слот), и сценарий дальше пропускается, пока владелец не удалит устройство в
// кабинете. HWID фиксированный, а не случайный, чтобы занять не больше одного слота.
const FOREIGN_HWID = 'XCPRTFOREIGN0001';

const NETWORK_CODES = ['dns_failed', 'timeout', 'tls_error', 'unreachable_direct', 'server_error'];

interface PreviewKernelInfo {
  count?: number;
  error?: { code?: string };
}

interface RefreshInfo {
  outcome?: string;
  kernels?: Record<string, { status?: string; error_code?: string }>;
}

function assertStandPreviewReady(
  previewData: Record<string, unknown> | undefined,
  dupMsg: string,
  emptyPrefix: string
): void {
  const sub = (
    (previewData?.subscriptions ?? []) as {
      error?: { code?: string };
      kernels?: Record<string, PreviewKernelInfo>;
    }[]
  )[0];
  const previewCodes = [
    sub?.error?.code ?? '',
    ...['xray', 'mihomo'].map((k) => sub?.kernels?.[k]?.error?.code ?? '')
  ].filter(Boolean);
  expect(previewCodes.includes('dup_subscription'), dupMsg).toBe(false);
  const net = previewCodes.find((c) => NETWORK_CODES.includes(c));
  test.skip(!!net, `провайдер подписки недоступен: ${net}`);
  expect(
    previewCodes.length === 0 &&
      (sub?.kernels?.xray?.count ?? 0) > 0 &&
      (sub?.kernels?.mihomo?.count ?? 0) > 0,
    `${emptyPrefix}: ${previewCodes.join(',') || 'пустой набор'}`
  ).toBe(true);
}

async function addStandSubscriptionToDraft(
  page: Page,
  token: unknown,
  before: Set<string>
): Promise<string> {
  const view = await api(page, 'GET', '/api/configlayer/sources');
  const add = await api(page, 'POST', '/api/configlayer/sources/add', {
    revision: Number(view.data?.draft_revision ?? 0),
    token
  });
  expect(add.status, 'добавление подписки стенда в черновик').toBe(200);
  const added = (await listSources(page)).filter((s) => !before.has(s.id));
  expect(added.length, 'новый источник один').toBe(1);
  return added[0].id;
}

async function refreshAndExpectDualReject(page: Page, id: string): Promise<void> {
  const rf = await api(page, 'POST', '/api/configlayer/sources/refresh', { id });
  expect(rf.status, 'обновление подписки с чужим HWID').toBe(200);
  const out = (rf.data ?? {}) as RefreshInfo;
  const st = (k: string) => out.kernels?.[k]?.status ?? '';
  const codes = ['xray', 'mihomo']
    .map((k) => {
      const code = out.kernels?.[k]?.error_code;
      return `${k}=${st(k)}${code ? '/' + code : ''}`;
    })
    .join(' ');
  test.skip(out.outcome === 'network', `провайдер подписки недоступен: ${codes}`);
  test.skip(
    (st('xray') === 'ok' && st('mihomo') === 'ok') ||
      ['unchanged', 'pending_updated', 'applied', 'deferred'].includes(out.outcome ?? ''),
    `провайдер принял чужой HWID ${FOREIGN_HWID}: лимит устройств не исчерпан, удалите это устройство в личном кабинете провайдера`
  );
  expect(
    out.outcome === 'rejected' && st('xray') === 'rejected' && st('mihomo') === 'rejected',
    `отказ по обоим ядрам: итог ${out.outcome} ${codes}`
  ).toBe(true);
}

async function verifyRejectedCabinetLinks(
  page: Page,
  notice: Locator,
  id: string,
  testInfo: TestInfo
): Promise<void> {
  // ссылка кабинета и данные провайдера из ответа с отказом (G-145-16). Значения ссылок
  // не печатаются: при падении матчеры атрибутов показали бы ссылку провайдера
  const diag = await api(page, 'GET', `/api/configlayer/sources/diagnostics?id=${id}&kernel=xray`);
  const headers = (diag.data?.headers ?? []) as { name?: string }[];
  const hasCabinetHeader = headers.some(
    (h) => (h.name ?? '').toLowerCase() === 'profile-web-page-url'
  );
  if (!hasCabinetHeader) {
    testInfo.annotations.push({
      type: 'info',
      description: 'ответ с отказом без ссылки кабинета: проверки ссылок пропущены'
    });
    return;
  }
  const sv = await api(page, 'GET', '/api/configlayer/sources');
  const meta = (
    (sv.data?.sources ?? []) as {
      id: string;
      meta?: { web_url?: string; expire?: number; support_url?: string };
    }[]
  ).find((s) => s.id === id)?.meta;
  expect(!!meta?.web_url, 'у источника есть ссылка кабинета после отказа').toBe(true);
  const want = new URL(meta?.web_url ?? '').href;
  const noticeHref = await notice.getByTestId('notice-cabinet-link').getAttribute('href');
  expect(noticeHref === want, 'ссылка кабинета в уведомлении совпадает с метаданными').toBe(true);
  await expandCard(page, id);
  const cabinet = page.getByTestId(`nodes-cabinet-${id}`);
  await expect(cabinet).toBeVisible({ timeout: T.action });
  expect(
    (await cabinet.getAttribute('href')) === want,
    'ссылка кабинета в карточке совпадает с метаданными'
  ).toBe(true);
  await expect(
    page.getByTestId(`nodes-source-${id}`).getByTestId('source-status-cabinet').first()
  ).toBeVisible();
  if (meta?.expire) await expect(page.getByTestId(`nodes-expire-${id}`)).toBeVisible();
  if (meta?.support_url) await expect(page.getByTestId(`nodes-support-${id}`)).toBeVisible();
}

async function captureRejectedNoticeMatrix(
  page: Page,
  notice: Locator,
  id: string,
  testInfo: TestInfo
): Promise<void> {
  // снимки для визуальной проверки: каталог отчёта вне репозитория, в отчёт не прикладываются
  for (const theme of ['light', 'dark']) {
    await page.evaluate((th) => localStorage.setItem('theme', th), theme);
    await page.reload({ timeout: T.page, waitUntil: 'domcontentloaded' });
    for (const width of [1440, 390]) {
      await openNodes(page, width);
      expect(
        await page.evaluate(() => document.documentElement.getAttribute('data-theme')),
        'тема применена'
      ).toBe(theme);
      await expect(notice).toHaveCount(1, { timeout: T.action });
      await page
        .getByTestId('config-notices')
        .screenshot({ path: testInfo.outputPath(`notices-${theme}-${width}.png`) });
      await page
        .getByTestId(`nodes-source-${id}`)
        .screenshot({ path: testInfo.outputPath(`card-${theme}-${width}.png`) });
    }
  }
}

test(
  'notices: отказ провайдера по обоим ядрам — одно уведомление со ссылкой кабинета, закрытие снимает оба',
  { tag: CORE_TAG },
  async ({ page }, testInfo) => {
    test.skip(
      `${RT.arch}/${RT.core}` !== REJECT_PAIR,
      'сценарий с чужим HWID идёт только на паре arm64/xray: не больше одного за прогон'
    );
    test.setTimeout(T.save * 10);
    const guard = attachConsoleGuard(page);
    await startPage(page);
    const kernels = await installedKernels(page);
    test.skip(
      !(kernels.xray && kernels.mihomo),
      'нужны оба ядра: уведомления приходят по одному на ядро'
    );

    // адрес настоящей подписки стенда: только в переменной, в вывод не попадает
    const subUrl = process.env.XCP_RT_SUBSCRIPTION_URL ?? '';
    test.skip(
      !/^https?:\/\//.test(subUrl),
      'адрес подписки стенда не задан (XCP_SUBSCRIPTION_URL в конфиге целей)'
    );

    const before = new Set((await listSources(page)).map((s) => s.id));
    const preview = await api(page, 'POST', '/api/configlayer/sources/preview', {
      text: subUrl,
      files: []
    });
    expect(preview.status, 'предпросмотр подписки стенда').toBe(200);
    assertStandPreviewReady(
      preview.data as Record<string, unknown> | undefined,
      'подписка стенда уже есть в новом слое: стенд не в исходном состоянии',
      'подписка стенда не отдаёт узлов с HWID панели'
    );

    let id = '';
    try {
      id = await addStandSubscriptionToDraft(page, preview.data?.token, before);

      const rev = await api(page, 'GET', '/api/configlayer/sources');
      const upd = await api(page, 'POST', '/api/configlayer/sources/update', {
        revision: Number(rev.data?.draft_revision ?? 0),
        id,
        patch: { hwid: FOREIGN_HWID }
      });
      expect(upd.status, 'чужой HWID у подписки в черновике').toBe(200);
      // смена HWID в черновике снимает ожидающий снимок: «Применить» не пишет узлов в ядра
      await applyAndWait(page);

      await refreshAndExpectDualReject(page, id);

      // сервер ведёт два уведомления
      await expect
        .poll(async () => (await noticeIds(page, `source_rejected:${id}:`)).sort(), {
          timeout: T.action
        })
        .toEqual([`source_rejected:${id}:mihomo`, `source_rejected:${id}:xray`]);

      // на экране оно одно
      await openNodes(page);
      const notice = page.locator(`[data-notice^="source_rejected:${id}:"]`);
      await expect(notice).toHaveCount(1, { timeout: T.action });

      // SHELL-02: при пустом черновике бейдж меню «Конфигурация» считает слитую пару
      // source_rejected по двум ядрам как 1, совпадая с числом видимых карточек уведомлений
      expect(await draftChanges(page), 'черновик пуст после применения').toBe(0);
      const visibleNoticesCount = await page
        .locator('[data-testid="config-notices"] [data-notice]')
        .count();
      expect(
        visibleNoticesCount,
        'видимое уведомление отказа есть в списке'
      ).toBeGreaterThanOrEqual(1);
      const configBadge = page.locator('.sidebar-nav a[href="#/config"] .nav-badge-config');
      await expect(configBadge).toBeVisible({ timeout: T.action });
      await expect(configBadge).toHaveText(String(visibleNoticesCount));

      await verifyRejectedCabinetLinks(page, notice, id, testInfo);
      await captureRejectedNoticeMatrix(page, notice, id, testInfo);

      // закрытие снимает на сервере оба уведомления и не возвращает их после перезагрузки
      await openNodes(page);
      await notice.locator('.alert-close-btn').click();
      await expect(notice).toHaveCount(0, { timeout: T.action });
      if (visibleNoticesCount === 1) {
        await expect(configBadge).toHaveCount(0, { timeout: T.action });
      } else {
        await expect(configBadge).toHaveText(String(visibleNoticesCount - 1), {
          timeout: T.action
        });
      }
      await expect
        .poll(async () => (await noticeIds(page, `source_rejected:${id}:`)).length, {
          timeout: T.action
        })
        .toBe(0);
      await page.reload({ timeout: T.page, waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.page });
      await expect(notice).toHaveCount(0, { timeout: T.action });
    } finally {
      // возврат стенда: источник убран из применённого состояния
      if (id) {
        const view = await api(page, 'GET', '/api/configlayer/sources');
        await api(page, 'POST', '/api/configlayer/sources/delete', {
          revision: Number(view.data?.draft_revision ?? 0),
          id
        });
        await applyAndWait(page);
      }
    }
    await guard.assertClean();
  }
);

/** Критичные и серьёзные нарушения axe внутри открытого диалога. */
async function dialogViolations(page: Page): Promise<string[]> {
  // модаль появляется с затуханием: axe не должен видеть полупрозрачный кадр
  await page.waitForTimeout(500);
  const scan = await new AxeBuilder({ page })
    .include('[role="dialog"]')
    .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'])
    .analyze();
  return scan.violations
    .filter((v) => v.impact === 'critical' || v.impact === 'serious')
    .map(
      (v) =>
        `${v.id} (${v.impact}): ${v.nodes
          .slice(0, 3)
          .map((n) => n.target.join(' '))
          .join(' | ')}`
    );
}

test(
  'modals: Esc закрывает, фокус заперт и возвращается на вызвавшую кнопку, axe без нарушений',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'клавиатурное управление, ловушка фокуса и axe модалей узлов не зависят от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await startPage(page);
    const port = randomPort();
    await addToDraft(page, [BAD_SUB, nodeLink('vless_ws.txt', port, 'FocusA')].join('\n'));
    const id = await subId(page);

    await openNodes(page);
    await expandCard(page, 'my');
    const row = page
      .locator('.node-row')
      .filter({ hasText: `:${port}` })
      .first();
    const editBtn = row.locator('[data-testid^="nodes-edit-"]');

    const menuTrigger = page.getByTestId(`nodes-source-menu-${id}`);
    const cases: {
      name: string;
      trigger: Locator;
      open: () => Promise<void>;
      modal: string;
      ready: Locator;
    }[] = [
      {
        name: 'настройки',
        trigger: menuTrigger,
        open: () => openSourceMenuAction(page, id, 'settings'),
        modal: 'nodes-settings-modal',
        ready: page.getByTestId('nodes-settings-exclude')
      },
      {
        name: 'диагностика',
        trigger: menuTrigger,
        open: () => openSourceMenuAction(page, id, 'diag'),
        modal: 'nodes-diag-modal',
        ready: page.getByTestId('nodes-diag-kernel')
      },
      {
        name: 'правка узла',
        trigger: editBtn,
        open: () => editBtn.click(),
        modal: 'nodes-edit-modal',
        ready: page.getByTestId('nodes-edit-text')
      }
    ];

    const problems: string[] = [];
    for (const c of cases) {
      await c.trigger.focus();
      await c.open();
      const modal = page.getByTestId(c.modal);
      await expect(modal, c.name).toBeVisible({ timeout: T.action });
      await expect(c.ready, c.name).toBeVisible({ timeout: T.action });

      // при открытии фокус уходит в диалог
      await expect
        .poll(async () => (await focusState(page, c.modal)).inside, {
          message: `${c.name}: начальный фокус в диалоге`,
          timeout: T.action
        })
        .toBe(true);

      // Tab, пришедший пока фокус ещё вне диалога (на вызвавшей кнопке, раньше начального
      // фокуса), не должен уводить его на страницу под модалью: фокус уводится наружу
      // намеренно, чтобы окно гонки воспроизводилось детерминированно.
      for (const key of ['Tab', 'Shift+Tab']) {
        await c.trigger.focus();
        const before = await focusState(page, c.modal);
        if (!before.dialog) {
          problems.push(`${c.name}: диалог закрылся при возврате фокуса на кнопку`);
          break;
        }
        await page.keyboard.press(key);
        const after = await focusState(page, c.modal);
        if (!after.dialog) problems.push(`${c.name}: диалог закрылся после ${key} с кнопки`);
        else if (!after.inside)
          problems.push(`${c.name}: фокус вне диалога на ${after.active} после ${key} с кнопки`);
      }
      // дальше Escape и обход Tab имеют смысл только при фокусе в диалоге
      expect(problems, problems.join('\n')).toEqual([]);

      // фокус заперт: Tab по кругу не выводит его из диалога
      for (let i = 0; i < 14; i++) {
        await page.keyboard.press('Tab');
        const inside = await page.evaluate(
          (sel) => document.querySelector(sel)?.contains(document.activeElement) ?? false,
          `[data-testid="${c.modal}"]`
        );
        if (!inside) {
          problems.push(`${c.name}: фокус вышел из диалога после ${i + 1} Tab`);
          break;
        }
      }

      for (const v of await dialogViolations(page)) problems.push(`${c.name}: axe ${v}`);

      await page.keyboard.press('Escape');
      await expect(modal, c.name).toHaveCount(0, { timeout: T.action });
      // фокус вернулся на постоянный триггер (если его строка не пересоздана)
      if (c.name !== 'правка узла') await expect(c.trigger, c.name).toBeFocused();
    }
    expect(problems, problems.join('\n')).toEqual([]);

    await guard.assertClean();
  }
);

test(
  'modals: 390 px, темы dark и light — модали без горизонтальной прокрутки и в пределах экрана',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'вёрстка модалей узлов на 390 px не зависит от активного ядра; covered-by: live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.addInitScript(() => localStorage.setItem('theme', 'dark'));
    await startPage(page);
    const port = randomPort();
    await addToDraft(
      page,
      [LONG_SUB, nodeLink('vless_ws.txt', port, 'NarrowLongNameNarrowLongNameNarrowLongName')].join(
        '\n'
      )
    );
    const id = await subId(page);

    await openNodes(page, 390);
    await expandCard(page, 'my');

    const fits = async (name: string) => {
      const m = await page.evaluate(() => {
        const d = document.querySelector('[role="dialog"]') as HTMLElement | null;
        const r = d?.getBoundingClientRect();
        return {
          page: document.documentElement.scrollWidth,
          inner: window.innerWidth,
          dialogScroll: d ? d.scrollWidth - d.clientWidth : 0,
          left: r?.left ?? 0,
          right: r?.right ?? 0
        };
      });
      expect(m.page, `${name}: страница шире окна`).toBeLessThanOrEqual(m.inner + 1);
      expect(m.dialogScroll, `${name}: диалог прокручивается по горизонтали`).toBeLessThanOrEqual(
        1
      );
      expect(m.left, `${name}: диалог левее экрана`).toBeGreaterThanOrEqual(-1);
      expect(m.right, `${name}: диалог правее экрана`).toBeLessThanOrEqual(m.inner + 1);
    };

    const fitsBothThemes = async (name: string) => {
      for (const theme of ['dark', 'light'] as const) {
        await switchThemeInPlace(page, theme);
        await fits(`${name} (${theme})`);
      }
    };

    // настройки: полный длинный адрес и длинный HWID переносятся
    await openSourceMenuAction(page, id, 'settings');
    const settings = page.getByTestId('nodes-settings-modal');
    await expect(settings).toBeVisible({ timeout: T.action });
    await page.getByTestId('nodes-settings-url-reveal').click();
    await expect(page.getByTestId('nodes-settings-url-input')).toBeVisible({ timeout: T.action });
    await advanced(settings).locator('summary').click();
    await settings.locator('input[id$="-hwid"]').fill('H'.repeat(120));
    await fitsBothThemes('настройки');
    await page.keyboard.press('Escape');
    await expect(settings).toHaveCount(0);

    // диагностика
    await openSourceMenuAction(page, id, 'diag');
    await expect(page.getByTestId('nodes-diag-modal')).toBeVisible({ timeout: T.action });
    await diagSettled(page);
    await fitsBothThemes('диагностика');
    await page.keyboard.press('Escape');
    await expect(page.getByTestId('nodes-diag-modal')).toHaveCount(0);

    // правка узла: длинная ссылка без пробелов переносится внутри поля
    await page
      .locator('.node-row')
      .filter({ hasText: `:${port}` })
      .first()
      .locator('[data-testid^="nodes-edit-"]')
      .click();
    await expect(page.getByTestId('nodes-edit-text')).toBeVisible({ timeout: T.action });
    await expect(page.getByTestId('nodes-edit-save')).toBeEnabled({ timeout: T.action });
    await fitsBothThemes('правка узла');

    await guard.assertClean();
  }
);

interface RoutingRuleBrief {
  id: string;
  target?: { kind?: string; id?: string };
  conds?: { type?: string; values?: string[] }[];
}

interface RoutingGroupBrief {
  id: string;
  name: string;
  sources?: { ids?: string[] };
}

function extractSubHostname(subUrl: string): string {
  try {
    return new URL(subUrl).hostname;
  } catch {
    return '';
  }
}

function collectReferencedSources(groups: RoutingGroupBrief[]): Set<string> {
  const referenced = new Set<string>();
  for (const g of groups) {
    for (const sid of g.sources?.ids ?? []) {
      if (sid) referenced.add(sid);
    }
  }
  return referenced;
}

async function collectOrphanLiveAudit(page: Page, subUrl: string) {
  const rView = await api(page, 'GET', '/api/configlayer/routing');
  expect(rView.status, 'GET /api/configlayer/routing').toBe(200);
  const rRules = (rView.data?.rules ?? []) as RoutingRuleBrief[];
  const rGroups = (rView.data?.groups ?? []) as RoutingGroupBrief[];
  const orphanGroups = rGroups.filter((g) => g.name === 'RT Живой аудит');
  const orphanGroupIds = new Set(orphanGroups.map((g) => g.id));
  const orphanRules = rRules.filter(
    (r) =>
      (r.target?.kind === 'group' && orphanGroupIds.has(r.target.id ?? '')) ||
      (r.conds ?? []).some((c) => (c.values ?? []).includes('audit.example.invalid'))
  );
  const orphanRuleIds = new Set(orphanRules.map((r) => r.id));
  const remainingGroups = rGroups.filter((g) => !orphanGroupIds.has(g.id));
  const remainingRules = rRules.filter((r) => !orphanRuleIds.has(r.id));
  const referencedSourceIds = collectReferencedSources(remainingGroups);
  const orphanSourceIds = new Set<string>(
    [...collectReferencedSources(orphanGroups)].filter(
      (sid) => sid !== 'my' && !referencedSourceIds.has(sid)
    )
  );
  const subHost = extractSubHostname(subUrl);
  if (subHost) {
    for (const s of await listSources(page)) {
      const isOrphanSub =
        s.kind === 'subscription' &&
        s.id !== 'my' &&
        s.host === subHost &&
        !referencedSourceIds.has(s.id);
      if (isOrphanSub) orphanSourceIds.add(s.id);
    }
  }
  return {
    orphanGroups,
    orphanRules,
    orphanSourceIds,
    shouldRelease:
      (orphanGroups.length > 0 || orphanRules.length > 0) &&
      remainingGroups.length === 0 &&
      remainingRules.length === 0
  };
}

async function deleteLiveAuditEntities(
  page: Page,
  opts: { ruleIds: string[]; groupIds: string[]; sourceIds: Iterable<string>; release: boolean },
  prefix: string
): Promise<void> {
  for (const id of opts.ruleIds) {
    const del = await api(page, 'POST', '/api/configlayer/routing/rules/delete', {
      revision: (await routingInfo(page)).revision,
      id
    });
    expect([200, 404], `${prefix}: удаление правила live-audit`).toContain(del.status);
  }
  for (const id of opts.groupIds) {
    const del = await api(page, 'POST', '/api/configlayer/routing/groups/delete', {
      revision: (await routingInfo(page)).revision,
      id,
      cascade: { mode: '' }
    });
    expect([200, 404], `${prefix}: удаление группы live-audit`).toContain(del.status);
  }
  if (opts.release) {
    const info = await routingInfo(page);
    if (info.desired) {
      const rel = await api(page, 'POST', '/api/configlayer/routing/release', {
        revision: info.revision
      });
      expect(rel.status, `${prefix}: возврат маршрутизации`).toBe(200);
    }
  }
  for (const id of opts.sourceIds) {
    const sView = await api(page, 'GET', '/api/configlayer/sources');
    expect(sView.status, `${prefix}: GET /api/configlayer/sources`).toBe(200);
    const del = await api(page, 'POST', '/api/configlayer/sources/delete', {
      revision: Number(sView.data?.draft_revision ?? 0),
      id
    });
    expect([200, 404], `${prefix}: удаление источника live-audit`).toContain(del.status);
  }
}

async function sweepOrphanLiveAudit(page: Page, subUrl: string): Promise<void> {
  // Идемпотентная зачистка сирот прерванного прогона (правило/группа/источник живого аудита)
  await waitApplyIdle(page, 'перед стартом живого аудита');
  await resetDraft(page);
  const { orphanGroups, orphanRules, orphanSourceIds, shouldRelease } =
    await collectOrphanLiveAudit(page, subUrl);
  if (orphanGroups.length === 0 && orphanRules.length === 0 && orphanSourceIds.size === 0) return;
  await deleteLiveAuditEntities(
    page,
    {
      ruleIds: orphanRules.map((r) => r.id),
      groupIds: orphanGroups.map((g) => g.id),
      sourceIds: orphanSourceIds,
      release: shouldRelease
    },
    'зачистка сирот'
  );
  if ((await draftChanges(page)) > 0) await applyAndWait(page);
  await waitApplyIdle(page, 'после зачистки сирот живого аудита');
  await resetDraft(page);
}

async function createLiveAuditGroupAndRule(
  page: Page,
  subId: string
): Promise<{ groupId: string; ruleId: string }> {
  const savedGroup = await api(page, 'POST', '/api/configlayer/routing/groups/save', {
    revision: (await routingInfo(page)).revision,
    group: {
      id: '',
      name: 'RT Живой аудит',
      mode: 'manual',
      sources: { all: false, ids: [subId] },
      include: [],
      exclude: [],
      regex: false,
      picks: [],
      members: [],
      reserve: ''
    }
  });
  expect(savedGroup.status, 'сохранение группы живого аудита').toBe(200);
  const groupId = String((savedGroup.data?.group as { id?: string } | undefined)?.id ?? '');
  expect(groupId, 'идентификатор созданной группы').not.toBe('');

  const savedRule = await api(page, 'POST', '/api/configlayer/routing/rules/save', {
    revision: (await routingInfo(page)).revision,
    rule: {
      id: '',
      enabled: true,
      origin: '',
      conds: [{ type: 'domain', values: ['audit.example.invalid'], lists: [] }],
      target: { kind: 'group', id: groupId },
      raw: null
    }
  });
  expect(savedRule.status, 'сохранение правила живого аудита').toBe(200);
  const ruleId = String((savedRule.data?.rule as { id?: string } | undefined)?.id ?? '');
  expect(ruleId, 'идентификатор созданного правила').not.toBe('');
  return { groupId, ruleId };
}

async function verifyLiveAuditDraftTabs(
  page: Page,
  groupId: string,
  ruleId: string
): Promise<void> {
  await page.goto('/#/config/groups', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.page });
  const groupsTab = page.getByTestId('groups-tab');
  await expect(groupsTab).toBeVisible({ timeout: T.action });
  await expect(groupsTab.locator('.skeleton')).toHaveCount(0, { timeout: T.action });
  await expect(page.getByTestId(`group-card-${groupId}`)).toBeVisible({ timeout: T.action });

  await page.goto('/#/config/rules', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.page });
  const rulesTab = page.getByTestId('rules-tab');
  await expect(rulesTab).toBeVisible({ timeout: T.action });
  await expect(rulesTab.locator('.skeleton')).toHaveCount(0, { timeout: T.action });
  await expect(page.getByTestId(`rule-row-${ruleId}`)).toBeVisible({ timeout: T.action });
}

async function applyLiveAuditAndWaitCore(
  page: Page,
  core: string,
  wasManaged: boolean
): Promise<void> {
  if (!wasManaged) {
    await takeAndApply(page);
  } else {
    await applyAndWait(page);
    await rebuildReleased(page);
  }
  await expect
    .poll(
      async () => {
        const st = await api(page, 'GET', '/api/service/status');
        if (st.status !== 200) return false;
        const running = Array.isArray(st.data?.running_kernels)
          ? (st.data?.running_kernels as unknown[]).map(String)
          : [];
        return running.includes(core) && st.data?.kernel_conflict === false;
      },
      {
        message: `активное ядро ${core} запущено без конфликта`,
        timeout: T.save,
        intervals: [1000]
      }
    )
    .toBe(true);
}

async function selectLiveAuditProxyNode(page: Page, groupId: string): Promise<void> {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/#/proxies', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('proxies-layer-page')).toBeVisible({ timeout: T.page });
  const groupCard = page.getByTestId(`proxy-group-${groupId}`);
  await expect(groupCard, `proxy-group-${groupId}`).toBeVisible({ timeout: T.page });

  // Контракт FilterToolbar и Input clearable на #/proxies (>768px + touch-размер очистки)
  const toolbar = page.locator('.filter-toolbar').first();
  await expect(toolbar).toBeVisible({ timeout: T.action });
  const rowLayout = await toolbar.evaluate((el) => {
    const search = el.querySelector<HTMLElement>('.filter-toolbar-search');
    const actions = el.querySelector<HTMLElement>('.filter-toolbar-actions');
    if (!search || !actions) return null;
    const sb = search.getBoundingClientRect();
    const ab = actions.getBoundingClientRect();
    return {
      searchCenterY: sb.top + sb.height / 2,
      actionsCenterY: ab.top + ab.height / 2,
      searchRight: sb.right,
      actionsLeft: ab.left
    };
  });
  expect(rowLayout, 'секции .filter-toolbar на #/proxies').not.toBeNull();
  expect(
    Math.abs((rowLayout?.searchCenterY ?? 0) - (rowLayout?.actionsCenterY ?? 999)),
    'на >768px .filter-toolbar остаётся однострочным'
  ).toBeLessThanOrEqual(8);
  expect(
    (rowLayout?.actionsLeft ?? 0) >= (rowLayout?.searchRight ?? 1) - 2,
    'поиск и действия расположены на одной горизонтали'
  ).toBe(true);

  const searchInput = toolbar.locator('input[type="search"]').first();
  const clearBtn = toolbar.locator('.input-clear-btn');
  await expect(clearBtn).toHaveCount(0);
  await searchInput.fill('__no_match_probe__');
  await expect(clearBtn).toBeVisible({ timeout: T.action });
  await page.setViewportSize({ width: 390, height: 844 });
  const clearTouchBox = await clearBtn.boundingBox();
  expect(
    clearTouchBox?.width ?? 0,
    'ширина .input-clear-btn на touch >= 44px'
  ).toBeGreaterThanOrEqual(43.5);
  expect(
    clearTouchBox?.height ?? 0,
    'высота .input-clear-btn на touch >= 44px'
  ).toBeGreaterThanOrEqual(43.5);
  await page.setViewportSize({ width: 1440, height: 900 });
  await clearBtn.click();
  await expect(searchInput).toHaveValue('');
  await expect(clearBtn).toHaveCount(0);
  await expect(searchInput).toBeFocused();
  await expect(groupCard, `proxy-group-${groupId} после очистки поиска`).toBeVisible({
    timeout: T.action
  });

  const cardToggle = groupCard.locator('.pc-toggle').first();
  if ((await cardToggle.getAttribute('aria-expanded')) !== 'true') {
    await groupCard.locator('.pc-name').first().click();
  }
  await expect(cardToggle).toHaveAttribute('aria-expanded', 'true', { timeout: T.action });

  const tileBase = `[data-testid^="proxy-node-${groupId}-"]:not(.disabled):not([aria-disabled="true"])`;
  const clickableTiles = groupCard.locator(tileBase);
  await expect
    .poll(async () => clickableTiles.count(), {
      message: 'поддерживаемые кликабельные плитки узлов в созданной группе',
      timeout: T.save,
      intervals: [500]
    })
    .toBeGreaterThanOrEqual(1);

  const candidate =
    (await clickableTiles.count()) >= 2
      ? groupCard.locator(`${tileBase}:not([aria-pressed="true"])`).first()
      : clickableTiles.first();
  await expect(candidate).toBeVisible({ timeout: T.action });
  const targetTestId = await candidate.getAttribute('data-testid');
  expect(targetTestId, 'testId выбранной плитки узла').toBeTruthy();
  const targetTile = groupCard.getByTestId(targetTestId!);
  if ((await targetTile.getAttribute('aria-pressed')) !== 'true') {
    await targetTile.click();
    await expect(targetTile, 'переключение плитки узла').toHaveAttribute('aria-pressed', 'true', {
      timeout: T.save
    });
    await expect(page.locator('.toast--error')).toHaveCount(0);
  } else {
    await expect(targetTile).toHaveAttribute('aria-pressed', 'true');
  }
  expect(await draftChanges(page), 'выбор узла не создаёт изменений черновика').toBe(0);
}

async function verifyLiveAuditXrayIp(page: Page): Promise<void> {
  const ipRes = await page.request.get('/api/network/ip');
  expect(ipRes.status(), 'GET /api/network/ip').toBe(200);
  const ipBody = (await ipRes.json()) as { success?: boolean };
  expect(ipBody.success, 'GET /api/network/ip success').toBe(true);

  await page.goto('/#/config/setup', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('config-setup')).toBeVisible({ timeout: T.page });
  const step7Toggle = page.getByTestId('setup-step-7-toggle');
  await expect(step7Toggle).toBeVisible({ timeout: T.action });
  if ((await step7Toggle.getAttribute('aria-expanded')) !== 'true') {
    await step7Toggle.click();
  }
  await expect(step7Toggle).toHaveAttribute('aria-expanded', 'true', { timeout: T.action });

  const ipResult = page.getByTestId('setup-ip-result');
  const ipSettled = /^(proxied|direct_ok|direct_warn|failed)$/;
  await expect(ipResult, 'setup-ip-result завершён').toHaveAttribute('data-state', ipSettled, {
    timeout: T.save
  });
  const ipCheckBtn = page.getByTestId('setup-ip-check');
  if ((await ipCheckBtn.isVisible()) && (await ipCheckBtn.isEnabled())) {
    const recheckRes = page.waitForResponse(
      (r) => new URL(r.url()).pathname === '/api/network/ip',
      { timeout: T.save }
    );
    await ipCheckBtn.click();
    await recheckRes;
    await expect(ipCheckBtn).toBeEnabled({ timeout: T.save });
    await expect(ipResult, 'setup-ip-result после повторной проверки').toHaveAttribute(
      'data-state',
      ipSettled,
      { timeout: T.save }
    );
  }
}

async function verifyLiveAuditMihomoPages(
  page: Page,
  groupId: string,
  setTracking: (enabled: boolean) => void,
  unexpected409: string[]
): Promise<void> {
  await expect
    .poll(
      async () => {
        const cap = await api(page, 'GET', '/api/capabilities');
        if (cap.status !== 200) return false;
        const mihomo = (cap.data?.mihomo ?? {}) as {
          api_reachable?: boolean;
          no_socket?: boolean;
        };
        return mihomo.api_reachable === true && mihomo.no_socket !== true;
      },
      {
        message: 'capabilities: Mihomo API доступен и сокет активен',
        timeout: T.save,
        intervals: [1000]
      }
    )
    .toBe(true);

  setTracking(true);

  await page.goto('/#/proxies', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('proxies-layer-page')).toBeVisible({ timeout: T.page });
  await expect(page.getByTestId(`proxy-group-${groupId}`)).toBeVisible({ timeout: T.page });
  await expect(page.getByTestId('mihomo-no-socket')).toHaveCount(0);

  await page.goto('/#/rules', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('tab-diagnostic')).toBeVisible({ timeout: T.page });
  await expect(page.getByTestId('tab-diagnostic')).toBeEnabled({ timeout: T.action });
  await expect(page.getByTestId('tab-all_rules')).toBeEnabled({ timeout: T.action });
  await expect(page.getByTestId('rules-offline-badge')).toHaveCount(0);

  await page.goto('/#/connections', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.locator('.main-content .status-indicator.connected').first()).toBeVisible({
    timeout: T.page
  });
  await expect(page.getByTestId('mihomo-no-socket')).toHaveCount(0);

  setTracking(false);
  expect(unexpected409, 'отсутствуют ответы HTTP 409 при обходе страниц рантайма Mihomo').toEqual(
    []
  );
}

async function cleanupLiveAuditStand(
  page: Page,
  ctx: { applied: boolean; ruleIds: string[]; stand: RoutingStand; subId: string }
): Promise<void> {
  if (!ctx.applied) {
    await resetDraft(page);
    return;
  }
  // Выбор узла на #/proxies запускает фоновый RunLive trigger=select (материализация
  // xcp-groups для неактивного ядра): ждём его завершения до POST /api/configlayer/apply.
  await waitApplyIdle(page, 'до уборки живого аудита');
  await deleteLiveAuditEntities(
    page,
    {
      ruleIds: ctx.ruleIds,
      groupIds: ctx.stand.groupIds,
      sourceIds: ctx.subId ? [ctx.subId] : [],
      release: !ctx.stand.wasManaged
    },
    'уборка'
  );
  if ((await draftChanges(page)) > 0) await applyAndWait(page);
  await waitApplyIdle(page, 'после уборки живого аудита');
  await resetDraft(page);
}

test(
  'live-audit: реальная подписка -> группа -> правила -> Применить -> Прокси/Правила/Подключения',
  {
    tag: [CORE_TAG, FULL_TAG],
    annotation: {
      type: TIER_FULL_ANNOTATION,
      description:
        'реальная загрузка: сквозной аудит реальной подписки стенда на активном ядре с проверкой внешнего IP'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 10);
    const core = RT.core;
    test.skip(core !== 'xray' && core !== 'mihomo', 'сквозной аудит идёт на ядрах xray и mihomo');

    // адрес настоящей подписки стенда: только в переменной, в вывод не попадает
    const subUrl = process.env.XCP_RT_SUBSCRIPTION_URL ?? '';
    test.skip(
      !/^https?:\/\//.test(subUrl),
      'адрес подписки стенда не задан (XCP_SUBSCRIPTION_URL в конфиге целей)'
    );

    const guard = attachConsoleGuard(page);
    let trackRuntime409 = false;
    const unexpected409: string[] = [];
    const onResponse = (res: { url(): string; status(): number }) => {
      if (!trackRuntime409 || res.status() !== 409) return;
      try {
        const pathname = new URL(res.url()).pathname.replace(
          /\/api\/proxy-providers\/[^/]+/,
          '/api/proxy-providers/<provider>'
        );
        unexpected409.push(pathname);
      } catch {
        unexpected409.push('unknown');
      }
    };
    page.on('response', onResponse);

    await startPage(page);
    await sweepOrphanLiveAudit(page, subUrl);

    const beforeSources = new Set((await listSources(page)).map((s) => s.id));
    const stand: RoutingStand = {
      groupIds: [],
      myBefore: await myEntryIds(page),
      wasManaged: (await routingInfo(page)).desired
    };
    const ruleIds: string[] = [];
    let subId = '';
    let applied = false;

    try {
      // a) Источник-подписка: предпросмотр и добавление в черновик
      const preview = await api(page, 'POST', '/api/configlayer/sources/preview', {
        text: subUrl,
        files: []
      });
      expect(preview.status, 'предпросмотр подписки стенда').toBe(200);
      assertStandPreviewReady(
        preview.data as Record<string, unknown> | undefined,
        'подписка стенда уже есть в слое: стенд не в исходном состоянии',
        'подписка стенда не отдаёт узлов для обоих ядер'
      );
      subId = await addStandSubscriptionToDraft(page, preview.data?.token, beforeSources);

      await openNodes(page);
      await expect(page.getByTestId(`nodes-source-${subId}`)).toBeVisible({ timeout: T.action });
      await openSourceMenuAction(page, subId, 'diag');
      await expect(page.getByTestId('nodes-diag-modal')).toBeVisible({ timeout: T.action });
      await diagSettled(page);
      await verifyDiagnosticsCollapsedCounts(page, subId, core);
      await page.keyboard.press('Escape');
      await expect(page.getByTestId('nodes-diag-modal')).toHaveCount(0);

      // b) Ручная группа и правило маршрутизации на неё
      const { groupId, ruleId } = await createLiveAuditGroupAndRule(page, subId);
      stand.groupIds.push(groupId);
      ruleIds.push(ruleId);
      await verifyLiveAuditDraftTabs(page, groupId, ruleId);

      // c) Применение и проверка активного ядра без конфликта
      applied = true;
      await applyLiveAuditAndWaitCore(page, core, stand.wasManaged);

      // d) Выбор поддерживаемого узла на странице «Прокси» без создания черновика
      await selectLiveAuditProxyNode(page, groupId);

      // e–f) Ветка Xray (AUD-01) или Mihomo (AUD-02 / MIHO-02)
      if (core === 'xray') {
        await verifyLiveAuditXrayIp(page);
      } else {
        await verifyLiveAuditMihomoPages(
          page,
          groupId,
          (v) => {
            trackRuntime409 = v;
          },
          unexpected409
        );
      }
    } finally {
      trackRuntime409 = false;
      page.off('response', onResponse);
      await cleanupLiveAuditStand(page, { applied, ruleIds, stand, subId });
    }

    await guard.assertClean();
  }
);
