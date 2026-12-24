// e2e-pages: proxies traffic
// router-area: routing
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { test, expect, type Browser, type Locator, type Page } from '@playwright/test';
import { axeSevere } from './lib/axe';
import { attachConsoleGuard } from './lib/console';
import { T } from './lib/env';
import { ONE_CORE_ANNOTATION, ONE_CORE_TAG, SLOW_ANNOTATION } from './lib/known';
import { settleMotion } from './lib/motion';
import { switchThemeInPlace } from './lib/pages';
import { escapeRe } from './lib/regex';
import {
  addToDraft,
  api,
  nodeLink,
  randomPort,
  resetDraft,
  waitApplyIdle,
  withPanel
} from './lib/nodes-api';
import {
  myEntryIds,
  restoreRouting,
  routingInfo,
  takeAndApply,
  type RoutingStand
} from './lib/routing-api';

// Расписание в карточке группы на «Прокси» (фазы 152 и 163, SPX-02, PRX2-04):
// Progressive Disclosure пустых секций расписания/лимитов (компактные триггеры без пустого
// короба), окно, покрывающее время роутера, строка «По расписанию до», конфликт окон, подсказка
// окна через полночь, удаление с подтверждением и сворачивание секции, перехват выбором другого
// узла и «Вернуть расписание», переход «Задать лимит» на «Трафик → Лимиты» и axe карточки,
// плоской секции расписания и модалки в обеих темах. Подготовка одна на спек: два узла «Моих
// узлов» на портах, где сервер не слушает, ручная группа и группа «авто», взятие маршрутизации и
// «Применить». Время окон — по часам роутера из вида «Прокси». В конце стенд возвращается: окна
// удаляются, группы и узлы убираются, маршрутизация отпускается, если не была взята, черновик
// сбрасывается. Ответы сети не подменяются; в сообщения провалов попадают только testId и коды,
// без имён узлов. На 390 px axe-тест замеряет цели касания 44 px раскрытой карточки (включая
// триггеры `+ Расписание` / `+ Лимит`), плоской секции шести неактивных окон и модалки окна
// (пробел G-152-1) и то, что зоны касания соседних целей не пересекаются (пробел G-152-4).

const PREFIX = 'RTSC-';

const stand: RoutingStand = { groupIds: [], myBefore: [], wasManaged: false };
let manualId = '';
let autoId = '';
let standRead = false;
// Окна, созданные сценариями: удаляются в конце теста и ещё раз в afterAll
const windows = new Set<string>();

test.describe.configure({ mode: 'serial' });

interface RtMember {
  member: string;
  kind: 'group' | 'node' | 'direct' | 'reject';
}

interface RtWindow {
  id: string;
  member: string;
  active: boolean;
}

interface RtGroup {
  id: string;
  current: string;
  members: RtMember[];
  schedule: RtWindow[];
  hold?: { kind?: string; window?: string };
}

interface RouterClock {
  /** Unix, секунды. */
  now: number;
  /** Смещение пояса роутера от UTC, секунды. */
  offset: number;
}

const LOCALES = ['ru', 'en'].map(
  (lang) =>
    JSON.parse(
      readFileSync(
        fileURLToPath(new URL(`../../src/locales/${lang}.json`, import.meta.url)),
        'utf8'
      )
    ) as Record<string, string>
);

/**
 * Текст ключа на обоих языках (язык панели стенда заранее неизвестен); параметры {…} —
 * любой текст. exact — строка целиком.
 */
function say(key: string, exact = false): RegExp {
  const parts = LOCALES.map((l) => {
    const text = l[key];
    if (!text) throw new Error(`ключа ${key} нет в словаре`);
    return escapeRe(text).replace(/\\\{\w+\\\}/g, '.*?');
  });
  const body = `(${parts.join('|')})`;
  return new RegExp(exact ? `^${body}$` : body);
}

/** Вид «Прокси»: группа и часы роутера из GET /api/configlayer/proxies. */
async function runtimeView(page: Page, id: string): Promise<{ g: RtGroup; clock: RouterClock }> {
  const view = await api(page, 'GET', '/api/configlayer/proxies');
  expect(view.status, 'GET /api/configlayer/proxies').toBe(200);
  const g = ((view.data?.groups ?? []) as RtGroup[]).find((x) => x.id === id);
  expect(g, `группа ${id} в виде /api/configlayer/proxies`).toBeTruthy();
  const c = (view.data?.clock ?? {}) as { now?: number; offset?: number };
  return {
    g: { ...g!, current: g!.current ?? '', members: g!.members ?? [], schedule: g!.schedule ?? [] },
    clock: { now: Number(c.now ?? 0), offset: Number(c.offset ?? 0) }
  };
}

