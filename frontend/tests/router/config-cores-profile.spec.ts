// e2e-pages: config/cores
// router-area: profiles
import { test, expect, type Page } from '@playwright/test';
import { axeSevere } from './lib/axe';
import { attachConsoleGuard } from './lib/console';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { T } from './lib/env';
import { ONE_CORE_ANNOTATION, ONE_CORE_TAG } from './lib/known';
import { api, resetDraft, waitApplyIdle, withPanel } from './lib/nodes-api';
import { switchThemeInPlace } from './lib/pages';

// Плашка профиля Mihomo над секциями ядра (фаза 147, план 20): владелец профиля, «Управлять
// в панели» через диалог взятия маршрутизации со строкой о переносе секций, причина
// выключенного блока api Xray ниже минимальной версии, доступность и 390 px. Ответы сети не
// подменяются. Черновик сбрасывается до и после прогона; сами тесты только открывают вкладку
// и диалог и закрывают его «Отменой» — в черновик и на диск не пишут. Ядро не запускается, не
// останавливается и не меняется.

const LOCALES = ['ru', 'en'].map((lang) =>
  fileURLToPath(new URL(`../../src/locales/${lang}.json`, import.meta.url))
);

/** Тексты ключа на обоих языках интерфейса: язык панели стенда заранее неизвестен. */
function texts(key: string): string[] {
  return LOCALES.map(
    (file) => (JSON.parse(readFileSync(file, 'utf8')) as Record<string, string>)[key]
  );
}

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

/** Вид Mihomo настоящего API: установлено ли ядро и кто владеет профилем. */
async function mihomoView(page: Page): Promise<{ installed: boolean; owner: string }> {
  const view = await api(page, 'GET', '/api/configlayer/cores?kernel=mihomo');
  expect(view.status, 'GET /api/configlayer/cores?kernel=mihomo').toBe(200);
  const profile = (view.data?.profile ?? {}) as { owner?: string };
  return { installed: view.data?.installed === true, owner: profile.owner ?? '' };
}

/** Ревизия черновика по снимку слоя. */
async function draftRevision(page: Page): Promise<number> {
  const snap = await api(page, 'GET', '/api/configlayer/state');
  expect(snap.status, 'GET /api/configlayer/state').toBe(200);
  return Number(snap.data?.draft_revision);
}

/** Значения секций Mihomo сохранены, число правок черновика: от них зависит ход кнопок плашки. */
async function layerState(page: Page): Promise<{ saved: boolean; draftChanges: number }> {
  const snap = await api(page, 'GET', '/api/configlayer/state');
  expect(snap.status, 'GET /api/configlayer/state').toBe(200);
  const routing = (snap.data?.routing ?? {}) as { mihomo_saved?: boolean };
  return {
    saved: routing.mihomo_saved === true,
    draftChanges: Number(snap.data?.draft_changes ?? 0)
  };
}

test(
  'cores: плашка профиля Mihomo',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'отображение плашки профиля Mihomo не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    const mihomo = await mihomoView(page);
    test.skip(!mihomo.installed, 'Mihomo не установлен');
    const revision = await draftRevision(page);

    await openConfig(page, '#/config/cores');
    await tabReady(page, 'cores-tab');
    await page.getByTestId('kernel-switch-mihomo').click();
    await expect(page.getByTestId('cores-panel-mihomo')).toBeVisible();

    const notice = page.getByTestId('mihomo-profile-notice');
    await expect(notice).toBeVisible({ timeout: T.page });
    await expect(notice).toHaveAttribute('data-owner', mihomo.owner);

    if (mihomo.owner === 'panel') {
      // профиль у панели: кнопка возврата есть, не нажимается
      await expect(page.getByTestId('mihomo-profile-release')).toBeVisible();
    } else if (mihomo.owner === 'pending') {
      // взятие ждёт «Применить»: бейдж без действий
      await expect(page.getByTestId('mihomo-profile-pending')).toBeVisible();
      await expect(notice.getByRole('button')).toHaveCount(0);
    } else {
      const state = await layerState(page);
      const take = page.getByTestId('mihomo-profile-take');
      if (state.saved && state.draftChanges > 0) {
        // возврат идёт применением всего черновика: кнопка неактивна, причина написана строкой
        await expect(take).toBeDisabled();
        await expect(page.getByTestId('mihomo-profile-draft-block')).toBeVisible();
      } else if (state.saved) {
        // значения секций сохранены: «Управлять в панели» — подтверждение возврата, не диалог взятия
        await take.click();
        const dialog = page.getByRole('dialog');
        await expect(dialog).toBeVisible({ timeout: T.action });
        await expect(page.getByTestId('take-routing-modal')).toHaveCount(0);
        await page.keyboard.press('Escape');
        await expect(dialog).toBeHidden({ timeout: T.action });
      } else {
        // xkeen, user или нет файла: «Управлять в панели» открывает диалог взятия маршрутизации
        await take.click();
        const modal = page.getByTestId('take-routing-modal');
        await expect(modal).toBeVisible({ timeout: T.action });
        await expect(modal.getByTestId('take-routing-sections')).toBeVisible({ timeout: T.page });
        await page.getByTestId('take-routing-cancel').click();
        await expect(modal).toBeHidden({ timeout: T.action });
      }
      expect(await draftRevision(page), 'черновик не изменился').toBe(revision);
    }

    await guard.assertClean();
  }
);

