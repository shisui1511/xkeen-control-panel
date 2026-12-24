// e2e-pages: config/nodes config/groups config/rules config/lists config/cores config/files config/setup proxies logs connections
// e2e-kind: read
// router-area: ui-shell
import { test, expect, type Page } from '@playwright/test';
import { attachConsoleGuard } from './lib/console';
import { T } from './lib/env';
import { FULL_TAG, ONE_CORE_ANNOTATION, ONE_CORE_TAG, TIER_FULL_ANNOTATION } from './lib/known';

// Визуальная проверка вкладок раздела «Конфигурация» (CFG-05, D-20) и страницы мастера
// первого запуска #/config/setup (149 D-28, фаза 149.1).
// Read-спек обходит шесть вкладок: узлы, группы, правила, списки, ядра, файлы — и мастер.
// У мастера нет полосы вкладок: ждётся корень config-setup, пункт 4 пропускается. Перед
// проверками мастера шаг 7 приводится к устойчивому виду (D-09: страница сама проверяет IP при
// открытии, если шаги 5 и 6 выполнены): итог проверки или «заперт» — по ответу сервера. Затем
// каждый шаг раскрывается по очереди (нажатие заголовка — не изменяющее действие), и пункты 2
// и 3 повторяются; сообщение провала называет номер шага. Внешние запросы автопроверки IP идут
// под сборщиком консоли, как у бейджа IP на «Прокси» (pages.spec.ts).
// Страница «Прокси» (фаза 150) — отдельный срез, как мастер: корень proxies-layer-page,
// без полосы вкладок; первая карточка группы раскрывается нажатием на имя в шапке (не изменяющее
// действие), и пункты 2 и 3 повторяются на раскрытой карточке.
// Проверяет:
// 1. Консоль и сеть: нет console.error, pageerror, ответов 5xx или оборванных запросов.
// 2. Горизонтальная прокрутка страницы: document.scrollingElement.scrollWidth <= innerWidth.
// 3. Отсутствие обрезанных подписей без многоточия у кнопок, вкладок, бейджей, заголовков.
//    Подписью считается собственный видимый текст элемента: элемент отмечается, только если
//    прямоугольник его текстового узла выходит за правый край клиентской области (G149-03).
//    Сужение сознательное: нетекстовое переполнение внутри элемента эта проверка больше
//    не ловит. Это сенсорная зона переключателя (global.css .toggle-switch::after, 44×44
//    при ширине 34 px), иконки и абсолютно позиционированные декоративные слои. Содержимое,
//    вылезающее за окно, по-прежнему ловит проверка горизонтальной прокрутки (пункт 2).
// 4. На экранах <= 768 px полоса config-tabs не шире окна (горизонтальный скролл полосы).
//
// В сообщения провалов попадают только testId и классы элементов (CFG-05 privacy).

const TABS = ['nodes', 'groups', 'rules', 'lists', 'cores', 'files'] as const;

// Страница мастера — не вкладка раздела: свой корень и без полосы вкладок
const SETUP = 'setup';

// Страница «Прокси»: не вкладка раздела, свой адрес и корень
const PROXIES = 'proxies';

type TabName = (typeof TABS)[number] | typeof SETUP | typeof PROXIES;

// Итог проверки IP шага 7 мастера (IpCheckResult data-state)
const IP_RESULT = /^(proxied|direct_ok|direct_warn|failed)$/;

const VIEWPORTS: Record<number, { width: number; height: number }> = {
  390: { width: 390, height: 844 },
  768: { width: 768, height: 1024 },
  1280: { width: 1280, height: 800 }
};

/**
 * Шаг 7 мастера в устойчивом виде (D-09): шаги 5 и 6 выполнены по ответу сервера — страница
 * сама проверяет IP при открытии, ждём итог; иначе шаг заперт. Только чтение состояния.
 */
