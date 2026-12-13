// e2e-pages: config/files
// router-area: configlayer
import { randomInt } from 'node:crypto';
import { existsSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { test, expect, type Browser, type Locator, type Page } from '@playwright/test';
import { attachConsoleGuard } from './lib/console';
import { RT, T } from './lib/env';
import { CORE_TAG } from './lib/known';
import { api, withPanel } from './lib/nodes-api';

// Запись во вкладке «Файлы» (#/config/files) настоящей панели и элементы, появляющиеся
// только при записи: окно подтверждения сохранения (SaveConfirm) и предупреждения Preflight.
// Проверка на 390 px в обеих темах и на обоих ядрах (Xray и Mihomo):
// - используются только временные пользовательские файлы (owner === 'user') с префиксом
//   FIXTURE_PREFIX (вне стоп-списка XKeen и без префикса xcp-), реальные конфиги не трогаются;
// - правка детерминированно вызывает предупреждения Preflight (preflight.dns_over_vless и
//   preflight.lan_rdp) и проверяет, что на 390×844 при открытом .preflight-warnings область
//   CodeMirror (.cm-content) сохраняет кликабельную высоту ≥ 80 px и принимает реальный клик;
// - исходное содержимое возвращается вторым сохранением, при сбое работает afterEach
//   (restorePending), а в afterAll фикстура удаляется вместе с резервными копиями.

test.describe.configure({ mode: 'serial' });

const THEMES = ['light', 'dark'] as const;
const VIEWPORT = { width: 390, height: 844 };

const XRAY_DIR = '/opt/etc/xray/configs';
const MIHOMO_DIR = '/opt/etc/mihomo';
// без слов стоп-списка XKeen и без префикса xcp- управляемых файлов
const FIXTURE_PREFIX = 'zz_e2e_preflight_';

interface CoreFixtureConfig {
  dir: string;
  initial: string;
  what: string;
  makeName: () => string;
  edit: (orig: string) => string;
}

function fixtureConfig(core: 'xray' | 'mihomo'): CoreFixtureConfig {
  if (core === 'xray') {
    return {
      dir: XRAY_DIR,
      initial: '{}\n',
      what: 'фикстура Xray',
      // подстрока routing в имени без ключа "routing" детерминированно даёт предупреждения Preflight
      makeName: () => `${FIXTURE_PREFIX}routing_${randomInt(100000, 1000000)}.json`,
      edit: () => '{\n\n}\n'
    };
  }
  return {
    dir: MIHOMO_DIR,
    initial: 'log-level: warning\n',
    what: 'фикстура Mihomo',
    // YAML без секции rules: детерминированно даёт предупреждения Preflight
    makeName: () => `${FIXTURE_PREFIX}${randomInt(100000, 1000000)}.yaml`,
    edit: (orig) =>
      orig.includes('log-level: warning')
        ? orig.replace('log-level: warning', 'log-level: error')
        : 'log-level: error\n'
  };
}

let fixtureName = '';
let fixturePath = '';

/** Пути изменённых файлов с исходным текстом: ждут возврата, пока не подтверждён второй записью. */
const pendingRestore = new Map<string, string>();

/**
 * Копия ожидающих возврата файлов на диске ПК рядом со storageState (удаляется вместе с ним при
 * выходе pw-suite.sh). После падения Playwright перезапускает воркер, и карта в новом процессе
 * пуста: без копии следующий тест принял бы изменённый файл стенда за исходный (IN-02).
 */
const RESTORE_FILE = process.env.XCP_PW_STATE ? `${process.env.XCP_PW_STATE}.restore.json` : '';

function persistPending(): void {
  if (!RESTORE_FILE) return;
  if (pendingRestore.size === 0) rmSync(RESTORE_FILE, { force: true });
  else
    writeFileSync(RESTORE_FILE, JSON.stringify(Object.fromEntries(pendingRestore)), {
      mode: 0o600
    });
}

/** Подтягивает записи, оставшиеся от упавшего воркера; запись текущего процесса главнее. */
function loadPending(): void {
  if (!RESTORE_FILE || !existsSync(RESTORE_FILE)) return;
  const data = JSON.parse(readFileSync(RESTORE_FILE, 'utf8')) as Record<string, string>;
  for (const [path, text] of Object.entries(data)) {
    if (!pendingRestore.has(path)) pendingRestore.set(path, text);
  }
}

/** Запрос к API панели из страницы с её сессией; тело уходит строкой, как у Редактора. */
async function rawRequest(
  page: Page,
  method: string,
  path: string,
  body?: string
): Promise<{ status: number; text: string }> {
  return page.evaluate(
    async ({ method, path, body }) => {
      const res = await fetch(path, {
        method,
        headers: {
          'Content-Type': 'application/json',
          'X-CSRF-Token': localStorage.getItem('csrf_token') ?? ''
        },
        body
      });
      return { status: res.status, text: await res.text() };
    },
    { method, path, body }
  );
}

/** Имена файлов каталога по API панели (ответ — массив или конверт data). */
async function listFiles(page: Page, dir: string): Promise<{ name: string; path: string }[]> {
  const res = await page.evaluate(async (d) => {
    const r = await fetch(`/api/config/list?dir=${encodeURIComponent(d)}`);
    return { status: r.status, text: await r.text() };
  }, dir);
  expect(res.status, `GET /api/config/list ${dir}`).toBe(200);
  let payload: unknown = null;
  try {
    payload = JSON.parse(res.text);
  } catch {
    payload = null;
  }
  const arr = Array.isArray(payload)
    ? payload
    : payload && typeof payload === 'object' && Array.isArray((payload as { data?: unknown }).data)
      ? ((payload as { data: unknown[] }).data as unknown[])
      : [];
  return arr.filter(
    (f): f is { name: string; path: string } =>
      typeof f === 'object' &&
      f !== null &&
      typeof (f as { name?: unknown }).name === 'string' &&
      typeof (f as { path?: unknown }).path === 'string'
  );
}

/** Удаляет файл вместе с его резервными копиями; 404 не ошибка. */
async function deleteWithBackups(page: Page, path: string): Promise<void> {
  const q = encodeURIComponent(path);
  const backups = await page.evaluate(async (p) => {
    const r = await fetch(`/api/config/backups?path=${p}`);
    return { status: r.status, text: await r.text() };
  }, q);
  if (backups.status === 200) {
    let list: unknown = [];
    try {
      list = JSON.parse(backups.text);
    } catch {
      list = [];
    }
    for (const b of Array.isArray(list) ? list : []) {
      if (typeof b !== 'string') continue;
      const res = await api(page, 'POST', `/api/config/delete?path=${encodeURIComponent(b)}`);
      expect([200, 404], 'уборка: удаление копии').toContain(res.status);
    }
  }
  const res = await api(page, 'POST', `/api/config/delete?path=${q}`);
  expect([200, 404], 'уборка: удаление файла').toContain(res.status);
}

async function sweepFixtures(page: Page, dir: string): Promise<void> {
  for (const f of await listFiles(page, dir)) {
    if (f.name.startsWith(FIXTURE_PREFIX)) await deleteWithBackups(page, f.path);
  }
}

interface Box {
  x: number;
  y: number;
  width: number;
  height: number;
}

/** Элемент видим целиком внутри окна браузера и (если задано) внутри рамки окна. */
async function expectInside(page: Page, loc: Locator, what: string, frame?: Box): Promise<Box> {
  const b = await loc.boundingBox();
  expect(b, `${what}: нет рамки`).not.toBeNull();
  const box = b!;
  const vp = page.viewportSize()!;
  expect(box.width, `${what}: нулевая ширина`).toBeGreaterThan(0);
  expect(box.height, `${what}: нулевая высота`).toBeGreaterThan(0);
  expect(box.x, `${what}: левый край ${box.x}`).toBeGreaterThanOrEqual(-0.5);
  expect(
    box.x + box.width,
    `${what}: правый край ${box.x + box.width} из ${vp.width}`
  ).toBeLessThanOrEqual(vp.width + 0.5);
  expect(box.y, `${what}: верхний край ${box.y}`).toBeGreaterThanOrEqual(-0.5);
  expect(
    box.y + box.height,
    `${what}: нижний край ${box.y + box.height} из ${vp.height}`
  ).toBeLessThanOrEqual(vp.height + 0.5);
  if (frame) {
    expect(box.x, `${what}: левее окна`).toBeGreaterThanOrEqual(frame.x - 0.5);
    expect(box.x + box.width, `${what}: правее окна`).toBeLessThanOrEqual(
      frame.x + frame.width + 0.5
    );
    expect(box.y, `${what}: выше окна`).toBeGreaterThanOrEqual(frame.y - 0.5);
    expect(box.y + box.height, `${what}: ниже окна`).toBeLessThanOrEqual(
      frame.y + frame.height + 0.5
    );
  }
  return box;
}

/** Нажимает Tab, пока фокус не побывает на каждой из кнопок действий окна. */
async function expectKeyboardReach(page: Page, count: number): Promise<void> {
  const reached = new Set<number>();
  for (let i = 0; i < 12 && reached.size < count; i++) {
    await page.keyboard.press('Tab');
    const idx = await page.evaluate(() => {
      const el = document.activeElement;
      if (!el) return -1;
      const all = Array.from(
        document.querySelectorAll('[role="dialog"] .confirm-modal-actions button')
      );
      return all.indexOf(el as HTMLButtonElement);
    });
    if (idx >= 0) reached.add(idx);
  }
  expect(reached.size, 'клавиатурой достижимы не все кнопки действий окна').toBe(count);
}

/** Открывает панель файлов и файл по имени (во встроенном #/config/files на 390 px — шторка). */
async function openFile(page: Page, name: string): Promise<void> {
  const pane = page.locator('.file-tree-pane');
  if (!(await pane.first().isVisible())) {
    const emptyBtn = page.locator('.editor-empty-actions .btn-secondary');
    const sheetToggle = page.locator('.files-sheet-toggle');
    const toggleBtn = page.locator('.btn-sidebar-toggle');
    await expect(emptyBtn.or(sheetToggle).or(toggleBtn).first()).toBeVisible({ timeout: T.page });
    if (await emptyBtn.first().isVisible()) await emptyBtn.first().click();
    else if (await sheetToggle.first().isVisible()) await sheetToggle.first().click();
    else await toggleBtn.first().click();
  }
  await expect(pane.first()).toBeVisible({ timeout: T.action });
  const row = pane.first().locator(`.file-row:has(.fr-name[title="${name}"])`).first();
  await expect(row).toBeVisible({ timeout: T.page });
  await row.click();
  await expect(page.locator(`.editor-tab:has-text("${name}")`).first()).toBeVisible({
    timeout: T.page
  });
  await expect(page.locator('.cm-content').first()).toBeVisible({ timeout: T.page });
}

/** Заменяет весь текст в редакторе: выделить всё и вставить одним событием. */
async function replaceContent(page: Page, content: string): Promise<void> {
  const cm = page.locator('.cm-content').first();
  await cm.click({ timeout: T.action });
  await page.keyboard.press('Control+a');
  await page.keyboard.insertText(content);
}

/** «Сохранить» из шапки: на узком экране кнопка в меню «Ещё». Возвращает окно подтверждения. */
async function pressSave(page: Page): Promise<Locator> {
  const more = page.locator('.btn-overflow-trigger');
  if (await more.isVisible()) {
    await more.click();
    await page.locator('.overflow-dropdown .dropdown-item').first().click();
  } else {
    await page.locator('.eph-right .btn-desktop-only').first().click();
  }
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible({ timeout: T.action });
  return dialog;
}

/** Проверки окна подтверждения, затем подтверждение. Возвращает число кнопок действий. */
async function confirmSave(page: Page, what: string): Promise<number> {
  const dialog = await pressSave(page);
  // окно появляется с анимацией: ждём, пока рамка остановится
  await page.waitForTimeout(400);
  const frame = await expectInside(page, dialog, `${what}: окно подтверждения`);
  const buttons = dialog.locator('.confirm-modal-actions button');
  const n = await buttons.count();
  expect(n, `${what}: кнопок действий в окне`).toBeGreaterThanOrEqual(2);
  for (let i = 0; i < n; i++) {
    const b = buttons.nth(i);
    await expect(b).toBeVisible();
    await expect(b).toBeEnabled();
    await expectInside(page, b, `${what}: кнопка ${i + 1} окна подтверждения`, frame);
  }
  await expectKeyboardReach(page, n);
  // последняя кнопка — «Сохранить»
  await buttons.nth(n - 1).click();
  await expect(dialog).toBeHidden({ timeout: T.save });
  return n;
}

/** Блок предупреждений Preflight после записи: проверяет геометрию и кнопку закрытия. */
async function checkPreflight(page: Page, what: string): Promise<boolean> {
  const block = page.locator('.preflight-warnings').first();
  const shown = await block.waitFor({ state: 'visible', timeout: T.action }).then(
    () => true,
    () => false
  );
  if (!shown) return false;
  await expectInside(page, block, `${what}: блок предупреждений Preflight`);
  const close = block.locator('.alert-close-btn');
  await expect(close.first(), `${what}: кнопка закрытия предупреждений`).toBeVisible({
    timeout: T.action
  });
  await expect(close.first()).toBeEnabled();
  await expectInside(page, close.first(), `${what}: кнопка закрытия предупреждений`);
  return true;
}

async function readFile(page: Page, path: string): Promise<string> {
  const res = await page.request.get(`/api/config/read?path=${encodeURIComponent(path)}`);
  expect(res.ok(), 'файл не читается').toBe(true);
  return res.text();
}

/** Закрывает видимые уведомления об успехе: прежний не должен засчитаться за новую запись. */
async function clearSuccessToasts(page: Page): Promise<void> {
  const closers = page.locator('.toast--success .toast__close');
  for (let i = await closers.count(); i > 0; i--) {
    await closers
      .first()
      .click({ timeout: 2000 })
      .catch(() => {});
  }
  await expect(page.locator('.toast--success')).toHaveCount(0, { timeout: T.action });
}

/**
 * Один цикл: открыть файл во вкладке «Файлы», записать правку через окно подтверждения,
 * строго проверить Preflight и кликабельность .cm-content при открытых предупреждениях,
 * закрыть предупреждения и вернуть исходное содержимое вторым сохранением.
 */
async function writeAndRestore(
  page: Page,
  core: string,
  dir: string,
  name: string,
  edit: (orig: string) => string,
  what: string
): Promise<void> {
  const path = `${dir}/${name}`;
  const orig = await readFile(page, path);
  const edited = edit(orig);
  expect(edited).not.toBe(orig);
  expect(
    edited.trimEnd(),
    `${what}: сверка записи была бы пустой (правка отличается только хвостовыми пробелами)`
  ).not.toBe(orig.trimEnd());
  // файл ждёт возврата с первой записи; при падении теста его вернёт afterEach
  pendingRestore.set(path, orig);
  persistPending();

  await openFile(page, name);
  await clearSuccessToasts(page);

  // --- правка и запись ----------------------------------------------------------
  await replaceContent(page, edited);
  const buttons = await confirmSave(page, `${what}, запись`);
  await expect(page.locator('.toast--success').first()).toBeVisible({ timeout: T.action });
  await expect(page.locator('.toast--error')).toHaveCount(0);
  expect(
    await page.evaluate(() => window.location.hash),
    `${what}: после записи сбился маршрут #/config/files`
  ).toBe('#/config/files');

  const preflight = await checkPreflight(page, `${what}, запись`);
  expect(preflight, `${what}: блок предупреждений Preflight не открылся`).toBe(true);

  // Регрессионная проверка на 390×844: при открытом .preflight-warnings область
  // CodeMirror не перекрыта, сохраняет высоту ≥ 80 px и принимает реальный клик без force.
  const cm = page.locator('.cm-content').first();
  await expect(cm, `${what}: .cm-content не виден при открытом Preflight`).toBeVisible({
    timeout: T.action
  });
  const cmBox = await cm.boundingBox();
  expect(cmBox, `${what}: нет рамки .cm-content при открытом Preflight`).not.toBeNull();
  expect(
    cmBox!.height,
    `${what}: высота .cm-content при открытом Preflight (${cmBox!.height}px) < 80px`
  ).toBeGreaterThanOrEqual(80);
  await cm.click({ timeout: T.action });

  // Закрытие предупреждений перед вторым сохранением возврата
  const preflightBlock = page.locator('.preflight-warnings').first();
  await preflightBlock.locator('.alert-close-btn').first().click({ timeout: T.action });
  await expect(preflightBlock, `${what}: блок Preflight не закрылся`).toBeHidden({
    timeout: T.action
  });

  console.log(
    `files-save ${what} (${name}): SaveConfirm проверен (кнопок ${buttons}); Preflight проверен и закрыт; .cm-content h=${Math.round(cmBox!.height)}px`
  );

  // ядро приняло запись: файл прочитывается обратно, служба работает без конфликта
  expect((await readFile(page, path)).trimEnd()).toBe(edited.trimEnd());
  const st = await page.request.get('/api/service/status');
  expect(st.ok(), 'статус службы недоступен после записи').toBe(true);
  const stBody = (await st.json()) as {
    data?: { running_kernels?: string[]; kernel_conflict?: boolean };
  };
  expect(stBody.data?.running_kernels ?? [], 'ядро не работает после записи').toContain(core);
  expect(stBody.data?.kernel_conflict ?? false).toBe(false);

  // --- возврат исходного значения вторым сохранением тем же путём -------------------
  await clearSuccessToasts(page);
  await replaceContent(page, orig);
  await confirmSave(page, `${what}, возврат`);
  await expect(page.locator('.toast--success').first()).toBeVisible({ timeout: T.action });
  await expect(page.locator('.toast--error')).toHaveCount(0);
  expect(
    await page.evaluate(() => window.location.hash),
    `${what}: после возврата сбился маршрут #/config/files`
  ).toBe('#/config/files');
  expect((await readFile(page, path)).trimEnd()).toBe(orig.trimEnd());
  pendingRestore.delete(path);
  persistPending();
}

/**
 * Возвращает исходный текст каждого изменённого файла через API тем же путём, что у Редактора
 * (запись и применение к ядру), и убеждается, что ядро работает без конфликта. Записи остаются
 * в карте и на диске, пока вся уборка не подтверждена. Возвращает описания неудач; в них только
 * имена файлов и коды HTTP.
 */
async function restorePending(page: Page): Promise<string[]> {
  const failed: string[] = [];
  for (const [path, orig] of pendingRestore) {
    const name = path.slice(path.lastIndexOf('/') + 1);
    const q = encodeURIComponent(path);
    const save = await rawRequest(page, 'POST', `/api/config/save?path=${q}`, orig);
    const apply =
      save.status === 200
        ? await rawRequest(page, 'POST', `/api/service/control?action=apply&path=${q}`)
        : { status: 0, text: '' };
    console.log(`уборка: ${name} возвращён (save http ${save.status}, apply http ${apply.status})`);
    if (save.status !== 200) failed.push(`${name}: save http ${save.status}`);
    else if (apply.status !== 200) failed.push(`${name}: apply http ${apply.status}`);
  }
  // файл возвращён, но ядро должно работать: упавший тест мог оставить его остановленным
  const deadline = Date.now() + T.save;
  let state: string;
  for (;;) {
    try {
      const st = await page.request.get('/api/service/status');
      if (st.ok()) {
        const d = (
          (await st.json()) as {
            data?: { running_kernels?: string[]; kernel_conflict?: boolean };
          }
        ).data;
        const kernels = d?.running_kernels ?? [];
        state = `ядра [${kernels.join(',')}], конфликт ${d?.kernel_conflict === true}`;
        if (kernels.length === 1 && kernels[0] === RT.core && d?.kernel_conflict !== true) break;
      } else {
        state = `статус http ${st.status()}`;
      }
    } catch {
      state = 'нет ответа';
    }
    if (Date.now() > deadline) {
      failed.push(`ядро ${RT.core} не работает после уборки (${state})`);
      break;
    }
    await page.waitForTimeout(3000);
  }
  if (failed.length === 0) {
    pendingRestore.clear();
    persistPending();
  }
  return failed;
}

/**
 * Начало теста: записи упавшего раньше воркера возвращаются до чтения исходного текста, иначе
 * изменённый файл был бы принят за исходный. Неудача — падение теста: стенд остался грязным.
 */
async function recoverLeftovers(browser: Browser): Promise<void> {
  loadPending();
  if (pendingRestore.size === 0) return;
  console.log(`files-save: от прежнего прогона остался файл (${pendingRestore.size}), возвращаю`);
  const failed = await withPanel(browser, restorePending);
  if (failed.length > 0) {
    throw new Error(
      `стенд не вернулся в исходное состояние до начала теста (${failed.join('; ')})`
    );
  }
}

test.beforeAll(async ({ browser }) => {
  const core = RT.core;
  if (core !== 'xray' && core !== 'mihomo') return;
  await recoverLeftovers(browser);
  await withPanel(browser, async (page) => {
    const cfg = fixtureConfig(core);
    await sweepFixtures(page, cfg.dir);
    fixtureName = cfg.makeName();
    fixturePath = `${cfg.dir}/${fixtureName}`;
    const q = encodeURIComponent(fixturePath);
    const saved = await rawRequest(page, 'POST', `/api/config/save?path=${q}`, cfg.initial);
    expect(saved.status, `создание временного файла ${fixtureName}`).toBe(200);
  });
});

/**
 * Уборка после падения или тайм-аута. Ошибка уборки добавляется к падению теста, не заменяя
 * его.
 */
test.afterEach(async ({ browser }, testInfo) => {
  if (pendingRestore.size === 0) return;
  testInfo.setTimeout(testInfo.timeout + 2 * T.save * pendingRestore.size + T.save);
  const failed = await withPanel(browser, restorePending);
  if (failed.length > 0) {
    throw new Error(`уборка: стенд не вернулся в исходное состояние (${failed.join('; ')})`);
  }
});

test.afterAll(async ({ browser }) => {
  const core = RT.core;
  if (core !== 'xray' && core !== 'mihomo') return;
  await withPanel(browser, async (page) => {
    const cfg = fixtureConfig(core);
    if (fixturePath) await deleteWithBackups(page, fixturePath);
    await sweepFixtures(page, cfg.dir);
  });
});

/** Закрывает видимые баннеры уведомлений раздела «Конфигурация», чтобы на 390 px редактор не уезжал вниз. */
async function dismissConfigNotices(page: Page): Promise<void> {
  const btns = page.locator('[data-testid="config-notices"] .alert-close-btn');
  for (let i = 0; i < 6; i++) {
    const before = await btns.count();
    if (before === 0) break;
    await btns
      .first()
      .click({ timeout: T.action })
      .catch(() => {});
    await expect
      .poll(() => btns.count(), { timeout: 2000 })
      .toBeLessThan(before)
      .catch(() => {});
  }
}

for (const theme of THEMES) {
  test(
    `files-save theme:${theme} vp:390 core:${RT.core || 'unknown'}`,
    { tag: CORE_TAG },
    async ({ page, browser }) => {
      test.setTimeout(300_000 * RT.slow);
      const core = RT.core;
      test.skip(core !== 'xray' && core !== 'mihomo', 'активное ядро стенда не определено');
      if (core !== 'xray' && core !== 'mihomo') return;
      await recoverLeftovers(browser);

      const cfg = fixtureConfig(core);
      const guard = attachConsoleGuard(page);
      await page.setViewportSize(VIEWPORT);
      await page.addInitScript((th) => {
        localStorage.setItem('theme', th);
      }, theme);
      await page.goto('/#/config/files', { timeout: T.page, waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('files-tab')).toBeVisible({ timeout: T.page });
      expect(await page.evaluate(() => document.documentElement.getAttribute('data-theme'))).toBe(
        theme
      );
      await dismissConfigNotices(page);

      await writeAndRestore(page, core, cfg.dir, fixtureName, cfg.edit, cfg.what);

      await guard.assertClean();
    }
  );
}
