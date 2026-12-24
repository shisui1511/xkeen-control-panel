// e2e-pages: proxies traffic
// router-area: routing
import { execFile } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { expect, test, type Browser, type Page } from '@playwright/test';
import { axeSevere } from './lib/axe';
import { attachConsoleGuard } from './lib/console';
import { RT, T } from './lib/env';
import { CORE_TAG, ONE_CORE_ANNOTATION, ONE_CORE_TAG } from './lib/known';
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
import {
  applyAndWait,
  myEntryIds,
  restoreRouting,
  routingInfo,
  takeAndApply,
  type RoutingStand
} from './lib/routing-api';

const SPEED = '/api/configlayer/proxies/speedtest';
const PAGE = '/#/proxies?tab=speedtest';
const PREFIX = 'RTSP-';
const stand: RoutingStand = { groupIds: [], myBefore: [], wasManaged: false };
let standPrepared = false;

test.describe.configure({ mode: 'serial' });

async function standNodeLink(core: string): Promise<string | null> {
  if (core !== 'xray' && core !== 'mihomo') return null;
  const file = `/opt/tmp/xcp-sp153/${core}.json`;
  try {
    const { stdout } = await run(
      'sh',
      [
        '-c',
        '. scripts/router/lib.sh && rt_load_targets && rt_ssh arm64 "$1"',
        'sh',
        `test -f '${file}' && test ! -L '${file}' && case "$(ls -ld '${file}')" in -rw-------\\ *) cat '${file}' ;; *) exit 1 ;; esac`
      ],
      { cwd: repo, env: { ...process.env, ROUTERS: 'arm64' }, timeout: T.page, maxBuffer: 8192 }
    );
    const fixture = JSON.parse(stdout) as {
      links_file?: string;
      link_line?: number;
      node_format?: string;
    };
    const name = fixture.links_file ?? '';
    const lineNo = Number(fixture.link_line ?? 0);
    if (
      !name ||
      name === '..' ||
      name.includes('/') ||
      name.includes('\\') ||
      !Number.isInteger(lineNo) ||
      lineNo < 1 ||
      fixture.node_format === 'clash_yaml'
    ) {
      return null;
    }
    const raw = readFileSync(
      fileURLToPath(new URL(`../../../internal/nodes/testdata/links/${name}`, import.meta.url)),
      'utf8'
    );
    const line = raw.split(/\r?\n/)[lineNo - 1]?.trim() ?? '';
    return line || null;
  } catch {
    return null;
  }
}

async function prepareSpeedStand(browser: Browser): Promise<void> {
  await withPanel(browser, async (page) => {
    await resetDraft(page);
    const info = await routingInfo(page);
    const view = await api(page, 'GET', '/api/configlayer/proxies');
    const groups = (view.data?.groups ?? []) as {
      mode?: string;
      members?: { kind?: string; ref?: string }[];
    }[];
    const hasManual = groups.some(
      (g) =>
        g.mode === 'manual' &&
        (g.members ?? []).filter((m) => m.kind === 'node' && m.ref).length >= 2
    );
    if (info.desired && String(view.data?.state ?? '') === 'panel' && hasManual) return;
    stand.wasManaged = info.desired;
    stand.myBefore = await myEntryIds(page);
    standPrepared = true;
    const port = randomPort();
    const realLink = await standNodeLink(RT.core);
    await addToDraft(
      page,
      [
        realLink ?? nodeLink('vless_ws.txt', port, `${PREFIX}a`),
        nodeLink('trojan_grpc.txt', port + 1, `${PREFIX}b`)
      ].join('\n')
    );
    const afterAdd = await routingInfo(page);
    const existingManual = afterAdd.groups.find((g) => g.mode === 'manual');
    if (existingManual) {
      stand.groupIds = [];
    } else {
      const saved = await api(page, 'POST', '/api/configlayer/routing/groups/save', {
        revision: afterAdd.revision,
        group: {
          id: '',
          name: 'RT Скорость',
          mode: 'manual',
          sources: { all: false, ids: ['my'] },
          include: [],
          exclude: [],
          regex: false,
          picks: [],
          members: [],
          reserve: ''
        }
      });
      expect(saved.status, 'группа теста скорости').toBe(200);
      const groupId = String((saved.data?.group as { id?: string } | undefined)?.id ?? '');
      expect(groupId, 'идентификатор группы теста скорости').not.toBe('');
      stand.groupIds = [groupId];
    }
    await takeAndApply(page);
  });
}

test.beforeAll(async ({ browser }) => {
  test.setTimeout(T.save * 8);
  await prepareSpeedStand(browser);
});

test.afterAll(async ({ browser }) => {
  test.setTimeout(T.save * 6);
  if (!standPrepared) return;
  try {
    await withPanel(browser, (page) => restoreRouting(page, stand));
  } finally {
    await withPanel(browser, async (page) => {
      await waitApplyIdle(page, 'перед сбросом черновика');
      await resetDraft(page);
    });
  }
});
const repo = fileURLToPath(new URL('../../../', import.meta.url));
const run = promisify(execFile);
const DICTS = ['ru', 'en'].map(
  (lang) =>
    JSON.parse(
      readFileSync(
        fileURLToPath(new URL(`../../src/locales/${lang}.json`, import.meta.url)),
        'utf8'
      )
    ) as Record<string, string>
);

function say(key: string): RegExp {
  const parts = DICTS.map((dict) => {
    const text = dict[key];
    if (!text) throw new Error(`ключа ${key} нет в словаре`);
    return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  });
  return new RegExp(parts.join('|'));
}

// Сохранённый адрес файла может содержать секретные параметры.
test.use({ trace: 'off', screenshot: 'off' });

async function addresses(core: string) {
  if (core !== 'xray' && core !== 'mihomo') throw new Error('На стенде не определено ядро.');
  const file = `/opt/tmp/xcp-sp153/${core}.json`;
  try {
    const { stdout } = await run(
      'sh',
      [
        '-c',
        '. scripts/router/lib.sh && rt_load_targets && rt_ssh arm64 "$1"',
        'sh',
        `test -f '${file}' && test ! -L '${file}' && case "$(ls -ld '${file}')" in -rw-------\\ *) cat '${file}' ;; *) exit 1 ;; esac`
      ],
      { cwd: repo, env: { ...process.env, ROUTERS: 'arm64' }, timeout: T.page, maxBuffer: 8192 }
    );
    const fixture = JSON.parse(stdout) as {
      direct_url?: string;
      download_url?: string;
      cancel_url?: string;
    };
    const direct = fixture.direct_url || fixture.download_url;
    const download = fixture.download_url || direct;
    if (direct && download && fixture.cancel_url) {
      return { direct, download, cancel: fixture.cancel_url };
    }
  } catch {
    throw new Error('Не удалось прочитать закрытые входы замера на стенде.');
  }
  throw new Error('На стенде нужны публичный файл замера и файл для проверки отмены.');
}

