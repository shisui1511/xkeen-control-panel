// e2e-pages: *
// e2e-kind: read
// router-area: ui-shell
import { test, expect, type Page } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';
import { attachConsoleGuard } from './lib/console';
import { RT, T } from './lib/env';
import { CORE_TAG, ONE_CORE_ANNOTATION, ONE_CORE_TAG } from './lib/known';
import { routes } from './lib/pages';

// Обход всех страниц настоящей панели цели (RT-05): две темы, ширины 1440 и 390 px.
// На каждой странице: она отрисовалась, консоль и сеть чистые (D-14), axe не находит
// нарушений critical/serious (WCAG 2.0/2.1 A/AA), на 390 px нет горизонтальной прокрутки.
//
// Список маршрутов берётся из AppShell.svelte во время прогона (lib/pages.ts): новая
// страница попадает в обход без правки этого файла. Страницы из обхода и проверки из
// axe не исключаются: находка размечается knownFailure с todo (D-12).
//
// Прежние адреса удалённых экранов (таблица D-10) входят в обход как перенаправления: адрес
// ведёт на страницу цели (подраздел «Конфигурации», с фазы 152 — также «Прокси» и «Трафик →
// Лимиты»), страница загружается и проходит те же проверки. Тест называется по странице цели
// записи (`page:<цель> … from:<адрес>`), метки известных находок берутся по ней же, поэтому
// сужение обхода по затронутым страницам его не теряет.
//
// Спек касается всех страниц (e2e-pages: *); выбор по маршрутам — через --grep по
// названию `page:<маршрут> theme:<тема> vp:<ширина>`.

const THEMES = ['light', 'dark'] as const;
const VIEWPORTS = [
  { width: 1440, height: 900 },
  { width: 390, height: 844 }
] as const;

// У каждой страницы есть общий заголовок страницы
const HEADING = '.main-content .page-header h1';

test(
  'page:settings router-class actual device',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'отображение класса роутера в настройках не зависит от активного ядра; covered-by: editor-mobile sheet-close vp:390'
    }
  },
  async ({ page }) => {
    const response = await page.request.get('/api/system/stats');
    expect(response.ok()).toBe(true);
    const { router_profile: profile, router_model: model, platform } = await response.json();
    expect(profile?.class).toMatch(/^(strong|medium|weak|minimal)$/);

    await page.goto('/#/settings?tab=about');
    const row = page.getByTestId('router-class-row');
    await expect(row.getByTestId('router-class-badge')).toHaveAttribute(
      'data-class',
      profile.class
    );
    const detail = row.getByTestId('router-class-detail');
    await expect(detail).toContainText(profile.arch);
    await expect(detail).toContainText(String(profile.cpus));
    await expect(detail).toContainText(String(profile.mem_total_mb));
    await expect(row.getByTestId('router-class-desc')).not.toBeEmpty();
    await expect(page.getByTestId('router-class-model')).toHaveText(model);
    await expect(page.getByTestId('router-class-platform')).toHaveText(platform);

    await page.goto('/#/');
    await expect(page.locator(HEADING)).toBeVisible();
    await expect(page.getByTestId('router-class-row')).toHaveCount(0);
  }
);