/** Индексы узлов группы по виду (testId плитки — proxy-node-<группа>-<индекс>). */
function nodeIndexes(g: RtGroup): number[] {
  return g.members.flatMap((m, i) => (m.kind === 'node' ? [i] : []));
}

const hhmm = (min: number) => {
  const m = ((min % 1440) + 1440) % 1440;
  return `${String(Math.floor(m / 60)).padStart(2, '0')}:${String(m % 60).padStart(2, '0')}`;
};

/**
 * Окно, покрывающее текущее время роутера: сегодня (0 — понедельник), «С» на час раньше, «По»
 * на час позже. У полуночи окно идёт через полночь, и оно ставится на все дни: так оно
 * покрывает время роутера и вчерашним продолжением.
 */
function coveringWindow(clock: RouterClock): { days: number[]; from: string; to: string } {
  const local = new Date((clock.now + clock.offset) * 1000);
  const min = local.getUTCHours() * 60 + local.getUTCMinutes();
  const today = (local.getUTCDay() + 6) % 7;
  const nearMidnight = min < 60 || min >= 23 * 60;
  return {
    days: nearMidnight ? [0, 1, 2, 3, 4, 5, 6] : [today],
    from: hhmm(min - 60),
    to: hhmm(min + 60)
  };
}

/** Окно через API (как модалка): возвращает его ID. */
async function saveWindow(
  page: Page,
  member: string,
  times: { days: number[]; from: string; to: string }
): Promise<string> {
  const res = await api(page, 'POST', '/api/configlayer/routing/schedule/save', {
    group: manualId,
    window: { id: '', member, enabled: true, ...times }
  });
  expect(res.status, 'POST routing/schedule/save').toBe(200);
  const id = String(res.data?.id ?? '');
  expect(id, 'ID окна').not.toBe('');
  windows.add(id);
  return id;
}

/** Удаляет окна сценариев; ошибки уборки не роняют тест. */
async function dropWindows(page: Page): Promise<void> {
  for (const id of [...windows]) {
    const res = await api(page, 'POST', '/api/configlayer/routing/schedule/delete', {
      group: manualId,
      id
    }).catch(() => null);
    if (res && (res.status === 200 || res.status === 404)) windows.delete(id);
  }
}