async function openSpeed(page: Page, address = PAGE) {
  await page.goto(address, { waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('speed-direct')).toBeVisible({ timeout: T.page });
}

async function snapshot(page: Page) {
  const res = await api(page, 'GET', SPEED);
  expect(res.status, 'снимок теста скорости').toBe(200);
  return res.data as {
    settings: { direct_url: string; node_url?: string };
    profile: { class: string; limits?: { speed?: { bytes?: number } } };
    batch: {
      id: string;
      state: string;
      scope?: string;
      actual_bytes: number;
      expected_bytes?: number;
      rows?: {
        ref?: string;
        status?: string;
        reason?: string;
        bytes?: number;
        kernel?: string;
        quota_accounting?: string;
      }[];
    } | null;
    heavy?: { kind?: string; id?: string };
    adapters?: Record<string, { state?: string; reason?: string }>;
    results?: {
      ref?: string;
      kernel?: string;
      kernel_version?: string;
      status?: string;
      reason?: string;
      quota_accounting?: string;
      bypass?: string;
      bytes?: number;
      mbps?: number | null;
      latency_ms?: number | null;
      cpu_peak_pct?: number | null;
      stale?: boolean;
      generation?: string;
    }[];
    catalog?: {
      nodes?: {
        ref?: string;
        display?: string;
        groups?: string[];
        fingerprint?: string;
        availability?: {
          available?: boolean;
          reason?: string;
          kernel?: string;
          route_generation?: string;
        };
      }[];
    };
  };
}

async function expectUnverifiedBanner(
  page: Page,
  snap?: Awaited<ReturnType<typeof snapshot>>
): Promise<boolean> {
  const current = snap ?? (await snapshot(page));
  const view = await api(page, 'GET', '/api/configlayer/proxies');
  const state = String(view.data?.state ?? '');
  if (state === 'stopped' || (state === 'user_profile' && view.data?.no_socket === true)) {
    return true;
  }
  const caps = await api(page, 'GET', '/api/capabilities');
  const activeKernel =
    caps.status === 200
      ? !caps.data?.kernel_conflict &&
        (caps.data?.active_kernel === 'xray' || caps.data?.active_kernel === 'mihomo')
        ? String(caps.data.active_kernel)
        : ''
      : RT.core;
  const activeAdapter = activeKernel ? current.adapters?.[activeKernel] : undefined;
  return activeAdapter
    ? activeAdapter.reason === 'adapter_unverified'
    : Object.values(current.adapters ?? {}).some(
        (adapter) => adapter.reason === 'adapter_unverified'
      );
}

async function setAddress(page: Page, address: string) {
  const response = page.waitForResponse(
    (res) => res.url().endsWith(SPEED + '/settings') && res.request().method() === 'PUT'
  );
  const input = page.getByTestId('speed-direct-url');
  await input.fill(address).catch(() => {
    throw new Error('Поле адреса замера недоступно.');
  });
  await input.press('Tab');
  return (await response).status();
}

async function replaceNodeAddress(page: Page, custom: string) {
  await page.getByTestId('speed-settings-toggle').click();
  const input = page.getByTestId('speed-node-url');
  await expect(input).toBeVisible();
  const saved = page.waitForResponse(
    (res) => res.url().endsWith(SPEED + '/settings') && res.request().method() === 'PUT'
  );
  await input.fill(custom);
  await input.press('Tab');
  expect([200, 400]).toContain((await saved).status());
  const reset = page.waitForResponse(
    (res) => res.url().endsWith(SPEED + '/settings') && res.request().method() === 'PUT'
  );
  await page.getByTestId('speed-node-reset').click();
  expect((await reset).status()).toBe(200);
  await expect
    .poll(async () => {
      const next = String((await snapshot(page)).settings.node_url ?? '');
      return next.length > 0 && next !== custom;
    })
    .toBe(true);
  await page.getByTestId('speed-settings-toggle').click();
}

async function startDirect(page: Page) {
  const profile = (await snapshot(page)).profile;
  await page.getByTestId('speed-direct-run').click();
  if (profile.class === 'weak' || profile.class === 'minimal') {
    await page
      .getByRole('dialog')
      .getByRole('button', { name: /Запустить всё равно|Run anyway/ })
      .click();
  }
}

test(
  'speed-direct-flow: запуск, вторая вкладка, отмена и остановленное ядро',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'прямой контрольный замер скорости, отмена и синхронизация вкладок не зависят от активного ядра; covered-by: speed-active-core: продуктовый путь узла, отказ адаптера, очередь и выбор'
    }
  },
  async ({ page, context }) => {
    test.setTimeout(T.save * 5);
    const core = RT.core;
    const urls = await addresses(core);
    await openSpeed(page);
    const previousURL = (await snapshot(page)).settings.direct_url;
    let previousNode: string | undefined;
    const second = await context.newPage();
    let startingPage: Page | undefined;
    let stopped = false;
    try {
      expect((await api(page, 'PUT', SPEED + '/settings', { direct_url: '' })).status).toBe(200);
      await openSpeed(page, PAGE + '&node=unknown');
      const primary = page.getByTestId('speed-direct-run');
      await expect(primary).toHaveAttribute('aria-disabled', 'true');
      await primary.press('Enter');
      const input = page.getByTestId('speed-direct-url');
      await expect(input).toBeFocused();
      await expect(input).toHaveValue('');
      expect(await setAddress(page, 'invalid')).toBe(400);
      await expect(input).toHaveAttribute('aria-invalid', 'true');
      if (await expectUnverifiedBanner(page)) {
        await expect(page.getByTestId('speed-nodes-unverified')).toBeVisible();
      } else {
        await expect(page.getByTestId('speed-nodes-unverified')).toHaveCount(0);
      }
      const denied = await api(page, 'POST', SPEED + '/start', {
        scope: 'node',
        node: 'my/00000000',
        confirmed: true
      });
      expect([404, 409]).toContain(denied.status);
      expect(await setAddress(page, urls.cancel)).toBe(200);
      await expect(page.getByTestId('speed-direct-estimate')).toBeVisible();
      const secondStream = second.waitForResponse(
        (res) => res.url().includes('/api/configlayer/events') && res.status() === 200,
        { timeout: T.page }
      );
      await openSpeed(second);
      await secondStream;
      startingPage = await context.newPage();
      await openSpeed(startingPage);
      await startDirect(startingPage);
      await expect(second.getByTestId('speed-status')).toHaveAttribute('data-state', 'running', {
        timeout: T.page
      });
      await second.getByTestId('proxies-tab-groups').click();
      await expect(second.getByTestId('proxies-ping-all')).toHaveAttribute('aria-disabled', 'true');
      await expect(
        second.getByTestId('proxies-ping-status').getByRole('link', { name: /Открыть|Open/ })
      ).toBeVisible();
      await second.getByTestId('proxies-tab-speedtest').click();
      await startingPage.close();
      await second.getByTestId('speed-cancel').click();
      await expect(second.getByTestId('speed-status')).toHaveAttribute('data-state', 'cancelled');
      await expect(second.getByTestId('speed-direct-run')).toBeFocused();
      await openSpeed(page);
      const status = page.getByTestId('speed-status');
      await expect(status).toHaveAttribute('data-state', 'cancelled');
      await expect(page.getByTestId('speed-direct-result')).toBeVisible();
      await page.reload({ waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('speed-direct')).toBeVisible({ timeout: T.page });
      await expect(status).toHaveAttribute('data-state', 'cancelled');
      await expect(page.getByTestId('speed-direct-result')).toBeVisible();
      await page.getByTestId('proxies-tab-groups').click();
      await expect(page.getByTestId('speedtest-panel')).toBeHidden();
      await page.getByTestId('proxies-tab-speedtest').click();
      await expect(page.getByTestId('speed-direct')).toBeVisible();
      await expect(status).toHaveAttribute('data-state', 'cancelled');
      previousNode = String((await snapshot(page)).settings.node_url ?? '');
      await replaceNodeAddress(page, urls.direct);

      await page.getByTestId('speed-settings-toggle').click();
      expect(await setAddress(page, urls.direct)).toBe(200);
      expect((await api(page, 'POST', '/api/service/control?action=stop')).status).toBe(200);
      stopped = true;
      await expect
        .poll(
          async () => {
            const state = await api(page, 'GET', '/api/service/status');
            return state.data?.is_running;
          },
          { timeout: T.save }
        )
        .toBe(false);
      await page.reload({ waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('speed-direct')).toBeVisible({ timeout: T.page });
      await expect(page.getByTestId('speed-nodes-unverified')).toHaveText(
        /Рабочее ядро остановлено|The working kernel is stopped/,
        { timeout: T.page }
      );
      await startDirect(page);
      await expect(status).toHaveAttribute('data-state', 'completed', { timeout: T.save });
      expect((await snapshot(page)).batch?.actual_bytes).toBeGreaterThan(0);
      await expect(page.getByTestId('speed-direct-result')).toBeVisible();
    } finally {
      await startingPage?.close();
      await second.close();
      try {
        const { batch } = await snapshot(page);
        if (batch?.state === 'running') {
          await api(page, 'POST', SPEED + '/cancel', { batch_id: batch.id });
        }
        if (previousNode !== undefined) {
          expect(
            (await api(page, 'PUT', SPEED + '/settings', { node_url: previousNode })).status
          ).toBe(200);
        }
        expect(
          (await api(page, 'PUT', SPEED + '/settings', { direct_url: previousURL })).status
        ).toBe(200);
      } finally {
        if (stopped) {
          expect((await api(page, 'POST', '/api/service/control?action=start')).status).toBe(200);
          await expect
            .poll(
              async () => {
                const state = await api(page, 'GET', '/api/service/status');
                return state.data?.running_kernels;
              },
              { timeout: T.save }
            )
            .toEqual([core]);
        }
      }
    }
  }
);

test(
  'speed-a11y: темы dark и light',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'проверка axe вкладки замера скорости не зависит от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem('theme', 'dark'));
    const guard = attachConsoleGuard(page);
    await openSpeed(page);
    await page.getByTestId('speed-settings-toggle').click();
    for (const theme of ['dark', 'light'] as const) {
      await switchThemeInPlace(page, theme);
      expect(
        await axeSevere(page, '[data-testid="proxies-runtime-tabs"]'),
        `${theme}: вкладки`
      ).toEqual([]);
      expect(await axeSevere(page, '[data-testid="speedtest-panel"]'), `${theme}: панель`).toEqual(
        []
      );
    }
    await guard.assertClean();
  }
);

