// e2e-pages: config/cores
// router-area: dns
import { test, expect, type Browser, type Locator, type Page } from '@playwright/test';
import { axeSevere } from './lib/axe';
import { attachConsoleGuard, type ConsoleGuard } from './lib/console';
import { T } from './lib/env';
import { assertDnsReadyOrSkip, enterDnsFamily, type DnsFamilyHandle } from './lib/families';
import { ONE_CORE_ANNOTATION, ONE_CORE_TAG, SLOW_ANNOTATION } from './lib/known';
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

// Общий баннер окна подтверждения перехвата DNS на настоящей панели (фаза 148, DNSF-05,
// D-05…D-08, D-25): перехват включается настоящим API службы, баннер виден на разных
// страницах оболочки, «Оставить» и «Откатить сейчас» решают окно, решение в одной вкладке
// снимает баннер в другой, вёрстка на 390 px под мобильной шапкой и над полосой черновика,
// доступность в обеих темах. Ответы сети не подменяются. После каждого теста окно
// закрывается и перехват выключается; после прогона подготовка убирается и черновик
// сбрасывается.

test.describe.configure({ mode: 'serial' });

// Включение — транзакция с перезапуском ядра; окно длится window.total_s (по умолчанию 60 с)
const ENABLE_TIMEOUT = T.save;
const TEST_TIMEOUT = T.save * 4;

const TOAST_KEPT = /Перехват DNS подтверждён\.|DNS interception confirmed\./;
const TOAST_ROLLED = /Перехват DNS откачен\.|DNS interception rolled back\./;

interface DnsView {
  state: string;
  blocks: string[];
  unavailableReason: string;
  owner: { kind: string };
  window?: { kind: string; deadline_ms: number; total_s: number };
}

/** Состояние перехвата по настоящему API службы. */
async function dnsView(page: Page): Promise<DnsView> {
  const res = await api(page, 'GET', '/api/configlayer/dns');
  expect(res.status, 'GET /api/configlayer/dns').toBe(200);
  const d = res.data ?? {};
  return {
    state: String(d.state ?? ''),
    blocks: (d.blocks ?? []) as string[],
    unavailableReason: String(d.unavailable_reason ?? ''),
    owner: (d.owner ?? { kind: '' }) as { kind: string },
    window: d.window as DnsView['window']
  };
}

/** Ждёт состояние перехвата из списка. */
async function waitState(page: Page, states: string[], timeout = ENABLE_TIMEOUT): Promise<void> {
  await expect
    .poll(async () => (await dnsView(page)).state, { timeout, intervals: [500, 1000, 2000] })
    .toMatch(new RegExp(`^(${states.join('|')})$`));
}

/**
 * Закрывает окно (откат) и выключает перехват: стенд возвращается к DNS прошивки. Ждёт
 * конца транзакций, чтобы следующий тест начинал с состояния off.
 */
async function restoreDns(page: Page): Promise<void> {
  let view = await dnsView(page);
  if (view.state === 'applying') {
    await waitState(page, ['off', 'window', 'on', 'waiting', 'unavailable']);
    view = await dnsView(page);
  }
  if (view.state === 'window') {
    const res = await api(page, 'POST', '/api/configlayer/dns/rollback', {});
    expect([200, 409], 'откат окна при уборке').toContain(res.status);
    await waitState(page, ['off', 'on', 'waiting', 'unavailable']);
    view = await dnsView(page);
  }
  if (view.state === 'on' || view.state === 'waiting') {
    const res = await api(page, 'POST', '/api/configlayer/dns/disable', {});
    expect(res.status, 'выключение перехвата при уборке').toBe(200);
    await waitState(page, ['off', 'unavailable']);
  }
}

async function restoreAll(browser: Browser): Promise<void> {
  await withPanel(browser, async (page) => {
    await restoreDns(page);
    await resetDraft(page);
  });
}

