// e2e-pages: config/rules config/groups config/nodes
// router-area: ui-shell
import { test, expect, type CDPSession, type Locator, type Page } from '@playwright/test';
import { attachConsoleGuard } from './lib/console';
import { T } from './lib/env';
import { ONE_CORE_ANNOTATION, ONE_CORE_TAG } from './lib/known';
import { settleMotion } from './lib/motion';
import {
  addToDraft,
  api,
  listSources,
  nodeLink,
  randomPort,
  resetDraft,
  waitApplyIdle,
  withPanel
} from './lib/nodes-api';

// Цели касания в подвалах диалогов раздела «Конфигурация» на настоящей панели: на узком
// экране и на касании (там плотность compact сжимает .btn до 32 px) кнопки подвала не ниже
// 44 px. Ответы сети не подменяются: черновик наполняют настоящие маршруты предпросмотра и
// добавления, подписка — адрес зарезервированной зоны .invalid. Черновик сбрасывается до и
// после прогона; диалоги закрываются без сохранения.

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

const BAD_SUB = 'https://sub.invalid/feed';

async function startPage(page: Page): Promise<void> {
  await page.goto('/', { timeout: T.page, waitUntil: 'domcontentloaded' });
  await page.locator('.main-content').first().waitFor({ state: 'visible', timeout: T.page });
}

