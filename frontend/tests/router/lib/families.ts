import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { basename, join } from 'node:path';
import { expect, test, type Browser, type Page } from '@playwright/test';
import { T } from './env';
import {
  emptyDnsTargetPrep,
  ensureDnsTarget,
  hasWorkingSubscription,
  releaseDnsTarget,
  type DnsTargetPrep
} from './dns-target';
import { api, resetDraft, waitApplyIdle, withPanel } from './nodes-api';

// Общая идемпотентная подготовка DNS-семейства Playwright (D-10, D-12, D-16, D-31):
// в проходе pw-suite.sh спеки config-dns-*.spec.ts идут подряд и делят одну подготовку;
// при переходе на чужой спек её снимает exitForeignFamilies, а при завершении прогона —
// хвостовой zz-family-cleanup.spec.ts. Одиночный ручной запуск убирает за собой в leave().

export const KERNEL_SKIP_BLOCKS = ['stopped', 'conflict'] as const;
export const PREP_FAIL_BLOCKS = ['draft', 'section', 'routing', 'group', 'busy', 'window'] as const;

const FAMILY_DNS_STATE = 'family-dns.json';
const FAMILY_DNS_FAILED = 'family-dns.failed';

export interface DnsReadyView {
  state: string;
  blocks: string[];
  unavailableReason?: string;
}

export interface DnsFamilyHandle {
  skipReason: string | null;
  leave: (page: Page) => Promise<void>;
}

/**
 * Проверяет готовность DNS-перехвата после подготовки (D-16):
 * - unavailable / stopped / conflict → причина для test.skip;
 * - draft / section / routing / group / busy / window или неизвестные блокировки → явный FAIL;
 * - блокировок нет → null.
 */
export function assertDnsReadyOrSkip(view: DnsReadyView): string | null {
  if (view.state === 'unavailable') {
    return view.unavailableReason
      ? `перехват недоступен на стенде: ${view.unavailableReason}`
      : 'перехват недоступен на стенде';
  }
  const kernelBlocks = view.blocks.filter((b) =>
    (KERNEL_SKIP_BLOCKS as readonly string[]).includes(b)
  );
  if (kernelBlocks.length > 0) {
    return `ядро не готово к перехвату: ${kernelBlocks.join(', ')}`;
  }
  const bad = view.blocks.filter(
    (b) =>
      (PREP_FAIL_BLOCKS as readonly string[]).includes(b) ||
      !(KERNEL_SKIP_BLOCKS as readonly string[]).includes(b)
  );
  if (bad.length > 0) {
    throw new Error(
      `подготовка не сработала: блокировки включения ${bad.join(', ')} — проверить состояние стенда и повторить после устранения блокировки`
    );
  }
  return null;
}

const familyDir = (): string => (process.env.XCP_PW_FAMILY_DIR ?? '').trim();

const stateFilePath = (dir: string): string => join(dir, FAMILY_DNS_STATE);
const failedFilePath = (dir: string): string => join(dir, FAMILY_DNS_FAILED);

function hasPrep(prep: DnsTargetPrep): boolean {
  return Boolean(
    prep.groupId || prep.routingTaken || prep.sectionKernel || prep.nodeName || prep.subscriptionId
  );
}

/** Читает состояние подготовки из family-dns.json (только разрешённые поля без секретов). */
function readPrep(dir: string): DnsTargetPrep {
  const empty = emptyDnsTargetPrep();
  if (!dir) return empty;
  const file = stateFilePath(dir);
  if (!existsSync(file)) return empty;
  try {
    const raw = JSON.parse(readFileSync(file, 'utf8')) as Partial<DnsTargetPrep>;
    return {
      groupId: typeof raw.groupId === 'string' ? raw.groupId : '',
      routingTaken: raw.routingTaken === true,
      sectionKernel: typeof raw.sectionKernel === 'string' ? raw.sectionKernel : '',
      nodeName: typeof raw.nodeName === 'string' ? raw.nodeName : '',
      subscriptionId: typeof raw.subscriptionId === 'string' ? raw.subscriptionId : ''
    };
  } catch {
    return empty;
  }
}