async function verifySpeedRowsMobile390(panel: ReturnType<Page['getByTestId']>): Promise<void> {
  const problems = await panel.evaluate((root) => {
    function checkRowGeometry(row: HTMLElement, label: string, issues: string[]): void {
      const rect = row.getBoundingClientRect();
      if (row.scrollWidth > row.clientWidth + 1 || rect.right > window.innerWidth + 1) {
        issues.push(
          `${label}: горизонтальный вылет (${Math.round(rect.right)} > ${window.innerWidth})`
        );
      }
      const actions = row.querySelector<HTMLElement>('.speed-actions');
      const metrics = row.querySelector<HTMLElement>('.speed-metrics-line');
      if (!actions || !metrics) return;
      const aRect = actions.getBoundingClientRect();
      const mRect = metrics.getBoundingClientRect();
      if (aRect.top >= mRect.top) {
        issues.push(`${label}: действия не в 1-м ярусе над метриками`);
      }
      const extra = row.querySelector<HTMLElement>('.speed-extra');
      const coreHeight = extra ? mRect.bottom - rect.top + 16 : rect.height;
      if (coreHeight > 120) {
        issues.push(`${label}: 2-ярусная высота ${Math.round(coreHeight)}px > 120px`);
      }
    }

    function checkRowButtons(row: HTMLElement, label: string, issues: string[]): void {
      for (const btn of row.querySelectorAll<HTMLElement>('button')) {
        const b = btn.getBoundingClientRect();
        if (b.width <= 0 || b.height <= 0) continue;
        if (b.width < 43.5 || b.height < 43.5) {
          issues.push(`${label}: кнопка ${Math.round(b.width)}x${Math.round(b.height)}px < 44px`);
        }
      }
    }

    const rows = Array.from(
      root.querySelectorAll<HTMLElement>('[data-testid="speed-direct"], [data-testid="speed-row"]')
    );
    if (rows.length === 0) return ['не найдено строк speed-direct/speed-row'];
    const issues: string[] = [];
    for (const row of rows) {
      const rect = row.getBoundingClientRect();
      if (rect.width <= 0 || rect.height <= 0) continue;
      const label = row.getAttribute('data-testid') ?? 'row';
      checkRowGeometry(row, label, issues);
      checkRowButtons(row, label, issues);
    }
    return issues;
  });
  expect(problems, '390px: компактная 2-ярусная вёрстка speed-row/speed-direct').toEqual([]);
}

test(
  'speed-viewport: адрес, клавиатура и ширина вкладки',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'маршрутизация, клавиатурная навигация и вёрстка вкладки скорости не зависят от активного ядра; covered-by: routing: взятие и отпускание'
    }
  },
  async ({ page }) => {
    let guard = attachConsoleGuard(page);
    await openSpeed(page);
    const groups = page.getByTestId('proxies-tab-groups');
    const speed = page.getByTestId('proxies-tab-speedtest');
    const panel = page.getByTestId('speedtest-panel');
    await expect(speed).toHaveAttribute('aria-controls', 'speedtest-panel');
    await expect(panel).toHaveAttribute('aria-labelledby', 'proxies-tab-speedtest');
    await speed.press('ArrowLeft');
    await expect(groups).toBeFocused();
    await expect(page).toHaveURL(/#\/proxies$/);
    await expect(panel).toBeHidden();
    await groups.press('ArrowRight');
    await expect(speed).toBeFocused();
    await expect(page).toHaveURL(/#\/proxies\?tab=speedtest$/);
    for (const theme of ['light', 'dark']) {
      await page.evaluate((value) => localStorage.setItem('theme', value), theme);
      await guard.assertClean();
      await page.reload({ waitUntil: 'domcontentloaded' });
      guard = attachConsoleGuard(page);
      await expect(panel).toBeVisible({ timeout: T.page });
      await page.getByTestId('speed-settings-toggle').click();
      await expect(page.getByTestId('speed-direct-url')).toBeVisible();
      for (const width of [390, 768, 1280]) {
        await page.setViewportSize({ width, height: 900 });
        const layout = await panel.evaluate((element, narrow) => {
          const nodes = [...element.querySelectorAll('button, a, input, select')].filter((node) => {
            const box = node.getBoundingClientRect();
            const style = getComputedStyle(node);
            return (
              style.display !== 'none' &&
              style.visibility !== 'hidden' &&
              box.width > 0 &&
              box.height > 0
            );
          });
          const boxes = nodes.map((node) => {
            const box = node.getBoundingClientRect();
            return {
              tag: node.tagName,
              top: box.top,
              right: box.right,
              bottom: box.bottom,
              left: box.left,
              height: box.height
            };
          });
          let overlap = false;
          for (let i = 0; i < boxes.length; i += 1) {
            for (let j = i + 1; j < boxes.length; j += 1) {
              const a = boxes[i];
              const b = boxes[j];
              const widthOverlap = Math.min(a.right, b.right) - Math.max(a.left, b.left);
              const heightOverlap = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top);
              if (widthOverlap > 1 && heightOverlap > 1) overlap = true;
            }
          }
          const shortButton =
            narrow && boxes.some((box) => box.tag === 'BUTTON' && box.height < 44);
          return {
            overlap,
            shortButton,
            count: boxes.length,
            overflow: element.scrollWidth <= element.clientWidth + 1
          };
        }, width <= 768);
        expect(layout.overflow).toBe(true);
        expect(layout.overlap).toBe(false);
        expect(layout.shortButton).toBe(false);
        expect(layout.count).toBeGreaterThan(0);
        if (width === 390) {
          await verifySpeedRowsMobile390(panel);
        }
      }
    }
    test.info().annotations.push(
      {
        type: 'limitation',
        description: 'CPU: отдельная ветка ограничения процессором на стенде не создаётся'
      },
      {
        type: 'limitation',
        description: 'MIPS: отдельный профиль мощности не создаётся'
      },
      {
        type: 'limitation',
        description: '60 узлов: шаг страницы не наполняется синтетическими узлами'
      },
      {
        type: 'limitation',
        description: 'длинные имена: отдельный набор не создаётся, проверяется только живой список'
      }
    );
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.setViewportSize({ width: 390, height: 900 });
    await expect(panel).toBeVisible({ timeout: T.page });
    expect(await panel.evaluate((element) => element.scrollWidth <= element.clientWidth + 1)).toBe(
      true
    );
    const runBox = await page.getByTestId('speed-direct-run').boundingBox();
    expect(runBox?.height ?? 0).toBeGreaterThanOrEqual(44);
    await guard.assertClean();
  }
);

type SpeedSnap = Awaited<ReturnType<typeof snapshot>>;