test(
  'page:dashboard theme:light sw-clean-and-theme-init',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'чистая инициализация темы и отсутствие service worker не зависят от активного ядра; covered-by: editor-mobile sheet-close vp:390'
    }
  },
  async ({ page }) => {
    let guard = attachConsoleGuard(page);
    const themeInitStatuses: number[] = [];
    const onResponse = (res: { url(): string; status(): number }) => {
      try {
        if (new URL(res.url()).pathname === '/theme-init.js') {
          themeInitStatuses.push(res.status());
        }
      } catch {
        // не-HTTP ответ не относится к /theme-init.js
      }
    };
    page.on('response', onResponse);

    const assertLightTheme = async (stage: string) => {
      const state = await page.evaluate(() => ({
        stored: localStorage.getItem('theme'),
        theme: document.documentElement.getAttribute('data-theme'),
        scheme: document.documentElement.getAttribute('data-scheme'),
        themeColor:
          document.querySelector('meta[name="theme-color"]')?.getAttribute('content') ?? ''
      }));
      expect(state.stored, `${stage}: localStorage.theme`).toBe('light');
      expect(state.theme, `${stage}: data-theme`).toBe('light');
      expect(state.scheme, `${stage}: data-scheme`).toBe('light');
      expect(state.themeColor, `${stage}: meta[name="theme-color"]`).toBe('#22303d');
    };

    try {
      await page.setViewportSize({ width: 1440, height: 900 });
      await page.addInitScript(() => {
        if (window.location.protocol !== 'http:' && window.location.protocol !== 'https:') return;
        if (!sessionStorage.getItem('rt_theme_seeded')) {
          localStorage.setItem('theme', 'light');
          sessionStorage.setItem('rt_theme_seeded', '1');
        }
      });

      await page.goto('/#/dashboard', { timeout: T.page });
      await expect(page.locator(HEADING).first()).toBeVisible({ timeout: T.page });
      await page.evaluate(() => document.fonts.ready);
      await assertLightTheme('до перезагрузки');
      // Контракт ConsoleGuard: assertClean до навигации открепляет сборщики; about:blank
      // закрывает открытый SSE /api/configlayer/events до подключения второго ConsoleGuard.
      await guard.assertClean();
      await page.goto('about:blank');

      guard = attachConsoleGuard(page);
      await page.goto('/#/dashboard', { timeout: T.page });
      await expect(page.locator(HEADING).first()).toBeVisible({ timeout: T.page });
      await page.evaluate(() => document.fonts.ready);
      await assertLightTheme('после перезагрузки');

      // SHELL-01 / SHELL-02: PWA-метатег, семантический <main> + skip-link и плоская ИА Sidebar
      await expect(
        page.locator('meta[name="mobile-web-app-capable"][content="yes"]'),
        'meta[name="mobile-web-app-capable"] присутствует в <head>'
      ).toHaveCount(1);
      await expect(page.locator('main#main-content')).toBeVisible();
      const skipLink = page.locator('.skip-link[href="#main-content"]');
      await expect(skipLink).toBeAttached();
      await skipLink.focus();
      await page.keyboard.press('Enter');
      await expect(page.locator('main#main-content')).toBeFocused();
      expect(await page.evaluate(() => window.location.hash)).toBe('#/dashboard');
      await expect(page.getByTestId('nav-skeleton')).toHaveCount(0, { timeout: T.action });
      const sidebarStructure = await page.evaluate(() => {
        const nav = document.querySelector('.sidebar-nav');
        if (!nav) return null;
        const directHrefs = Array.from(nav.querySelectorAll(':scope > a.nav-item')).map(
          (el) => el.getAttribute('href') ?? ''
        );
        const groups = Array.from(nav.querySelectorAll('details.nav-group'));
        const groupItemCounts = groups.map((g) => g.querySelectorAll('a.nav-item').length);
        const rulesInFirstGroup = Boolean(groups[0]?.querySelector('a.nav-item[href="#/rules"]'));
        const warnOnProxies = Boolean(
          nav.querySelector('a.nav-item[href="#/proxies"] .nav-badge-warn')
        );
        const warnOnRules = Boolean(
          nav.querySelector('a.nav-item[href="#/rules"] .nav-badge-warn')
        );
        return {
          directHrefs,
          groupCount: groups.length,
          groupItemCounts,
          rulesInFirstGroup,
          warnOnProxies,
          warnOnRules
        };
      });
      expect(sidebarStructure, 'структура Sidebar').not.toBeNull();
      expect(sidebarStructure!.directHrefs, '3 плоских верхних раздела Sidebar').toEqual([
        '#/dashboard',
        '#/proxies',
        '#/config'
      ]);
      expect(sidebarStructure!.groupCount, 'ровно 2 группы details.nav-group').toBe(2);
      expect(
        sidebarStructure!.groupItemCounts.every((c) => c >= 2),
        `0 однопунктовых групп в Sidebar (получено: ${sidebarStructure!.groupItemCounts.join(', ')})`
      ).toBe(true);
      expect(
        sidebarStructure!.rulesInFirstGroup,
        'ссылка #/rules находится внутри первой группы (Наблюдение)'
      ).toBe(true);
      expect(sidebarStructure!.warnOnProxies, 'на #/proxies нет .nav-badge-warn').toBe(false);
      expect(sidebarStructure!.warnOnRules, 'на #/rules нет .nav-badge-warn').toBe(false);

      expect(
        themeInitStatuses.filter((status) => status === 200).length,
        '/theme-init.js загружен с HTTP 200 при входе и после перезагрузки'
      ).toBeGreaterThanOrEqual(2);
      expect(
        themeInitStatuses.filter((status) => status !== 200),
        '/theme-init.js без ошибочных статусов'
      ).toEqual([]);

      await expect
        .poll(
          () =>
            page.evaluate(async () =>
              'serviceWorker' in navigator
                ? (await navigator.serviceWorker.getRegistrations()).length
                : 0
            ),
          { message: 'регистрации Service Worker отсутствуют (G8)', timeout: T.action }
        )
        .toBe(0);
      await expect
        .poll(
          () =>
            page.evaluate(async () =>
              typeof caches !== 'undefined'
                ? (await caches.keys()).filter((k) => k.startsWith('xcp-v'))
                : []
            ),
          { message: 'устаревшие кэши xcp-v* отсутствуют (G8)', timeout: T.action }
        )
        .toEqual([]);
      await guard.assertClean();
    } finally {
      guard.detach();
      page.off('response', onResponse);
    }
  }
);

// Вкладка раздела «Конфигурация» загружена: адрес цели, вкладка видна, скелетона нет
function configTabReady(hash: string, testId: string): (page: Page) => Promise<void> {
  return async (page) => {
    await expect
      .poll(() => page.evaluate(() => window.location.hash), { timeout: T.page })
      .toBe(hash);
    const tab = page.getByTestId(testId);
    await expect(tab).toBeVisible({ timeout: T.page });
    await expect(tab.locator('.skeleton')).toHaveCount(0, { timeout: T.page });
  };
}

interface LegacyAddress {
  /** Прежний маршрут без «#/». */
  from: string;
  /** Страница цели: по ней метки известных находок, визит и название теста. */
  route: string;
  /** Адрес подраздела, куда панель ведёт прежний адрес. */
  target: string;
  ready: (page: Page) => Promise<void>;
}

// Прежние адреса удалённых экранов: генератор Mihomo — вкладка секций ядер «Xray │ Mihomo»,
// менеджер DAT — вкладка «Списки» (цель — страница config). Фаза 152 добавила Smart Proxy —
// «Прокси» (цель proxies) и квоты — вкладку «Лимиты» на «Трафике» (цель traffic).
const LEGACY: readonly LegacyAddress[] = [
  {
    from: 'mihomo-gen',
    route: 'config',
    target: '#/config/cores',
    ready: configTabReady('#/config/cores', 'cores-tab')
  },
  {
    from: 'dat',
    route: 'config',
    target: '#/config/lists',
    ready: configTabReady('#/config/lists', 'lists-tab')
  },
  {
    from: 'smartproxy',
    route: 'proxies',
    target: '#/proxies',
    ready: proxiesReady
  },
  {
    from: 'trafficquotas',
    route: 'traffic',
    target: '#/traffic?tab=limits',
    ready: limitsTabReady
  }
];

// Прокси: группы Mihomo и значок внешнего IP клиента. Нарушения контраста живут в счётчиках
// разделов групп и в значке маршрута IP, которых нет, пока виден скелетон или идёт проверка IP.
async function proxiesReady(page: Page): Promise<void> {
  const fail = (what: string, ms: number) =>
    new Error(`страница proxies не загрузила данные за ${Math.round(ms / 1000)} с: ${what}`);
  const workspace = page.locator('.main-content');

  // группы загружены либо показано пустое состояние (Mihomo не запущен): скелетона нет
  await expect(workspace.locator('.skeleton-card'))
    .toHaveCount(0, { timeout: T.page })
    .catch(() => {
      throw fail('группы прокси не загрузились', T.page);
    });

  // проверка внешнего IP клиента закончилась (показан адрес или кнопка повторной проверки)
  await expect(workspace.locator('.pill-label').filter({ hasText: /Определение IP|Detecting IP/ }))
    .toHaveCount(0, { timeout: T.page })
    .catch(() => {
      throw fail('проверка внешнего IP не закончилась', T.page);
    });
}