/** Пишет в family-dns.json только ID/флаги/имя RtDnsNode*, без URL и имён узлов подписки. */
function writePrep(dir: string, prep: DnsTargetPrep): void {
  if (!dir) return;
  mkdirSync(dir, { recursive: true });
  const safe: DnsTargetPrep = {
    groupId: prep.groupId,
    routingTaken: prep.routingTaken,
    sectionKernel: prep.sectionKernel,
    nodeName: prep.nodeName,
    subscriptionId: prep.subscriptionId ?? ''
  };
  writeFileSync(stateFilePath(dir), `${JSON.stringify(safe, null, 2)}\n`, 'utf8');
}

function writeFailed(dir: string, reason: string): void {
  if (!dir) return;
  mkdirSync(dir, { recursive: true });
  writeFileSync(failedFilePath(dir), `${reason}\n`, 'utf8');
}

function clearMarkers(dir: string): void {
  if (!dir) return;
  rmSync(stateFilePath(dir), { force: true });
  rmSync(failedFilePath(dir), { force: true });
}

export function hasDnsFamilyMarker(): boolean {
  const dir = familyDir();
  if (!dir) return false;
  return existsSync(stateFilePath(dir)) || existsSync(failedFilePath(dir));
}

function formatPrepFailure(err: unknown): string {
  const msg = err instanceof Error ? err.message : String(err);
  if (msg.startsWith('подготовка не сработала:')) return msg;
  return `подготовка не сработала: ${msg} — проверить состояние стенда и повторить после устранения блокировки`;
}

async function dnsView(page: Page): Promise<DnsReadyView> {
  const res = await api(page, 'GET', '/api/configlayer/dns');
  expect(res.status, 'GET /api/configlayer/dns').toBe(200);
  const d = res.data ?? {};
  return {
    state: String(d.state ?? ''),
    blocks: (d.blocks ?? []) as string[],
    unavailableReason: String(d.unavailable_reason ?? '')
  };
}

async function waitDnsState(page: Page, states: string[]): Promise<void> {
  await expect
    .poll(async () => (await dnsView(page)).state, {
      timeout: T.save * 2,
      intervals: [500, 1000, 2000]
    })
    .toMatch(new RegExp(`^(${states.join('|')})$`));
}

/** Выключает перехват и закрывает окно, если осталось после предыдущего спека. */
async function restoreDnsOff(page: Page): Promise<void> {
  let view = await dnsView(page);
  if (view.state === 'applying') {
    await waitDnsState(page, ['off', 'window', 'on', 'waiting', 'unavailable']);
    view = await dnsView(page);
  }
  if (view.state === 'window') {
    const res = await api(page, 'POST', '/api/configlayer/dns/rollback', {});
    expect([200, 409], 'откат окна при подготовке семейства DNS').toContain(res.status);
    await waitDnsState(page, ['off', 'on', 'waiting', 'unavailable']);
    view = await dnsView(page);
  }
  if (view.state === 'on' || view.state === 'waiting') {
    const res = await api(page, 'POST', '/api/configlayer/dns/disable', {});
    expect(res.status, 'выключение перехвата при подготовке семейства DNS').toBe(200);
    await waitDnsState(page, ['off', 'unavailable']);
  }
}

/**
 * Идемпотентный вход в семейство DNS Playwright (D-10, D-12, D-16, D-31).
 * Под pw-suite.sh (задан XCP_PW_FAMILY_DIR) оставляет подготовку для следующих DNS-спеков;
 * при одиночном ручном запуске leave() снимает подготовку сам.
 */