async function verifySpeedTabQuotaAndAdapters(page: Page, snap: SpeedSnap): Promise<void> {
  const direct = (snap.results ?? []).find((row) => row.ref === 'direct');
  const quotaUnknown = say('speed.direct.quota_unknown');
  if (direct?.quota_accounting === 'excluded') {
    await expect(page.getByTestId('speed-rank-direct')).not.toContainText(quotaUnknown);
  } else {
    await expect(page.getByTestId('speed-rank-direct')).toContainText(quotaUnknown);
  }
  if (direct?.bypass === 'verified' && direct.quota_accounting !== 'excluded') {
    await expect(page.getByTestId('speed-rank-direct')).toContainText(quotaUnknown);
  }
  const adapters = Object.values(snap.adapters ?? {});
  if (await expectUnverifiedBanner(page, snap)) {
    await expect(page.getByTestId('speed-nodes-unverified')).toBeVisible();
  } else {
    await expect(page.getByTestId('speed-nodes-unverified')).toHaveCount(0);
  }
  await expect(page.getByTestId('speed-direct')).toBeVisible();
  if (adapters.length === 0 || adapters.some((adapter) => adapter.state !== 'verified')) {
    test.info().annotations.push({
      type: 'limitation',
      description:
        'положительный узловой замер не доказан: имя speed-active-core остаётся отдельному плану'
    });
  }
}

async function verifySpeedTabEstimates(page: Page, snap: SpeedSnap): Promise<void> {
  if (snap.heavy?.kind === 'ping') {
    await expect(page.getByTestId('speed-status')).toContainText(say('speed.busy_ping'));
  } else {
    await expect(page.getByTestId('speed-start-error')).toHaveCount(0);
  }
  const scopeEstimate = page.getByTestId('speed-scope-estimate');
  if ((await scopeEstimate.count()) > 0) await expect(scopeEstimate.first()).not.toHaveText('');
  if (snap.settings.direct_url) {
    await expect(page.getByTestId('speed-direct-estimate')).toBeVisible();
  } else {
    test.info().annotations.push({
      type: 'limitation',
      description: 'ожидаемый объём прямого замера скрыт: адрес файла на стенде пуст'
    });
  }
}

test(
  'speed-limits-note: честный расход на вкладке и в лимитах',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'отображение расхода трафика замера и пометки в лимитах не зависят от активного ядра; covered-by: speed-active-core: продуктовый путь узла, отказ адаптера, очередь и выбор'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.page * 3);
    const guard = attachConsoleGuard(page);
    await openSpeed(page);
    const snap = await snapshot(page);
    await expect(page.getByTestId('proxies-tab-speedtest')).toBeVisible();
    await expect(page.getByTestId('speed-direct')).toBeVisible();
    await expect(page.getByTestId('speed-limits-note')).toContainText(say('speed.limits_note'));
    await verifySpeedTabQuotaAndAdapters(page, snap);
    await verifySpeedTabEstimates(page, snap);
    const view = await api(page, 'GET', '/api/configlayer/proxies');
    expect(view.status, 'вид прокси').toBe(200);
    const state = String(view.data?.state ?? '');
    const noSocket = state === 'user_profile' && view.data?.no_socket === true;
    await expect(page.getByTestId('speed-direct')).toBeVisible();
    if (!noSocket) {
      test.info().annotations.push({
        type: 'limitation',
        description: `no_socket не активен (state=${state}); вкладка direct проверена в текущем состоянии`
      });
    }
    await page.goto('/#/traffic?tab=limits', { waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('traffic-limits-measure-note')).toContainText(
      say('speed.limits_note'),
      {
        timeout: T.page
      }
    );
    await page.getByTestId('traffic-limit-add').click();
    await expect(page.getByTestId('traffic-limit-measure-note')).toContainText(
      say('speed.limits_note')
    );
    await page.getByTestId('traffic-limit-cancel').click();
    await guard.assertClean();
  }
);

interface SpeedMember {
  member: string;
  kind: string;
  ref?: string;
}

interface SpeedGroup {
  id: string;
  mode: string;
  current: string;
  members: SpeedMember[];
  hold?: { kind?: string };
}

async function proxyGroups(page: Page): Promise<SpeedGroup[]> {
  const res = await api(page, 'GET', '/api/configlayer/proxies');
  expect(res.status, 'вид прокси').toBe(200);
  return ((res.data?.groups ?? []) as SpeedGroup[]).map((group) => ({
    ...group,
    current: group.current ?? '',
    members: group.members ?? []
  }));
}

async function servicePid(page: Page): Promise<number> {
  const res = await api(page, 'GET', '/api/service/status');
  expect(res.status, 'состояние службы').toBe(200);
  return Number(res.data?.pid ?? 0);
}

interface CatalogNode {
  ref?: string;
  groups?: string[];
  availability?: { available?: boolean };
}

async function runSkipped(
  page: Page,
  body: { scope: 'group'; group: string } | { scope: 'all' },
  source: string
) {
  if (!(await page.getByTestId('speed-source').isVisible())) await openSpeed(page);
  const select = page.getByTestId('speed-source');
  if ((await select.inputValue()) !== source) await select.selectOption(source);
  const started = await api(page, 'POST', SPEED + '/start', { ...body, confirmed: true });
  expect([200, 202]).toContain(started.status);
  await expect
    .poll(async () => (await speedBatch(page))?.state ?? '', { timeout: T.save })
    .not.toBe('running');
  const snap = await api(page, 'GET', SPEED);
  const batch = snap.data?.batch as {
    scope?: string;
    skipped?: number;
    rows?: { ref?: string; status?: string; reason?: string }[];
  } | null;
  expect(batch?.scope).toBe(body.scope);
  const nodes = (batch?.rows ?? []).filter((row) => row.ref && row.ref !== 'direct');
  expect(nodes.length).toBeGreaterThan(0);
  expect(nodes.every((row) => row.status === 'skipped' && (row.reason ?? '') !== '')).toBe(true);
  await expect(page.getByTestId('speed-skipped')).toBeVisible({ timeout: T.page });
}

async function queueSkips(page: Page, groupId: string) {
  const snap = await api(page, 'GET', SPEED);
  expect(snap.status).toBe(200);
  const nodes = (snap.data?.catalog as { nodes?: CatalogNode[] } | undefined)?.nodes ?? [];
  const groupNodes = nodes.filter((node) => (node.groups ?? []).includes(groupId) && node.ref);
  const previous = String(
    (snap.data?.settings as { direct_url?: string } | undefined)?.direct_url ?? ''
  );
  if ((snap.data?.batch as { state?: string } | null)?.state === 'running') {
    test.info().annotations.push({
      type: 'limitation',
      description: 'очередь группы и списка не запускалась: уже идёт другой замер'
    });
    return;
  }
  try {
    expect((await api(page, 'PUT', SPEED + '/settings', { direct_url: '' })).status).toBe(200);
    if (groupNodes.length === 0 || groupNodes.some((node) => node.availability?.available)) {
      test.info().annotations.push({
        type: 'limitation',
        description:
          'очередь группы не запускалась: нет недоступных узлов или адаптер уже допускает замер'
      });
    } else {
      await runSkipped(page, { scope: 'group', group: groupId }, groupId);
    }
    if (nodes.length === 0 || nodes.some((node) => node.availability?.available)) {
      test.info().annotations.push({
        type: 'limitation',
        description:
          'очередь всего списка не запускалась: нет недоступных узлов или адаптер уже допускает замер'
      });
    } else {
      await runSkipped(page, { scope: 'all' }, '__all__');
    }
  } finally {
    expect((await api(page, 'PUT', SPEED + '/settings', { direct_url: previous })).status).toBe(
      200
    );
    const batch = await speedBatch(page);
    if (batch?.state === 'running') {
      await api(page, 'POST', SPEED + '/cancel', { batch_id: batch.id });
    }
  }
}