// «Трафик → Лимиты»: вкладка «Лимиты» активна, список лимитов загружен (скелетона нет)
async function limitsTabReady(page: Page): Promise<void> {
  await expect(page.getByTestId('traffic-tab-limits')).toHaveAttribute('aria-selected', 'true', {
    timeout: T.page
  });
  const tab = page.getByTestId('traffic-limits');
  await expect(tab).toBeVisible({ timeout: T.page });
  await expect(tab.locator('[aria-busy="true"]')).toHaveCount(0, { timeout: T.page });
}

// Подключения: индикатор в шапке зелёный («Онлайн») только после соединения сокета Mihomo.
// Нарушение контраста живёт именно в этом зелёном индикаторе, поэтому проверка до соединения
// даёт плавающий вердикт (то KNOWN, то XPASS). Если Clash API ядра выключен (api_reachable
// false в /api/capabilities), индикатор законно остаётся «нет связи» и ждать нечего.
async function connectionsReady(page: Page): Promise<void> {
  if (RT.core !== 'mihomo') return;
  const reachable = await page.evaluate(async () => {
    const res = await fetch('/api/capabilities', { credentials: 'same-origin' });
    const body = (await res.json()) as {
      data?: { mihomo?: { api_reachable?: boolean } };
      mihomo?: { api_reachable?: boolean };
    };
    return Boolean((body.data ?? body).mihomo?.api_reachable);
  });
  if (!reachable) return;
  await expect(page.locator('.main-content .status-indicator.connected').first())
    .toBeVisible({ timeout: T.page })
    .catch(() => {
      throw new Error(
        `страница connections не загрузила данные за ${Math.round(T.page / 1000)} с: сокет подключений не соединился`
      );
    });
}

// Подсказка «У профиля нет доступа к API» (D-13) на «Прокси» и «Подключениях» видна ровно
// тогда, когда сервер сообщает no_socket: профиль панели, остановленное ядро и Xray её не дают.
// Признак читается из /api/capabilities после загрузки страницы. Плашку на вкладке «Лимиты»
// «Трафика» проверяет сценарий proxies-runtime no-socket.
const NO_SOCKET_ROUTES = new Set(['proxies', 'connections']);

async function serverNoSocket(page: Page): Promise<boolean> {
  return page.evaluate(async () => {
    const res = await fetch('/api/capabilities', { credentials: 'same-origin' });
    const body = (await res.json()) as {
      data?: { mihomo?: { no_socket?: boolean } };
      mihomo?: { no_socket?: boolean };
    };
    return (body.data ?? body).mihomo?.no_socket === true;
  });
}

// Ожидание данных страницы перед axe: маршрут -> функция готовности
const READY: Record<string, (page: Page) => Promise<void>> = {
  connections: connectionsReady,
  proxies: proxiesReady
};

// Маршруты, чей тест читает ядро: connectionsReady ждёт сокет Mihomo только на Mihomo
const CORE_ROUTES = new Set(['connections']);

interface Visit {
  /** Страница панели: по ней метки известных находок и подсказка no_socket. */
  route: string;
  /** Адрес перехода. */
  address: string;
  /** Адрес, на котором страница должна остаться (или куда должна перенаправить). */
  expected: string;
  ready?: (page: Page) => Promise<void>;
}

async function openVisitPage(page: Page, visit: Visit): Promise<void> {
  await page.goto(`/${visit.address}`, { timeout: T.page, waitUntil: 'domcontentloaded' });
  const heading = page.locator(HEADING).first();
  try {
    await expect(heading).toBeVisible({ timeout: 15_000 });
  } catch {
    await page.reload({ timeout: T.page, waitUntil: 'domcontentloaded' });
    await expect(heading).toBeVisible({ timeout: T.page });
  }
}

function formatSevereAxe(severe: Awaited<ReturnType<AxeBuilder['analyze']>>['violations']): string {
  const list = severe.map((v) => {
    const nodes = v.nodes.slice(0, 3).map((n) => {
      const msg = (n.any[0]?.message ?? '')
        .replace(/^Element has insufficient color contrast of /, 'контраст ')
        .replace(/, font size:.*?\)/, ')')
        .replace(/\. Expected contrast ratio of /, ', нужно ');
      return `${n.target.join(' ')} [${msg}]`;
    });
    return `${v.id} (${v.impact}, узлов ${v.nodes.length}): ${nodes.join(' | ')}`;
  });
  return `axe: нарушений critical/serious ${severe.length}:\n- ${list.join('\n- ')}`;
}

async function checkAccessibility(page: Page, problems: string[]): Promise<void> {
  const scan = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'])
    .exclude('.cm-editor')
    .exclude('.xterm')
    .analyze();
  const severe = scan.violations.filter((v) => v.impact === 'critical' || v.impact === 'serious');
  if (severe.length > 0) {
    problems.push(formatSevereAxe(severe));
  }
}

