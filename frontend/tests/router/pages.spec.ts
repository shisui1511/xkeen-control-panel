// e2e-pages: *
// e2e-kind: read
// router-area: ui-shell
import { test, expect, type Page } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';
import { attachConsoleGuard } from './lib/console';
import { RT, T } from './lib/env';
import { CORE_TAG, ONE_CORE_ANNOTATION, ONE_CORE_TAG, coreTagsOf, knownFailure } from './lib/known';
import { routes } from './lib/pages';

// Обход всех страниц настоящей панели цели (RT-05): две темы, ширины 1440 и 390 px.
// На каждой странице: она отрисовалась, консоль и сеть чистые (D-14), axe не находит
// нарушений critical/serious (WCAG 2.0/2.1 A/AA), на 390 px нет горизонтальной прокрутки.
//
// Список маршрутов берётся из Dashboard.svelte во время прогона (lib/pages.ts): новая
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

const LIGHT_NARROW_TINTED_ALL = new Set(['console', 'proxies', 'traffic']);

function markLightTintedKnown(route: string, wide: boolean): void {
  // Зелёный и синий текст на подкрашенном фоне в светлой теме: контраст 3.8–4.3 из 4.5.
  // На 1440 px connections, console и traffic проходят, остаются 390 px и proxies на Mihomo.
  if (route === 'logs' || (!wide && LIGHT_NARROW_TINTED_ALL.has(route))) {
    knownFailure('*', 'light-tinted-badge-text-contrast');
  }
  if ((!wide && route === 'connections') || (wide && route === 'proxies')) {
    knownFailure('arm64/mihomo', 'light-tinted-badge-text-contrast');
  }
}

function markMutedSmallLabelKnown(route: string, light: boolean, wide: boolean): void {
  // Приглушённый текст мелких меток, счётчиков и подписей
  if (route === 'proxies') knownFailure('arm64/mihomo', 'muted-small-label-text-contrast');
  if (light && (route === 'logs' || (!wide && route === 'services'))) {
    knownFailure('*', 'muted-small-label-text-contrast');
  }
}

// Известные находки обхода (D-12): каждая размечена todo из pending и конкретной
// комбинацией маршрута, темы, ширины и цели/ядра. Страница из обхода не исключается и
// проверка axe не отключается: помеченный тест обязан падать, иначе XPASS (метка устарела).
// Селектор: * | <arch> | <arch>/<ядро> | */<ядро>. Вызовы — со строковыми литералами:
// их читает scripts/router/check-known.sh.
function markKnown(route: string, theme: string, width: number): void {
  const light = theme === 'light';
  const wide = width === 1440;

  // Капсула состояния на узком экране: тёмный фон не зависит от темы, цвет текста — зависит
  if (light && width === 390) {
    knownFailure('*', 'status-capsule-mobile-traffic-contrast');
  }
  if (light) markLightTintedKnown(route, wide);
  // Бейдж вида выпуска в баннере обновления (dashboard, светлая тема, 1440 px) есть, пока
  // доступен более новый не-stable выпуск: метка ставится в самом тесте, когда бейдж на странице
  markMutedSmallLabelKnown(route, light, wide);
}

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

async function checkAccessibility(
  page: Page,
  route: string,
  theme: (typeof THEMES)[number],
  width: number,
  problems: string[]
): Promise<void> {
  const scan = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'])
    .exclude('.cm-editor')
    .exclude('.xterm')
    .analyze();
  const severe = scan.violations.filter((v) => v.impact === 'critical' || v.impact === 'serious');
  // Состояние списка выпусков внешнее, баннер приходит асинхронно: без бейджа нарушения
  // нет, и метка дала бы XPASS. Решение принимается по результату axe, а не по DOM до него.
  // axe называет узел кратчайшим селектором (.badge-info), без предка, поэтому
  // принадлежность бейджа баннеру проверяется по странице после проверки.
  const hasInfoBadgeContrast = severe.some(
    (v) =>
      v.id === 'color-contrast' && v.nodes.some((n) => n.target.join(' ').includes('.badge-info'))
  );
  if (
    route === 'dashboard' &&
    theme === 'light' &&
    width === 1440 &&
    hasInfoBadgeContrast &&
    (await page.locator('.update-banner .badge-info').count()) > 0
  ) {
    knownFailure('*', 'light-tinted-badge-text-contrast');
  }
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
  markKnown(route, theme, vp.width);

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
    await checkAccessibility(page, route, theme, vp.width, problems);

    // горизонтальная прокрутка на узком экране
    if (vp.width === 390) {
      const wide = await page.evaluate(() => ({
        scroll: document.documentElement.scrollWidth,
        inner: window.innerWidth
      }));
      if (wide.scroll > wide.inner + 1) {
        problems.push(`прокрутка: scrollWidth ${wide.scroll} шире окна ${wide.inner}`);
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
        // Теги ядра (D-04): явный @core по CORE_ROUTES и автоматический @core-label из меток
        // известных падений с ядром в селекторе. Название теста не меняется: по нему --grep.
        const tag = [
          ...coreTagsOf(() => markKnown(route, theme, vp.width)),
          ...(CORE_ROUTES.has(route) ? [CORE_TAG] : [])
        ];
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
        const tag = [
          ...coreTagsOf(() => markKnown(legacy.route, theme, vp.width)),
          ...(CORE_ROUTES.has(legacy.route) ? [CORE_TAG] : [])
        ];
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