async function keepGroupFilter(page: Page, groupId: string) {
  await page.goto(`/#/proxies?group=${encodeURIComponent(groupId)}`, {
    waitUntil: 'domcontentloaded'
  });
  const card = page.getByTestId(`proxy-group-${groupId}`);
  await expect(card).toBeVisible({ timeout: T.page });
  const chip = card.getByRole('button', { name: /Рабочие|Working/ });
  await chip.click();
  await expect(chip).toHaveClass(/active/);
  await page.getByTestId('proxies-tab-speedtest').click();
  await expect(page.getByTestId('speed-direct')).toBeVisible();
  await page.getByTestId('proxies-tab-groups').click();
  await expect(card.getByRole('button', { name: /Рабочие|Working/ })).toHaveClass(/active/);
}

async function speedBatch(page: Page): Promise<{ id: string; state: string } | null> {
  const res = await api(page, 'GET', SPEED);
  expect(res.status, 'снимок замера').toBe(200);
  const batch = res.data?.batch as { id?: string; state?: string } | null | undefined;
  if (!batch?.id || !batch.state) return null;
  return { id: batch.id, state: batch.state };
}

async function confirmIfWeak(page: Page, profileClass: string) {
  if (profileClass === 'weak' || profileClass === 'minimal') {
    await page
      .getByRole('dialog')
      .getByRole('button', { name: /Запустить всё равно|Run anyway/ })
      .click();
  }
}

async function selectMemberSafe(page: Page, groupId: string, member: string) {
  await expect
    .poll(
      async () => {
        const res = await api(page, 'POST', '/api/configlayer/routing/select', {
          group: groupId,
          member
        });
        if (res.status === 200) return 'ok';
        if (
          res.status === 409 &&
          ['select_busy', 'apply_busy', 'kernel_restarting', 'kernel_op_in_progress'].includes(
            String(res.code ?? '')
          )
        ) {
          return 'busy';
        }
        return `${res.status}:${res.code ?? ''}`;
      },
      { message: 'переключение узла группы', timeout: T.save, intervals: [1000] }
    )
    .toBe('ok');
}

async function launchSpeedOnce(
  page: Page,
  trigger: () => Promise<void>,
  profileClass?: string
): Promise<string> {
  const startResp = page.waitForResponse(
    (res) => res.url().endsWith(SPEED + '/start') && res.request().method() === 'POST',
    { timeout: T.page }
  );
  await trigger();
  if (profileClass) await confirmIfWeak(page, profileClass);
  const started = await startResp;
  expect([200, 202]).toContain(started.status());
  const body = (await started.json()) as { data?: { batch_id?: string } };
  const startedId = String(body.data?.batch_id ?? '');
  expect(startedId, 'batch_id запущенного замера').not.toBe('');
  let finalState = '';
  await expect
    .poll(
      async () => {
        const s = await snapshot(page);
        const st = s.batch?.id === startedId ? (s.batch?.state ?? '') : '';
        if (st === 'completed' || st === 'failed') finalState = st;
        return finalState;
      },
      { timeout: T.save * 2, intervals: [500] }
    )
    .not.toBe('');
  return finalState;
}

async function launchSpeedBatch(page: Page, trigger: () => Promise<void>, profileClass?: string) {
  let state = await launchSpeedOnce(page, trigger, profileClass);
  // Единичный сетевой таймаут внешнего узла на стенде: один повтор перед падением.
  if (profileClass && state === 'failed')
    state = await launchSpeedOnce(page, trigger, profileClass);
  expect(state, 'итоговое состояние батча замера').toBe('completed');
  await expect(page.getByTestId('speed-status')).toHaveAttribute('data-state', 'completed', {
    timeout: T.page
  });
  return snapshot(page);
}

function pickManualGroup(groups: SpeedGroup[], initial: SpeedSnap): SpeedGroup {
  const availNodes = (initial.catalog?.nodes ?? []).filter(
    (node) => node.availability?.available === true
  );
  const withTwo = (group: SpeedGroup) =>
    group.mode === 'manual' &&
    group.members.filter((member) => member.kind === 'node' && member.ref).length >= 2;
  const manual =
    groups.find(
      (group) => withTwo(group) && availNodes.some((node) => (node.groups ?? []).includes(group.id))
    ) ?? groups.find(withTwo);
  if (!manual) throw new Error('На стенде нет ручной группы с двумя узлами.');
  return manual;
}

async function verifyDirectMeasure(page: Page, directUrl: string) {
  expect((await api(page, 'PUT', SPEED + '/settings', { direct_url: directUrl })).status).toBe(200);
  await openSpeed(page);
  const afterDirect = await launchSpeedBatch(page, () => startDirect(page));
  const directRow = page.getByTestId('speed-rank-direct');
  await expect(directRow).toBeVisible();
  await expect(directRow).not.toHaveAttribute('data-rank');
  await expect(directRow).toContainText(say('speed.direct.maybe_proxied'));
  await expect(directRow).toContainText(say('speed.direct.quota_unknown'));
  await expect(page.getByTestId('speed-direct-cpu')).not.toHaveText('');
  const directRes = (afterDirect.results ?? []).find((row) => row.ref === 'direct');
  expect(directRes?.status).toBe('ok');
  expect(directRes?.bytes ?? 0).toBeGreaterThan(0);
  expect(directRes?.bypass).toBe('unverified');
  expect(directRes?.quota_accounting).toBe('unverified');
  return directRow;
}

async function verifyUnverifiedAdapterBranch(
  page: Page,
  manualId: string,
  core: string,
  reason: string | undefined,
  directRow: ReturnType<Page['getByTestId']>
): Promise<void> {
  await page.getByTestId('speed-source').selectOption(manualId);
  await expect(page.getByTestId('speed-nodes-unverified')).toBeVisible();
  await expect(page.getByTestId('speed-none-eligible')).toBeVisible();
  await expect(page.getByTestId('speed-scope-run')).toHaveCount(0);
  const rows = page.locator('[data-testid="speed-row"]');
  const rowCount = await rows.count();
  expect(rowCount).toBeGreaterThan(0);
  for (let i = 0; i < rowCount; i += 1) {
    await expect(rows.nth(i)).toHaveAttribute('data-unavailable', 'true');
    await expect(rows.nth(i).locator('.speed-reason')).not.toHaveText('');
  }
  const resultsBeforeDenied = (await snapshot(page)).results?.length ?? 0;
  const startRespPromise = page.waitForResponse(
    (res) => res.url().endsWith(SPEED + '/start') && res.request().method() === 'POST',
    { timeout: T.page }
  );
  await rows.first().locator('[data-speed-measure]').click();
  expect((await startRespPromise).status()).toBe(409);
  await expect(page.getByTestId('speed-start-error')).toBeVisible({ timeout: T.page });
  const afterDenied = await snapshot(page);
  expect(afterDenied.results?.length ?? 0).toBe(resultsBeforeDenied);
  expect(afterDenied.batch?.scope).not.toBe('node');
  await expect(page.locator('[data-rank]')).toHaveCount(0);
  await expect(directRow).toBeVisible();

  const qStart = await api(page, 'POST', SPEED + '/start', {
    scope: 'group',
    group: manualId,
    confirmed: true
  });
  expect([200, 202]).toContain(qStart.status);
  await expect
    .poll(async () => (await snapshot(page)).batch?.state ?? '', { timeout: T.save })
    .not.toBe('running');
  const qSnap = await snapshot(page);
  expect(qSnap.batch?.scope).toBe('group');
  const qRows = qSnap.batch?.rows ?? [];
  const qDirect = qRows.find((row) => row.ref === 'direct');
  const qNodes = qRows.filter((row) => row.ref && row.ref !== 'direct');
  expect(qDirect?.status).toBe('ok');
  expect(qDirect?.quota_accounting).toBe('unverified');
  expect(qNodes.length).toBeGreaterThan(0);
  expect(
    qNodes.every(
      (row) =>
        row.status === 'skipped' &&
        row.reason === reason &&
        (row.bytes ?? 0) === 0 &&
        row.quota_accounting !== 'excluded'
    )
  ).toBe(true);
  await expect(page.getByTestId('speed-skipped')).toBeVisible({ timeout: T.page });
  test.info().annotations.push({
    type: 'limitation',
    description: `adapter-unavailable (${core}/${reason ?? 'unknown'}): положительный узловой замер не поддержан и не зачтён`
  });
}