async function openTab(page: Page, route: string, tab: string): Promise<void> {
  await page.goto(`/#/config/${route}`, { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('config-page')).toBeVisible({ timeout: T.page });
  await expect(page.getByTestId(tab)).toBeVisible({ timeout: T.page });
  await expect(page.getByTestId(tab).locator('.skeleton')).toHaveCount(0, { timeout: T.page });
}

/** Кнопки подвала ниже 44 px: «подпись ширина×высота». */
async function shortButtons(page: Page, modal: Locator, footer: string): Promise<string[]> {
  await expect(modal.locator(`${footer} .btn`).first()).toBeVisible({ timeout: T.action });
  await settleMotion(page);
  return modal.locator(`${footer} .btn`).evaluateAll((els) =>
    els
      .map((el) => ({ el, b: el.getBoundingClientRect() }))
      .filter(({ b }) => b.width > 0 && b.height < 43.5)
      .map(
        ({ el, b }) => `«${el.textContent?.trim()}» ${Math.round(b.width)}x${Math.round(b.height)}`
      )
  );
}

/** Открывает диалоги вкладок по очереди и собирает кнопки подвала ниже 44 px. */
async function footerProblems(page: Page, width: number, height: number): Promise<string[]> {
  await page.setViewportSize({ width, height });
  await startPage(page);
  await resetDraft(page);
  const port = randomPort();
  await addToDraft(page, [BAD_SUB, nodeLink('vless_ws.txt', port, 'TouchA')].join('\n'));
  const sub = (await listSources(page)).find((s) => s.host === 'sub.invalid');
  expect(sub, 'подписка из черновика').toBeTruthy();

  const density = await page.evaluate(() => document.documentElement.dataset.density);
  expect(density, 'на этой ширине авто-плотность compact').toBe('compact');

  const problems: string[] = [];
  const check = async (name: string, modal: Locator, footer: string) => {
    await expect(modal, name).toBeVisible({ timeout: T.action });
    await settleMotion(page);
    const layout = await modal.evaluate((el) => {
      const backdrop = el.parentElement;
      const rect = el.getBoundingClientRect();
      const modalFooter = el.querySelector<HTMLElement>(':scope > .modal-footer');
      return {
        hasBackdropParent: Boolean(backdrop?.classList.contains('modal-backdrop')),
        backdropParentTag: backdrop?.parentElement?.tagName ?? '',
        width: rect.width,
        bottom: rect.bottom,
        vw: window.innerWidth,
        vh: window.innerHeight,
        hasModalFooter: Boolean(modalFooter),
        modalFooterPosition: modalFooter ? getComputedStyle(modalFooter).position : null
      };
    });
    if (!layout.hasBackdropParent || layout.backdropParentTag !== 'BODY') {
      problems.push(
        `${name}: .modal-backdrop должен быть смонтирован прямым дочерним узлом BODY (получено ${layout.backdropParentTag || 'null'})`
      );
    }
    if (width <= 768) {
      if (Math.abs(layout.width - layout.vw) > 2 || Math.abs(layout.bottom - layout.vh) > 2) {
        problems.push(
          `${name}: на <=768px ожидался нижний лист во всю ширину у нижней кромки экрана (${Math.round(layout.width)}/${layout.vw}, bottom=${Math.round(layout.bottom)}/${layout.vh})`
        );
      }
    } else if (layout.width >= layout.vw - 32) {
      problems.push(
        `${name}: на >768px диалог должен сохранять центрированную десктопную раскладку (${Math.round(layout.width)}/${layout.vw})`
      );
    }
    if (
      (name === 'настройки подписки' ||
        name === 'группа' ||
        name === 'правило' ||
        name === 'выбор списка' ||
        name === 'пресет') &&
      !layout.hasModalFooter
    ) {
      problems.push(`${name}: отсутствует штатный <footer class="modal-footer">`);
    }
    if (layout.hasModalFooter && layout.modalFooterPosition !== 'sticky') {
      problems.push(
        `${name}: .modal-footer должен иметь position: sticky (получено ${layout.modalFooterPosition})`
      );
    }
    for (const v of await shortButtons(page, modal, footer)) problems.push(`${name}: ${v}`);
  };
  const close = async (modal: Locator) => {
    await page.keyboard.press('Escape');
    await expect(modal).toHaveCount(0, { timeout: T.action });
  };

  // правила: диалог правила, выбор списка поверх него, пресеты
  await openTab(page, 'rules', 'rules-tab');
  await page.getByTestId('rules-add').click();
  const rule = page.getByTestId('rule-modal');
  await check('правило', rule, '.re-footer');
  await rule.getByTestId('rule-cond-type-0').selectOption('geosite');
  await rule.getByTestId('rule-cond-pick-0').click();
  const picker = page.getByTestId('list-picker');
  await expect(picker.getByTestId('list-picker-loading')).toHaveCount(0, { timeout: T.page });
  await check('выбор списка', picker, '.lp-footer');
  await close(picker);
  await close(rule);
  await page.getByTestId('rules-preset').click();
  const preset = page.getByTestId('preset-modal');
  await expect(preset.getByTestId('preset-loading')).toHaveCount(0, { timeout: T.page });
  await check('пресет', preset, '.pm-footer');
  await close(preset);

  // группы: диалог группы и удаление существующей группы
  await openTab(page, 'groups', 'groups-tab');
  await page.getByTestId('groups-add').first().click();
  const group = page.getByTestId('group-modal');
  await check('группа', group, '.gm-footer');
  await close(group);
  const routing = await api(page, 'GET', '/api/configlayer/routing');
  expect(routing.status, 'GET /api/configlayer/routing').toBe(200);
  const groups = (routing.data?.groups ?? []) as { id: string }[];
  if (groups.length > 0) {
    await page.getByTestId(`group-delete-${groups[0].id}`).click();
    const del = page.getByTestId('group-delete-modal');
    await check('удаление группы', del, '.gd-footer');
    await close(del);
  } else {
    test.info().annotations.push({ type: 'note', description: 'групп нет: удаление не проверено' });
  }

  // узлы: настройки подписки (через порталируемое меню) и правка узла
  await openTab(page, 'nodes', 'nodes-tab');
  await page.getByTestId(`nodes-source-menu-${sub!.id}`).click();
  await page.getByTestId(`nodes-settings-${sub!.id}`).click();
  const settings = page.getByTestId('nodes-settings-modal');
  await check('настройки подписки', settings, '.ss-footer');
  await close(settings);
  const toggle = page.getByTestId('nodes-source-my').locator('.sc-expand');
  if ((await toggle.getAttribute('aria-expanded')) !== 'true') await toggle.click();
  await page
    .locator('.node-row')
    .filter({ hasText: `:${port}` })
    .first()
    .locator('[data-testid^="nodes-edit-"]')
    .click();
  const edit = page.getByTestId('nodes-edit-modal');
  await expect(edit.getByTestId('nodes-edit-text')).toBeVisible({ timeout: T.action });
  // предпросмотр исходного текста закончился: закрытие раньше обрывает его запрос
  await expect(edit.getByTestId('nodes-edit-save')).toBeEnabled({ timeout: T.action });
  await check('правка узла', edit, '.ne-footer');
  await close(edit);

  await resetDraft(page);
  return problems;
}

test(
  'dialogs: 390 px — кнопки подвала не ниже 44 px',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'высота кнопок подвала диалогов на 390 px не зависит от активного ядра; covered-by: editor-mobile sheet-close vp:390'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    const problems = await footerProblems(page, 390, 844);
    expect(problems, problems.join('\n')).toEqual([]);
    await guard.assertClean();
  }
);