test(
  'cores: плашка Mihomo — кнопка по владельцу',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'кнопка плашки профиля Mihomo по владельцу не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    const mihomo = await mihomoView(page);
    test.skip(!mihomo.installed, 'Mihomo не установлен');

    await openConfig(page, '#/config/cores');
    await tabReady(page, 'cores-tab');
    await page.getByTestId('kernel-switch-mihomo').click();
    await expect(page.getByTestId('cores-panel-mihomo')).toBeVisible();
    const notice = page.getByTestId('mihomo-profile-notice');
    await expect(notice).toBeVisible({ timeout: T.page });

    const release = page.getByTestId('mihomo-profile-release');
    const take = page.getByTestId('mihomo-profile-take');
    if (mihomo.owner === 'panel') {
      // профиль у панели: отпускается только Mihomo, текст кнопки — «Отпустить Mihomo»
      await expect(release).toBeVisible();
      await expect(take).toHaveCount(0);
      const label = (await release.innerText()).trim();
      expect(texts('cfg.sec.profile_release_btn'), 'текст кнопки отпускания').toContain(label);
    } else if (mihomo.owner === 'pending') {
      // взятие ждёт «Применить»: бейдж без действий
      await expect(page.getByTestId('mihomo-profile-pending')).toBeVisible();
      await expect(release).toHaveCount(0);
      await expect(take).toHaveCount(0);
    } else {
      // xkeen, user, нет файла, отпускание ждёт «Применить»: «Управлять в панели»
      await expect(take).toBeVisible();
      await expect(release).toHaveCount(0);
      const label = (await take.innerText()).trim();
      expect(texts('cfg.sec.take_btn'), 'текст кнопки взятия').toContain(label);
    }

    await guard.assertClean();
  }
);

test(
  'cores: диалог с плашки показывает только Mihomo',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'диалог взятия маршрутизации с плашки профиля Mihomo не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);
    const mihomo = await mihomoView(page);
    test.skip(!mihomo.installed, 'Mihomo не установлен');
    test.skip(
      mihomo.owner === 'panel' || mihomo.owner === 'pending',
      'профилем управляет панель или взятие ждёт «Применить»: кнопки взятия нет'
    );
    test.skip(
      (await layerState(page)).saved,
      'значения секций сохранены: кнопка ведёт в подтверждение возврата, не в диалог'
    );
    const revision = await draftRevision(page);

    await openConfig(page, '#/config/cores');
    await tabReady(page, 'cores-tab');
    await page.getByTestId('kernel-switch-mihomo').click();
    await expect(page.getByTestId('cores-panel-mihomo')).toBeVisible();

    await page.getByTestId('mihomo-profile-take').click();
    const modal = page.getByTestId('take-routing-modal');
    await expect(modal).toBeVisible({ timeout: T.action });
    // диалог загрузился: секция Mihomo есть, файлов и предупреждений Xray нет
    await expect(modal.locator('[data-kernel="mihomo"]')).toHaveCount(1, { timeout: T.page });
    await expect(modal.locator('[data-kernel="xray"]')).toHaveCount(0);
    await expect(modal.getByTestId('take-routing-move')).toHaveCount(0);

    await page.getByTestId('take-routing-cancel').click();
    await expect(modal).toBeHidden({ timeout: T.action });
    expect(await draftRevision(page), 'черновик не изменился').toBe(revision);

    await guard.assertClean();
  }
);

