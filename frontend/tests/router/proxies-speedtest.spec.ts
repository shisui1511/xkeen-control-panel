// e2e-pages: proxies
// router-area: routing
import { execFile } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { expect, test, type Page } from '@playwright/test';
import { axeSevere } from './lib/axe';
import { attachConsoleGuard } from './lib/console';
import { RT, T } from './lib/env';
import { CORE_TAG } from './lib/known';
import { api } from './lib/nodes-api';

const SPEED = '/api/configlayer/proxies/speedtest';
const PAGE = '/#/proxies?tab=speedtest';
const repo = fileURLToPath(new URL('../../../', import.meta.url));
const run = promisify(execFile);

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
        `test -f '${file}' && test ! -L '${file}' && test "$(stat -c %a '${file}')" = 600 && cat '${file}'`
      ],
      { cwd: repo, env: { ...process.env, ROUTERS: 'arm64' }, timeout: T.page, maxBuffer: 8192 }
    );
    const fixture = JSON.parse(stdout) as {
      direct_url?: string;
      download_url?: string;
      cancel_url?: string;
    };
    const direct = fixture.direct_url || fixture.download_url;
    if (direct && fixture.cancel_url) return { direct, cancel: fixture.cancel_url };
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
    settings: { direct_url: string };
    profile: { class: string };
    batch: { id: string; state: string; actual_bytes: number } | null;
  };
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
    tag: CORE_TAG
  },
  async ({ page, context }) => {
    test.setTimeout(T.save * 5);
    const core = RT.core;
    const urls = await addresses(core);
    await openSpeed(page);
    const previousURL = (await snapshot(page)).settings.direct_url;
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
      await expect(page.getByTestId('speed-nodes-unverified')).toBeVisible();
      const denied = await api(page, 'POST', SPEED + '/start', {
        scope: 'node',
        node: 'unknown',
        confirmed: true
      });
      expect([404, 409]).toContain(denied.status);
      expect(await setAddress(page, urls.cancel)).toBe(200);
      await expect(page.getByTestId('speed-direct-estimate')).toBeVisible();
      await openSpeed(second);
      startingPage = await context.newPage();
      await openSpeed(startingPage);
      await startDirect(startingPage);
      await expect(second.getByTestId('speed-status')).toHaveAttribute('data-state', 'running');
      await startingPage.close();
      await second.getByTestId('speed-cancel').click();
      await expect(second.getByTestId('speed-status')).toHaveAttribute('data-state', 'cancelled');
      await expect(second.getByTestId('speed-direct-run')).toBeFocused();
      await openSpeed(page);
      const status = page.getByTestId('speed-status');
      await expect(status).toHaveAttribute('data-state', 'cancelled');
      await expect(page.getByTestId('speed-direct-result')).toBeVisible();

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
      await openSpeed(page);
      await expect(page.getByTestId('speed-nodes-unverified')).toHaveText(
        /Рабочее ядро остановлено|The working kernel is stopped/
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

for (const theme of ['light', 'dark']) {
  test(`speed-a11y theme:${theme}`, async ({ page }) => {
    await page.addInitScript((value) => localStorage.setItem('theme', value), theme);
    const guard = attachConsoleGuard(page);
    await openSpeed(page);
    await page.getByTestId('speed-settings-toggle').click();
    expect(await axeSevere(page, '[data-testid="proxies-runtime-tabs"]')).toEqual([]);
    await guard.assertClean();
  });
}

test('speed-viewport: адрес, клавиатура и ширина вкладки', async ({ page }) => {
  const guard = attachConsoleGuard(page);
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
  await page.getByTestId('speed-settings-toggle').click();
  for (const width of [390, 768, 1280]) {
    await page.setViewportSize({ width, height: 900 });
    await expect(page.getByTestId('speed-direct-url')).toBeVisible();
    await expect
      .poll(() => panel.evaluate((element) => element.scrollWidth <= element.clientWidth + 1))
      .toBe(true);
  }
  await guard.assertClean();
});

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

async function speedBatch(page: Page): Promise<{ id: string; state: string } | null> {
  const res = await api(page, 'GET', SPEED);
  expect(res.status, 'снимок замера').toBe(200);
  const batch = res.data?.batch as { id?: string; state?: string } | null | undefined;
  if (!batch?.id || !batch.state) return null;
  return { id: batch.id, state: batch.state };
}

test(
  'speed-selection: переход из плитки не выбирает узел и не запускает замер',
  { tag: CORE_TAG },
  async ({ page }) => {
    test.setTimeout(T.save * 4);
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

      await page.goto(
        `/#/proxies?tab=speedtest&node=${encodeURIComponent('speed-missing')}&group=${encodeURIComponent(manual.id)}`,
        { waitUntil: 'domcontentloaded' }
      );
      await expect(page.getByTestId('speed-direct')).toBeVisible({ timeout: T.page });
      await expect(page.getByTestId('speed-focus-missing')).toBeVisible();
      await expect(page.getByTestId('speed-rank')).toBeVisible();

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
      const held = manual.hold?.kind === 'quota';
      if (held) await expect(button).toHaveAttribute('aria-disabled', 'true');
      await button.click();
      await expect
        .poll(
          async () => (await proxyGroups(page)).find((group) => group.id === manual.id)?.current,
          {
            timeout: T.save
          }
        )
        .toBe(held ? manual.current : other.member);
      changed = !held;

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
            result.ref !== 'direct' &&
            result.status === 'ok' &&
            result.mbps != null &&
            !result.stale
        );
      if (proven) {
        await expect(page.locator('[data-rank="1"]')).toBeVisible();
      } else {
        const unavailable = page.locator('[data-unavailable="true"]');
        if ((await unavailable.count()) > 0) await expect(unavailable.first()).toBeVisible();
        else await expect(page.getByTestId('speed-nodes-unverified')).toBeVisible();
        test.info().annotations.push({
          type: 'limitation',
          description:
            'adapter-unavailable: положительный результат узла не подтверждён, строка остаётся с причиной'
        });
      }
    } finally {
      if (changed) {
        expect(
          (
            await api(page, 'POST', '/api/configlayer/routing/select', {
              group: manual.id,
              member: manual.current
            })
          ).status,
          'возврат прежнего узла'
        ).toBe(200);
      }
    }
  }
);