async function checkPage(
  page: Page,
  visit: Visit,
  theme: (typeof THEMES)[number],
  vp: (typeof VIEWPORTS)[number]
): Promise<void> {
  const { route } = visit;
  // сборщики консоли и сети подключаются до перехода, чтобы ранние ошибки не терялись
  const guard = attachConsoleGuard(page);
  const problems: string[] = [];

  await page.setViewportSize({ width: vp.width, height: vp.height });
  await page.addInitScript((th) => {
    localStorage.setItem('theme', th);
  }, theme);

  try {
    await openVisitPage(page, visit);
    // Панель опрашивает API постоянно, полной тишины сети не будет: ждём затишья
    // ограниченное время и в любом случае проверяем консоль
    await page.waitForLoadState('networkidle', { timeout: T.network }).catch(() => {});
    // переход между вкладками идёт с затуханием: axe не должен видеть полупрозрачный кадр
    await page.waitForTimeout(500);
    await visit.ready?.(page);

    // маршрут не подменён чужим редиректом, прежний адрес привёл в свой подраздел
    const hash = await page.evaluate(() => window.location.hash);
    if (!hash.startsWith(visit.expected)) {
      problems.push(`маршрут: после перехода на ${visit.address} адрес ${hash}`);
    }
    if (NO_SOCKET_ROUTES.has(route)) {
      const want = await serverNoSocket(page);
      const shown = await page.getByTestId('mihomo-no-socket').count();
      if (shown !== (want ? 1 : 0)) {
        problems.push(`подсказка no_socket: на странице ${shown}, на сервере ${want}`);
      }
    }
    const applied = await page.evaluate(() => document.documentElement.getAttribute('data-theme'));
    if (applied !== theme) {
      problems.push(`тема: применена ${applied}, ожидалась ${theme}`);
    }

    // консоль и сеть
    await guard.assertClean().catch((e: Error) => problems.push(e.message));

    // доступность
    await checkAccessibility(page, problems);

    // горизонтальная прокрутка, компактная плотность и сенсорный пол >= 44px на узком экране
    if (vp.width === 390) {
      const mobile = await page.evaluate(() => {
        const root = document.documentElement;
        const rootStyle = getComputedStyle(root);
        const resolvePx = (prop: string): number => {
          const raw = rootStyle.getPropertyValue(prop).trim();
          const direct = parseFloat(raw);
          if (Number.isFinite(direct)) return direct;
          const probe = document.createElement('div');
          probe.style.position = 'fixed';
          probe.style.visibility = 'hidden';
          probe.style.height = `var(${prop})`;
          document.body.appendChild(probe);
          const px = parseFloat(getComputedStyle(probe).height);
          probe.remove();
          return px;
        };
        return {
          scroll: root.scrollWidth,
          inner: window.innerWidth,
          density: root.getAttribute('data-density'),
          btnH: resolvePx('--btn-h'),
          inputH: resolvePx('--input-h')
        };
      });
      if (mobile.scroll > mobile.inner + 1) {
        problems.push(`прокрутка: scrollWidth ${mobile.scroll} шире окна ${mobile.inner}`);
      }
      if (mobile.density !== 'compact') {
        problems.push(`плотность 390px: data-density=${mobile.density}, ожидалась compact`);
      }
      if (!(mobile.btnH >= 44)) {
        problems.push(`сенсорный пол 390px: --btn-h=${mobile.btnH}px, нужно >= 44px`);
      }
      if (!(mobile.inputH >= 44)) {
        problems.push(`сенсорный пол 390px: --input-h=${mobile.inputH}px, нужно >= 44px`);
      }
    }

    if (problems.length > 0) {
      throw new Error(problems.join('\n'));
    }
  } finally {
    // Закрывает SSE/WS потоки до снятия контекста Playwright (trace: retain-on-failure иначе
    // ждёт закрытия потоков и может упереться в таймаут теста при teardown контекста).
    await page.goto('about:blank').catch(() => {});
  }
}

// Тесты одной страницы идут в одном воркере по очереди (mode default): консоль открывает
// сеанс терминала, и параллельные вкладки упираются в лимит сеансов панели
for (const route of routes()) {
  test.describe(route, () => {
    test.describe.configure({ mode: 'default' });
    for (const theme of THEMES) {
      for (const vp of VIEWPORTS) {
        // Тег ядра (D-04): явный @core по CORE_ROUTES. Название теста не меняется: по нему --grep.
        const tag = CORE_ROUTES.has(route) ? [CORE_TAG] : [];
        test(`page:${route} theme:${theme} vp:${vp.width}`, { tag }, async ({ page }) => {
          await checkPage(
            page,
            { route, address: `#/${route}`, expected: `#/${route}`, ready: READY[route] },
            theme,
            vp
          );
        });
      }
    }
  });
}

// Прежние адреса удалённых экранов: перенаправление на страницу цели и те же проверки; метки
// известных находок, тег ядра и название теста — по странице цели записи
for (const legacy of LEGACY) {
  test.describe(`#/${legacy.from}`, () => {
    test.describe.configure({ mode: 'default' });
    for (const theme of THEMES) {
      for (const vp of VIEWPORTS) {
        const tag = CORE_ROUTES.has(legacy.route) ? [CORE_TAG] : [];
        test(
          `page:${legacy.route} theme:${theme} vp:${vp.width} from:${legacy.from}`,
          { tag },
          async ({ page }) => {
            await checkPage(
              page,
              {
                route: legacy.route,
                address: `#/${legacy.from}`,
                expected: legacy.target,
                ready: legacy.ready
              },
              theme,
              vp
            );
          }
        );
      }
    }
  });
}

// ── Регрессионные проверки DS3FIX-01..04 (read-only) ────────────────────────

test(
  'page:login a11y-and-touch vp:390',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'доступность формы входа и сенсорная зона чекбокса не зависят от активного ядра; covered-by: editor-mobile sheet-close vp:390'
    }
  },
  async ({ browser, baseURL }) => {
    const ctx = await browser.newContext({
      baseURL: baseURL ?? RT.url,
      storageState: { cookies: [], origins: [] },
      viewport: { width: 390, height: 844 },
      hasTouch: true,
      ignoreHTTPSErrors: true
    });
    const loginPage = await ctx.newPage();
    const guard = attachConsoleGuard(loginPage);
    try {
      await loginPage.goto('/#/login', { timeout: T.page });
      const title = loginPage.locator('h1.login-title');
      await expect(title).toBeVisible({ timeout: T.page });
      await expect(title).not.toBeEmpty();

      const rememberWrap = loginPage.locator('.remember-me').first();
      await expect(rememberWrap).toBeVisible({ timeout: T.action });
      const rememberInput = rememberWrap.locator('input[type="checkbox"]').first();
      await expect(rememberInput).toBeAttached();

      const accessibleName = await rememberInput.evaluate((el) => {
        const aria = el.getAttribute('aria-label')?.trim() ?? '';
        if (aria) return aria;
        const label = el.closest('label')?.textContent?.trim() ?? '';
        return label;
      });
      expect(accessibleName, 'локализованное accessible name чекбокса «Запомнить меня»').not.toBe(
        ''
      );
      expect(accessibleName.toLowerCase(), 'чекбокс не отдаёт сырое "on"').not.toBe('on');

      const box = await rememberWrap.boundingBox();
      expect(box, 'рамка чекбокса «Запомнить меня»').not.toBeNull();
      expect(
        box!.height,
        'высота зоны чекбокса на мобильном вьюпорте >= 44px'
      ).toBeGreaterThanOrEqual(44);

      await guard.assertClean();
    } finally {
      await loginPage.goto('about:blank').catch(() => {});
      await ctx.close();
    }
  }
);