async function settleIpStep(page: Page): Promise<void> {
  const res = await page.request.get('/api/configlayer/wizard');
  expect(res.ok(), 'GET /api/configlayer/wizard').toBe(true);
  const body = (await res.json()) as { data?: { steps?: { id: string; done: boolean }[] } };
  const steps = body.data?.steps ?? [];
  const done = (id: string) => steps.find((s) => s.id === id)?.done === true;
  const box = page.getByTestId('setup-ip-result');
  if (done('apply') && done('start')) {
    await expect(box, 'setup-ip-result: итог автопроверки').toHaveAttribute(
      'data-state',
      IP_RESULT,
      {
        timeout: 20_000
      }
    );
  } else {
    await expect(box, 'setup-ip-result: шаг 7 заперт').toHaveAttribute('data-state', 'locked', {
      timeout: T.action
    });
  }
}

async function waitForTabReady(page: Page, tab: TabName): Promise<void> {
  if (tab === PROXIES) {
    await expect(page.getByTestId('proxies-layer-page')).toBeVisible({ timeout: T.page });
    // вид загружен: скелетонов страницы нет
    await expect(page.locator('[data-testid="proxies-layer-page"] [aria-busy="true"]')).toHaveCount(
      0,
      { timeout: T.page }
    );
  } else if (tab === SETUP) {
    await expect(page.getByTestId('config-setup')).toBeVisible({ timeout: T.page });
    await expect(page.getByTestId('setup-steps')).toBeVisible({ timeout: T.page });
  } else {
    await expect(page.getByTestId('config-tabs')).toBeVisible({ timeout: T.page });
    await expect(page.getByTestId(`${tab}-tab`)).toBeVisible({ timeout: T.page });
  }
  await page.waitForLoadState('networkidle', { timeout: T.network }).catch(() => {});
  if (tab === SETUP) await settleIpStep(page);
  await page.waitForTimeout(300);
}

async function collectExpandedTabProblems(
  page: Page,
  tab: TabName,
  problems: string[]
): Promise<void> {
  // Мастер: каждый шаг раскрывается по очереди, пункты 2 и 3 повторяются на раскрытом шаге
  if (tab === SETUP) {
    for (let n = 1; n <= 7; n++) {
      const toggle = page.getByTestId(`setup-step-${n}-toggle`);
      if ((await toggle.getAttribute('aria-expanded')) !== 'true') await toggle.click();
      await expect(page.getByTestId(`setup-step-${n}-body`)).toBeVisible({ timeout: T.action });
      await page.waitForTimeout(300);
      for (const p of await layoutProblems(page)) problems.push(`шаг ${n}: ${p}`);
    }
    return;
  }

  // «Прокси»: первая карточка группы раскрывается, пункты 2 и 3 повторяются на раскрытой
  if (tab === PROXIES) {
    const card = page.locator('[data-testid^="proxy-group-"].pc-card').first();
    if ((await card.count()) === 0) return;
    const head = card.locator('.pc-toggle').first();
    if ((await head.getAttribute('aria-expanded')) !== 'true') {
      await card.locator('.pc-name').first().click();
    }
    await expect(head).toHaveAttribute('aria-expanded', 'true', { timeout: T.action });
    await page.waitForTimeout(300);
    for (const p of await layoutProblems(page)) problems.push(`раскрытая карточка группы: ${p}`);
  }
}

async function checkTab(
  page: Page,
  tab: TabName,
  theme: 'light' | 'dark',
  width: 390 | 768 | 1280
): Promise<void> {
  const guard = attachConsoleGuard(page);
  await page.setViewportSize(VIEWPORTS[width]);

  await page
    .addInitScript((th) => {
      localStorage.setItem('theme', th);
    }, theme)
    .catch(() => {});

  await page.goto(tab === PROXIES ? '/#/proxies' : `/#/config/${tab}`);

  await page.evaluate((th) => {
    localStorage.setItem('theme', th);
    document.documentElement.setAttribute('data-theme', th);
    document.documentElement.setAttribute('data-scheme', th === 'light' ? 'light' : 'dark');
  }, theme);

  await waitForTabReady(page, tab);
  const problems = await layoutProblems(page);
  await collectExpandedTabProblems(page, tab, problems);

  // 4. Полоса вкладок на узком экране не шире окна (у мастера и «Прокси» полосы нет)
  if (width <= 768 && tab !== SETUP && tab !== PROXIES) {
    const tabsWidth = await page.evaluate(() => {
      const tabs = document.querySelector('[data-testid="config-tabs"]');
      if (!tabs) return null;
      return {
        width: tabs.getBoundingClientRect().width,
        inner: window.innerWidth
      };
    });
    if (tabsWidth && tabsWidth.width > tabsWidth.inner + 1) {
      problems.push(`config-tabs: ширина ${tabsWidth.width} шире окна ${tabsWidth.inner}`);
    }
  }

  await guard.assertClean().catch((e: Error) => problems.push(e.message));

  if (problems.length > 0) {
    throw new Error(`[tab:${tab} theme:${theme} vp:${width}]\n` + problems.join('\n'));
  }
}