// Общая подготовка семейства DNS (D-31): в pw-suite делится между DNS-спеками
let family: DnsFamilyHandle | null = null;

test.beforeAll(async ({ browser }) => {
  test.setTimeout(T.save * 8);
  await withPanel(browser, async (page) => {
    family = await enterDnsFamily(page);
  });
});

test.afterEach(async ({ browser }) => {
  await restoreAll(browser);
});

test.afterAll(async ({ browser }) => {
  test.setTimeout(T.save * 10);
  await restoreAll(browser);
  await withPanel(browser, async (page) => {
    if (family) await family.leave(page);
    await waitApplyIdle(page, 'перед сбросом черновика');
    await resetDraft(page);
  });
});

/** Страница, на которой API панели доступно из браузера (сессия и токен CSRF). */
async function startPage(page: Page): Promise<void> {
  await page.goto('/', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await page.locator('.main-content').first().waitFor({ state: 'visible', timeout: T.page });
}

/** Переход на страницу оболочки по маршруту. */
async function gotoRoute(page: Page, route: string): Promise<void> {
  await page.goto(`/#/${route}`, { timeout: T.page, waitUntil: 'domcontentloaded' });
  await page.locator('.main-content').first().waitFor({ state: 'visible', timeout: T.page });
}

/**
 * Переход на страницу оболочки с заменой сборщика консоли: собранные нарушения проверяются
 * до перехода (assertClean затем отключает сборщики), а уход со страницы обрывает опросы её
 * запросов (ERR_ABORTED без ответа), это не нарушение страницы, которую покидают.
 */
async function gotoGuarded(page: Page, guard: ConsoleGuard, route: string): Promise<ConsoleGuard> {
  await guard.assertClean();
  await gotoRoute(page, route);
  return attachConsoleGuard(page);
}

/**
 * Включает перехват через API и ждёт окно подтверждения. Штатная блокировка ядра
 * (stopped/conflict/unavailable) пропускает тест; блокировки подготовки дают явный FAIL (D-16).
 */
async function openWindow(page: Page): Promise<void> {
  const before = await dnsView(page);
  const reason = assertDnsReadyOrSkip(before);
  test.skip(reason !== null, reason ?? '');
  test.skip(before.state !== 'off', `перехват в состоянии ${before.state}`);
  const res = await api(page, 'POST', '/api/configlayer/dns/enable', {});
  expect(res.status, 'POST /api/configlayer/dns/enable').toBe(200);
  await waitState(page, ['window']);
}

function banner(page: Page): Locator {
  return page.getByTestId('dns-confirm-banner');
}

/** SHELL-04: единый слот системных баннеров держит активным только 'dns' (ровно 1 видимый баннер). */
async function expectSingleActiveDnsBanner(page: Page): Promise<void> {
  const slot = page.getByTestId('system-banners-slot');
  await expect(slot).toHaveAttribute('data-active-banner', 'dns');
  const visibleCount = await slot.evaluate(
    (el) =>
      Array.from(el.children).filter((child) => {
        const node = child as HTMLElement;
        const cs = getComputedStyle(node);
        const r = node.getBoundingClientRect();
        return cs.display !== 'none' && cs.visibility !== 'hidden' && r.width > 0 && r.height > 0;
      }).length
  );
  expect(visibleCount, 'в system-banners-slot ровно 1 видимый баннер').toBe(1);
}

/** Число секунд отсчёта из баннера. */
async function bannerSeconds(page: Page): Promise<number> {
  return Number(await page.getByTestId('dns-confirm-seconds').getAttribute('data-seconds'));
}

test(
  'dns-banner: окно видно на разных страницах, «Оставить» подтверждает',
  {
    tag: ONE_CORE_TAG,
    annotation: [
      {
        type: SLOW_ANNOTATION,
        description: 'включение перехвата DNS с перезапуском ядра и окном подтверждения'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'баннер окна подтверждения перехвата DNS не зависит от ядра; covered-by: dns-flow: включение — шаги транзакции, окно, DNS у ядра'
      }
    ]
  },
  async ({ page }) => {
    test.setTimeout(TEST_TIMEOUT);
    let guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await openWindow(page);

    guard = await gotoGuarded(page, guard, 'config/cores');
    await expect(banner(page)).toBeVisible({ timeout: T.action });
    await expectSingleActiveDnsBanner(page);
    await expect(banner(page)).toHaveAttribute('data-kind', 'enable');
    await expect(banner(page)).toHaveAttribute('role', 'alert');
    await expect(page.getByTestId('dns-confirm-seconds')).toHaveAttribute('role', 'timer');
    // В окне единственная основная кнопка на странице — «Оставить» в баннере: карточка
    // своих кнопок не показывает, кнопка предупреждения о старом перенаправлении вторичная
    const card = page.getByTestId('dns-takeover-card');
    await expect(card).toBeVisible({ timeout: T.action });
    await expect(card.locator('.btn-primary')).toHaveCount(0);
    await expect(banner(page).locator('.btn-primary')).toHaveCount(1);
    // Озвучивание: у alert баннера нет aria-label (иначе часть скринридеров читает только
    // имя без тела), строка состояния карточки в окне не дублирует отсчёт баннера
    expect(await banner(page).getAttribute('aria-label'), 'aria-label баннера').toBeNull();
    await expect(page.getByTestId('dns-state')).toHaveAttribute('aria-live', 'off');

    // Отсчёт идёт по сроку сервера: число уменьшается, а тело role="alert" остаётся прежним
    // (иначе скринридер зачитывал бы его заново)
    const body = banner(page).locator('.dns-banner__body');
    const bodyBefore = await body.textContent();
    const first = await bannerSeconds(page);
    // Длина окна — из ответа службы (срок, который действует у панели), а не копия в тесте
    const total = (await dnsView(page)).window?.total_s ?? 0;
    expect(first, 'остаток окна в секундах').toBeGreaterThan(0);
    expect(total, 'window.total_s в ответе службы').toBeGreaterThan(0);
    expect(first, 'остаток окна не больше total_s').toBeLessThanOrEqual(total);
    await expect.poll(() => bannerSeconds(page), { timeout: T.action }).toBeLessThan(first);
    expect(await body.textContent(), 'тело баннера не меняется с отсчётом').toBe(bodyBefore);

    // Баннер в оболочке, а не на странице карточки
    for (const route of ['services', 'logs']) {
      guard = await gotoGuarded(page, guard, route);
      await expect(banner(page), `баннер на #/${route}`).toBeVisible({ timeout: T.action });
      await expect(banner(page)).toHaveCount(1);
    }

    guard = await gotoGuarded(page, guard, 'config/cores');
    await expect(banner(page)).toBeVisible({ timeout: T.action });
    await page.getByTestId('dns-confirm-keep').click();
    await expect(banner(page)).toHaveCount(0, { timeout: T.action });
    await expect(page.locator('.toast--success').filter({ hasText: TOAST_KEPT })).toBeVisible({
      timeout: T.action
    });
    await expect(page.getByTestId('dns-state')).toHaveAttribute('data-state', 'on', {
      timeout: T.action
    });

    await guard.assertClean();
  }
);

test(
  'dns-banner: «Откатить сейчас» возвращает DNS прошивке',
  {
    tag: ONE_CORE_TAG,
    annotation: [
      {
        type: SLOW_ANNOTATION,
        description: 'включение перехвата DNS и откат с перезапуском ядра'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'кнопка отката в баннере окна перехвата DNS не зависит от ядра; covered-by: dns-flow: включение — шаги транзакции, окно, DNS у ядра'
      }
    ]
  },
  async ({ page }) => {
    test.setTimeout(TEST_TIMEOUT);
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await openWindow(page);

    await gotoRoute(page, 'config/cores');
    await expect(banner(page)).toBeVisible({ timeout: T.action });
    await page.getByTestId('dns-confirm-rollback').click();
    await expect(page.locator('.toast--info').filter({ hasText: TOAST_ROLLED })).toBeVisible({
      timeout: ENABLE_TIMEOUT
    });
    await expect(banner(page)).toHaveCount(0);
    await expect(page.getByTestId('dns-state')).toHaveAttribute('data-state', 'off', {
      timeout: T.action
    });

    await guard.assertClean();
  }
);

test(
  'dns-banner: решение в одной вкладке снимает баннер в другой',
  {
    tag: ONE_CORE_TAG,
    annotation: [
      {
        type: SLOW_ANNOTATION,
        description:
          'включение перехвата DNS с перезапуском ядра и окном подтверждения в двух вкладках'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'синхронизация баннера перехвата DNS между вкладками не зависит от ядра; covered-by: dns-flow: включение — шаги транзакции, окно, DNS у ядра'
      }
    ]
  },
  async ({ page }) => {
    test.setTimeout(TEST_TIMEOUT);
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    await openWindow(page);

    const second = await page.context().newPage();
    const guard2 = attachConsoleGuard(second);
    try {
      await second.setViewportSize({ width: 1440, height: 900 });
      await gotoRoute(page, 'services');
      await gotoRoute(second, 'logs');
      await expect(banner(page), 'баннер в первой вкладке').toBeVisible({ timeout: T.action });
      await expect(banner(second), 'баннер во второй вкладке').toBeVisible({
        timeout: T.action
      });

      // Обе вкладки видят одно окно: срок одинаковый с точностью до секунды отсчёта
      const [a, b] = await Promise.all([bannerSeconds(page), bannerSeconds(second)]);
      expect(Math.abs(a - b), 'одно окно в двух вкладках').toBeLessThanOrEqual(2);

      await second.getByTestId('dns-confirm-keep').click();
      await expect(banner(second)).toHaveCount(0, { timeout: T.action });
      await expect(banner(page), 'событие снимает баннер в первой вкладке').toHaveCount(0, {
        timeout: 3000
      });

      await guard2.assertClean();
    } finally {
      await second.close();
    }
    await guard.assertClean();
  }
);

test(
  'dns-banner: 390 px — под мобильной шапкой, над полосой черновика, цели 44 px',
  {
    tag: ONE_CORE_TAG,
    annotation: [
      {
        type: SLOW_ANNOTATION,
        description:
          'включение перехвата DNS с перезапуском ядра и окном подтверждения на узком экране'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'вёрстка баннера перехвата DNS на 390 px не зависит от ядра; covered-by: dns-flow: включение — шаги транзакции, окно, DNS у ядра'
      }
    ]
  },
  async ({ page }) => {
    test.setTimeout(TEST_TIMEOUT);
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 390, height: 844 });
    await startPage(page);
    await openWindow(page);

    await gotoRoute(page, 'config/cores');
    const b = banner(page);
    await expect(b).toBeVisible({ timeout: T.action });
    await expectSingleActiveDnsBanner(page);
    // CFG2-01: при чистом черновике полоса скрыта
    await expect(page.getByTestId('config-draftbar')).toHaveCount(0);

    // Создаём черновик для проверки взаимной липкости обеих полос и сбрасываем его в finally
    try {
      await addToDraft(page, nodeLink('vless_ws.txt', randomPort(), 'RtDnsSticky'));
      await expect(page.getByTestId('config-draftbar')).toBeVisible({ timeout: T.page });

      // Прокрутка вниз: оба липких блока приклеиваются
      await page.evaluate(() => {
        window.scrollTo(0, document.documentElement.scrollHeight);
        for (const el of document.querySelectorAll('.main-content')) {
          el.scrollTop = el.scrollHeight;
        }
      });
      await page.waitForTimeout(300);

      const pageScroll = await page.evaluate(
        () => document.documentElement.scrollWidth - document.documentElement.clientWidth
      );
      expect(pageScroll, 'горизонтальная прокрутка страницы').toBeLessThanOrEqual(0);

      const header = await page.locator('.mobile-header').boundingBox();
      const bannerBox = await b.boundingBox();
      expect(bannerBox, 'баннер виден').toBeTruthy();
      if (header && bannerBox) {
        expect(bannerBox.y, 'баннер под мобильной шапкой').toBeGreaterThanOrEqual(
          header.y + header.height - 1
        );
      }
      expect(
        (bannerBox?.x ?? 0) + (bannerBox?.width ?? 0),
        'баннер в пределах экрана'
      ).toBeLessThanOrEqual(390);

      // Высота баннера опубликована для смещения липких блоков
      const published = await page.evaluate(() =>
        parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--dns-banner-h'))
      );
      expect(published, '--dns-banner-h').toBeGreaterThan(0);

      const draftBox = await page.getByTestId('config-draftbar').boundingBox();
      if (draftBox && bannerBox) {
        expect(draftBox.y, 'полоса черновика не перекрыта баннером').toBeGreaterThanOrEqual(
          bannerBox.y + bannerBox.height - 1
        );
      }

      const boxes = await b.locator('button').evaluateAll((els) =>
        els.map((e) => {
          const r = e.getBoundingClientRect();
          return {
            id: e.getAttribute('data-testid') ?? e.tagName,
            right: r.right,
            height: r.height
          };
        })
      );
      expect(boxes.length, 'кнопки баннера').toBe(2);
      for (const box of boxes) {
        expect(box.right, `${box.id} в пределах экрана`).toBeLessThanOrEqual(390);
        expect(box.height, `${box.id}: высота цели нажатия`).toBeGreaterThanOrEqual(44);
      }

      // Решение окна снимает смещение
      await page.getByTestId('dns-confirm-keep').click();
      await expect(b).toHaveCount(0, { timeout: T.action });
      await expect
        .poll(() =>
          page.evaluate(() =>
            parseFloat(
              getComputedStyle(document.documentElement).getPropertyValue('--dns-banner-h')
            )
          )
        )
        .toBe(0);
    } finally {
      await resetDraft(page);
    }

    await guard.assertClean();
  }
);