test(
  'page:desktop-coarse-and-traffic vp:1920',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'изоляция (pointer: coarse) на 1920px, терминал, поля поиска и график трафика не зависят от активного ядра; covered-by: editor-mobile sheet-close vp:390'
    }
  },
  async ({ page, browser, baseURL }) => {
    const guard = attachConsoleGuard(page);
    try {
      await page.setViewportSize({ width: 1920, height: 1080 });

      // 1. #/console при десктопном hover: hover — .touch-keys скрыта, .xterm-viewport без overflow-x
      await page.goto('/#/console', { timeout: T.page });
      await expect(page.locator(HEADING).first()).toBeVisible({ timeout: T.page });
      const terminalCheck = await page.evaluate(() => {
        const touchKeys = document.querySelector<HTMLElement>('.touch-keys');
        const viewport = document.querySelector<HTMLElement>('.xterm-viewport');
        return {
          touchKeysDisplay: touchKeys ? getComputedStyle(touchKeys).display : 'none',
          xtermOverflowX: viewport ? getComputedStyle(viewport).overflowX : null
        };
      });
      expect(terminalCheck.touchKeysDisplay, 'Terminal .touch-keys скрыта при hover: hover').toBe(
        'none'
      );
      if (terminalCheck.xtermOverflowX !== null) {
        expect(terminalCheck.xtermOverflowX, '.xterm-viewport overflow-x').toBe('hidden');
      }

      // 1b. #/console вкладка «Команды» (чтение GET /api/console/commands без запуска команд):
      // семантика tabpanel + region, наличие неинтерактивных и диагностических плиток XKeen 2.1+,
      // отсутствие интерактивных -uk/-ux/-um без auto и выведенного -modules.
      await page.locator('#console-tab-commands').click({ timeout: T.action });
      const commandsPanel = page.locator('#console-panel-commands[role="tabpanel"]');
      await expect(commandsPanel).toBeVisible({ timeout: T.action });
      await expect(commandsPanel.locator('.term-output[role="region"]')).toBeVisible({
        timeout: T.action
      });
      await expect(commandsPanel.locator('.cmd-tile').first()).toBeVisible({ timeout: T.page });
      const tileTitles = await commandsPanel.locator('.cmd-tile .tile-name span').allTextContents();
      const trimmedTitles = tileTitles.map((s) => s.trim());
      for (const wantCmd of [
        'xkeen -uk auto',
        'xkeen -ux auto',
        'xkeen -um auto',
        'xkeen -xtest',
        'xkeen -mtest',
        'xkeen -health',
        'xkeen -cfd',
        'xkeen -pbr status',
        'xkeen -pbr codes',
        'xkeen -killswitch status',
        'xkeen -sb status'
      ]) {
        expect(trimmedTitles, `плитка ${wantCmd} присутствует в консоли`).toContain(wantCmd);
      }
      for (const removedCmd of ['xkeen -uk', 'xkeen -ux', 'xkeen -um', 'xkeen -modules']) {
        expect(trimmedTitles, `устаревшая плитка ${removedCmd} удалена`).not.toContain(removedCmd);
      }

      // 2. Поля поиска в #/connections (на Mihomo) и #/logs на 1920px имеют ширину >= 260px
      const searchRoutes =
        RT.core === 'mihomo' ? (['connections', 'logs'] as const) : (['logs'] as const);
      for (const route of searchRoutes) {
        await page.goto(`/#/${route}`, { timeout: T.page });
        await expect(page.locator(HEADING).first()).toBeVisible({ timeout: T.page });
        const search = page.locator('.search-input:visible').first();
        await expect(search, `${route}: поле поиска видимо`).toBeVisible({ timeout: T.action });
        const box = await search.boundingBox();
        expect(box, `${route}: рамка поля поиска`).not.toBeNull();
        expect(box!.width, `${route}: ширина поля поиска >= 260px`).toBeGreaterThanOrEqual(260);
      }

      // 3. #/traffic на 1920px отрисовывает SVG-график на Mihomo либо плашку режима Xray
      await page.goto('/#/traffic', { timeout: T.page });
      await expect(page.locator(HEADING).first()).toBeVisible({ timeout: T.page });
      if (RT.core === 'mihomo') {
        await expect(page.locator('.chart-svg-container svg').first()).toBeVisible({
          timeout: T.page
        });
      } else {
        await expect(page.getByTestId('traffic-xray-mihomo-only')).toBeVisible({
          timeout: T.page
        });
      }

      await guard.assertClean();
    } finally {
      await page.goto('about:blank').catch(() => {});
    }

    // 4. Десктоп 1920×1080 с pointer: coarse (hasTouch: true): кнопки в карточках #/config/cores
    // не растягиваются на всю ширину контейнера (width < containerWidth * 0.8)
    const storageState = await page.context().storageState();
    const coarseCtx = await browser.newContext({
      baseURL: baseURL ?? RT.url,
      storageState,
      viewport: { width: 1920, height: 1080 },
      hasTouch: true,
      ignoreHTTPSErrors: true
    });
    const coarsePage = await coarseCtx.newPage();
    const coarseGuard = attachConsoleGuard(coarsePage);
    try {
      await coarsePage.goto('/#/config/cores', { timeout: T.page });
      await expect(coarsePage.getByTestId('cores-tab')).toBeVisible({ timeout: T.page });
      const stretched = await coarsePage.evaluate(() => {
        const bad: string[] = [];
        for (const btn of document.querySelectorAll<HTMLElement>('.card .btn')) {
          const rect = btn.getBoundingClientRect();
          if (rect.width <= 0 || rect.height <= 0) continue;
          const card = btn.closest<HTMLElement>('.card');
          if (!card) continue;
          const cardRect = card.getBoundingClientRect();
          if (cardRect.width >= 400 && rect.width >= cardRect.width * 0.8) {
            bad.push(
              `${btn.className}: ${Math.round(rect.width)}px / ${Math.round(cardRect.width)}px`
            );
          }
        }
        return bad;
      });
      expect(
        stretched,
        '#/config/cores при 1920px pointer: coarse — кнопки карточек не растянуты на всю ширину'
      ).toEqual([]);
      await coarseGuard.assertClean();
    } finally {
      await coarsePage.goto('about:blank').catch(() => {});
      await coarseCtx.close();
    }
  }
);