test(
  'cores: причина блока api Xray',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'отображение причины блокировки блока api Xray не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    await startPage(page);

    const xrayView = await api(page, 'GET', '/api/configlayer/cores?kernel=xray');
    expect(xrayView.status, 'GET /api/configlayer/cores?kernel=xray').toBe(200);
    const snap = await api(page, 'GET', '/api/configlayer/state');
    expect(snap.status, 'GET /api/configlayer/state').toBe(200);
    const features = (snap.data?.features ?? {}) as Record<string, string>;
    const routing = (snap.data?.routing ?? {}) as {
      desired?: boolean;
      xray?: { taken?: boolean } | null;
    };
    const expected =
      xrayView.data?.installed === true &&
      features.xray_hot_swap_api === 'unavailable' &&
      (routing.desired === true || routing.xray?.taken === true)
        ? 1
        : 0;

    await openConfig(page, '#/config/cores');
    await tabReady(page, 'cores-tab');
    await expect(page.getByTestId('xray-api-unavailable')).toHaveCount(expected, {
      timeout: T.page
    });

    await guard.assertClean();
  }
);

/** Открывает вид Mihomo с плашкой профиля; без Mihomo тест пропускается. */
async function openMihomoNotice(page: Page, theme: 'dark' | 'light', width: number) {
  await page.addInitScript((th) => localStorage.setItem('theme', th), theme);
  await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
  await startPage(page);
  const mihomo = await mihomoView(page);
  test.skip(!mihomo.installed, 'Mihomo не установлен');

  await openConfig(page, '#/config/cores');
  await tabReady(page, 'cores-tab');
  expect(
    await page.evaluate(() => document.documentElement.getAttribute('data-theme')),
    'применена тема'
  ).toBe(theme);
  await page.getByTestId('kernel-switch-mihomo').click();
  const notice = page.getByTestId('mihomo-profile-notice');
  await expect(notice).toBeVisible({ timeout: T.page });
  return notice;
}

test(
  'sections axe: плашка профиля, темы dark и light',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'проверка axe плашки профиля Mihomo не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await openMihomoNotice(page, 'dark', 1280);

    const problems: string[] = [];
    for (const theme of ['dark', 'light'] as const) {
      await switchThemeInPlace(page, theme);
      for (const v of await axeSevere(page, ['[data-testid="mihomo-profile-notice"]'])) {
        problems.push(`${theme}: axe ${v}`);
      }
    }
    expect(problems, problems.join('\n')).toEqual([]);

    await guard.assertClean();
  }
);

test(
  'cores: 390 px плашка профиля, темы dark и light — без горизонтальной прокрутки, кнопка не меньше 44 px',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'вёрстка плашки профиля Mihomo на 390 px не зависит от активного ядра; covered-by: profiles: активация и возврат'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    const notice = await openMihomoNotice(page, 'dark', 390);

    for (const theme of ['dark', 'light'] as const) {
      await switchThemeInPlace(page, theme);
      const pageScroll = await page.evaluate(
        () => document.documentElement.scrollWidth - document.documentElement.clientWidth
      );
      expect(pageScroll, `${theme}: горизонтальная прокрутка страницы`).toBeLessThanOrEqual(0);

      // когда взятие ждёт «Применить», кнопок в плашке нет
      const buttons = notice.getByRole('button');
      const count = await buttons.count();
      for (let i = 0; i < count; i++) {
        const box = await buttons.nth(i).boundingBox();
        expect(box, `${theme}: кнопка ${i} видна`).not.toBeNull();
        expect(box!.height, `${theme}: высота кнопки ${i}`).toBeGreaterThanOrEqual(44);
        expect(box!.x + box!.width, `${theme}: кнопка ${i} в пределах экрана`).toBeLessThanOrEqual(
          390
        );
      }
    }

    await guard.assertClean();
  }
);
