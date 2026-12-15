// e2e-pages: config/lists
// router-area: routing
import { test, expect, type Page } from '@playwright/test';
import { axeSevere } from './lib/axe';
import { attachConsoleGuard } from './lib/console';
import { knownFailure, ONE_CORE_ANNOTATION, ONE_CORE_TAG } from './lib/known';
import { T } from './lib/env';
import { api, resetDraft, waitApplyIdle, withPanel } from './lib/nodes-api';

// Вкладка «Списки» раздела «Конфигурация» (менеджер geodata XKeen, фаза 146.1, план 09):
// открытие кликом и перенаправление со старого адреса #/dat (таблица адресов D-10). Ответы сети
// не подменяются. Черновик сбрасывается до и после прогона. Ядро не читается и не меняется.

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

/** Вкладка загружена: она видна и скелетона больше нет. */
async function tabReady(page: Page, testId: string): Promise<void> {
  const tab = page.getByTestId(testId);
  await expect(tab).toBeVisible({ timeout: T.page });
  await expect(tab.locator('.skeleton')).toHaveCount(0, { timeout: T.page });
}

test(
  'lists: вкладка открывается кликом',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'открытие вкладки списков не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await openConfig(page, '#/config/nodes');

    await page.getByTestId('config-tab-lists').click();
    await expect(page).toHaveURL(/#\/config\/lists$/);
    await expect(page.getByTestId('config-tab-lists')).toHaveAttribute('aria-selected', 'true');
    await tabReady(page, 'lists-tab');
    await expect(page.getByTestId('nodes-tab')).toHaveCount(0);

    // вкладка стоит между «Правила» и «Xray │ Mihomo»
    const order = await page
      .getByTestId('config-tabs')
      .locator('[data-testid^="config-tab-"]')
      .evaluateAll((els) => els.map((el) => el.getAttribute('data-testid')));
    expect(order).toEqual([
      'config-tab-nodes',
      'config-tab-groups',
      'config-tab-rules',
      'config-tab-lists',
      'config-tab-cores',
      'config-tab-files'
    ]);

    // строка сводки совпадает с числом файлов в снимке менеджера
    const view = await api(page, 'GET', '/api/configlayer/geodata');
    expect(view.status, 'GET /api/configlayer/geodata').toBe(200);
    const files = Number(view.data?.files);
    expect(Number.isFinite(files), 'в снимке есть число файлов').toBe(true);
    await expect(page.getByTestId('geo-summary')).toHaveText(
      new RegExp(`(Файлов|Files): ${files}(?!\\d)`),
      { timeout: T.action }
    );

    await guard.assertClean();
  }
);

test(
  'lists: #/dat ведёт на вкладку',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'редирект #/dat на вкладку списков не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto('/#/dat', { timeout: T.page, waitUntil: 'domcontentloaded' });

    await expect(page).toHaveURL(/#\/config\/lists$/, { timeout: T.page });
    await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.page });
    await tabReady(page, 'lists-tab');
    await expect(page.getByTestId('config-tab-lists')).toHaveAttribute('aria-selected', 'true');
    // пункта меню старой страницы нет
    await expect(page.locator('a[href="#/dat"]')).toHaveCount(0);

    await guard.assertClean();
  }
);

/** Источник менеджера из снимка: файл на диске, вид geosite или geoip. */
interface GeoSource {
  file: string;
  kind: string;
  present: boolean;
}

async function presentSources(page: Page): Promise<GeoSource[]> {
  const view = await api(page, 'GET', '/api/configlayer/geodata');
  expect(view.status, 'GET /api/configlayer/geodata').toBe(200);
  const sources = (view.data?.sources ?? []) as GeoSource[];
  return sources.filter((s) => s.present);
}

interface TagRow {
  tag: string;
  count: number;
}

async function tagsOf(page: Page, file: string): Promise<TagRow[]> {
  const res = await api(
    page,
    'GET',
    `/api/configlayer/geodata/tags?${new URLSearchParams({ file }).toString()}`
  );
  expect(res.status, 'GET /api/configlayer/geodata/tags').toBe(200);
  return (res.data?.tags ?? []) as TagRow[];
}