test(
  'page:mobile-touch-targets vp:393',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'сенсорные размеры >=44px и локализованные aria-label на 393px не зависят от активного ядра; covered-by: editor-mobile sheet-close vp:390'
    }
  },
  async ({ page, browser, baseURL }) => {
    const storageState = await page.context().storageState();
    const ctx = await browser.newContext({
      baseURL: baseURL ?? RT.url,
      storageState,
      viewport: { width: 393, height: 852 },
      hasTouch: true,
      ignoreHTTPSErrors: true
    });
    const mPage = await ctx.newPage();
    const guard = attachConsoleGuard(mPage);
    try {
      await mPage.addInitScript(() => {
        localStorage.setItem('density', 'compact');
      });

      // 1. Dashboard: data-density=compact, BottomDock 5 слотов + overflow: hidden,
      //    капсула статуса >=44x44px, слот баннеров <=1, ServiceCard и SystemInfoWidget >=44px
      await mPage.goto('/#/dashboard', { timeout: T.page });
      await expect(mPage.locator(HEADING).first()).toBeVisible({ timeout: T.page });
      const dashChecks = await mPage.evaluate(() => {
        function checkDockItems(items: HTMLElement[], problems: string[]): void {
          const expectedHrefs = ['#/dashboard', '#/proxies', '#/config', '#/logs'];
          for (let i = 0; i < 4; i++) {
            const href = items[i].getAttribute('href') ?? '';
            if (href !== expectedHrefs[i]) {
              problems.push(`.bottom-dock слот ${i}: href=${href}, ожидался ${expectedHrefs[i]}`);
            }
          }
          if (items[4].getAttribute('aria-haspopup') !== 'dialog') {
            problems.push(
              `.bottom-dock слот 4: aria-haspopup=${items[4].getAttribute('aria-haspopup')}, ожидался dialog`
            );
          }
          for (const item of items) {
            const r = item.getBoundingClientRect();
            if (r.width <= 0 || r.height <= 0) {
              problems.push(`.bottom-dock .dock-item не виден: ${item.textContent?.trim()}`);
            }
            const lbl = item.querySelector<HTMLElement>('.dock-label');
            if (!lbl || !lbl.textContent?.trim()) {
              problems.push('.bottom-dock .dock-label отсутствует или пуст');
            } else if (lbl.scrollWidth > lbl.clientWidth + 1) {
              problems.push(
                `.dock-label «${lbl.textContent.trim()}» обрезан: scrollWidth ${lbl.scrollWidth} > clientWidth ${lbl.clientWidth}`
              );
            }
          }
        }

        function checkBottomDock(problems: string[]): void {
          const dock = document.querySelector<HTMLElement>('.bottom-dock');
          if (!dock) {
            problems.push('.bottom-dock не найден');
            return;
          }
          if (getComputedStyle(dock).overflow !== 'hidden') {
            problems.push(`.bottom-dock overflow=${getComputedStyle(dock).overflow}, нужен hidden`);
          }
          const items = Array.from(dock.querySelectorAll<HTMLElement>('.dock-item'));
          if (items.length !== 5) {
            problems.push(`.bottom-dock .dock-item: найдено ${items.length}, ожидалось 5`);
            return;
          }
          checkDockItems(items, problems);
        }

        function checkCapsuleAndBanners(problems: string[]): void {
          const capsuleBtn = document.querySelector<HTMLElement>('.capsule-mobile-btn');
          if (!capsuleBtn) {
            problems.push('.capsule-mobile-btn не найдена в мобильной шапке');
          } else {
            const r = capsuleBtn.getBoundingClientRect();
            if (r.width < 43.5 || r.height < 43.5) {
              problems.push(
                `.capsule-mobile-btn: ${Math.round(r.width)}x${Math.round(r.height)}px < 44x44px`
              );
            }
            if (capsuleBtn.getAttribute('aria-haspopup') !== 'menu') {
              problems.push(
                `.capsule-mobile-btn aria-haspopup=${capsuleBtn.getAttribute('aria-haspopup')}, нужен menu`
              );
            }
            if (!capsuleBtn.querySelector('.capsule-mobile')) {
              problems.push('.capsule-mobile-btn не оборачивает .capsule-mobile');
            }
          }
          const bannersSlot = document.querySelector<HTMLElement>(
            '[data-testid="system-banners-slot"]'
          );
          if (!bannersSlot) {
            problems.push('[data-testid="system-banners-slot"] не найден');
            return;
          }
          const visibleBanners = Array.from(bannersSlot.children).filter((child) => {
            const el = child as HTMLElement;
            const cs = getComputedStyle(el);
            const r = el.getBoundingClientRect();
            return (
              cs.display !== 'none' && cs.visibility !== 'hidden' && r.width > 0 && r.height > 0
            );
          });
          if (visibleBanners.length > 1) {
            problems.push(
              `system-banners-slot: одновременно видно ${visibleBanners.length} баннеров (максимум 1)`
            );
          }
        }

        function checkDashboardTargets(problems: string[]): void {
          for (const el of document.querySelectorAll<HTMLElement>('.svc-actions .btn, .svc-more')) {
            const r = el.getBoundingClientRect();
            if (r.width <= 0 || r.height <= 0) continue;
            if (r.height < 43.5 || r.width < 43.5) {
              problems.push(
                `ServiceCard ${el.className}: ${Math.round(r.width)}x${Math.round(r.height)}px < 44x44px`
              );
            }
          }
          for (const el of document.querySelectorAll<HTMLElement>('.about-link')) {
            const r = el.getBoundingClientRect();
            if (r.width <= 0 || r.height <= 0) continue;
            if (r.height < 43.5) {
              problems.push(
                `SystemInfoWidget .about-link: height ${Math.round(r.height)}px < 44px`
              );
            }
          }
        }

        const problems: string[] = [];
        const density = document.documentElement.getAttribute('data-density');
        if (density !== 'compact') problems.push(`data-density=${density}, ожидался compact`);
        checkBottomDock(problems);
        checkCapsuleAndBanners(problems);
        checkDashboardTargets(problems);
        return problems;
      });
      expect(dashChecks, 'Dashboard 393px touch targets & shell invariants').toEqual([]);

      // 2. Settings: открываем раздел general (на <=768px #/settings без tab оставляет список разделов hidden={listMode})
      await mPage.goto('/#/settings?tab=general', { timeout: T.page });
      await expect(mPage.locator(HEADING).first()).toBeVisible({ timeout: T.page });
      await expect(mPage.locator('.accent-swatch').first()).toBeVisible({ timeout: T.page });
      const rawTokens = [
        'auto',
        'dark',
        'light',
        'charcoal',
        'dusk',
        'amber',
        'custom',
        '5000',
        'on'
      ];
      const settingsChecks = await mPage.evaluate((rawList) => {
        function checkTapBoxes(selector: string, label: string, problems: string[]): void {
          let count = 0;
          for (const el of document.querySelectorAll<HTMLElement>(selector)) {
            const r = el.getBoundingClientRect();
            if (r.width <= 0 || r.height <= 0) continue;
            count++;
            if (r.width < 43.5 || r.height < 43.5) {
              problems.push(`${label}: ${Math.round(r.width)}x${Math.round(r.height)}px < 44x44px`);
            }
          }
          if (count === 0) {
            problems.push(`${label}: не найдено ни одного видимого элемента`);
          }
        }

        function checkRadioLabels(raw: Set<string>, problems: string[]): void {
          let radioCount = 0;
          for (const radio of document.querySelectorAll<HTMLInputElement>('input[type="radio"]')) {
            radioCount++;
            const aria = radio.getAttribute('aria-label')?.trim() ?? '';
            if (!aria || raw.has(aria) || /^[a-z0-9_.-]+$/.test(aria)) {
              problems.push(
                `radio[name=${radio.name}][value=${radio.value}]: некорректный aria-label=${JSON.stringify(aria)}`
              );
            }
          }
          if (radioCount === 0) {
            problems.push('input[type="radio"]: не найдено ни одной радиокнопки');
          }
        }

        const problems: string[] = [];
        checkTapBoxes('.accent-swatch', '.accent-swatch', problems);
        checkTapBoxes('.seg-item', 'Settings .seg-item', problems);
        checkRadioLabels(new Set(rawList), problems);
        return problems;
      }, rawTokens);
      expect(settingsChecks, 'Settings 393px swatches & radio aria-label').toEqual([]);

      // 3. Proxies: дождаться загрузки данных страницы перед замером SegmentedControl и PanelGroupCard/ClashGroupCard >=44px
      await mPage.goto('/#/proxies', { timeout: T.page });
      await expect(mPage.getByTestId('proxies-layer-page')).toBeVisible({ timeout: T.page });
      await proxiesReady(mPage);
      const proxiesChecks = await mPage.evaluate(() => {
        const problems: string[] = [];
        for (const seg of document.querySelectorAll<HTMLElement>('.seg-item')) {
          const r = seg.getBoundingClientRect();
          if (r.width <= 0 || r.height <= 0) continue;
          if (r.width < 43.5 || r.height < 43.5) {
            problems.push(
              `SegmentedControl .seg-item: ${Math.round(r.width)}x${Math.round(r.height)}px < 44x44px`
            );
          }
        }
        for (const el of document.querySelectorAll<HTMLElement>('.pc-toggle, .gc-lat-box')) {
          const r = el.getBoundingClientRect();
          if (r.width <= 0 || r.height <= 0) continue;
          if (r.height < 43.5) {
            problems.push(
              `PanelGroupCard/ClashGroupCard ${el.className}: height ${Math.round(r.height)}px < 44px`
            );
          }
        }
        return problems;
      });
      expect(proxiesChecks, 'Proxies 393px touch targets').toEqual([]);

      await guard.assertClean();
    } finally {
      await mPage.goto('about:blank').catch(() => {});
      await ctx.close();
    }
  }
);