/** Пункты 2 и 3: горизонтальная прокрутка страницы и обрезанные подписи без многоточия. */
async function layoutProblems(page: Page): Promise<string[]> {
  const problems: string[] = [];

  // 1. Горизонтальная прокрутка страницы
  const wide = await page.evaluate(() => {
    const el = document.scrollingElement ?? document.documentElement;
    return {
      scroll: el.scrollWidth,
      inner: window.innerWidth
    };
  });
  if (wide.scroll > wide.inner + 1) {
    problems.push(`прокрутка: scrollWidth ${wide.scroll} шире окна ${wide.inner}`);
  }

  // 2. Обрезанные подписи без ellipsis. Подпись — текст элемента: переключатель без
  // текста шире своей клиентской области только из-за сенсорной зоны
  // global.css .toggle-switch::after и в провал не попадает (G149-03).
  const truncated = await page.evaluate(() => {
    // Текстовый прямоугольник элемента выходит за правый край его клиентской области.
    function textOverflows(el: HTMLElement): boolean {
      const edge = el.getBoundingClientRect().left + el.clientLeft + el.clientWidth;
      const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
      for (let node = walker.nextNode(); node; node = walker.nextNode()) {
        if (!node.textContent || node.textContent.trim() === '') continue;
        const range = document.createRange();
        range.selectNodeContents(node);
        for (const rect of Array.from(range.getClientRects())) {
          if (rect.width > 0 && rect.right > edge + 1) return true;
        }
      }
      return false;
    }

    const selector =
      '.tab-btn, .btn, .badge, h1, h2, h3, label, .status-line, [data-testid$="-badge"]';
    const elements = Array.from(document.querySelectorAll(selector));
    const bad: string[] = [];
    for (const el of elements) {
      if (!(el instanceof HTMLElement)) continue;
      if (el.offsetWidth === 0 || el.offsetHeight === 0) continue;
      if (el.scrollWidth > el.clientWidth + 1) {
        const style = window.getComputedStyle(el);
        if (style.textOverflow !== 'ellipsis' && textOverflows(el)) {
          const testId = el.getAttribute('data-testid') || '';
          const cls = el.className ? String(el.className).trim() : '';
          const tag = el.tagName.toLowerCase();
          bad.push(
            `${tag}${testId ? `[data-testid="${testId}"]` : ''}${cls ? `.${cls.split(/\s+/).join('.')}` : ''} (scrollWidth=${el.scrollWidth}, clientWidth=${el.clientWidth})`
          );
        }
      }
    }
    return bad;
  });
  if (truncated.length > 0) {
    problems.push(
      `обрезанный текст без ellipsis (${truncated.length}):\n- ${truncated.join('\n- ')}`
    );
  }
  return problems;
}

// ── Ярус gate: два среза (390 светлая и 1280 тёмная) ──
for (const tab of TABS) {
  test(
    `config-visual tab:${tab} slices:gate`,
    {
      tag: ONE_CORE_TAG,
      annotation: {
        type: ONE_CORE_ANNOTATION,
        description:
          'визуальный срез gate вкладок конфигурации не зависит от активного ядра; covered-by: editor-mobile sheet-close vp:390'
      }
    },
    async ({ page }) => {
      await checkTab(page, tab, 'light', 390);
      await checkTab(page, tab, 'dark', 1280);
    }
  );
}