interface TouchPoint {
  x: number;
  y: number;
}

/** Последовательность точек касания через CDP с опциональной паузой и типом завершения. */
async function touchSwipePath(
  cdp: CDPSession,
  path: TouchPoint[],
  opts: {
    endType?: 'touchEnd' | 'touchCancel' | 'hold';
    stepDelayMs?: number;
  } = {}
): Promise<void> {
  const { endType = 'touchEnd', stepDelayMs = 16 } = opts;
  if (path.length === 0) return;
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [path[0]] });
  for (let i = 1; i < path.length; i++) {
    if (stepDelayMs > 0) await new Promise((resolve) => setTimeout(resolve, stepDelayMs));
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [path[i]] });
  }
  if (endType !== 'hold') {
    await cdp.send('Input.dispatchTouchEvent', { type: endType, touchPoints: [] });
  }
}

function linearPoints(from: TouchPoint, to: TouchPoint, steps = 6): TouchPoint[] {
  const pts: TouchPoint[] = [from];
  for (let i = 1; i <= steps; i++) {
    pts.push({
      x: from.x + ((to.x - from.x) * i) / steps,
      y: from.y + ((to.y - from.y) * i) / steps
    });
  }
  return pts;
}

test.describe('касание', () => {
  test.use({ hasTouch: true });

  test(
    'dialogs: касание на 1024 px — кнопки подвала не ниже 44 px',
    {
      tag: ONE_CORE_TAG,
      annotation: {
        type: ONE_CORE_ANNOTATION,
        description:
          'высота кнопок подвала диалогов на касании 1024 px не зависит от активного ядра; covered-by: editor-mobile sheet-close vp:390'
      }
    },
    async ({ page }) => {
      const guard = attachConsoleGuard(page);
      const problems = await footerProblems(page, 1024, 768);
      const coarse = await page.evaluate(() => matchMedia('(pointer: coarse)').matches);
      expect(coarse, 'эмуляция касания включает (pointer: coarse)').toBe(true);
      expect(problems, problems.join('\n')).toEqual([]);
      await guard.assertClean();
    }
  );

  test(
    'dialogs: 390 px — жест нижнего листа, клавиатура и reduced motion',
    {
      tag: ONE_CORE_TAG,
      annotation: {
        type: ONE_CORE_ANNOTATION,
        description:
          'жесты нижнего листа, клавиатура и reduced motion на 390 px не зависят от активного ядра; covered-by: editor-mobile sheet-close vp:390'
      }
    },
    async ({ page }) => {
      const guard = attachConsoleGuard(page);
      const cdp = await page.context().newCDPSession(page);
      try {
        await page.setViewportSize({ width: 390, height: 844 });
        await startPage(page);
        await resetDraft(page);
        await addToDraft(page, BAD_SUB);
        const sub = (await listSources(page)).find((s) => s.host === 'sub.invalid');
        expect(sub, 'подписка из черновика').toBeTruthy();

        await openTab(page, 'nodes', 'nodes-tab');
        const trigger = page.getByTestId(`nodes-source-menu-${sub!.id}`);
        const modal = page.getByTestId('nodes-settings-modal');

        const openSettingsSheet = async () => {
          await trigger.click();
          await page.getByTestId(`nodes-settings-${sub!.id}`).click();
          await expect(modal).toBeVisible({ timeout: T.action });
          await settleMotion(page);
        };

        const headerAnchor = async (): Promise<TouchPoint> => {
          const box = await modal.locator('.modal-header').boundingBox();
          expect(box, 'шапка нижнего листа имеет геометрию').toBeTruthy();
          return { x: box!.x + box!.width / 2, y: box!.y + box!.height / 2 };
        };

        // 1. Touch: частичный свайп меняет data-dragging и скрам, затем возвращается в покой
        await openSettingsSheet();
        const start1 = await headerAnchor();
        await touchSwipePath(cdp, linearPoints(start1, { x: start1.x, y: start1.y + 44 }, 5), {
          endType: 'hold'
        });
        await page.waitForTimeout(40);
        const midDrag = await modal.evaluate((el) => {
          const backdrop = el.parentElement;
          const scrim = backdrop?.style.getPropertyValue('--sheet-scrim-opacity') ?? '';
          return {
            dragging: backdrop?.getAttribute('data-dragging') ?? null,
            scrimOpacity: scrim ? Number.parseFloat(scrim) : 1,
            transform: el.style.transform
          };
        });
        expect(midDrag.dragging, 'во время перетаскивания выставлен data-dragging').toBe('true');
        expect(midDrag.scrimOpacity, 'подложка светлеет пропорционально прогрессу').toBeLessThan(1);
        expect(midDrag.transform, 'контейнер следует за пальцем по Y').toContain('translateY(');
        await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
        await settleMotion(page);
        await expect(modal, 'короткий свайп возвращает лист на место').toBeVisible();
        const afterCancel = await modal.evaluate((el) => {
          const backdrop = el.parentElement;
          return {
            dragging: backdrop?.getAttribute('data-dragging') ?? null,
            scrim: backdrop?.style.getPropertyValue('--sheet-scrim-opacity') ?? ''
          };
        });
        expect(afterCancel.dragging).toBeNull();
        expect(afterCancel.scrim).toBe('');

        // 2. Touch: реверс движения обратно вверх отменяет закрытие
        const start2 = await headerAnchor();
        const reversePath = [
          ...linearPoints(start2, { x: start2.x, y: start2.y + 120 }, 5),
          ...linearPoints(
            { x: start2.x, y: start2.y + 120 },
            { x: start2.x, y: start2.y + 45 },
            4
          ).slice(1)
        ];
        await touchSwipePath(cdp, reversePath, { endType: 'touchEnd' });
        await settleMotion(page);
        await expect(modal, 'реверс пальца вверх отменяет закрытие').toBeVisible();

        // 3. Touch: системное прерывание touchCancel отменяет закрытие
        const start3 = await headerAnchor();
        await touchSwipePath(cdp, linearPoints(start3, { x: start3.x, y: start3.y + 120 }, 5), {
          endType: 'touchCancel'
        });
        await settleMotion(page);
        await expect(modal, 'touchCancel отменяет закрытие листа').toBeVisible();

        // 4. Touch: гард при фокусе поля ввода и состоянии data-keyboard-open
        const firstInput = modal.locator('input.input').first();
        await firstInput.fill('keep-value');
        await firstInput.focus();
        await modal.evaluate((el) => {
          el.parentElement?.setAttribute('data-keyboard-open', 'true');
        });
        const handleOpacityKb = await modal
          .locator('.modal-header')
          .evaluate((header) => getComputedStyle(header, '::before').opacity);
        expect(handleOpacityKb, 'при открытой клавиатуре ручка свайпа скрыта').toBe('0');
        const start4 = await headerAnchor();
        await touchSwipePath(cdp, linearPoints(start4, { x: start4.x, y: start4.y + 140 }, 6), {
          endType: 'touchEnd'
        });
        await expect(modal, 'свайп при фокусе ввода не закрывает диалог').toBeVisible();
        await expect(firstInput).toHaveValue('keep-value');
        await modal.evaluate((el) => {
          el.parentElement?.removeAttribute('data-keyboard-open');
          if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
        });

        // 5. Touch: полный свайп вниз за порог закрывает лист и снимает drawer-locked
        const start5 = await headerAnchor();
        await touchSwipePath(cdp, linearPoints(start5, { x: start5.x, y: start5.y + 150 }, 6), {
          endType: 'touchEnd'
        });
        await expect(modal, 'свайп вниз за порог закрывает лист').toHaveCount(0, {
          timeout: T.action
        });
        const lockedAfterSwipe = await page.evaluate(() =>
          document.body.classList.contains('drawer-locked')
        );
        expect(lockedAfterSwipe, 'после закрытия свайпом снят body.drawer-locked').toBe(false);

        // 6. Keyboard: фокус удерживается внутри диалога по Tab/Shift+Tab, Escape возвращает фокус на триггер
        await openSettingsSheet();
        const focusedInside = async () =>
          modal.evaluate((el) => el.contains(document.activeElement));
        expect(await focusedInside(), 'начальный фокус находится внутри диалога').toBe(true);
        await page.keyboard.press('Tab');
        expect(await focusedInside(), 'Tab удерживает фокус внутри диалога').toBe(true);
        await page.keyboard.press('Shift+Tab');
        expect(await focusedInside(), 'Shift+Tab удерживает фокус внутри диалога').toBe(true);
        await page.keyboard.press('Escape');
        await expect(modal, 'Escape закрывает нижний лист').toHaveCount(0, { timeout: T.action });
        const focusReturned = await trigger.evaluate((el) => document.activeElement === el);
        expect(focusReturned, 'после Escape фокус возвращён на кнопку-триггер').toBe(true);

        // 7. Reduced motion: 1ms/0s длительности и мгновенный коммит свайпа без задержки уезда
        await page.emulateMedia({ reducedMotion: 'reduce' });
        await page.evaluate(() => {
          localStorage.setItem('animations', 'false');
          document.documentElement.setAttribute('data-motion', 'reduced');
        });
        await openSettingsSheet();
        const motionCss = await modal.evaluate((el) => {
          const backdrop = el.parentElement;
          const header = el.querySelector('.modal-header');
          return {
            modalAnim: getComputedStyle(el).animationDuration,
            scrimTrans: backdrop ? getComputedStyle(backdrop, '::before').transitionDuration : '',
            handleTrans: header ? getComputedStyle(header, '::before').transitionDuration : ''
          };
        });
        expect(motionCss.modalAnim, 'reduced motion гасит анимацию появления листа').toBe('0.001s');
        expect(motionCss.scrimTrans, 'reduced motion обнуляет переход скрама').toBe('0s');
        expect(motionCss.handleTrans, 'reduced motion обнуляет переход ручки').toBe('0s');
        const startRm = await headerAnchor();
        await touchSwipePath(cdp, linearPoints(startRm, { x: startRm.x, y: startRm.y + 150 }, 6), {
          endType: 'touchEnd'
        });
        await expect(modal, 'при reduced motion свайп закрывает лист без задержки').toHaveCount(0, {
          timeout: T.action
        });
        await guard.assertClean();
      } finally {
        await page.emulateMedia({ reducedMotion: 'no-preference' }).catch(() => {});
        await page
          .evaluate(() => {
            localStorage.removeItem('animations');
            document.documentElement.removeAttribute('data-motion');
          })
          .catch(() => {});
        await cdp.detach().catch(() => {});
        await resetDraft(page).catch(() => {});
      }
    }
  );
});