async function entriesOf(
  page: Page,
  file: string,
  tag: string,
  limit: number
): Promise<{ total: number; entries: string[] }> {
  const q = new URLSearchParams({ file, tag, q: '', offset: '0', limit: String(limit) });
  const res = await api(page, 'GET', `/api/configlayer/geodata/entries?${q.toString()}`);
  expect(res.status, 'GET /api/configlayer/geodata/entries').toBe(200);
  return {
    total: Number(res.data?.total ?? 0),
    entries: (res.data?.entries ?? []) as string[]
  };
}

/** Число изменений черновика слоя: диалог правила без «Сохранить» его не меняет. */
async function draftChanges(page: Page): Promise<number> {
  const st = await api(page, 'GET', '/api/configlayer/state');
  expect(st.status, 'GET /api/configlayer/state').toBe(200);
  return Number(st.data?.draft_changes ?? 0);
}

/** Тег с наибольшим числом записей: у него записи не умещаются в одну страницу. */
function biggestTag(tags: TagRow[]): TagRow | undefined {
  return tags.reduce<TagRow | undefined>(
    (best, x) => (best === undefined || x.count > best.count ? x : best),
    undefined
  );
}

test(
  'lists: инспектор',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'инспектор списков geodata не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await openConfig(page, '#/config/lists');
    await tabReady(page, 'lists-tab');

    const sources = await presentSources(page);
    test.skip(sources.length === 0, 'на стенде нет ни одного файла баз');
    const file = sources[0].file;
    const big = biggestTag(await tagsOf(page, file));
    test.skip(big === undefined, 'в первом файле баз нет тегов');
    const tag = big?.tag ?? '';
    const draftBefore = await draftChanges(page);

    // ступень «Теги»: настоящие теги файла с роутера
    await page.getByTestId(`geo-source-open-${file}`).click();
    const inspector = page.getByTestId('geo-inspector');
    await expect(inspector).toBeVisible({ timeout: T.action });
    const rows = inspector.getByTestId('geo-tag-list').locator('li');
    await expect(rows.first()).toBeVisible({ timeout: T.page });

    // поиск тега: в списке не больше 300 строк, нужный тег находится запросом
    await inspector.getByTestId('geo-tag-search').fill(tag);
    await expect(inspector.getByTestId(`geo-tag-${tag}`)).toBeVisible({ timeout: T.action });

    // ступень «Записи»: не больше 100 строк, «Показать ещё записи» добавляет следующие
    await inspector.getByTestId(`geo-tag-${tag}`).getByTestId('geo-open-entries').click();
    await expect(inspector.getByTestId('geo-entry-search')).toBeVisible({ timeout: T.action });
    const entryRows = inspector.getByTestId('geo-entry');
    await expect(entryRows.first()).toBeVisible({ timeout: T.page });
    const { total } = await entriesOf(page, file, tag, 1);
    expect(await entryRows.count(), 'первая страница записей').toBeLessThanOrEqual(100);
    if (total > 100) {
      const more = inspector.getByTestId('geo-entry-more');
      await expect(more).toBeVisible({ timeout: T.action });
      await more.click();
      await expect(entryRows).toHaveCount(Math.min(total, 200), { timeout: T.page });
    }

    // «Назад к тегам»: список тегов на месте
    await inspector.getByTestId('geo-inspector-back').click();
    await expect(inspector.getByTestId('geo-tag-list')).toBeVisible({ timeout: T.action });

    // «Создать правило в черновике» закрывает инспектор и открывает диалог правила со списком
    await inspector.getByTestId(`geo-tag-${tag}`).getByTestId('geo-make-rule').click();
    await expect(inspector).toHaveCount(0, { timeout: T.action });
    const ruleModal = page.getByTestId('rule-modal');
    await expect(ruleModal).toBeVisible({ timeout: T.action });
    await expect(ruleModal.getByTestId('rule-cond-lists-0')).toContainText(`${file} · ${tag}`, {
      timeout: T.action
    });
    await ruleModal.getByTestId('rule-cancel').click();
    await expect(ruleModal).toHaveCount(0, { timeout: T.action });
    expect(await draftChanges(page), 'черновик не изменился').toBe(draftBefore);

    await guard.assertClean();
  }
);