async function openProxies(page: Page, hash = '#/proxies', width = 1440): Promise<void> {
  await page.setViewportSize({ width, height: width <= 480 ? 844 : 900 });
  await page.goto(`/${hash}`, { timeout: T.page, waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('proxies-layer-page')).toBeVisible({ timeout: T.page });
}

/** Карточка группы раскрыта. */
async function expandCard(page: Page, id: string) {
  const card = page.getByTestId(`proxy-group-${id}`);
  await expect(card, `proxy-group-${id}`).toBeVisible({ timeout: T.page });
  const head = card.locator('.pc-toggle').first();
  if ((await head.getAttribute('aria-expanded')) !== 'true') {
    await card.locator('.pc-name').first().click();
  }
  await expect(head).toHaveAttribute('aria-expanded', 'true', { timeout: T.action });
  return card;
}

/** Дни модалки окна: чипы нажимаются, пока набор не совпадёт с нужным. */
async function setDays(page: Page, days: number[]): Promise<void> {
  for (let d = 0; d < 7; d++) {
    const chip = page.getByTestId(`schedule-window-day-${d}`);
    const pressed = (await chip.getAttribute('aria-pressed')) === 'true';
    if (pressed !== days.includes(d)) await chip.click();
    await expect(chip).toHaveAttribute('aria-pressed', String(days.includes(d)));
  }
}

/**
 * Цели касания ниже 44 px внутри scope: «подпись ширинаxвысота». Правило — как у
 * expectTouchTargets в config-setup, цель 44 px по UI-SPEC 152: кнопки, ссылки-кнопки, поля и
 * переключатели (label.toggle-switch — нативный флажок внутри скрыт 0×0); у кнопок, ссылок и
 * переключателей цель — большее из рамки и зоны ::after, у тех, что без .btn, меряется и
 * ширина; у полей — только высота. Подпись — testId, классы или тег: текст, aria-label и title
 * (имена узлов и лимитов) в отчёт не попадают.
 */
async function touchTargetsBelow44(scope: Locator): Promise<string[]> {
  await settleMotion(scope.page());
  return scope
    .locator('button, a.btn, a.pc-trigger-link, select, input, label.toggle-switch')
    .evaluateAll((els) =>
      els
        .filter((el) => el.getClientRects().length > 0)
        .filter(
          (el) =>
            !(el instanceof HTMLInputElement && ['checkbox', 'radio', 'hidden'].includes(el.type))
        )
        .map((el, i) => {
          const rect = el.getBoundingClientRect();
          let h = rect.height;
          let w = rect.width;
          const tag = el.tagName.toLowerCase();
          const target = tag === 'button' || tag === 'a' || el.classList.contains('toggle-switch');
          if (target) {
            const zone = getComputedStyle(el, '::after');
            if (zone.content !== 'none' && zone.position === 'absolute') {
              const zh = parseFloat(zone.height);
              const zw = parseFloat(zone.width);
              if (Number.isFinite(zh)) h = Math.max(h, zh);
              if (Number.isFinite(zw)) w = Math.max(w, zw);
            }
          }
          const classes = [...el.classList].slice(0, 2);
          const label =
            el.getAttribute('data-testid') ??
            (classes.length ? `.${classes.join('.')}` : `${tag}#${i}`);
          return {
            label,
            h: Math.round(h),
            w: Math.round(w),
            low: h < 43.5 || (target && !el.classList.contains('btn') && w < 43.5)
          };
        })
        .filter((b) => b.low)
        .map(({ label, w, h }) => `${label} ${w}x${h}`)
    );
}

/**
 * Пары целей касания внутри scope, чьи зоны пересекаются: «подпись × подпись ширинаxвысота»
 * (размер пересечения). Цели — те же, что у touchTargetsBelow44; прямоугольник цели — большее
 * из рамки и зоны ::after с центром в центре рамки: зоны проекта центрированы (tap-zone-44 и
 * общий список зон в global.css — через translate(-50%, -50%), переключатель — симметричным
 * inset). Пара, где одна цель содержит другую, не сравнивается; пересечение больше 0,5 px по
 * обеим осям — провал, допуск как у замера размера. Подпись — testId (у переключателя без
 * своего — testId вложенного флажка), классы или тег: текст, aria-label и title (имена узлов и
 * лимитов) в отчёт не попадают. Пробел G-152-4: замер размера пересечений не видит.
 */
async function touchZonesOverlapping(scope: Locator): Promise<string[]> {
  await settleMotion(scope.page());
  return scope
    .locator('button, a.btn, a.pc-trigger-link, select, input, label.toggle-switch')
    .evaluateAll((els) => {
      const targets = els
        .filter((el) => el.getClientRects().length > 0)
        .filter(
          (el) =>
            !(el instanceof HTMLInputElement && ['checkbox', 'radio', 'hidden'].includes(el.type))
        )
        .map((el, i) => {
          const rect = el.getBoundingClientRect();
          let w = rect.width;
          let h = rect.height;
          const tag = el.tagName.toLowerCase();
          const toggle = el.classList.contains('toggle-switch');
          if (tag === 'button' || tag === 'a' || toggle) {
            const zone = getComputedStyle(el, '::after');
            if (zone.content !== 'none' && zone.position === 'absolute') {
              const zw = parseFloat(zone.width);
              const zh = parseFloat(zone.height);
              if (Number.isFinite(zw)) w = Math.max(w, zw);
              if (Number.isFinite(zh)) h = Math.max(h, zh);
            }
          }
          const cx = rect.left + rect.width / 2;
          const cy = rect.top + rect.height / 2;
          const classes = [...el.classList].slice(0, 2);
          const label =
            el.getAttribute('data-testid') ??
            (toggle ? el.querySelector('input')?.getAttribute('data-testid') : null) ??
            (classes.length ? `.${classes.join('.')}` : `${tag}#${i}`);
          return {
            el,
            label,
            left: cx - w / 2,
            right: cx + w / 2,
            top: cy - h / 2,
            bottom: cy + h / 2
          };
        });
      const out: string[] = [];
      for (let a = 0; a < targets.length; a++) {
        for (let b = a + 1; b < targets.length; b++) {
          const p = targets[a];
          const q = targets[b];
          if (p.el.contains(q.el) || q.el.contains(p.el)) continue;
          const ox = Math.min(p.right, q.right) - Math.max(p.left, q.left);
          const oy = Math.min(p.bottom, q.bottom) - Math.max(p.top, q.top);
          if (ox > 0.5 && oy > 0.5) {
            out.push(`${p.label} × ${q.label} ${Math.round(ox)}x${Math.round(oy)}`);
          }
        }
      }
      return out;
    });
}

async function prepare(browser: Browser): Promise<void> {
  await withPanel(browser, async (page) => {
    await resetDraft(page);
    stand.wasManaged = (await routingInfo(page)).desired;
    stand.myBefore = await myEntryIds(page);
    standRead = true;
    const port = randomPort();
    await addToDraft(
      page,
      [
        nodeLink('vless_ws.txt', port, `${PREFIX}a`),
        nodeLink('trojan_grpc.txt', port + 1, `${PREFIX}b`)
      ].join('\n')
    );
    const save = async (group: Record<string, unknown>): Promise<string> => {
      const res = await api(page, 'POST', '/api/configlayer/routing/groups/save', {
        revision: (await routingInfo(page)).revision,
        group: {
          id: '',
          mode: 'manual',
          sources: { all: false, ids: ['my'] },
          include: [PREFIX],
          exclude: [],
          regex: false,
          picks: [],
          members: [],
          reserve: '',
          ...group
        }
      });
      expect(res.status, 'сохранение группы').toBe(200);
      const id = String((res.data?.group as { id?: string } | undefined)?.id ?? '');
      expect(id, 'идентификатор группы').not.toBe('');
      return id;
    };
    manualId = await save({ name: 'RT Расписание' });
    stand.groupIds = [manualId];
    autoId = await save({ name: 'RT Расписание авто', mode: 'auto' });
    stand.groupIds = [autoId, manualId];
    await takeAndApply(page);
    // признак «применена» бэкенд ставит только ручным группам; «авто» должна быть в списке
    const groups = (await routingInfo(page)).groups;
    expect(groups.find((g) => g.id === manualId)?.applied, 'ручная группа теста применена').toBe(
      true
    );
    expect(
      groups.some((g) => g.id === autoId),
      'группа «авто» теста есть в списке'
    ).toBe(true);
    const { g } = await runtimeView(page, manualId);
    expect(nodeIndexes(g).length, 'два узла в ручной группе').toBe(2);
  });
}

test.beforeAll(async ({ browser }) => {
  // сброс черновика, узлы, две группы, взятие маршрутизации и «Применить» с перезапуском ядра
  test.setTimeout(T.save * 8);
  await withPanel(browser, (page) => resetDraft(page));
  await prepare(browser);
});

test.afterAll(async ({ browser }) => {
  test.setTimeout(T.save * 6);
  try {
    if (standRead) {
      await withPanel(browser, async (page) => {
        await dropWindows(page);
        await restoreRouting(page, stand);
      });
    }
  } finally {
    await withPanel(browser, async (page) => {
      await waitApplyIdle(page, 'перед сбросом черновика');
      await resetDraft(page);
    });
  }
});

test(
  'proxies-schedule: окно в карточке — добавление, пересечение, через полночь, удаление',
  {
    tag: ONE_CORE_TAG,
    annotation: [
      {
        type: SLOW_ANNOTATION,
        description:
          'выбор узла арбитром при входе в окно и возврат при удалении: Xray перезапускается'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'логика окон расписания в карточке прокси не зависит от ядра; covered-by: routing: взятие и отпускание'
      }
    ]
  },
  async ({ page }) => {
    test.setTimeout(T.save * 4);
    const guard = attachConsoleGuard(page);
    try {
      await openProxies(page, `#/proxies?group=${manualId}`);
      await expandCard(page, manualId);
      const block = page.getByTestId(`proxy-group-schedule-${manualId}`);
      const addTrigger = page.getByTestId(`proxy-group-schedule-add-${manualId}`);
      // PRX2-04: до создания первого окна пустого короба расписания нет — виден только триггер
      await expect(block).toHaveCount(0);
      await expect(addTrigger).toBeVisible({ timeout: T.page });
      await expect(page.getByTestId(`proxy-group-state-${manualId}`)).toHaveCount(0);

      const { g, clock } = await runtimeView(page, manualId);
      const [, idxB] = nodeIndexes(g);
      const memberB = g.members[idxB].member;
      const cover = coveringWindow(clock);

      // «Добавить окно»: узел B, день и время роутера ±1 ч
      await addTrigger.click();
      const modal = page.getByTestId('schedule-window-modal');
      await expect(modal).toBeVisible({ timeout: T.action });
      await page.getByTestId('schedule-window-member').selectOption(memberB);
      await setDays(page, cover.days);
      await page.getByTestId('schedule-window-from').fill(cover.from);
      await page.getByTestId('schedule-window-to').fill(cover.to);
      await expect(page.getByTestId('schedule-window-overlap')).toHaveCount(0);
      const saveResp = page.waitForResponse(
        (r) =>
          r.request().method() === 'POST' &&
          r.url().includes('/api/configlayer/routing/schedule/save'),
        { timeout: T.save }
      );
      await page.getByTestId('schedule-window-save').click();
      expect((await saveResp).status(), 'POST routing/schedule/save').toBe(200);
      await expect(modal).toHaveCount(0, { timeout: T.action });

      const saved = (await runtimeView(page, manualId)).g.schedule;
      expect(saved.length, 'окно в виде группы').toBe(1);
      const first = saved[0].id;
      windows.add(first);
      await expect(block).toBeVisible({ timeout: T.action });
      await expect(page.getByTestId(`proxy-group-schedule-clock-${manualId}`)).toContainText(
        /\d{2}:\d{2}/
      );
      await expect(page.getByTestId(`proxy-group-schedule-window-${first}`)).toBeVisible({
        timeout: T.action
      });

      // Окно покрывает время роутера: арбитр держит группу, строка «По расписанию до HH:MM»
      const state = page.getByTestId(`proxy-group-state-${manualId}`);
      await expect(state).toContainText(say('proxies.rt.sched.state_active'), {
        timeout: T.save
      });
      await expect(state).toContainText(/\d{2}:\d{2}/);
      await expect
        .poll(async () => (await runtimeView(page, manualId)).g.current, {
          message: 'выбран узел окна',
          timeout: T.save
        })
        .toBe(memberB);

      // Второе окно на те же дни и время: конфликт блокирует «Сохранить окно»
      await page.getByTestId(`proxy-group-schedule-add-${manualId}`).click();
      await expect(modal).toBeVisible({ timeout: T.action });
      await setDays(page, cover.days);
      await page.getByTestId('schedule-window-from').fill(cover.from);
      await page.getByTestId('schedule-window-to').fill(cover.to);
      const overlap = page.getByTestId('schedule-window-overlap');
      await expect(overlap).toBeVisible({ timeout: T.action });
      await expect(overlap).toHaveAttribute('role', 'alert');
      await expect(overlap).toContainText(say('proxies.rt.sched.err_overlap'));
      await expect(page.getByTestId('schedule-window-save')).toBeDisabled();

      // «По» не позже «С»: окно закончится на следующий день
      await page.getByTestId('schedule-window-from').fill('23:00');
      await page.getByTestId('schedule-window-to').fill('01:00');
      await expect(modal).toContainText(say('proxies.rt.sched.hint_overnight'), {
        timeout: T.action
      });

      // Закрыть без сохранения: второго окна нет
      await modal.getByRole('button', { name: say('proxies.rt.sched.cancel', true) }).click();
      await expect(modal).toHaveCount(0, { timeout: T.action });
      expect((await runtimeView(page, manualId)).g.schedule.length, 'окно одно').toBe(1);

      // Удаление через подтверждение: «Оставить окно» ничего не меняет
      const dialog = page.getByRole('dialog');
      await page.getByTestId(`proxy-group-schedule-delete-${first}`).click();
      await expect(
        dialog.getByRole('button', { name: say('proxies.rt.sched.delete_confirm', true) })
      ).toBeVisible({ timeout: T.action });
      await dialog
        .getByRole('button', { name: say('proxies.rt.sched.delete_cancel', true) })
        .click();
      await expect(dialog).toHaveCount(0, { timeout: T.action });
      await expect(page.getByTestId(`proxy-group-schedule-window-${first}`)).toBeVisible();

      await page.getByTestId(`proxy-group-schedule-delete-${first}`).click();
      await dialog
        .getByRole('button', { name: say('proxies.rt.sched.delete_confirm', true) })
        .click();
      await expect(dialog).toHaveCount(0, { timeout: T.save });
      windows.delete(first);
      await expect(page.getByTestId(`proxy-group-schedule-window-${first}`)).toHaveCount(0, {
        timeout: T.action
      });
      // PRX2-04: после удаления последнего окна секция сворачивается обратно в компактный триггер
      await expect(block).toHaveCount(0, { timeout: T.action });
      await expect(addTrigger).toBeVisible({ timeout: T.action });
      await expect(addTrigger, 'возврат фокуса на триггер + Расписание').toBeFocused({
        timeout: T.action
      });
      // Удержания больше нет: строка состояния исчезает
      await expect(state).toHaveCount(0, { timeout: T.save });

      // D-10 / PRX2-04: у группы «авто» узел выбирает ядро — нет ни секции расписания, ни триггера
      await expandCard(page, autoId);
      await expect(page.getByTestId(`proxy-group-schedule-${autoId}`)).toHaveCount(0);
      await expect(page.getByTestId(`proxy-group-schedule-add-${autoId}`)).toHaveCount(0);
      await guard.assertClean();
    } finally {
      await dropWindows(page);
    }
  }
);

test(
  'proxies-schedule: перехват и «Вернуть расписание»',
  {
    tag: ONE_CORE_TAG,
    annotation: [
      {
        type: SLOW_ANNOTATION,
        description: 'вход в окно, выбор плиткой и возврат расписания: Xray перезапускается трижды'
      },
      {
        type: ONE_CORE_ANNOTATION,
        description:
          'перехват и возврат расписания на странице прокси не зависит от ядра; covered-by: routing: взятие и отпускание'
      }
    ]
  },
  async ({ page }) => {
    test.setTimeout(T.save * 5);
    const guard = attachConsoleGuard(page);
    try {
      await openProxies(page, `#/proxies?group=${manualId}`);
      const card = await expandCard(page, manualId);
      const { g, clock } = await runtimeView(page, manualId);
      const [idxA, idxB] = nodeIndexes(g);
      const memberA = g.members[idxA].member;
      const memberB = g.members[idxB].member;

      // Окно на B действует сейчас
      await saveWindow(page, memberB, coveringWindow(clock));
      const state = page.getByTestId(`proxy-group-state-${manualId}`);
      await expect(state).toContainText(say('proxies.rt.sched.state_active'), {
        timeout: T.save
      });
      const tileA = card.getByTestId(`proxy-node-${manualId}-${idxA}`);
      const tileB = card.getByTestId(`proxy-node-${manualId}-${idxB}`);
      await expect(tileB).toHaveAttribute('aria-pressed', 'true', { timeout: T.save });

      // Выбор другого узла внутри окна — перехват до конца окна (D-04)
      const selectResp = page.waitForResponse(
        (r) =>
          r.request().method() === 'POST' && r.url().includes('/api/configlayer/routing/select'),
        { timeout: T.save }
      );
      await tileA.click();
      expect((await selectResp).status(), 'POST routing/select').toBe(200);
      await expect(
        page.locator('.toast').filter({ hasText: say('proxies.rt.sched.toast_override') })
      ).toBeVisible({ timeout: T.save });
      await expect(state).toContainText(say('proxies.rt.sched.state_override'), {
        timeout: T.save
      });
      await expect(state).toContainText(/\d{2}:\d{2}/);
      await expect(tileA).toHaveAttribute('aria-pressed', 'true', { timeout: T.save });
      expect((await runtimeView(page, manualId)).g.hold?.kind, 'удержание — перехват').toBe(
        'override'
      );

      // «Вернуть расписание»: группа снова на узле окна
      const restore = page.getByTestId(`proxy-group-restore-${manualId}`);
      await expect(restore).toBeVisible();
      await expect(restore).toHaveText(say('proxies.rt.sched.restore'));
      await restore.click();
      await expect(
        page.locator('.toast').filter({ hasText: say('proxies.rt.sched.toast_restored') })
      ).toBeVisible({ timeout: T.save });
      await expect(state).toContainText(say('proxies.rt.sched.state_active'), {
        timeout: T.save
      });
      await expect(restore).toHaveCount(0);
      await expect
        .poll(async () => (await runtimeView(page, manualId)).g.current, {
          message: 'группа вернулась на узел окна',
          timeout: T.save
        })
        .toBe(memberB);
      expect(memberA, 'узлы окна и перехвата разные').not.toBe(memberB);
      await guard.assertClean();
    } finally {
      await dropWindows(page);
    }
  }
);

test(
  'proxies-schedule: «Задать лимит» открывает форму на «Трафике»',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'переход «Задать лимит» с карточки прокси на вкладку трафика не зависит от ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await openProxies(page, `#/proxies?group=${manualId}`);
    // Ссылка есть, только пока на группу не действует ни один лимит (свой или общий)
    const limits = await api(page, 'GET', '/api/traffic/limits');
    expect(limits.status, 'GET /api/traffic/limits').toBe(200);
    const list = (limits.data?.limits ?? []) as { target_type: string; target_id: string }[];
    const before = list.length;
    test.skip(
      list.some((l) => l.target_type === 'all' || l.target_id === manualId),
      'на стенде есть общий лимит: у группы нет ссылки «Задать лимит»'
    );
    await expandCard(page, manualId);
    // PRX2-04: без лимитов пустого короба GroupQuota нет, отображается компактный триггер
    await expect(page.getByTestId(`proxy-group-quota-${manualId}`)).toHaveCount(0);
    const set = page.getByTestId(`proxy-group-quota-set-${manualId}`);
    await expect(set).toBeVisible({ timeout: T.page });
    await expect(set).toHaveText(say('proxies.rt.quota.trigger_add'));
    // уход со страницы обрывает опрос «Прокси» самой панелью: «Прокси» проверяется до перехода,
    // «Трафик» — своим сборщиком после него
    await guard.assertClean();
    await set.click();
    const trafficGuard = attachConsoleGuard(page);
    await expect
      .poll(() => page.evaluate(() => window.location.hash), { timeout: T.page })
      .toBe(`#/traffic?tab=limits&new=1&group=${encodeURIComponent(manualId)}`);
    await expect(page.getByTestId('traffic-tab-limits')).toHaveAttribute('aria-selected', 'true', {
      timeout: T.page
    });
    const modal = page.getByTestId('traffic-limit-modal');
    await expect(modal).toBeVisible({ timeout: T.page });
    // Цель формы — группа карточки (D-17)
    await expect(page.getByTestId('traffic-limit-field-target')).toHaveValue(manualId, {
      timeout: T.action
    });
    await modal.getByRole('button', { name: say('traffic.limits.cancel', true) }).click();
    await expect(modal).toHaveCount(0, { timeout: T.action });
    const after = await api(page, 'GET', '/api/traffic/limits');
    expect(((after.data?.limits ?? []) as unknown[]).length, 'лимит не создан').toBe(before);
    await trafficGuard.assertClean();
  }
);