// ── Ярус full: полная матрица (390/768/1280 × две темы, кроме срезов gate, D-20) ──
for (const tab of TABS) {
  test(
    `config-visual tab:${tab} matrix:full`,
    {
      tag: [FULL_TAG, ONE_CORE_TAG],
      annotation: [
        {
          type: TIER_FULL_ANNOTATION,
          description: 'визуальная матрица: 390/768/1280 × две темы, кроме срезов gate (D-20)'
        },
        {
          type: ONE_CORE_ANNOTATION,
          description:
            'полная визуальная матрица вкладок конфигурации не зависит от активного ядра; covered-by: editor-mobile sheet-close vp:390'
        }
      ]
    },
    async ({ page }) => {
      await checkTab(page, tab, 'dark', 390);
      await checkTab(page, tab, 'light', 768);
      await checkTab(page, tab, 'dark', 768);
      await checkTab(page, tab, 'light', 1280);
    }
  );
}

// ── Страница мастера #/config/setup (149 D-28): те же срезы gate и матрица full ──
test(
  'config-visual tab:setup slices:gate',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'визуальный срез gate мастера настройки не зависит от активного ядра; covered-by: editor-mobile sheet-close vp:390'
    }
  },
  async ({ page }) => {
    await checkTab(page, SETUP, 'light', 390);
    await checkTab(page, SETUP, 'dark', 1280);
  }
);

test(
  'config-visual tab:setup matrix:full',
  {
    tag: [FULL_TAG, ONE_CORE_TAG],
    annotation: [
      {
        type: TIER_FULL_ANNOTATION,
        description: 'визуальная матрица: 390/768/1280 × две темы, кроме срезов gate (149.1 D-28)'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'полная визуальная матрица мастера настройки не зависит от активного ядра; covered-by: editor-mobile sheet-close vp:390'
      }
    ]
  },
  async ({ page }) => {
    await checkTab(page, SETUP, 'dark', 390);
    await checkTab(page, SETUP, 'light', 768);
    await checkTab(page, SETUP, 'dark', 768);
    await checkTab(page, SETUP, 'light', 1280);
  }
);

// ── Страница «Прокси» (фаза 150): те же срезы gate и матрица full ──
test('config-visual tab:proxies slices:gate', async ({ page }) => {
  await checkTab(page, PROXIES, 'light', 390);
  await checkTab(page, PROXIES, 'dark', 1280);
});

test(
  'config-visual tab:proxies matrix:full',
  {
    tag: FULL_TAG,
    annotation: {
      type: TIER_FULL_ANNOTATION,
      description: 'визуальная матрица: 390/768/1280 × две темы, кроме срезов gate (150 UI-SPEC)'
    }
  },
  async ({ page }) => {
    await checkTab(page, PROXIES, 'dark', 390);
    await checkTab(page, PROXIES, 'light', 768);
    await checkTab(page, PROXIES, 'dark', 768);
    await checkTab(page, PROXIES, 'light', 1280);
  }
);

async function verifyClientIpPopoverClamped(page: Page): Promise<void> {
  const trigger = page.locator('.client-ip-pill .pill-main').first();
  if ((await trigger.count()) === 0) return;
  for (const vp of [
    { width: 480, height: 800 },
    { width: 768, height: 1024 }
  ]) {
    await page.setViewportSize(vp);
    await expect(trigger).toBeVisible({ timeout: T.action });
    await trigger.click();
    const popover = page.locator('.client-ip-popover').first();
    await expect(popover, `ClientExitIpBadge поповер на ${vp.width}px`).toBeVisible({
      timeout: T.action
    });
    const bounds = await popover.evaluate((el) => {
      const r = el.getBoundingClientRect();
      return {
        left: r.left,
        right: r.right,
        clientWidth: document.documentElement.clientWidth
      };
    });
    expect(
      bounds.left,
      `ClientExitIpBadge поповер на ${vp.width}px: left >= 8`
    ).toBeGreaterThanOrEqual(8);
    expect(
      bounds.right,
      `ClientExitIpBadge поповер на ${vp.width}px: right <= clientWidth - 8`
    ).toBeLessThanOrEqual(bounds.clientWidth - 8);
    await page.keyboard.press('Escape');
    await expect(popover).toHaveCount(0, { timeout: T.action });
  }
}