export async function enterDnsFamily(page: Page): Promise<DnsFamilyHandle> {
  const dir = familyDir();
  if (dir && existsSync(failedFilePath(dir))) {
    const reason = readFileSync(failedFilePath(dir), 'utf8').trim();
    throw new Error(
      formatPrepFailure(reason || 'предыдущая попытка подготовки семейства DNS упала')
    );
  }

  const prep = readPrep(dir);
  const makeLeave = (): ((p: Page) => Promise<void>) => async (p: Page) => {
    if (dir) return;
    await restoreDnsOff(p);
    await releaseDnsTarget(p, prep);
    await waitApplyIdle(p, 'после уборки подготовки DNS');
    await resetDraft(p);
  };

  // Быстрая GET-сверка: если стенд уже готов, повторная подготовка не запускается
  const [dns, st, routing] = await Promise.all([
    dnsView(page),
    api(page, 'GET', '/api/configlayer/state'),
    api(page, 'GET', '/api/configlayer/routing')
  ]);
  expect(st.status, 'GET /api/configlayer/state').toBe(200);
  expect(routing.status, 'GET /api/configlayer/routing').toBe(200);

  if (
    dns.state === 'unavailable' ||
    dns.blocks.some((b) => (KERNEL_SKIP_BLOCKS as readonly string[]).includes(b))
  ) {
    return { skipReason: assertDnsReadyOrSkip(dns), leave: async () => {} };
  }

  const subNeeded = /^https?:\/\//.test((process.env.XCP_RT_SUBSCRIPTION_URL ?? '').trim());
  const subReady = !subNeeded || (await hasWorkingSubscription(page));
  const issues = Array.isArray(routing.data?.issues)
    ? (routing.data.issues as { code?: string }[])
    : [];
  const noGroupEmpty = !issues.some((i) => i?.code === 'group_empty');

  if (
    dns.state === 'off' &&
    Number(st.data?.draft_changes ?? -1) === 0 &&
    dns.blocks.length === 0 &&
    subReady &&
    noGroupEmpty
  ) {
    return { skipReason: null, leave: makeLeave() };
  }

  const prepareOnce = async (): Promise<string | null> => {
    await restoreDnsOff(page);
    await waitApplyIdle(page, 'перед подготовкой DNS-семейства');
    await resetDraft(page);
    await ensureDnsTarget(page, prep);
    if (dir && (hasPrep(prep) || existsSync(stateFilePath(dir)))) {
      writePrep(dir, prep);
    }
    const after = await dnsView(page);
    return assertDnsReadyOrSkip(after);
  };

  let skipReason: string | null = null;
  try {
    skipReason = await prepareOnce();
  } catch {
    // Одна переподготовка при сбое (D-12)
    try {
      await restoreDnsOff(page);
      await releaseDnsTarget(page, prep);
      await waitApplyIdle(page, 'после сброса первой попытки подготовки DNS');
      await resetDraft(page);
      skipReason = await prepareOnce();
    } catch (err2) {
      const msg = formatPrepFailure(err2);
      if (dir) {
        if (hasPrep(prep)) writePrep(dir, prep);
        writeFailed(dir, msg);
      }
      throw new Error(msg, { cause: err2 });
    }
  }

  if (dir && (hasPrep(prep) || existsSync(stateFilePath(dir)))) {
    writePrep(dir, prep);
  }
  return { skipReason, leave: makeLeave() };
}

/** Снимает общую подготовку DNS-семейства и удаляет маркеры семейства. */
export async function exitDnsFamily(page: Page): Promise<void> {
  const dir = familyDir();
  if (!dir || !hasDnsFamilyMarker()) return;
  const prep = readPrep(dir);
  try {
    await restoreDnsOff(page);
    await waitApplyIdle(page, 'перед снятием подготовки DNS-семейства');
    await resetDraft(page);
    await releaseDnsTarget(page, prep);
    await waitApplyIdle(page, 'после снятия подготовки DNS-семейства');
    await resetDraft(page);
  } finally {
    clearMarkers(dir);
  }
}

/** Выходит из DNS-семейства при старте первого не-DNS спека. */
export async function exitForeignFamilies(page: Page): Promise<void> {
  if (!hasDnsFamilyMarker()) return;
  let specFile = '';
  try {
    specFile = test.info().file;
  } catch {
    return;
  }
  const base = basename(specFile);
  if (/^config-dns-.*\.spec\.ts$/.test(base) || base === 'zz-family-cleanup.spec.ts') {
    return;
  }
  await exitDnsFamily(page);
}

/** Хвостовая уборка всех открытых семейств Playwright (вызывается zz-family-cleanup.spec.ts). */
export async function exitAllFamilies(browser: Browser): Promise<void> {
  if (!hasDnsFamilyMarker()) return;
  await withPanel(browser, async (page) => {
    await exitDnsFamily(page);
  });
}
