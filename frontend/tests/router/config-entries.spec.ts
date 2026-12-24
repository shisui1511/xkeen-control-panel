// e2e-pages: config/files config/cores config/nodes config/rules config/lists config/setup dashboard proxies rules
// router-area: ui-shell
import { execFile } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { test, expect, type Page } from '@playwright/test';
import { attachConsoleGuard, type ConsoleGuard } from './lib/console';
import { RT, T } from './lib/env';
import { hasDnsFamilyMarker } from './lib/families';
import { api, waitApplyIdle, withPanel } from './lib/nodes-api';

// Входы в настройку (фаза 151, D-09…D-11): экраны, писавшие конфиг ядра мимо слоя, удалены,
// их прежние адреса по одной таблице ведут в подразделы «Конфигурации». Пункта «Редактор» в
// меню нет; адрес #/editor ведёт во вкладку «Файлы» и открывает файл из адреса (запрос
// ?file=/?path= или путь после #/editor/), небезопасный путь не открывается. Перенаправление
// не зависит от порядка параметров запроса; на «Прокси» нет вкладки «Провайдеры», на
// «Правилах» — вкладки «Исключения». Сценарии только читают: файлы открываются без правки,
// черновик не трогается. Ответы сети не подменяются.

import { CORE_TAG, ONE_CORE_ANNOTATION, ONE_CORE_TAG, SLOW_ANNOTATION } from './lib/known';

test.describe.configure({ mode: 'serial' });

// Файл содержит секретный сценарий окна «Панель начала с чистого листа»: ни trace, ни видео, ни
// снимков — с самого начала, до подготовки. Параметры воркера (trace/video/screenshot) нельзя
// задавать внутри describe, поэтому они выключены на весь файл.
test.use({ trace: 'off', video: 'off', screenshot: 'off' });

// Снять подготовку чужого семейства (например DNS) до первого теста и до backupLegacy/перезапусков xcp.
test.beforeAll(async ({ browser }) => {
  if (!hasDnsFamilyMarker()) return;
  test.setTimeout(T.save * 10);
  await withPanel(browser, async () => {});
});

const VP_DESKTOP = { width: 1280, height: 800 };
const XRAY_CONFIGS = '/opt/etc/xray/configs';

/**
 * Полная загрузка панели с адреса (через about:blank, чтобы вкладки «Файлов» не остались от
 * прошлого адреса). Сборщик консоли подключается до перехода; проверить его — до следующей
 * загрузки.
 */
async function loadFresh(page: Page, hash: string): Promise<ConsoleGuard> {
  await page.goto('about:blank');
  const guard = attachConsoleGuard(page);
  await page.goto(`/${hash}`, { timeout: T.page, waitUntil: 'domcontentloaded' });
  return guard;
}

/** Файлы каталога по API панели (ответ — массив или конверт data); только простые пути. */
async function listFiles(page: Page, dir: string): Promise<{ name: string; path: string }[]> {
  const res = await api(page, 'GET', `/api/config/list?dir=${encodeURIComponent(dir)}`);
  expect(res.status, 'GET /api/config/list').toBe(200);
  const arr: unknown = res.data;
  if (!Array.isArray(arr)) return [];
  return arr.filter(
    (f): f is { name: string; path: string } =>
      typeof f === 'object' &&
      f !== null &&
      typeof (f as { name?: unknown }).name === 'string' &&
      typeof (f as { path?: unknown }).path === 'string' &&
      /^\/[\w./-]+$/.test((f as { path: string }).path)
  );
}

/** Прежний адрес Редактора привёл во вкладку «Файлы». */
async function expectFilesTab(page: Page): Promise<void> {
  await page.waitForURL((url) => url.hash === '#/config/files', { timeout: T.action });
  await expect(page.getByTestId('files-tab')).toBeVisible({ timeout: T.page });
}

test(
  'config-entries editor-redirect vp:1280',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'редирект старого маршрута редактора на вкладку файлов не зависит от активного ядра; covered-by: editor-mobile sheet-close vp:390'
    }
  },
  async ({ page }) => {
    await page.setViewportSize(VP_DESKTOP);

    // Пункта «Редактор» в меню нет: файлы живут только в «Конфигурация → Файлы» (D-11)
    let guard = await loadFresh(page, '#/');
    await page.waitForLoadState('networkidle');
    const nav = page.locator('nav.sidebar-nav');
    await expect(nav).toBeVisible({ timeout: T.page });
    await expect(nav.locator('a[href="#/config/files"], a[href^="#/editor"]')).toHaveCount(0);

    // Адрес #/editor без файла ведёт во вкладку «Файлы»
    await page.goto('/#/editor', { timeout: T.page, waitUntil: 'domcontentloaded' });
    await expectFilesTab(page);
    const files = await listFiles(page, XRAY_CONFIGS);
    await guard.assertClean();

    // Небезопасный путь: перенаправление есть, файл не открывается
    guard = await loadFresh(page, `#/editor?file=${encodeURIComponent('/opt/../etc/passwd')}`);
    await expectFilesTab(page);
    await page.waitForLoadState('networkidle');
    await expect(page.locator('.editor-tab')).toHaveCount(0);
    await guard.assertClean();

    if (files.length === 0) {
      test.info().annotations.push({
        type: 'skip-part',
        description:
          'в каталоге конфигураций Xray нет файлов — открытие файла из адреса не проверено'
      });
      return;
    }

    // Путь файла в запросе (?file= и ?path=, с другими параметрами) и в адресе #/editor/<путь>
    // открывает файл во вкладке «Файлы»; адрес после перенаправления — без пути
    const variants = [
      (p: string) => `#/editor?file=${encodeURIComponent(p)}`,
      (p: string) => `#/editor?view=1&path=${encodeURIComponent(p)}`,
      (p: string) => `#/editor/${encodeURIComponent(p)}`
    ];
    for (const [i, variant] of variants.entries()) {
      const file = files[i % files.length];
      guard = await loadFresh(page, variant(file.path));
      await expectFilesTab(page);
      await expect(
        page.locator(`.editor-tab.active[data-path="${file.path}"]`),
        `вариант адреса ${i + 1}: файл открыт во вкладке «Файлы»`
      ).toBeVisible({ timeout: T.page });
      await expect(page.getByTestId('files-tab').locator('.cm-content').first()).toBeVisible({
        timeout: T.page
      });
      await guard.assertClean();
    }
  }
);