/** Простой домен из записи dat (без разбора регулярок и ключевых слов), иначе пусто. */
function plainDomain(entry: string): string {
  const v = entry.replace(/^(domain|full):/, '');
  return /^[a-z0-9-]+(\.[a-z0-9-]+)+$/.test(v) ? v : '';
}

test(
  'lists: куда относится',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'проверка принадлежности доменов и адресов к спискам не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await openConfig(page, '#/config/lists');
    await tabReady(page, 'lists-tab');

    const site = (await presentSources(page)).find((s) => s.kind === 'geosite');
    test.skip(site === undefined, 'на стенде нет файла geosite');
    const file = site?.file ?? '';
    const big = biggestTag(await tagsOf(page, file));
    test.skip(big === undefined, 'в файле geosite нет тегов');
    const sample = (await entriesOf(page, file, big?.tag ?? '', 100)).entries
      .map(plainDomain)
      .find((d) => d !== '');
    test.skip(sample === undefined, 'в первых записях нет простого домена');
    const domain = sample ?? '';
    const draftBefore = await draftChanges(page);

    // настоящий поиск по dat роутера; тот же запрос к API даёт ожидаемый первый результат
    const api1 = await api(
      page,
      'GET',
      `/api/configlayer/geodata/lookup?${new URLSearchParams({ q: domain }).toString()}`
    );
    expect(api1.status, 'GET /api/configlayer/geodata/lookup').toBe(200);
    const matches = (api1.data?.matches ?? []) as { file: string; tag: string }[];
    expect(
      matches.some((m) => m.file === file),
      'домен найден в файле, из которого он взят'
    ).toBe(true);

    const card = page.getByTestId('geo-lookup');
    await expect(card.getByTestId('geo-lookup-go')).toBeDisabled();
    await card.getByTestId('geo-lookup-input').fill(domain);
    await card.getByTestId('geo-lookup-go').click();
    const results = card.getByTestId('geo-lookup-result');
    await expect(results.first()).toBeVisible({ timeout: T.page });
    await expect(results.first()).toContainText(`${matches[0].file} · ${matches[0].tag}`);

    // «Создать правило с этим списком» открывает диалог правила со списком «файл · тег»
    await results.first().getByTestId('geo-lookup-make-rule').click();
    const ruleModal = page.getByTestId('rule-modal');
    await expect(ruleModal).toBeVisible({ timeout: T.action });
    await expect(ruleModal.getByTestId('rule-cond-lists-0')).toContainText(
      `${matches[0].file} · ${matches[0].tag}`,
      { timeout: T.action }
    );
    await ruleModal.getByTestId('rule-cancel').click();
    await expect(ruleModal).toHaveCount(0, { timeout: T.action });
    expect(await draftChanges(page), 'черновик не изменился').toBe(draftBefore);

    // запрос без совпадений: пустое состояние, прежние результаты убраны
    await card.getByTestId('geo-lookup-input').fill('no-such-name-zzzz.xcp-no-such-zone');
    await card.getByTestId('geo-lookup-go').click();
    await expect(card.getByTestId('geo-lookup-empty')).toBeVisible({ timeout: T.page });
    await expect(results).toHaveCount(0);

    await guard.assertClean();
  }
);