async function checkEmptyCardAxe(page: Page, width: number, problems: string[]): Promise<void> {
  const card = await expandCard(page, manualId);
  await expect(page.getByTestId(`proxy-group-schedule-${manualId}`)).toHaveCount(0);
  await expect(page.getByTestId(`proxy-group-schedule-add-${manualId}`)).toBeVisible({
    timeout: T.page
  });
  await expect(card.locator('.skeleton')).toHaveCount(0, { timeout: T.page });
  for (const theme of ['dark', 'light'] as const) {
    await switchThemeInPlace(page, theme);
    expect(
      await page.evaluate(() => document.documentElement.getAttribute('data-theme')),
      `${width} px, ${theme}: применена тема`
    ).toBe(theme);
    if (width === 390) {
      expect(
        await page.evaluate(() => document.documentElement.dataset.density),
        `${theme}: на 390 px авто-плотность compact`
      ).toBe('compact');
      for (const v of await touchTargetsBelow44(card)) {
        problems.push(`390 px ${theme}, касание карточки: ${v}`);
      }
      for (const v of await touchZonesOverlapping(card)) {
        problems.push(`390 px ${theme}, пересечение зон касания карточки: ${v}`);
      }
      const wide = await page.evaluate(() => ({
        scroll: document.documentElement.scrollWidth,
        inner: window.innerWidth
      }));
      if (wide.scroll > wide.inner + 1) {
        problems.push(`390 px ${theme}: scrollWidth ${wide.scroll} шире окна ${wide.inner}`);
      }
    }
    for (const v of await axeSevere(page, `[data-testid="proxy-group-${manualId}"]`)) {
      problems.push(`${width} px ${theme}, карточка: ${v}`);
    }
  }
}