// ── Регрессионные проверки DASH2-03 и DASH2-04 (read-only) ──────────────────

async function assertDashboardTelemetryAndAbout(
  page: Page,
  vpLabel: string,
  checkTouchHeight: boolean
): Promise<void> {
  const resWidget = page.getByTestId('system-resources-widget');
  await expect(resWidget).toBeVisible({ timeout: T.page });
  await expect(resWidget.locator('.res-cell[data-metric]')).toHaveCount(4, { timeout: T.page });

  const textProblems = await resWidget.evaluate((root) => {
    const problems: string[] = [];
    const cells = Array.from(root.querySelectorAll<HTMLElement>('.res-cell[data-metric]'));
    const order = cells.map((c) => c.getAttribute('data-metric') ?? '');
    const expected = ['cpu', 'ram', 'disk', 'uptime'];
    if (order.join(',') !== expected.join(',')) {
      problems.push(
        `порядок data-metric: [${order.join(', ')}], ожидался [${expected.join(', ')}]`
      );
    }

    const notes = Array.from(root.querySelectorAll<HTMLElement>('.res-note'));
    const values = Array.from(root.querySelectorAll<HTMLElement>('.res-value'));
    if (notes.length < 3) {
      problems.push(`найдено .res-note: ${notes.length}, ожидалось >= 3`);
    }
    if (values.length < 4) {
      problems.push(`найдено .res-value: ${values.length}, ожидалось 4`);
    }
    for (const note of notes) {
      if (getComputedStyle(note).textOverflow === 'ellipsis') {
        problems.push(`.res-note использует text-overflow: ellipsis (${note.textContent?.trim()})`);
      }
      if (note.scrollWidth > note.clientWidth + 1) {
        problems.push(
          `.res-note обрезан по горизонтали: scrollWidth ${note.scrollWidth} > clientWidth ${note.clientWidth}`
        );
      }
    }
    for (const val of values) {
      if (val.scrollWidth > val.clientWidth + 1) {
        problems.push(
          `.res-value обрезан по горизонтали: scrollWidth ${val.scrollWidth} > clientWidth ${val.clientWidth}`
        );
      }
    }
    return problems;
  });

  const footProblems = await resWidget.evaluate((root) => {
    const problems: string[] = [];
    const cells = Array.from(root.querySelectorAll<HTMLElement>('.res-cell[data-metric]'));
    const rows = cells.map((cell) => {
      const foot = cell.querySelector<HTMLElement>('.res-foot');
      return {
        metric: cell.getAttribute('data-metric') ?? '?',
        cellRect: cell.getBoundingClientRect(),
        footRect: foot ? foot.getBoundingClientRect() : null
      };
    });
    for (const item of rows) {
      if (!item.footRect || item.footRect.height <= 0) {
        problems.push(`${item.metric}: отсутствует видимый .res-foot`);
      }
    }
    let alignedPairs = 0;
    for (let i = 0; i < rows.length; i++) {
      for (let j = i + 1; j < rows.length; j++) {
        const a = rows[i];
        const b = rows[j];
        if (Math.abs(a.cellRect.top - b.cellRect.top) > 4) continue;
        if (!a.footRect || !b.footRect) continue;
        alignedPairs++;
        const delta = Math.abs(a.footRect.bottom - b.footRect.bottom);
        if (delta > 2) {
          problems.push(
            `.res-foot ряда (${a.metric}, ${b.metric}) разъехались по bottom на ${delta.toFixed(1)}px`
          );
        }
      }
    }
    if (alignedPairs === 0) {
      problems.push('не найдено ни одной пары соседних ячеек в одном ряду для сверки .res-foot');
    }
    return problems;
  });

  expect([...textProblems, ...footProblems], `${vpLabel}: SystemResourcesWidget DASH2-03`).toEqual(
    []
  );

  const infoWidget = page.getByTestId('system-info-widget');
  await expect(infoWidget).toBeVisible({ timeout: T.page });
  const infoKeys = await infoWidget
    .locator('.info-row')
    .evaluateAll((rows) => rows.map((row) => row.getAttribute('data-info-key') ?? ''));
  expect(infoKeys, `${vpLabel}: SystemInfoWidget ровно 4 строки DASH2-04`).toEqual([
    'device',
    'wan',
    'xkeen',
    'panel'
  ]);

  const aboutBtn = infoWidget.locator('.about-link');
  await expect(aboutBtn).toBeVisible({ timeout: T.action });
  if (checkTouchHeight) {
    const box = await aboutBtn.boundingBox();
    expect(box, `${vpLabel}: рамка .about-link`).not.toBeNull();
    expect(box!.height, `${vpLabel}: высота .about-link >= 44px`).toBeGreaterThanOrEqual(43.5);
  }

  await aboutBtn.click();
  const modal = page.getByTestId('system-about-modal');
  await expect(modal).toBeVisible({ timeout: T.action });

  const modalProblems = await modal.evaluate((root) => {
    const problems: string[] = [];
    const sections = Array.from(root.querySelectorAll<HTMLElement>('.diag-section'));
    if (sections.length !== 2) {
      problems.push(`SystemAboutModal .diag-section: найдено ${sections.length}, ожидалось 2`);
    } else {
      const goTitle = sections[0].querySelector('.section-title')?.textContent?.trim() ?? '';
      if (!goTitle) {
        problems.push('SystemAboutModal: отсутствует заголовок секции Go Runtime');
      }
      const goItems = sections[0].querySelectorAll('.diag-item').length;
      if (goItems < 7) {
        problems.push(`SystemAboutModal Go Runtime .diag-item: ${goItems}, ожидалось >= 7`);
      }

      const envItems = sections[1].querySelectorAll('.diag-item').length;
      if (envItems < 14) {
        problems.push(`SystemAboutModal Entware/System .diag-item: ${envItems}, ожидалось >= 14`);
      }
      const cfgPath =
        sections[1].querySelector('.diag-config-val .mono')?.textContent?.trim() ?? '';
      if (!cfgPath) {
        problems.push('SystemAboutModal: отсутствует путь конфига в .diag-config-val .mono');
      }
    }

    const footer = root.querySelector<HTMLElement>('.modal-footer');
    if (!footer) {
      problems.push('SystemAboutModal: отсутствует .modal-footer');
    } else {
      const pos = getComputedStyle(footer).position;
      if (pos !== 'sticky') {
        problems.push(`SystemAboutModal .modal-footer position=${pos}, ожидался sticky`);
      }
      if (!footer.querySelector('[data-testid="system-about-close"]')) {
        problems.push(
          'SystemAboutModal: кнопка [data-testid="system-about-close"] отсутствует в .modal-footer'
        );
      }
    }
    return problems;
  });
  expect(modalProblems, `${vpLabel}: SystemAboutModal DASH2-04`).toEqual([]);

  await modal.locator('.modal-footer').getByTestId('system-about-close').click();
  await expect(modal).toHaveCount(0, { timeout: T.action });
}

