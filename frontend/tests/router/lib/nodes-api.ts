import { randomInt } from 'node:crypto';
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { expect, type Browser, type Locator, type Page } from '@playwright/test';
import { RT, T } from './env';

// Помощники роутерных сценариев вкладки «Узлы»: вызовы API панели из страницы с её сессией,
// наполнение черновика настоящими маршрутами предпросмотра и добавления, включение флага слоя
// на время прогона. Сеть не подменяется. В вывод не попадают имена узлов и содержимое ссылок.

const LINKS = fileURLToPath(new URL('../../../../internal/nodes/testdata/links/', import.meta.url));

/** Ссылка узла из тестовых данных с заданным портом и именем (идентичность узла уникальна). */
export function nodeLink(file: string, port: number, name: string): string {
  const raw = readFileSync(`${LINKS}${file}`, 'utf8').trim();
  return raw.replace(/(@[^:/?#]+:)\d+/, `$1${port}`).replace(/#.*$/, '') + `#${name}`;
}

export const randomPort = (): number => randomInt(20000, 40000);

export interface ApiResult {
  status: number;
  data: Record<string, unknown> | null;
  code?: string;
}

/** Запрос к API панели из страницы с её сессией и токеном CSRF; тело ответа — конверт data. */
export async function api(
  page: Page,
  method: string,
  path: string,
  body?: unknown
): Promise<ApiResult> {
  return page.evaluate(
    async ({ method, path, body }) => {
      const res = await fetch(path, {
        method,
        headers: {
          'Content-Type': 'application/json',
          'X-CSRF-Token': localStorage.getItem('csrf_token') ?? ''
        },
        body: body === undefined ? undefined : JSON.stringify(body)
      });
      let data: Record<string, unknown> | null = null;
      let code: string | undefined;
      try {
        const payload = await res.json();
        data = payload && typeof payload === 'object' ? (payload.data ?? payload) : null;
        if (typeof payload?.code === 'string') code = payload.code;
      } catch {
        // У ответа без JSON есть только HTTP-статус.
      }
      return { status: res.status, data, code };
    },
    { method, path, body }
  );
}

let exitingForeignFamilies = false;

/**
 * Снимает подготовку чужого семейства (например DNS) при старте первого не-DNS спека.
 * Без маркеров в XCP_PW_FAMILY_DIR — мгновенный no-op без динамического импорта.
 */
async function maybeExitForeignFamilies(page: Page): Promise<void> {
  if (exitingForeignFamilies) return;
  const dir = (process.env.XCP_PW_FAMILY_DIR ?? '').trim();
  if (!dir) return;
  if (!existsSync(join(dir, 'family-dns.json')) && !existsSync(join(dir, 'family-dns.failed'))) {
    return;
  }
  exitingForeignFamilies = true;
  try {
    const { exitForeignFamilies } = await import('./families');
    await exitForeignFamilies(page);
  } finally {
    exitingForeignFamilies = false;
  }
}

export async function withPanel<R>(browser: Browser, fn: (page: Page) => Promise<R>): Promise<R> {
  const context = await browser.newContext({
    baseURL: RT.url,
    ignoreHTTPSErrors: true,
    storageState: process.env.XCP_PW_STATE
  });
  try {
    const page = await context.newPage();
    await page.goto('/', { timeout: T.page, waitUntil: 'domcontentloaded' });
    await page.locator('.main-content').first().waitFor({ state: 'visible', timeout: T.page });
    await maybeExitForeignFamilies(page);
    return await fn(page);
  } finally {
    await context.close();
  }
}

export async function resetDraft(page: Page): Promise<void> {
  await maybeExitForeignFamilies(page);
  const view = await api(page, 'GET', '/api/configlayer/sources');
  const revision = Number(view.data?.draft_revision ?? 0);
  const res = await api(page, 'POST', '/api/configlayer/draft/reset', { revision });
  expect(res.status, 'сброс черновика').toBe(200);
}

/** Кладёт ввод в черновик настоящими маршрутами предпросмотра и добавления. */
export async function addToDraft(page: Page, text: string): Promise<void> {
  const preview = await api(page, 'POST', '/api/configlayer/sources/preview', { text, files: [] });
  expect(preview.status, 'предпросмотр ввода').toBe(200);
  const view = await api(page, 'GET', '/api/configlayer/sources');
  const add = await api(page, 'POST', '/api/configlayer/sources/add', {
    revision: Number(view.data?.draft_revision ?? 0),
    token: preview.data?.token
  });
  expect(add.status, 'добавление в черновик').toBe(200);
}

export interface Installed {
  xray: boolean;
  mihomo: boolean;
}

export async function installedKernels(page: Page): Promise<Installed> {
  const view = await api(page, 'GET', '/api/configlayer/sources');
  expect(view.status, 'GET /api/configlayer/sources').toBe(200);
  const inst = (view.data?.installed ?? {}) as Partial<Installed>;
  return { xray: inst.xray === true, mihomo: inst.mihomo === true };
}

export interface SourceInfo {
  id: string;
  kind: string;
  name: string;
  host?: string;
  enabled: boolean;
  settings?: {
    exclude: string[];
    interval: { mode: string; hours?: number };
    hwid_custom: boolean;
  };
}

export async function listSources(page: Page): Promise<SourceInfo[]> {
  const view = await api(page, 'GET', '/api/configlayer/sources');
  expect(view.status, 'GET /api/configlayer/sources').toBe(200);
  return (view.data?.sources ?? []) as SourceInfo[];
}

/** Ждёт два последовательных снимка простоя конвейера применения. */
export async function waitApplyIdle(page: Page, what: string): Promise<void> {
  await maybeExitForeignFamilies(page);
  let streak = 0;
  await expect
    .poll(
      async () => {
        const res = await api(page, 'GET', '/api/configlayer/state');
        const apply = (res.data?.apply ?? {}) as { running?: boolean; trigger?: string };
        const holder = res.data?.busy_holder;
        const idle = res.status === 200 && apply.running === false && !holder;
        streak = idle ? streak + 1 : 0;
        if (streak >= 2) return 'idle';
        if (idle) return 'ожидание второго снимка простоя';
        if (res.status === 200 && apply.running) return `применение идёт: ${apply.trigger ?? ''}`;
        if (res.status === 200 && holder) return `замок держит ${holder}`;
        return `GET /api/configlayer/state ${res.status}`;
      },
      { message: `простой конвейера: ${what}`, timeout: T.save * 2, intervals: [1000] }
    )
    .toBe('idle');
}

/**
 * Дожидается окна изменений apply-preview-modal; если маршрутизацию ещё не принимала панель и
 * открылся диалог «Взять маршрутизацию», выбирает «Применить только узлы» без взятия.
 * Изменяющий UI-помощник: не входит в READ_NODES_API и не импортируется в e2e-kind: read спеки.
 */
export async function openApplyPreview(page: Page): Promise<Locator> {
  const modal = page.getByTestId('apply-preview-modal');
  const nodesOnly = page.getByTestId('take-routing-nodes-only');
  await expect(modal.or(nodesOnly)).toBeVisible({ timeout: T.action });
  if (await nodesOnly.isVisible()) await nodesOnly.click();
  await expect(modal).toBeVisible({ timeout: T.action });
  return modal;
}

/** Ждёт готовности единственного активного ядра без конфликта по /api/capabilities. */
export async function waitKernelReady(
  page: Page,
  what = 'готовность активного ядра'
): Promise<void> {
  await expect
    .poll(
      async () => {
        const res = await api(page, 'GET', '/api/capabilities');
        if (res.status !== 200) return `GET /api/capabilities ${res.status}`;
        if (res.data?.kernel_conflict === true) return 'конфликт ядер';
        const active = String(res.data?.active_kernel ?? '');
        const running = Array.isArray(res.data?.running_kernels)
          ? (res.data.running_kernels as string[])
          : [];
        const live = running.filter((k) => k === 'xray' || k === 'mihomo');
        if (live.length === 1 && (active === 'xray' || active === 'mihomo')) return 'ready';
        return `активное ядро=${active || 'none'}, запущено=[${live.join(',')}]`;
      },
      { message: `готовность ядра: ${what}`, timeout: T.save * 2, intervals: [1000] }
    )
    .toBe('ready');
}