async function prepareActiveCoreNode(
  page: Page,
  manual: SpeedGroup
): Promise<{ activeRef: string; readySnap: SpeedSnap; changedSelection: boolean }> {
  let readySnap = await snapshot(page);
  let changedSelection = false;
  const isStubNode = (ref?: string) => {
    if (!ref) return false;
    const cat = (readySnap.catalog?.nodes ?? []).find((n) => n.ref === ref);
    return (cat?.display ?? '').startsWith(PREFIX);
  };
  let activeNode = (readySnap.catalog?.nodes ?? []).find(
    (node) =>
      node.availability?.available === true &&
      (node.groups ?? []).includes(manual.id) &&
      !(node.display ?? '').startsWith(PREFIX)
  );
  if (!activeNode) {
    const manualNodes = manual.members.filter((member) => member.kind === 'node' && member.ref);
    const realNodes = manualNodes.filter((member) => !isStubNode(member.ref));
    const pool = realNodes.length > 0 ? realNodes : manualNodes;
    const target = pool.find((member) => member.member === manual.current) ?? pool[0];
    if (!target?.ref) throw new Error('В ручной группе нет узла для подготовки active-core.');
    if (manual.current !== target.member) {
      await selectMemberSafe(page, manual.id, target.member);
      changedSelection = true;
    }
    await waitApplyIdle(page, 'перед штатной подготовкой active-core пути');
    await applyAndWait(page);
    await expect
      .poll(
        async () => {
          readySnap = await snapshot(page);
          return (readySnap.catalog?.nodes ?? []).some(
            (node) =>
              node.ref === target.ref &&
              node.availability?.available === true &&
              (node.groups ?? []).includes(manual.id)
          );
        },
        { timeout: T.save * 2, intervals: [1000] }
      )
      .toBe(true);
    activeNode = (readySnap.catalog?.nodes ?? []).find((node) => node.ref === target.ref);
  }
  if (!activeNode?.ref) throw new Error('Подтверждённый узел active-core не найден в каталоге.');
  return { activeRef: activeNode.ref, readySnap, changedSelection };
}

async function verifyInactiveNodeDenied(
  page: Page,
  readySnap: SpeedSnap,
  manualId: string,
  activeRef: string
): Promise<void> {
  const inactiveNode = (readySnap.catalog?.nodes ?? []).find(
    (node) =>
      node.ref &&
      node.ref !== activeRef &&
      (node.groups ?? []).includes(manualId) &&
      node.availability?.available !== true
  );
  if (!inactiveNode?.ref) return;
  const inactiveRow = page.locator(`[data-speed-row="${inactiveNode.ref}"]`);
  await expect(inactiveRow).toHaveAttribute('data-unavailable', 'true');
  await expect(inactiveRow.locator('.speed-reason')).not.toHaveText('');
  const deniedPromise = page.waitForResponse(
    (res) => res.url().endsWith(SPEED + '/start') && res.request().method() === 'POST',
    { timeout: T.page }
  );
  await inactiveRow.locator('[data-speed-measure]').click();
  expect((await deniedPromise).status()).toBe(409);
  await expect(page.getByTestId('speed-start-error')).toBeVisible({ timeout: T.page });
  const afterInactive = await snapshot(page);
  expect(afterInactive.batch?.scope).not.toBe('node');
}

async function verifyActiveCoreNodeAndQueue(
  page: Page,
  core: string,
  activeRef: string,
  profileClass: string,
  activeRow: ReturnType<Page['locator']>,
  directRow: ReturnType<Page['getByTestId']>
): Promise<void> {
  const measuredSnap = await launchSpeedBatch(
    page,
    () => activeRow.locator('[data-speed-measure]').click(),
    profileClass
  );
  expect(measuredSnap.batch?.scope).toBe('node');
  expect(measuredSnap.batch?.actual_bytes ?? 0).toBeGreaterThan(0);
  const measuredNode = (measuredSnap.results ?? []).find((row) => row.ref === activeRef);
  expect(measuredNode?.status).toBe('ok');
  expect(measuredNode?.kernel).toBe(core);
  expect((measuredNode?.kernel_version ?? '').trim()).not.toBe('');
  expect(measuredNode?.bytes ?? 0).toBeGreaterThan(0);
  expect(measuredNode?.mbps ?? 0).toBeGreaterThan(0);
  expect(measuredNode?.latency_ms ?? 0).toBeGreaterThan(0);
  expect(measuredNode?.cpu_peak_pct).not.toBeNull();
  expect(measuredNode?.quota_accounting).toBe('excluded');
  await expect(activeRow).toHaveAttribute('data-rank', '1', { timeout: T.page });
  await expect(activeRow).toHaveAttribute('data-kernel', core);
  await expect(activeRow.locator('.speed-version')).not.toHaveText('');
  await expect(activeRow.locator('.speed-mbps')).not.toHaveText('—');
  await expect(activeRow.locator('.speed-ms')).not.toHaveText('—');
  await expect(activeRow.locator('.speed-cpu')).not.toHaveText('—');
  const nodeTraffic = activeRow.getByTestId('speed-node-traffic');
  await expect(nodeTraffic, 'расход трафика в строке измеренного узла').toBeVisible({
    timeout: T.page
  });
  await expect(nodeTraffic).toContainText(/\d/);
  await expect(directRow).not.toHaveAttribute('data-rank');

  await expect(page.getByTestId('speed-scope-run')).toBeVisible();
  const groupSnap = await launchSpeedBatch(
    page,
    () => page.getByTestId('speed-scope-run').click(),
    profileClass
  );
  expect(groupSnap.batch?.scope).toBe('group');
  const gRows = groupSnap.batch?.rows ?? [];
  expect(gRows.find((row) => row.ref === 'direct')?.status).toBe('ok');
  const gActive = gRows.find((row) => row.ref === activeRef);
  expect(gActive?.status).toBe('ok');
  expect(gActive?.quota_accounting).toBe('excluded');
  const gOthers = gRows.filter((row) => row.ref && row.ref !== 'direct' && row.ref !== activeRef);
  expect(gOthers.length).toBeGreaterThan(0);
  expect(
    gOthers.every((row) => ['ok', 'failed', 'skipped'].includes(row.status ?? '')),
    'статусы остальных узлов в групповом замере'
  ).toBe(true);
  const gSkipped = gOthers.filter((row) => row.status === 'skipped');
  if (gSkipped.length > 0) {
    expect(
      gSkipped.every(
        (row) =>
          (row.bytes ?? 0) === 0 && (row.reason ?? '') !== '' && row.quota_accounting !== 'excluded'
      )
    ).toBe(true);
    await expect(page.getByTestId('speed-skipped')).toBeVisible({ timeout: T.page });
  }
  const gMeasuredOthers = gOthers.filter((row) => row.status === 'ok');
  expect(
    gMeasuredOthers.every((row) => (row.bytes ?? 0) > 0 && row.quota_accounting === 'excluded'),
    'измеренные совместимые неактивные узлы исключены из квоты и имеют байты'
  ).toBe(true);
}