interface LegacyAddress {
  /** Прежний адрес удалённого экрана или вкладки. */
  from: string;
  /** Подраздел «Конфигурации», куда он ведёт. */
  target: string;
  /** Вкладка подраздела, видимая после перехода. */
  tab: string;
}

// Таблица прежних адресов D-10 с разными формами запроса: перенаправление решают путь и
// значение параметра, порядок и лишние параметры на него не влияют
const LEGACY: readonly LegacyAddress[] = [
  { from: '#/constructor', target: '#/config/cores', tab: 'cores-tab' },
  { from: '#/constructor?tab=routing', target: '#/config/cores', tab: 'cores-tab' },
  { from: '#/mihomo-gen', target: '#/config/cores', tab: 'cores-tab' },
  { from: '#/editor?tab=constructor', target: '#/config/cores', tab: 'cores-tab' },
  { from: '#/editor?file=x&tab=constructor', target: '#/config/cores', tab: 'cores-tab' },
  { from: '#/subscriptions', target: '#/config/nodes', tab: 'nodes-tab' },
  { from: '#/subscriptions/rt-legacy-sub-1', target: '#/config/nodes', tab: 'nodes-tab' },
  { from: '#/proxies?tab=providers', target: '#/config/nodes', tab: 'nodes-tab' },
  { from: '#/proxies?view=list&tab=providers', target: '#/config/nodes', tab: 'nodes-tab' },
  { from: '#/dat', target: '#/config/lists', tab: 'lists-tab' },
  { from: '#/rules?tab=exceptions', target: '#/config/rules', tab: 'rules-tab' },
  { from: '#/rules?q=1&tab=exceptions', target: '#/config/rules', tab: 'rules-tab' }
];