test(
  'lists: файлы Mihomo',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'отображение файлов провайдеров правил Mihomo не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await openConfig(page, '#/config/lists');
    await tabReady(page, 'lists-tab');

    const view = await api(page, 'GET', '/api/configlayer/geodata');
    expect(view.status, 'GET /api/configlayer/geodata').toBe(200);
    const mihomo = Array.isArray(view.data?.mihomo) ? (view.data?.mihomo as unknown[]) : [];

    // карточка свёрнута; заголовок-кнопка разворачивает её и сообщает состояние
    const card = page.getByTestId('geo-mihomo-files');
    const toggle = card.getByTestId('geo-mihomo-toggle');
    await expect(toggle).toHaveAttribute('aria-expanded', 'false');
    await expect(card.getByTestId('geo-mihomo-body')).toHaveCount(0);
    await toggle.click();
    await expect(toggle).toHaveAttribute('aria-expanded', 'true');
    await expect(card.getByTestId('geo-mihomo-body')).toBeVisible({ timeout: T.action });

    if (mihomo.length === 0) {
      await expect(card.getByTestId('geo-mihomo-empty')).toBeVisible();
    } else {
      await expect(card.getByTestId('geo-mihomo-file')).toHaveCount(mihomo.length);
      // карточка только для чтения: действий в строках нет
      await expect(card.getByTestId('geo-mihomo-file').locator('button, a')).toHaveCount(0);
    }

    await toggle.click();
    await expect(toggle).toHaveAttribute('aria-expanded', 'false');

    await guard.assertClean();
  }
);

for (const theme of ['dark', 'light'] as const) {
  test(
    `lists axe: ${theme}`,
    {
      tag: ONE_CORE_TAG,
      annotation: {
        type: ONE_CORE_ANNOTATION,
        description:
          'проверка axe вкладки и инспектора списков не зависит от активного ядра; covered-by: routing: взятие и отпускание'
      }
    },
    async ({ page }) => {
      const guard = attachConsoleGuard(page);
      // Переключатель карточки файлов Mihomo под курсором: акцент на подсветке, контраст 4.39
      if (theme === 'light') knownFailure('*', 'secondary-button-hover-text-contrast');
      await page.addInitScript((th) => localStorage.setItem('theme', th), theme);
      await page.setViewportSize({ width: 1280, height: 900 });
      await openConfig(page, '#/config/lists');
      await tabReady(page, 'lists-tab');
      expect(
        await page.evaluate(() => document.documentElement.getAttribute('data-theme')),
        'применённая тема'
      ).toBe(theme);

      // карточка Mihomo развёрнута один раз на тему, чтобы axe видел и её строки на всех ширинах
      const toggle = page.getByTestId('geo-mihomo-toggle');
      await toggle.scrollIntoViewIfNeeded();
      await toggle.click();
      await expect(page.getByTestId('geo-mihomo-body')).toBeVisible({ timeout: T.action });

      const problems: string[] = [];
      // 1280 идёт первым без смены viewport, чтобы курсор оставался на toggle (проверка :hover контраста)
      for (const width of [1280, 768, 390]) {
        if (width !== 1280) {
          await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
        }
        const scroll = await page.evaluate(() => {
          const root = document.documentElement;
          return root.scrollWidth - root.clientWidth;
        });
        if (scroll > 0)
          problems.push(`вкладка ${width}px: горизонтальная прокрутка страницы, ${scroll}px`);
        for (const v of await axeSevere(page, '[data-testid="lists-tab"]')) {
          problems.push(`вкладка ${width}px: axe ${v}`);
        }
      }

      // инспектор первого файла на диске: теги и записи первого тега на всех трёх ширинах
      const sources = await presentSources(page);
      if (sources.length > 0) {
        await page.setViewportSize({ width: 1280, height: 900 });
        await page.getByTestId(`geo-source-open-${sources[0].file}`).click();
        const inspector = page.getByTestId('geo-inspector');
        await expect(inspector.getByTestId('geo-tag-list')).toBeVisible({ timeout: T.page });
        for (const width of [390, 768, 1280]) {
          await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
          for (const v of await axeSevere(page, '[data-testid="geo-inspector"]')) {
            problems.push(`инспектор, теги ${width}px: axe ${v}`);
          }
        }
        await inspector.getByTestId('geo-open-entries').first().click();
        await expect(inspector.getByTestId('geo-entry-search')).toBeVisible({ timeout: T.action });
        await expect(inspector.getByTestId('geo-entry').first()).toBeVisible({ timeout: T.page });
        for (const width of [390, 768, 1280]) {
          await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
          for (const v of await axeSevere(page, '[data-testid="geo-inspector"]')) {
            problems.push(`инспектор, записи ${width}px: axe ${v}`);
          }
        }
      }
      expect(problems, problems.join('\n')).toEqual([]);

      await guard.assertClean();
    }
  );
}