async function verifyFilesAndSetupAt1080p(page: Page): Promise<void> {
  // 1. 1920×1080 на #/config/files: скрытый DraftBar при чистом состоянии (CFG2-01),
  // вписывание EditorStatusBar, квадратная кнопка .btn-new-file в FileTree с непустым aria-label
  await page.setViewportSize({ width: 1920, height: 1080 });
  await page.goto('/#/config/files', { timeout: T.page });
  await expect(page.getByTestId('files-tab')).toBeVisible({ timeout: T.page });
  await expect(
    page.getByTestId('config-draftbar'),
    'чистый DraftBar скрыт на #/config/files (0px sticky-высоты)'
  ).toHaveCount(0);

  const firstFile = page.locator('.file-tree-pane .file-row').first();
  await expect(firstFile, 'первый файл в FileTree виден').toBeVisible({ timeout: T.page });
  await firstFile.click();
  await expect(page.locator('.editor-loading-overlay')).toHaveCount(0, { timeout: T.page });
  await expect(page.locator('.cm-content').first()).toBeVisible({ timeout: T.page });

  const statusBar = page.locator('.editor-statusbar').first();
  await expect(statusBar, 'EditorStatusBar виден после открытия файла').toBeVisible({
    timeout: T.page
  });
  const sbBox = await statusBar.boundingBox();
  expect(sbBox, 'EditorStatusBar boundingBox').not.toBeNull();
  expect(
    sbBox!.y + sbBox!.height,
    'EditorStatusBar целиком помещается в высоту 1080p'
  ).toBeLessThanOrEqual(1080);

  const newFileBtn = page.locator('.btn-new-file:visible').first();
  await expect(newFileBtn, 'FileTree .btn-new-file видна').toBeVisible({ timeout: T.action });
  const nfBox = await newFileBtn.boundingBox();
  expect(nfBox, 'FileTree .btn-new-file boundingBox').not.toBeNull();
  expect(
    Math.abs(nfBox!.width - nfBox!.height),
    `FileTree .btn-new-file квадратная (${nfBox!.width}×${nfBox!.height})`
  ).toBeLessThanOrEqual(2);
  const nfAria = (await newFileBtn.getAttribute('aria-label'))?.trim() ?? '';
  expect(nfAria, 'FileTree .btn-new-file имеет непустой aria-label').not.toBe('');

  // 1б. 1920×1080 на #/config/setup: SetupWizard ограничен max-width: 720px и отцентрирован
  await page.goto('/#/config/setup', { timeout: T.page });
  const setupPage = page.getByTestId('config-setup');
  await expect(setupPage, 'страница мастера #/config/setup видна').toBeVisible({ timeout: T.page });
  const setupMetrics = await setupPage.evaluate((el) => {
    const style = getComputedStyle(el);
    const rect = el.getBoundingClientRect();
    const parent = el.parentElement;
    const parentRect = parent ? parent.getBoundingClientRect() : null;
    const parentStyle = parent ? getComputedStyle(parent) : null;
    const padLeft = parentStyle ? parseFloat(parentStyle.paddingLeft) || 0 : 0;
    const padRight = parentStyle ? parseFloat(parentStyle.paddingRight) || 0 : 0;
    const contentLeft = parentRect ? parentRect.left + padLeft : 0;
    const contentRight = parentRect ? parentRect.right - padRight : window.innerWidth;
    return {
      maxWidth: style.maxWidth,
      width: rect.width,
      leftGap: rect.left - contentLeft,
      rightGap: contentRight - rect.right
    };
  });
  expect(setupMetrics.maxWidth, 'SetupWizard max-width на десктопе').toBe('720px');
  expect(setupMetrics.width, 'SetupWizard ширина <= 720px').toBeLessThanOrEqual(721);
  expect(
    Math.abs(setupMetrics.leftGap - setupMetrics.rightGap),
    'SetupWizard отцентрирован по горизонтали'
  ).toBeLessThanOrEqual(2);
  await settleIpStep(page);
}