async function checkScheduleModalAxe(page: Page, width: number, problems: string[]): Promise<void> {
  await page.getByTestId(`proxy-group-schedule-add-${manualId}`).click();
  const modal = page.getByTestId('schedule-window-modal');
  await expect(modal).toBeVisible({ timeout: T.action });
  for (const theme of ['dark', 'light'] as const) {
    await switchThemeInPlace(page, theme);
    for (const v of await axeSevere(page, '.modal-container[role="dialog"]')) {
      problems.push(`${width} px ${theme}, модалка: ${v}`);
    }
    if (width === 390) {
      for (const v of await touchTargetsBelow44(page.locator('.modal-container[role="dialog"]'))) {
        problems.push(`390 px ${theme}, касание модалки окна: ${v}`);
      }
      for (const v of await touchZonesOverlapping(
        page.locator('.modal-container[role="dialog"]')
      )) {
        problems.push(`390 px ${theme}, пересечение зон касания модалки окна: ${v}`);
      }
    }
  }
  await modal.getByRole('button', { name: say('proxies.rt.sched.cancel', true) }).click();
  await expect(modal).toHaveCount(0, { timeout: T.action });
}

async function checkSixWindowsListAxe(page: Page, problems: string[]): Promise<void> {
  // Ветка списка: окон к этому шагу нет (предыдущие тесты их удаляют). Шесть окон на день
  // «сегодня + 3» по часам роутера (не сегодня, не вчера, не завтра), 01:00–01:30 …
  // 06:00–06:30: не пересекаются, не идут через полночь и сейчас не действуют — арбитр
  // узел не выбирает, ядро не перезапускается. Страница открывается заново, замер не
  // зависит от канала обновлений.
  try {
    const { g, clock } = await runtimeView(page, manualId);
    const member = g.members[nodeIndexes(g)[0]].member;
    const local = new Date((clock.now + clock.offset) * 1000);
    const day = (((local.getUTCDay() + 6) % 7) + 3) % 7;
    for (let h = 1; h <= 6; h++) {
      await saveWindow(page, member, {
        days: [day],
        from: hhmm(h * 60),
        to: hhmm(h * 60 + 30)
      });
    }
    await openProxies(page, `#/proxies?group=${manualId}`, 390);
    await expandCard(page, manualId);
    const listBlock = page.getByTestId(`proxy-group-schedule-${manualId}`);
    await expect(listBlock).toBeVisible({ timeout: T.page });
    await expect(page.getByTestId(`proxy-group-schedule-more-${manualId}`)).toBeVisible({
      timeout: T.page
    });
    await expect(listBlock.locator('[data-testid^="proxy-group-schedule-window-"]')).toHaveCount(
      5,
      { timeout: T.page }
    );
    // PRX2-04: плоская секция внутри карточки без боковой и верхней вложенной рамки
    const borders = await listBlock.evaluate((el) => {
      const s = getComputedStyle(el);
      return { left: s.borderLeftWidth, right: s.borderRightWidth, top: s.borderTopWidth };
    });
    if (borders.left !== '0px' || borders.right !== '0px' || borders.top !== '0px') {
      problems.push(
        `390 px, вложенная рамка блока расписания: left=${borders.left} right=${borders.right} top=${borders.top}`
      );
    }
    for (const v of await axeSevere(page, `[data-testid="proxy-group-schedule-${manualId}"]`)) {
      problems.push(`390 px, блок с окнами: ${v}`);
    }
    for (const v of await touchTargetsBelow44(listBlock)) {
      problems.push(`390 px, касание блока с окнами: ${v}`);
    }
    for (const v of await touchZonesOverlapping(listBlock)) {
      problems.push(`390 px, пересечение зон касания блока с окнами: ${v}`);
    }
  } finally {
    await dropWindows(page);
  }
  expect(windows.size, 'окна замера удалены').toBe(0);
}

test(
  'proxies-schedule axe: блок расписания и модалка, темы dark и light',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'проверка axe блока расписания и модалки не зависит от ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.page * 4);
    const guard = attachConsoleGuard(page);
    await page.addInitScript(() => localStorage.setItem('theme', 'dark'));
    const problems: string[] = [];
    for (const width of [390, 1280]) {
      await openProxies(page, `#/proxies?group=${manualId}`, width);
      await checkEmptyCardAxe(page, width, problems);
      await checkScheduleModalAxe(page, width, problems);
      if (width === 390) {
        await checkSixWindowsListAxe(page, problems);
      }
    }
    expect(problems, problems.join('\n')).toEqual([]);
    await guard.assertClean();
  }
);