test(
  'dns-banner: dns axe: баннер окна, темы dark и light',
  {
    tag: ONE_CORE_TAG,
    annotation: [
      {
        type: SLOW_ANNOTATION,
        description: 'включение перехвата DNS с перезапуском ядра и проверка axe в обеих темах'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'проверка доступности axe баннера перехвата DNS не зависит от ядра; covered-by: dns-flow: включение — шаги транзакции, окно, DNS у ядра'
      }
    ]
  },
  async ({ page }) => {
    test.setTimeout(TEST_TIMEOUT);
    const guard = attachConsoleGuard(page);
    await page.addInitScript(() => localStorage.setItem('theme', 'dark'));
    await page.setViewportSize({ width: 1280, height: 900 });
    await startPage(page);
    await openWindow(page);

    await gotoRoute(page, 'services');
    await expect(banner(page)).toBeVisible({ timeout: T.action });

    const problems: string[] = [];
    for (const theme of ['dark', 'light'] as const) {
      if (theme !== 'dark') await switchThemeInPlace(page, theme);
      const applied = await page.evaluate(() =>
        document.documentElement.getAttribute('data-theme')
      );
      if (applied !== theme) problems.push(`${theme}: тема применена ${applied}`);
      for (const v of await axeSevere(page, '[data-testid="dns-confirm-banner"]')) {
        problems.push(`${theme} axe ${v}`);
      }
    }
    expect(problems, problems.join('\n')).toEqual([]);

    await guard.assertClean();
  }
);