test(
  'page:dashboard resources-and-about vp:900-393',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'геометрия SystemResourcesWidget, 4 строки SystemInfoWidget и модалка SystemAboutModal не зависят от активного ядра; covered-by: editor-mobile sheet-close vp:390'
    }
  },
  async ({ page, browser, baseURL }) => {
    // 1. Промежуточная ширина 900x800 (диапазон 820–1100px)
    const initialViewport = page.viewportSize() ?? { width: 1280, height: 800 };
    const guard = attachConsoleGuard(page);
    try {
      await page.setViewportSize({ width: 900, height: 800 });
      await page.goto('/#/dashboard', { timeout: T.page });
      await expect(page.locator(HEADING).first()).toBeVisible({ timeout: T.page });
      await assertDashboardTelemetryAndAbout(page, 'vp:900x800', false);
      await guard.assertClean();
    } finally {
      guard.detach();
      await page.setViewportSize(initialViewport).catch(() => {});
      await page.goto('about:blank').catch(() => {});
    }

    // 2. Мобильная ширина 393x852 с сенсорным вводом
    const storageState = await page.context().storageState();
    const ctx = await browser.newContext({
      baseURL: baseURL ?? RT.url,
      storageState,
      viewport: { width: 393, height: 852 },
      hasTouch: true,
      ignoreHTTPSErrors: true
    });
    const mPage = await ctx.newPage();
    const mGuard = attachConsoleGuard(mPage);
    try {
      await mPage.goto('/#/dashboard', { timeout: T.page });
      await expect(mPage.locator(HEADING).first()).toBeVisible({ timeout: T.page });
      await assertDashboardTelemetryAndAbout(mPage, 'vp:393x852', true);
      await mGuard.assertClean();
    } finally {
      mGuard.detach();
      await mPage.goto('about:blank').catch(() => {});
      await ctx.close();
    }
  }
);