async function verifyInactiveCompatibleNode(
  page: Page,
  readySnap: SpeedSnap,
  core: string,
  manualId: string,
  activeRef: string,
  profileClass: string
): Promise<void> {
  const liveManual = (await proxyGroups(page)).find((group) => group.id === manualId);
  if (!liveManual) return;
  const beforeCurrent = liveManual.current;
  const availByRef = new Map(
    (readySnap.catalog?.nodes ?? []).map((node) => [node.ref ?? '', node])
  );
  const candidates = liveManual.members.filter((member) => {
    if (member.kind !== 'node' || !member.ref) return false;
    if (member.ref === activeRef || member.member === beforeCurrent) return false;
    return availByRef.get(member.ref)?.availability?.available === true;
  });
  const target =
    candidates.find((m) => !(availByRef.get(m.ref ?? '')?.display ?? '').startsWith(PREFIX)) ??
    candidates[0];
  if (!target?.ref) return;

  const targetRow = page.locator(`[data-speed-row="${target.ref}"]`);
  await expect(targetRow).toBeVisible({ timeout: T.page });
  await expect(targetRow).not.toHaveAttribute('data-unavailable', 'true');
  const finalState = await launchSpeedOnce(
    page,
    () => targetRow.locator('[data-speed-measure]').click(),
    profileClass
  );
  expect(['completed', 'failed']).toContain(finalState);
  const afterSnap = await snapshot(page);
  expect(afterSnap.batch?.scope).toBe('node');
  if (finalState === 'completed') {
    const measured = (afterSnap.results ?? []).find((row) => row.ref === target.ref);
    expect(measured?.status).toBe('ok');
    expect(measured?.kernel).toBe(core);
    expect(measured?.bytes ?? 0).toBeGreaterThan(0);
    expect(measured?.quota_accounting).toBe('excluded');
    await expect(targetRow.getByTestId('speed-node-traffic')).toBeVisible({ timeout: T.page });
  }
  const afterCurrent = (await proxyGroups(page)).find((group) => group.id === manualId)?.current;
  expect(
    afterCurrent,
    'CORE2-06: замер совместимого неактивного узла не меняет текущий маршрут группы'
  ).toBe(beforeCurrent);
}