test(
  'config-entries legacy-redirects vp:1280',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'редиректы устаревших маршрутов конфигурации не зависят от активного ядра; covered-by: editor-mobile sheet-close vp:390'
    }
  },
  async ({ page }) => {
    const guard = attachConsoleGuard(page);
    await page.setViewportSize(VP_DESKTOP);
    await page.goto('/#/', { timeout: T.page, waitUntil: 'domcontentloaded' });
    await page.waitForLoadState('networkidle');

    for (const { from, target, tab } of LEGACY) {
      await page.goto(`/${from}`, { timeout: T.page, waitUntil: 'domcontentloaded' });
      await page.waitForURL((url) => url.hash === target, { timeout: T.action });
      await expect(page.getByTestId(tab), `${from} → ${target}`).toBeVisible({ timeout: T.page });
    }

    // Действующие страницы с прежними вкладками остаются на месте и прежних вкладок не несут
    await page.goto('/#/proxies', { timeout: T.page, waitUntil: 'domcontentloaded' });
    await page.waitForLoadState('networkidle');
    await expect(page, '#/proxies не перенаправляется').toHaveURL(/#\/proxies$/);
    await expect(
      page.locator('.tabs-bar [data-value="providers"], .tabs [data-value="providers"]')
    ).toHaveCount(0);

    await page.goto('/#/rules', { timeout: T.page, waitUntil: 'domcontentloaded' });
    await page.waitForLoadState('networkidle');
    await expect(page, '#/rules не перенаправляется').toHaveURL(/#\/rules$/);
    await expect(page.getByTestId('tab-exceptions')).toHaveCount(0);

    await guard.assertClean();
  }
);

// --- Окно чистого старта и следы старой панели (фаза 151, D-04…D-06) ---
// Состояние готовит настоящая панель: при остановленной панели кладётся реестр старых
// подписок, штатный старт складывает его в архив и открывает окно. Адреса синтетические
// (домен .invalid, Unicode и percent-encoding), но обращаются с ними как с секретом: trace,
// видео и снимки выключены до подготовки, в сообщениях проверок — только коды и счёт, а
// сравнение адресов идёт без вывода значений. Исходные архив и файл состояния слоя
// сохраняются до подготовки и возвращаются в finally.

const run = promisify(execFile);
const REPO_ROOT = fileURLToPath(new URL('../../../', import.meta.url));
const XCP_DATA = '/opt/etc/xcp';
const XCP_INIT = '/opt/etc/init.d/S99xcp';
const XCP_STATE = `${XCP_DATA}/config_layer_state.json`;
const LEGACY_BACKUP = '/opt/tmp/xcp-e2e-legacy-reset';
// Файл выбора узла старой панели: панель узнаёт его по точному имени
const LEFTOVER_FILE = `${XRAY_CONFIGS}/04_outbounds.zz_xcp_default.json`;
const VP_PHONE = { width: 390, height: 844 };

/**
 * Команда на стенде arm64 через scripts/router/lib.sh из корня репозитория: алиас и доступы
 * берутся только из локального файла целей. Возвращает код выхода; сбой подготовки (файл
 * целей, связь) — ошибка. Вывод ssh в отчёт не попадает.
 */
async function standSh(remote: string, timeout = 60_000): Promise<number> {
  const code = await run(
    'sh',
    [
      '-c',
      '. scripts/router/lib.sh || exit 90; rt_load_targets || exit 91; rt_ssh arm64 "$1"',
      'sh',
      remote
    ],
    { cwd: REPO_ROOT, env: { ...process.env, ROUTERS: 'arm64' }, timeout }
  ).then(
    () => 0 as unknown,
    (err: unknown) => (err as { code?: unknown } | null)?.code
  );
  if (code === 3) throw new Error('стенд arm64: нет связи по ssh');
  if (code === 90 || code === 91) throw new Error('стенд arm64: файл целей не прочитан');
  if (typeof code !== 'number') {
    throw new Error('стенд arm64: команда не выполнена (таймаут или запуск sh)');
  }
  return code;
}

// Остановка панели init-скриптом и ожидание выхода процесса (до 60 с)
const STOP_PANEL =
  `${XCP_INIT} stop >/dev/null 2>&1; i=0; ` +
  `while pidof xcp >/dev/null 2>&1; do i=$((i+1)); [ $i -gt 60 ] && exit 20; sleep 1; done`;
const START_PANEL = `${XCP_INIT} start >/dev/null 2>&1 || exit 29`;

/** Ждёт, что панель после старта отвечает снимком слоя той же сессией. */
async function waitPanelUp(page: Page): Promise<void> {
  await expect
    .poll(
      async () => {
        try {
          return (await api(page, 'GET', '/api/configlayer/state')).status;
        } catch {
          return 0;
        }
      },
      { message: 'панель отвечает после перезапуска', timeout: T.save * 2, intervals: [2000] }
    )
    .toBe(200);
}

/**
 * Сохраняет исходные архив старых данных и файл состояния слоя. Копия от прерванного
 * прогона не перезаписывается: она и есть исходное состояние.
 */
async function backupLegacy(): Promise<void> {
  const code = await standSh(
    `B=${LEGACY_BACKUP}; [ -f "$B/.complete" ] && exit 0; rm -rf "$B"; ` +
      `mkdir -p "$B" && chmod 700 "$B" || exit 30; ` +
      `if [ -f ${XCP_STATE} ]; then cp -p ${XCP_STATE} "$B/state" || exit 31; fi; ` +
      `if [ -d ${XCP_DATA}/legacy ]; then cp -a ${XCP_DATA}/legacy "$B/legacy" || exit 32; fi; ` +
      `touch "$B/.complete"`
  );
  if (code !== 0) throw new Error(`legacy-backup: копия исходных данных не сделана (код ${code})`);
}

/** Возвращает исходные архив и файл состояния при остановленной панели и запускает её. */
async function restoreLegacy(page: Page): Promise<void> {
  const code = await standSh(
    `B=${LEGACY_BACKUP}; [ -f "$B/.complete" ] || exit 40; ${STOP_PANEL}; ` +
      `rm -rf ${XCP_DATA}/legacy ${XCP_DATA}/subscriptions.json || exit 41; ` +
      `if [ -d "$B/legacy" ]; then cp -a "$B/legacy" ${XCP_DATA}/legacy || exit 42; fi; ` +
      `if [ -f "$B/state" ]; then cp -p "$B/state" ${XCP_STATE} || exit 43; fi; ` +
      `rm -rf "$B"; ${START_PANEL}`,
    150_000
  );
  if (code !== 0) throw new Error(`legacy-restore: исходные данные не возвращены (код ${code})`);
  await waitPanelUp(page);
}

/**
 * Перезапуск панели с подготовкой окна: прежний архив и признак закрытия снимаются (нулевое
 * время закрытия файл состояния читает как «не закрыто»), registry — JSON реестра старых
 * подписок; null — перезапуск без подготовки.
 */
async function restartPanel(page: Page, registry: string | null): Promise<void> {
  if (registry !== null && registry.includes("'")) throw new Error('реестр с апострофом');
  const seed =
    registry === null
      ? ''
      : `rm -rf ${XCP_DATA}/legacy || exit 21; ` +
        `if [ -f ${XCP_STATE} ]; then sed -i 's/"closed_at"[[:space:]]*:[[:space:]]*"[^"]*"/"closed_at": "0001-01-01T00:00:00Z"/' ${XCP_STATE} || exit 22; fi; ` +
        `(umask 077; printf '%s' '${registry}' > ${XCP_DATA}/subscriptions.json) || exit 23; `;
  const code = await standSh(`${STOP_PANEL}; ${seed}${START_PANEL}`, 150_000);
  if (code !== 0) throw new Error(`legacy-seed: панель не перезапущена (код ${code})`);
  await waitPanelUp(page);
  // Страница со старым снимком слоя не должна пережить перезапуск: переход на тот же адрес с
  // другим фрагментом не перезагружает приложение, окно читало бы устаревший признак
  await page.goto('about:blank');
}

/** Синтетические адреса: длинный, Unicode в пути и percent-encoding в запросе. */
function legacyUrls(n: number): string[] {
  const tag = Date.now().toString(36);
  return Array.from({ length: n }, (_, i) =>
    i === 1
      ? `https://rt-legacy-${tag}-${i}.invalid/подписка/ключ?name=%D0%BF%D1%80%20x&q=ü`
      : `https://rt-legacy-${tag}-${i}.invalid/sub/${'a'.repeat(48)}?token=${tag}${i}%2F%3D`
  );
}

function registryOf(urls: string[]): string {
  return JSON.stringify(urls.map((url, i) => ({ id: `rt-legacy-${i}`, url })));
}

interface LegacyApi {
  pending: boolean;
  urls: number;
}

/** Состояние окна на сервере без адресов: признак и число адресов. */
async function legacyState(page: Page): Promise<LegacyApi> {
  const res = await api(page, 'GET', '/api/configlayer/legacy');
  expect(res.status, 'GET /api/configlayer/legacy').toBe(200);
  const urls = res.data?.urls;
  return { pending: res.data?.pending === true, urls: Array.isArray(urls) ? urls.length : -1 };
}

/** Сколько элементов страницы несут адрес в атрибуте (title, aria-*, data-* и т. п.). */
async function urlsInAttributes(page: Page, urls: string[]): Promise<number> {
  return page.evaluate((list) => {
    let n = 0;
    for (const el of Array.from(document.querySelectorAll('*'))) {
      for (const attr of Array.from(el.attributes)) {
        if (list.some((u) => attr.value.includes(u))) n++;
      }
    }
    return n;
  }, urls);
}

async function openAt(page: Page, hash: string): Promise<void> {
  await page.goto(`/${hash}`, { timeout: T.page, waitUntil: 'domcontentloaded' });
  await page.waitForLoadState('networkidle');
}

/** Кнопки окна целиком в ширине экрана. */
async function expectButtonsFit(page: Page, width: number): Promise<void> {
  for (const id of ['legacy-reset-setup', 'legacy-reset-close']) {
    const box = await page.getByTestId(id).boundingBox();
    expect(box, `${id}: кнопка видна`).not.toBeNull();
    if (!box) continue;
    expect(box.x >= 0 && box.x + box.width <= width, `${id}: кнопка не обрезана`).toBe(true);
  }
}

test.describe('config-entries legacy-reset', () => {
  test(
    'window vp:1280',
    {
      tag: ONE_CORE_TAG,
      annotation: [
        {
          type: SLOW_ANNOTATION,
          description:
            'четыре перезапуска панели init-скриптом с подготовкой окна и возврат исходных данных'
        },
        {
          type: ONE_CORE_ANNOTATION,
          description:
            'окно чистого старта при переходе со старого слоя не зависит от активного ядра; covered-by: editor-mobile sheet-close vp:390'
        }
      ]
    },
    async ({ page }) => {
      test.setTimeout(T.save * 12);
      await page.setViewportSize(VP_DESKTOP);
      await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
      await openAt(page, '#/');
      // Панель останавливается init-скриптом: конвейер применения не должен быть занят
      await waitApplyIdle(page, 'до перезапусков панели');
      await backupLegacy();
      const win = page.getByTestId('legacy-reset-window');
      try {
        // Длинный список: прокрутка внутри окна, фокус, адреса только текстом, копия целиком
        const urls = legacyUrls(8);
        await restartPanel(page, registryOf(urls));
        const guard = attachConsoleGuard(page);
        await openAt(page, '#/');
        await expect(win).toBeVisible({ timeout: T.page });
        await expect(page.getByTestId('legacy-reset-setup')).toBeFocused({ timeout: T.action });
        const copies = win.getByTestId('legacy-reset-copy');
        await expect(copies).toHaveCount(urls.length, { timeout: T.page });
        const shown = await win.locator('code').evaluateAll((els) => els.map((e) => e.textContent));
        expect(
          shown.length === urls.length && shown.every((u, i) => u === urls[i]),
          'адреса показаны текстом без изменений'
        ).toBe(true);
        expect(await urlsInAttributes(page, urls), 'адреса в атрибутах разметки').toBe(0);
        const scrolls = await win
          .getByTestId('legacy-reset-urls')
          .evaluate((el) => el.scrollHeight > el.clientHeight);
        expect(scrolls, 'длинный список прокручивается внутри окна').toBe(true);
        await copies.nth(1).click();
        await expect(win.locator('[aria-live="polite"]')).not.toBeEmpty({ timeout: T.action });
        const copied = await page.evaluate(
          (u) => navigator.clipboard.readText().then((got) => got === u),
          urls[1]
        );
        expect(copied, 'в буфере полный адрес с Unicode и percent-encoding').toBe(true);

        // Вторая вкладка видит окно; Esc в первой закрывает его на сервере, и окно уходит
        // из второй по событию legacy
        const second = await page.context().newPage();
        try {
          const secondGuard = attachConsoleGuard(second);
          await openAt(second, '#/');
          const secondWin = second.getByTestId('legacy-reset-window');
          await expect(secondWin).toBeVisible({ timeout: T.page });
          await page.bringToFront();
          await page.keyboard.press('Escape');
          await expect(win).toHaveCount(0, { timeout: T.action });
          await expect(secondWin).toHaveCount(0, { timeout: T.page });
          await secondGuard.assertClean();
        } finally {
          await second.close();
        }
        await expect
          .poll(() => legacyState(page), {
            message: 'окно закрыто на сервере, адреса убраны',
            timeout: T.action
          })
          .toEqual({ pending: false, urls: 0 });
        await openAt(page, '#/');
        await expect(win).toHaveCount(0);
        await guard.assertClean();

        // Закрытие переживает перезапуск панели
        await restartPanel(page, null);
        const restartGuard = attachConsoleGuard(page);
        await openAt(page, '#/');
        await expect(win).toHaveCount(0);
        expect((await legacyState(page)).pending, 'окно после перезапуска').toBe(false);
        await restartGuard.assertClean();

        // Ноль адресов: отдельный текст, «Настроить VPN» ведёт в мастер и закрывает окно
        await restartPanel(page, '[]');
        const emptyGuard = attachConsoleGuard(page);
        await openAt(page, '#/');
        await expect(win).toBeVisible({ timeout: T.page });
        await expect(win.getByTestId('legacy-reset-empty')).toBeVisible({ timeout: T.page });
        await expect(win.getByTestId('legacy-reset-unavailable')).toHaveCount(0);
        await page.getByTestId('legacy-reset-setup').click();
        await page.waitForURL((url) => url.hash.startsWith('#/config/setup'), {
          timeout: T.action
        });
        await expect(win).toHaveCount(0);
        expect((await legacyState(page)).pending, 'окно после «Настроить VPN»').toBe(false);
        await emptyGuard.assertClean();

        // Список недоступен: путь архива вместо списка, закрытие работает и на телефоне
        await restartPanel(page, registryOf(legacyUrls(1)));
        // Телефон со списком: зоны нажатия не ниже 44px, строка адреса той же высоты, порядок
        // кнопок в разметке совпадает с видимым (закрыть выше главной)
        await page.setViewportSize(VP_PHONE);
        await openAt(page, '#/');
        await expect(win).toBeVisible({ timeout: T.page });
        await expect(win.getByTestId('legacy-reset-copy')).toHaveCount(1, { timeout: T.page });
        const boxes = await win.evaluate((el) => {
          const box = (sel: string) => {
            const r = el.querySelector(sel)?.getBoundingClientRect();
            return r ? { y: r.y, h: r.height, w: r.width } : null;
          };
          return {
            copy: box('[data-testid="legacy-reset-copy"]'),
            row: box('.legacy-url'),
            close: box('[data-testid="legacy-reset-close"]'),
            setup: box('[data-testid="legacy-reset-setup"]')
          };
        });
        expect(boxes.copy && boxes.copy.h >= 43.5, '«Копировать» не ниже 44px').toBe(true);
        expect(boxes.close && boxes.close.h >= 43.5, '«Закрыть» не ниже 44px').toBe(true);
        expect(boxes.setup && boxes.setup.h >= 43.5, '«Настроить VPN» не ниже 44px').toBe(true);
        expect(
          boxes.row && boxes.copy && Math.abs(boxes.row.h - boxes.copy.h) <= 1,
          'строка адреса той же высоты, что «Копировать»'
        ).toBe(true);
        expect(
          boxes.close && boxes.setup && boxes.close.y < boxes.setup.y,
          'порядок кнопок в разметке совпадает с видимым'
        ).toBe(true);
        const rm = await standSh(`rm -f ${XCP_DATA}/legacy/urls.json`);
        expect(rm, 'список адресов убран с диска').toBe(0);
        // Страница уже держит прочитанный список: чтобы увидеть отказ чтения, перечитываем её
        await page.reload({ waitUntil: 'domcontentloaded' });
        const phoneGuard = attachConsoleGuard(page);
        await openAt(page, '#/');
        await expect(win).toBeVisible({ timeout: T.page });
        await expect(win.getByTestId('legacy-reset-unavailable')).toBeVisible({
          timeout: T.page
        });
        await expect(win.getByTestId('legacy-reset-empty')).toHaveCount(0);
        await expectButtonsFit(page, VP_PHONE.width);
        await page.getByTestId('legacy-reset-close').click();
        await expect(win).toHaveCount(0, { timeout: T.action });
        await expect
          .poll(async () => (await legacyState(page)).pending, {
            message: 'закрытие записано на сервер',
            timeout: T.action
          })
          .toBe(false);
        await phoneGuard.assertClean();
      } finally {
        await page.setViewportSize(VP_DESKTOP);
        await restoreLegacy(page);
      }
    }
  );

  test(
    'leftovers vp:1280',
    {
      tag: ONE_CORE_TAG,
      annotation: [
        {
          type: SLOW_ANNOTATION,
          description: 'уведомление появляется плановой сверкой слоя (раз в минуту)'
        },
        {
          type: ONE_CORE_ANNOTATION,
          description:
            'уведомление об остатках старого слоя не зависит от активного ядра; covered-by: editor-mobile sheet-close vp:390'
        }
      ]
    },
    async ({ page }) => {
      test.setTimeout(T.save * 6);
      await page.setViewportSize(VP_DESKTOP);
      const seeded = await standSh(
        `[ -d ${XRAY_CONFIGS} ] || exit 10; [ -e ${LEFTOVER_FILE} ] && exit 11; ` +
          `(umask 077; printf '%s' '{"outbounds":[]}' > ${LEFTOVER_FILE}) || exit 12`
      );
      if (seeded === 10 || seeded === 11) {
        test.info().annotations.push({
          type: 'skip-part',
          description:
            seeded === 10
              ? 'нет каталога конфигураций Xray — следы не подготовить'
              : 'на стенде уже есть файл выбора старой панели — тест его не трогает'
        });
        return;
      }
      expect(seeded, 'файл выбора старой панели подготовлен').toBe(0);
      try {
        const guard = attachConsoleGuard(page);
        await openAt(page, '#/config/nodes');
        const notice = page.locator('[data-notice="legacy_leftovers"]');
        await expect(notice).toBeVisible({ timeout: T.save * 2 });
        await expect(notice.locator('.alert-close-btn')).toHaveCount(0);
        await expect(notice.getByTestId('legacy-leftovers-files')).toContainText(
          '04_outbounds.zz_xcp_default.json'
        );
        expect(
          await notice.getByTestId('legacy-leftovers-files').locator('li').count(),
          'строк списка не больше пяти и строки «и ещё»'
        ).toBeLessThanOrEqual(6);
        await expect(notice.getByTestId('legacy-leftovers-files-link')).toHaveAttribute(
          'href',
          '#/config/files'
        );
        // «Применить» уведомление не блокирует: проверок черновика о следах нет
        const state = await api(page, 'GET', '/api/configlayer/state');
        expect(state.status, 'GET /api/configlayer/state').toBe(200);
        const checks = (state.data?.checks ?? []) as { code?: string }[];
        expect(
          checks.filter((c) => String(c.code ?? '').includes('legacy')).length,
          'проверки черновика о следах старой панели'
        ).toBe(0);
        await guard.assertClean();

        // В мастере уведомление скрыто
        const setupGuard = attachConsoleGuard(page);
        await openAt(page, '#/config/setup');
        await expect(page.locator('[data-notice="legacy_leftovers"]')).toHaveCount(0);
        await setupGuard.assertClean();

        // «Убрать»: подтверждение, кнопка в загрузке, уведомление уходит само, файла нет
        const cleanGuard = attachConsoleGuard(page);
        await openAt(page, '#/config/nodes');
        await expect(notice).toBeVisible({ timeout: T.page });
        await notice.getByTestId('legacy-leftovers-clean').click();
        const dialog = page.locator('[role="dialog"]:has(.confirm-actions)');
        await expect(dialog).toBeVisible({ timeout: T.action });
        await dialog.locator('.confirm-actions button').last().click();
        await expect(notice).toHaveCount(0, { timeout: T.save * 2 });
        expect(await standSh(`test ! -e ${LEFTOVER_FILE}`), 'файл выбора убран').toBe(0);
        await cleanGuard.assertClean();
      } finally {
        await standSh(`rm -f ${LEFTOVER_FILE}`);
      }
    }
  );
});

// --- Дашборд: сценарии обоих ядер (DASH2-01, DASH2-02) и настройка раскладки (DASH2-05) ---

test('dashboard core-scenarios pulse-and-latency', { tag: [CORE_TAG] }, async ({ page }) => {
  test.setTimeout(T.save * 3 + T.action * 2);
  const activeCore = RT.core;
  expect(activeCore === 'mihomo' || activeCore === 'xray', 'активное ядро определено').toBe(true);

  // 1. DASH2-01: на 390x844 при запущенном ядре пульс ведёт в #/proxies под обоими ядрами
  await page.setViewportSize(VP_PHONE);
  let guard = await loadFresh(page, '#/dashboard');
  let pingInFlight = false;
  try {
    await expect(page.getByTestId('dashboard-page')).toBeVisible({ timeout: T.page });
    const statusRes = await api(page, 'GET', '/api/service/status');
    expect(statusRes.status, 'GET /api/service/status').toBe(200);
    const runningKernels = Array.isArray(statusRes.data?.running_kernels)
      ? (statusRes.data.running_kernels as string[])
      : [];
    const coreRunning =
      statusRes.data?.is_running === true &&
      (statusRes.data?.active_kernel === activeCore || runningKernels.includes(activeCore));
    if (coreRunning) {
      await expect(page.locator('.pulse .pulse-metrics')).toBeVisible({ timeout: T.page });
      const pulseAction = page.getByTestId('pulse-primary-action');
      await expect(pulseAction).toBeVisible({ timeout: T.action });
      await pulseAction.click();
      await page.waitForURL((url) => url.hash === '#/proxies', { timeout: T.action });
      expect(
        await page.evaluate(() => window.location.hash),
        `${activeCore}: пульс открывает #/proxies без перехода в #/editor`
      ).toBe('#/proxies');
      await expect(page.getByTestId('proxies-layer-page')).toBeVisible({ timeout: T.page });
    }
    await guard.assertClean();

    // 2. DASH2-02: на 1280x800 «Тест задержки» активен на обоих ядрах и вызывает
    //    POST /api/configlayer/proxies/ping (не /api/mihomo/...)
    await page.setViewportSize(VP_DESKTOP);
    guard = await loadFresh(page, '#/dashboard');
    await expect(page.getByTestId('dashboard-page')).toBeVisible({ timeout: T.page });
    const latencyBtn = page.getByTestId('qa-latency-test');
    await expect(latencyBtn).toBeVisible({ timeout: T.page });
    await expect(latencyBtn, `${activeCore}: кнопка qa-latency-test не заблокирована`).toBeEnabled({
      timeout: T.page
    });

    const mihomoDelayCalls: string[] = [];
    const onRequest = (req: { url(): string; method(): string }) => {
      try {
        const p = new URL(req.url()).pathname;
        if (p.startsWith('/api/mihomo/') && (p.includes('delay') || p.includes('/proxies'))) {
          mihomoDelayCalls.push(`${req.method()} ${p}`);
        }
      } catch {
        // не-HTTP URL игнорируется
      }
    };
    page.on('request', onRequest);
    try {
      const waitPingResponse = () =>
        page.waitForResponse(
          (res) =>
            res.request().method() === 'POST' &&
            new URL(res.url()).pathname === '/api/configlayer/proxies/ping',
          { timeout: T.save }
        );

      const firstRespPromise = waitPingResponse();
      await latencyBtn.click();
      let pingResp = await firstRespPromise;
      let pingBody: { code?: string } | null = null;
      try {
        pingBody = (await pingResp.json()) as { code?: string };
      } catch {
        pingBody = null;
      }

      if (pingResp.status() === 409 && pingBody?.code === 'confirmation_required') {
        const dialog = page.locator('[role="dialog"]:has(.confirm-actions)');
        await expect(dialog).toBeVisible({ timeout: T.action });
        const secondRespPromise = waitPingResponse();
        await dialog.locator('.confirm-actions button').last().click();
        pingResp = await secondRespPromise;
        try {
          pingBody = (await pingResp.json()) as { code?: string };
        } catch {
          pingBody = null;
        }
      }

      const status = pingResp.status();
      expect(
        status < 500,
        `${activeCore}: POST /api/configlayer/proxies/ping без 5xx (status=${status})`
      ).toBe(true);
      if (status === 200) {
        pingInFlight = true;
      } else {
        const allowed409 = [
          'ping_no_targets',
          'heavy_busy',
          'ping_busy',
          'low_memory',
          'kernel_restarting',
          'kernel_op_in_progress',
          'ping_unavailable'
        ];
        expect(
          status === 409 && allowed409.includes(pingBody?.code ?? ''),
          `${activeCore}: ожидаемый статус 200 или штатный 409, получено ${status} (${pingBody?.code ?? '-'})`
        ).toBe(true);
      }

      await expect(
        latencyBtn,
        `${activeCore}: кнопка qa-latency-test возвращается в доступное состояние`
      ).toBeEnabled({ timeout: T.save * 2 + T.action });
      pingInFlight = false;
      expect(
        mihomoDelayCalls,
        `${activeCore}: тест задержки не обращается к /api/mihomo/...`
      ).toEqual([]);
    } finally {
      page.off('request', onRequest);
    }

    await guard.assertClean();
  } finally {
    guard.detach();
    if (pingInFlight) {
      await api(page, 'POST', '/api/configlayer/proxies/ping/cancel', {}).catch(() => {});
    }
    await page.setViewportSize(VP_DESKTOP).catch(() => {});
    await page.goto('about:blank').catch(() => {});
  }
});

test(
  'dashboard customize-layout persistence vp:1280',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'кнопочный режим настройки порядка и видимости карточек Дашборда не зависит от активного ядра; covered-by: dashboard core-scenarios pulse-and-latency'
    }
  },
  async ({ page }) => {
    const LAYOUT_KEY = 'xcp_dashboard_layout';
    const ALL_WIDGETS = [
      'problems',
      'services',
      'resources',
      'traffic',
      'quick_actions',
      'system_info'
    ] as const;
    const EXPECTED_CUSTOM_ORDER = [
      'problems',
      'resources',
      'services',
      'traffic',
      'quick_actions',
      'system_info'
    ];

    await page.setViewportSize(VP_DESKTOP);
    // Приводим исходную раскладку стенда к канонической до начала проверки
    await openAt(page, '#/dashboard');
    await api(page, 'POST', '/api/settings', { dashboard_layout: null });
    await page.evaluate((key) => {
      localStorage.removeItem(key);
    }, LAYOUT_KEY);

    let guard = await loadFresh(page, '#/dashboard');
    try {
      await expect(page.getByTestId('dashboard-page')).toBeVisible({ timeout: T.page });
      await page.getByTestId('dash-customize-btn').click();
      await expect(page.getByTestId('dash-customize-bar')).toBeVisible({ timeout: T.action });
      await expect(page.locator('[data-testid^="dash-widget-controls-"]')).toHaveCount(
        ALL_WIDGETS.length
      );
      for (const id of ALL_WIDGETS) {
        await expect(page.getByTestId(`dash-widget-controls-${id}`)).toBeVisible();
      }

      // Сенсорные кнопки перемещения >= 44x44px
      for (const testId of ['dash-widget-up-resources', 'dash-widget-down-resources']) {
        const box = await page.getByTestId(testId).boundingBox();
        expect(box, `${testId}: рамка кнопки`).not.toBeNull();
        expect(box!.width, `${testId}: ширина >= 44px`).toBeGreaterThanOrEqual(43.5);
        expect(box!.height, `${testId}: высота >= 44px`).toBeGreaterThanOrEqual(43.5);
      }

      // Критичные problems и services не имеют чекбокса скрытия; остальные 4 — имеют уникальные aria-label
      await expect(page.getByTestId('dash-widget-visible-problems')).toHaveCount(0);
      await expect(page.getByTestId('dash-widget-visible-services')).toHaveCount(0);
      const checkboxAriaLabels = new Set<string>();
      for (const id of ['quick_actions', 'system_info', 'resources', 'traffic']) {
        const cb = page.getByTestId(`dash-widget-visible-${id}`);
        await expect(cb, `чекбокс видимости ${id}`).toHaveCount(1);
        await expect(cb, `чекбокс ${id} включён по умолчанию`).toBeChecked();
        const aria = (await cb.getAttribute('aria-label'))?.trim() ?? '';
        expect(aria.length, `чекбокс ${id}: непустой aria-label`).toBeGreaterThan(0);
        checkboxAriaLabels.add(aria);
      }
      expect(checkboxAriaLabels.size, 'уникальные aria-label у 4 чекбоксов видимости').toBe(4);

      // Отмена по Escape откатывает черновик и возвращает клавиатурный фокус на триггер настройки
      await page.getByTestId('dash-widget-visible-system_info').uncheck();
      await page.keyboard.press('Escape');
      await expect(page.getByTestId('dash-customize-bar')).toHaveCount(0, { timeout: T.action });
      await expect(page.getByTestId('dash-customize-btn')).toBeFocused();
      await expect(page.getByTestId('system-info-widget')).toBeVisible();

      // Повторно открываем режим настройки, перемещаем resources выше services (с проверкой фокуса и role="status"), скрываем system_info и сохраняем
      await page.getByTestId('dash-customize-btn').click();
      await expect(page.getByTestId('dash-customize-bar')).toBeVisible({ timeout: T.action });
      await page.getByTestId('dash-widget-up-resources').click();
      await expect(page.getByTestId('dash-widget-up-resources')).toBeFocused();
      await expect(page.locator('p.sr-only[role="status"]')).not.toHaveText('');
      await page.getByTestId('dash-widget-visible-system_info').uncheck();
      await expect(page.getByTestId('dash-widget-visible-system_info')).not.toBeChecked();
      await page.getByTestId('dash-layout-save').click();
      await expect(page.getByTestId('dash-customize-bar')).toHaveCount(0, { timeout: T.action });

      await expect(page.getByTestId('system-info-widget')).toHaveCount(0);
      const gridOrderAfterSave = await page
        .locator('.dashboard-layout-grid .dash-section[data-widget-id]')
        .evaluateAll((els) => els.map((el) => el.getAttribute('data-widget-id') ?? ''));
      expect(gridOrderAfterSave, 'порядок карточек в сетке после сохранения').toEqual([
        'resources',
        'services',
        'traffic',
        'quick_actions'
      ]);

      const settingsAfterSave = await api(page, 'GET', '/api/settings');
      expect(settingsAfterSave.status, 'GET /api/settings после сохранения').toBe(200);
      expect(settingsAfterSave.data?.dashboard_layout, 'dashboard_layout на сервере').toEqual({
        order: EXPECTED_CUSTOM_ORDER,
        hidden: ['system_info']
      });

      const cachedRaw = await page.evaluate((key) => localStorage.getItem(key), LAYOUT_KEY);
      expect(cachedRaw, 'xcp_dashboard_layout сохранён в localStorage').not.toBeNull();
      expect(JSON.parse(cachedRaw!), 'содержимое xcp_dashboard_layout').toEqual({
        order: EXPECTED_CUSTOM_ORDER,
        hidden: ['system_info']
      });
      await guard.assertClean();

      // Перезагрузка: кастомная раскладка применяется с первого кадра без CLS
      guard = await loadFresh(page, '#/dashboard');
      await expect(page.getByTestId('dashboard-page')).toBeVisible({ timeout: T.page });
      await expect(page.getByTestId('system-info-widget')).toHaveCount(0);
      const gridOrderAfterReload = await page
        .locator('.dashboard-layout-grid .dash-section[data-widget-id]')
        .evaluateAll((els) => els.map((el) => el.getAttribute('data-widget-id') ?? ''));
      expect(gridOrderAfterReload, 'порядок карточек после перезагрузки').toEqual([
        'resources',
        'services',
        'traffic',
        'quick_actions'
      ]);

      // Сброс по умолчанию
      await page.getByTestId('dash-customize-btn').click();
      await expect(page.getByTestId('dash-customize-bar')).toBeVisible({ timeout: T.action });
      await page.getByTestId('dash-layout-reset').click();
      await expect(page.getByTestId('dash-customize-bar')).toHaveCount(0, { timeout: T.action });

      await expect(page.getByTestId('system-info-widget')).toBeVisible({ timeout: T.action });
      const gridOrderAfterReset = await page
        .locator('.dashboard-layout-grid .dash-section[data-widget-id]')
        .evaluateAll((els) => els.map((el) => el.getAttribute('data-widget-id') ?? ''));
      expect(gridOrderAfterReset, 'канонический порядок карточек после сброса').toEqual([
        'services',
        'resources',
        'traffic',
        'quick_actions',
        'system_info'
      ]);

      const settingsAfterReset = await api(page, 'GET', '/api/settings');
      expect(settingsAfterReset.status, 'GET /api/settings после сброса').toBe(200);
      expect(
        settingsAfterReset.data?.dashboard_layout ?? null,
        'dashboard_layout сброшен на сервере'
      ).toBeNull();

      const cachedAfterReset = await page.evaluate((key) => localStorage.getItem(key), LAYOUT_KEY);
      expect(cachedAfterReset, 'xcp_dashboard_layout удалён из localStorage').toBeNull();

      // Клиентская нормализация повреждённого кэша localStorage: критичный services не скрывается
      await page.evaluate((key) => {
        localStorage.setItem(
          key,
          JSON.stringify({
            order: ['unknown_widget', 'services'],
            hidden: ['problems', 'services', 'unknown_widget']
          })
        );
      }, LAYOUT_KEY);
      guard = await loadFresh(page, '#/dashboard');
      await expect(page.getByTestId('dashboard-page')).toBeVisible({ timeout: T.page });
      await expect(
        page.locator('.dashboard-layout-grid .dash-section[data-widget-id="services"]')
      ).toBeVisible();
      await guard.assertClean();
    } finally {
      guard.detach();
      if (!page.url().startsWith('http')) {
        await page
          .goto('/#/dashboard', { timeout: T.page, waitUntil: 'domcontentloaded' })
          .catch(() => {});
      }
      await api(page, 'POST', '/api/settings', { dashboard_layout: null }).catch(() => {});
      await page
        .evaluate((key) => {
          try {
            localStorage.removeItem(key);
          } catch {
            // origin недоступен
          }
        }, LAYOUT_KEY)
        .catch(() => {});
      await page.goto('about:blank').catch(() => {});
    }
  }
);