test(
  'config-visual ds3-geometry-and-mobile-393',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'скрытый чистый DraftBar, центрирование SetupWizard, вписывание EditorStatusBar в 1080p, кнопка FileTree и 393px тулбары не зависят от активного ядра; covered-by: editor-mobile sheet-close vp:390'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    try {
      await verifyFilesAndSetupAt1080p(page);

      // 2. 393px: отсутствие горизонтального вылета в #/logs и #/connections
      await page.setViewportSize({ width: 393, height: 852 });
      for (const route of ['logs', 'connections'] as const) {
        await page.goto(`/#/${route}`, { timeout: T.page });
        await expect(page.locator('.main-content .page-header h1').first()).toBeVisible({
          timeout: T.page
        });
        const overflow = await page.evaluate(() => {
          const inner = window.innerWidth;
          const scroll = document.documentElement.scrollWidth;
          const toolbarOut: string[] = [];
          for (const el of document.querySelectorAll<HTMLElement>(
            '.toolbar-row *, .logs-toolbar *, .conn-toolbar *'
          )) {
            const r = el.getBoundingClientRect();
            if (r.width <= 0 || r.height <= 0) continue;
            if (r.right > inner + 1) {
              toolbarOut.push(
                `${el.tagName}.${el.className}: right=${Math.round(r.right)} > ${inner}`
              );
            }
          }
          return { scroll, inner, toolbarOut };
        });
        expect(overflow.scroll, `${route} на 393px: scrollWidth <= innerWidth`).toBeLessThanOrEqual(
          overflow.inner + 1
        );
        expect(overflow.toolbarOut, `${route} на 393px: элементы тулбара без вылета`).toEqual([]);
      }

      // 3. 393px: в ClientExitIpBadge скрыт .routing-badge (display === 'none')
      await page.goto('/#/proxies', { timeout: T.page });
      await expect(page.getByTestId('proxies-layer-page')).toBeVisible({ timeout: T.page });
      await expect(
        page.locator('[data-testid="proxies-layer-page"] [aria-busy="true"]')
      ).toHaveCount(0, { timeout: T.page });
      await expect(page.locator('.client-ip-pill.is-loading')).toHaveCount(0, {
        timeout: T.page
      });
      await expect(
        page.locator('.pill-label').filter({ hasText: /Определение IP|Detecting IP/ })
      ).toHaveCount(0, { timeout: T.page });
      const routingCheck = await page.evaluate(() => {
        const hasPill = document.querySelector('.client-ip-pill') !== null;
        const hasRoute =
          document.querySelector('.client-ip-pill.is-proxied, .client-ip-pill.is-direct') !== null;
        const displays = Array.from(document.querySelectorAll<HTMLElement>('.routing-badge')).map(
          (el) => getComputedStyle(el).display
        );
        const scanRules = (rules: CSSRuleList, insideActiveMedia: boolean): boolean => {
          for (const rule of Array.from(rules)) {
            if (rule instanceof CSSMediaRule) {
              if (window.matchMedia(rule.conditionText).matches && scanRules(rule.cssRules, true)) {
                return true;
              }
            } else if (
              insideActiveMedia &&
              rule instanceof CSSStyleRule &&
              rule.selectorText.includes('.routing-badge') &&
              rule.style.display === 'none'
            ) {
              return true;
            }
          }
          return false;
        };
        let hasHideMediaRule = false;
        for (const sheet of Array.from(document.styleSheets)) {
          try {
            if (scanRules(sheet.cssRules, false)) {
              hasHideMediaRule = true;
              break;
            }
          } catch {
            // кросс-доменная таблица стилей недоступна для чтения cssRules
          }
        }
        return { hasPill, hasRoute, displays, hasHideMediaRule };
      });
      if (routingCheck.hasRoute) {
        expect(
          routingCheck.displays.length,
          'при определённом маршруте ClientExitIpBadge содержит .routing-badge в DOM'
        ).toBeGreaterThan(0);
      }
      if (routingCheck.hasPill) {
        expect(
          routingCheck.hasHideMediaRule,
          'активное CSS медиа-правило скрытия .routing-badge на 393px'
        ).toBe(true);
      }
      for (const display of routingCheck.displays) {
        expect(display, 'ClientExitIpBadge .routing-badge скрыт на 393px').toBe('none');
      }

      // 4. 480px и 768px: поповер ClientExitIpBadge целиком вписан в ширину окна (PRX2-05)
      await verifyClientIpPopoverClamped(page);

      await guard.assertClean();
    } finally {
      await page.goto('about:blank').catch(() => {});
    }
  }
);