async function verifyCancelAndReopen(
  page: Page,
  manualId: string,
  cancelUrl: string,
  downloadUrl: string,
  profileClass: string,
  activeRow: ReturnType<Page['locator']>
): Promise<void> {
  expect((await api(page, 'PUT', SPEED + '/settings', { node_url: cancelUrl })).status).toBe(200);
  await page.reload({ waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('speed-direct')).toBeVisible({ timeout: T.page });
  await page.getByTestId('speed-source').selectOption(manualId);
  const cancelStartResp = page.waitForResponse(
    (res) => res.url().endsWith(SPEED + '/start') && res.request().method() === 'POST',
    { timeout: T.page }
  );
  await activeRow.locator('[data-speed-measure]').click();
  await confirmIfWeak(page, profileClass);
  const cancelStarted = await cancelStartResp;
  expect([200, 202]).toContain(cancelStarted.status());
  const cancelId = String(
    ((await cancelStarted.json()) as { data?: { batch_id?: string } }).data?.batch_id ?? ''
  );
  expect(cancelId, 'batch_id отменяемого замера').not.toBe('');
  const cancelBtn = page.getByTestId('speed-cancel');
  if (await cancelBtn.isVisible({ timeout: 5000 }).catch(() => false)) {
    await cancelBtn.click();
  }
  await expect
    .poll(
      async () => {
        const s = await snapshot(page);
        return s.batch?.id === cancelId ? (s.batch?.state ?? '') : 'running';
      },
      { timeout: T.save * 2, intervals: [500] }
    )
    .not.toBe('running');
  const afterCancelState = (await snapshot(page)).batch?.state ?? '';
  expect(['cancelled', 'completed']).toContain(afterCancelState);
  await page.reload({ waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('speed-status')).toHaveAttribute('data-state', afterCancelState, {
    timeout: T.page
  });
  await expect(page.getByTestId('speed-direct-result')).toBeVisible();

  expect((await api(page, 'PUT', SPEED + '/settings', { node_url: downloadUrl })).status).toBe(200);
  await page.getByTestId('speed-source').selectOption(manualId);
  await launchSpeedBatch(
    page,
    () => activeRow.locator('[data-speed-measure]').click(),
    profileClass
  );
  await expect(activeRow).toHaveAttribute('data-rank', '1', { timeout: T.page });
}

async function verifyManualActivateStale(
  page: Page,
  manualId: string,
  activeRef: string,
  activeRow: ReturnType<Page['locator']>
): Promise<boolean> {
  const liveManual = (await proxyGroups(page)).find((group) => group.id === manualId);
  const otherMember = liveManual?.members.find(
    (member) => member.kind === 'node' && member.ref && member.ref !== activeRef
  );
  if (!liveManual || !otherMember?.ref) return false;
  const beforePid = await servicePid(page);
  const beforeBatchId = (await snapshot(page)).batch?.id ?? '';
  const activateBtn = page.locator(`[data-speed-activate][data-node="${otherMember.ref}"]`);
  await expect(activateBtn).toBeVisible({ timeout: T.page });
  const holdKind = liveManual.hold?.kind ?? '';
  const held = holdKind === 'quota';
  const scheduled = holdKind === 'schedule' || holdKind === 'override';
  if (held) await expect(activateBtn).toHaveAttribute('aria-disabled', 'true');
  const selectWait = scheduled
    ? page
        .waitForResponse(
          (res) =>
            res.url().includes('/api/configlayer/routing/select') &&
            res.request().method() === 'POST',
          { timeout: T.save }
        )
        .catch(() => null)
    : null;
  await activateBtn.click();
  let moved = false;
  if (scheduled) {
    const posted = await selectWait;
    if (posted) expect([200, 409]).toContain(posted.status());
    const nextCurrent =
      (await proxyGroups(page)).find((group) => group.id === manualId)?.current ?? '';
    moved = nextCurrent === otherMember.member;
  } else if (!held) {
    await expect
      .poll(async () => (await proxyGroups(page)).find((group) => group.id === manualId)?.current, {
        timeout: T.save
      })
      .toBe(otherMember.member);
    moved = true;
  }
  expect(await servicePid(page), 'PID ядра после ручного выбора').toBe(beforePid);
  const afterSelect = await snapshot(page);
  expect(afterSelect.batch?.id ?? '', 'ручной выбор не запускает второй замер').toBe(beforeBatchId);
  expect(afterSelect.batch?.state).not.toBe('running');
  if (moved) {
    const staleNode = (afterSelect.results ?? []).find((row) => row.ref === activeRef);
    expect(staleNode?.stale).toBe(true);
    await expect(activeRow).toContainText(say('speed.stale'), { timeout: T.page });
  }
  return moved;
}

test(
  'speed-active-core: продуктовый путь узла, отказ адаптера, очередь и выбор',
  { tag: CORE_TAG },
  async ({ page }) => {
    test.setTimeout(T.save * 8);
    const guard = attachConsoleGuard(page);
    const core = RT.core;
    const urls = await addresses(core);
    await openSpeed(page);
    const initial = await snapshot(page);
    const previousDirect = initial.settings.direct_url;
    const previousNode = initial.settings.node_url ?? '';
    const manual = pickManualGroup(await proxyGroups(page), initial);
    const origCurrent = manual.current;
    let changedSelection = false;

    const adapter = initial.adapters?.[core];
    expect(adapter, `статус адаптера ${core}`).toBeTruthy();

    try {
      const directRow = await verifyDirectMeasure(page, urls.direct);
      if (adapter?.state !== 'approved') {
        await verifyUnverifiedAdapterBranch(page, manual.id, core, adapter?.reason, directRow);
        await guard.assertClean();
        return;
      }
      const prepared = await prepareActiveCoreNode(page, manual);
      changedSelection = changedSelection || prepared.changedSelection;
      expect(
        (await api(page, 'PUT', SPEED + '/settings', { node_url: urls.download })).status
      ).toBe(200);
      await openSpeed(page);
      await page.getByTestId('speed-source').selectOption(manual.id);
      const activeRow = page.locator(`[data-speed-row="${prepared.activeRef}"]`);
      await expect(activeRow).toBeVisible({ timeout: T.page });
      await expect(activeRow).not.toHaveAttribute('data-unavailable', 'true');
      await verifyInactiveNodeDenied(page, prepared.readySnap, manual.id, prepared.activeRef);
      const profileClass = (await snapshot(page)).profile.class;
      await verifyActiveCoreNodeAndQueue(
        page,
        core,
        prepared.activeRef,
        profileClass,
        activeRow,
        directRow
      );
      await verifyInactiveCompatibleNode(
        page,
        prepared.readySnap,
        core,
        manual.id,
        prepared.activeRef,
        profileClass
      );
      await verifyCancelAndReopen(
        page,
        manual.id,
        urls.cancel,
        urls.download,
        profileClass,
        activeRow
      );
      if (await verifyManualActivateStale(page, manual.id, prepared.activeRef, activeRow)) {
        changedSelection = true;
      }
      await guard.assertClean();
    } finally {
      try {
        const cur = await snapshot(page);
        if (cur.batch?.state === 'running') {
          await api(page, 'POST', SPEED + '/cancel', { batch_id: cur.batch.id });
        }
        if (changedSelection && origCurrent) {
          await selectMemberSafe(page, manual.id, origCurrent);
        }
      } finally {
        await api(page, 'PUT', SPEED + '/settings', {
          direct_url: previousDirect,
          node_url: previousNode
        });
      }
    }
  }
);

async function verifyGaugeTransition(
  page: Page,
  manual: SpeedGroup,
  target: SpeedMember & { index: number; ref: string },
  beforePid: number,
  beforeBatch: Awaited<ReturnType<typeof speedBatch>>
): Promise<void> {
  await page.goto(`/#/proxies?group=${encodeURIComponent(manual.id)}`, {
    waitUntil: 'domcontentloaded'
  });
  const gauge = page.getByTestId(`proxy-node-speed-${manual.id}-${target.index}`);
  await expect(gauge).toBeVisible({ timeout: T.page });
  await gauge.click();
  await expect
    .poll(() =>
      page.evaluate(() => {
        const params = new URLSearchParams(window.location.hash.split('?')[1] ?? '');
        return {
          tab: params.get('tab') ?? '',
          node: params.get('node') ?? '',
          group: params.get('group') ?? ''
        };
      })
    )
    .toEqual({ tab: 'speedtest', node: target.ref, group: manual.id });
  await expect(page.getByTestId('speed-source')).toHaveValue(manual.id);
  await expect
    .poll(() =>
      page.locator('[data-testid="speed-row"]').evaluateAll((els, node) => {
        return (els as HTMLElement[]).some(
          (el) =>
            el.getAttribute('data-node') === node &&
            (el === document.activeElement || el.contains(document.activeElement))
        );
      }, target.ref)
    )
    .toBe(true);
  expect(await servicePid(page), 'PID после перехода').toBe(beforePid);
  const same = (await proxyGroups(page)).find((group) => group.id === manual.id);
  expect(same?.current, 'выбор после перехода').toBe(manual.current);
  const batch = await speedBatch(page);
  if (beforeBatch?.state === 'running') expect(batch?.id).toBe(beforeBatch.id);
  else expect(batch?.state).not.toBe('running');
  await expect(page.getByTestId('speed-rank-direct')).toBeVisible();
  await expect(page.getByTestId('speed-rank-direct')).not.toHaveAttribute('data-rank');
  await expect(page.getByTestId('speed-rank-direct')).toContainText(
    /Обход прокси не подтверждён|Proxy bypass is unverified/
  );
}

async function verifySelectionActivate(
  page: Page,
  manual: SpeedGroup,
  other: SpeedMember & { ref: string }
): Promise<boolean> {
  await page.goto(
    `/#/proxies?tab=speedtest&node=${encodeURIComponent(other.ref)}&group=${encodeURIComponent(manual.id)}`,
    { waitUntil: 'domcontentloaded' }
  );
  const activate = page.locator('[data-speed-activate]');
  let buttonIndex = -1;
  const count = await activate.count();
  for (let i = 0; i < count; i += 1) {
    if ((await activate.nth(i).getAttribute('data-node')) === other.ref) buttonIndex = i;
  }
  if (buttonIndex < 0) throw new Error('Кнопка выбора узла не найдена.');
  const button = activate.nth(buttonIndex);
  const holdKind = manual.hold?.kind ?? '';
  const held = holdKind === 'quota';
  const scheduled = holdKind === 'schedule' || holdKind === 'override';
  if (held) await expect(button).toHaveAttribute('aria-disabled', 'true');
  const selectWait = scheduled
    ? page
        .waitForResponse(
          (res) =>
            res.url().includes('/api/configlayer/routing/select') &&
            res.request().method() === 'POST',
          { timeout: T.save }
        )
        .catch(() => null)
    : null;
  await button.click();
  if (scheduled) {
    const posted = await selectWait;
    if (posted) expect([200, 409]).toContain(posted.status());
    const next = (await proxyGroups(page)).find((group) => group.id === manual.id)?.current ?? '';
    const changed = next !== manual.current;
    test.info().annotations.push({
      type: 'limitation',
      description: changed
        ? 'расписание не удержало ручной выбор: прежний узел будет возвращён'
        : 'расписание удержало ручной выбор на сервере'
    });
    return changed;
  }
  await expect
    .poll(async () => (await proxyGroups(page)).find((group) => group.id === manual.id)?.current, {
      timeout: T.save
    })
    .toBe(held ? manual.current : other.member);
  return !held;
}

async function verifySelectionProvenOrUnavailable(page: Page): Promise<void> {
  const snap = await api(page, 'GET', SPEED);
  const catalog = (snap.data?.catalog ?? {}) as {
    nodes?: { availability?: { available?: boolean } }[];
  };
  const measured = (snap.data?.results ?? []) as {
    ref?: string;
    status?: string;
    mbps?: number | null;
    stale?: boolean;
  }[];
  const proven =
    (catalog.nodes ?? []).some((node) => node.availability?.available) &&
    measured.some(
      (result) =>
        result.ref !== 'direct' && result.status === 'ok' && result.mbps != null && !result.stale
    );
  if (proven) {
    await expect(page.locator('[data-rank="1"]')).toBeVisible();
    return;
  }
  const unavailable = page.locator('[data-unavailable="true"]');
  if ((await unavailable.count()) > 0) await expect(unavailable.first()).toBeVisible();
  else await expect(page.getByTestId('speed-nodes-unverified')).toBeVisible();
  test.info().annotations.push({
    type: 'limitation',
    description:
      'adapter-unavailable: положительный результат узла не подтверждён, строка остаётся с причиной'
  });
}

test(
  'speed-selection: переход из плитки не выбирает узел и не запускает замер',
  {
    tag: ONE_CORE_TAG,
    annotation: {
      type: ONE_CORE_ANNOTATION,
      description:
        'навигация из плитки узла на вкладку скорости без побочных действий не зависит от активного ядра; covered-by: speed-active-core: продуктовый путь узла, отказ адаптера, очередь и выбор'
    }
  },
  async ({ page }) => {
    test.setTimeout(T.save * 6);
    await page.goto('/#/proxies', { waitUntil: 'domcontentloaded' });
    const groups = await proxyGroups(page);
    const manual = groups.find(
      (group) =>
        group.mode === 'manual' &&
        group.members.filter((member) => member.kind === 'node' && member.ref).length >= 2
    );
    if (!manual) throw new Error('На стенде нет ручной группы с двумя узлами.');
    const nodes = manual.members.flatMap((member, index) =>
      member.kind === 'node' && member.ref ? [{ ...member, index, ref: member.ref }] : []
    );
    const target = nodes.find((member) => member.member !== manual.current) ?? nodes[0];
    const other = nodes.find((member) => member.member !== manual.current);
    if (!other) throw new Error('В ручной группе нечего выбрать.');
    const beforePid = await servicePid(page);
    const beforeBatch = await speedBatch(page);
    let changed = false;
    try {
      await verifyGaugeTransition(page, manual, target, beforePid, beforeBatch);
      await page.goto(
        `/#/proxies?tab=speedtest&node=${encodeURIComponent('speed-missing')}&group=${encodeURIComponent(manual.id)}`,
        { waitUntil: 'domcontentloaded' }
      );
      await expect(page.getByTestId('speed-direct')).toBeVisible({ timeout: T.page });
      await expect(page.getByTestId('speed-focus-missing')).toBeVisible();
      await expect(page.getByTestId('speed-rank')).toBeVisible();
      changed = await verifySelectionActivate(page, manual, other);
      await verifySelectionProvenOrUnavailable(page);
      await queueSkips(page, manual.id);
      await keepGroupFilter(page, manual.id);
    } finally {
      if (changed && manual.current) {
        await selectMemberSafe(page, manual.id, manual.current);
      }
    }
  }
);
