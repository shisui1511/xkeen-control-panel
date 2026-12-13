import { expect, test, type Page } from '@playwright/test';
import { T } from './env';
import { addToDraft, api, listSources, nodeLink, randomPort, resetDraft } from './nodes-api';

// Подготовка стенда к перехвату DNS для роутерных сценариев (фаза 148): секция DNS ядра, маршрутизация
// панели и группа-цель «Прокси». Без неё включение заблокировано (section, routing, group), и
// сценарии перехвата падают с явной ошибкой подготовки (D-16). Помощник делает только недостающее
// и запоминает, что сделал сам: уборка возвращает ровно это. Сеть не подменяется.

export const DNS_TARGET_GROUP = 'Прокси';

/** Что помощник поменял на стенде. */
export interface DnsTargetPrep {
  groupId: string;
  routingTaken: boolean;
  sectionKernel: string;
  /** Имя узла из testdata, который помощник положил в «Мои узлы», чтобы группы не были пустыми. */
  nodeName: string;
  /** Внутренний идентификатор добавленной подписки стенда (без URL и имён узлов). */
  subscriptionId?: string;
}

export const emptyDnsTargetPrep = (): DnsTargetPrep => ({
  groupId: '',
  routingTaken: false,
  sectionKernel: '',
  nodeName: '',
  subscriptionId: ''
});

async function draftRevision(page: Page): Promise<number> {
  const st = await api(page, 'GET', '/api/configlayer/state');
  expect(st.status, 'GET /api/configlayer/state').toBe(200);
  return Number(st.data?.draft_revision ?? 0);
}

/** Запускает применение и ждёт его конца: применение не идёт, черновик пуст. */
async function applyAndWait(page: Page): Promise<void> {
  const start = await api(page, 'POST', '/api/configlayer/apply', {});
  expect(start.status, `запуск применения: ${JSON.stringify(start.data)}`).toBe(200);
  let lastResult = '';
  await expect
    .poll(
      async () => {
        const st = await api(page, 'GET', '/api/configlayer/state');
        const apply = (st.data?.apply ?? {}) as {
          running?: boolean;
          result?: { ok?: boolean; code?: string; message?: string };
        };
        const changes = Number(st.data?.draft_changes ?? -1);
        if (apply.running === false && changes === 0) return 'done';
        if (apply.running === false && apply.result?.ok === false) {
          lastResult = `${apply.result.code ?? 'failed'}: ${apply.result.message ?? ''}`.trim();
          return `failed:${lastResult}`;
        }
        return 'running';
      },
      { timeout: T.save * 3, intervals: [2000] }
    )
    .toBe('done');
}

/** Есть ли среди включённых источников подписка с хотя бы одним узлом. */
export async function hasWorkingSubscription(page: Page): Promise<boolean> {
  const view = await api(page, 'GET', '/api/configlayer/sources');
  expect(view.status, 'GET /api/configlayer/sources').toBe(200);
  const sources = (view.data?.sources ?? []) as {
    kind?: string;
    enabled?: boolean;
    nodes?: unknown[];
    node_count?: number;
  }[];
  return sources.some(
    (s) =>
      s.kind === 'subscription' &&
      s.enabled !== false &&
      ((Array.isArray(s.nodes) && s.nodes.length > 0) || Number(s.node_count ?? 0) > 0)
  );
}

/** Добавляет реальную подписку стенда без утечек URL и имён узлов; при отказе бросает явную ошибку. */
async function addStandSubscription(
  page: Page,
  subUrl: string,
  prep: DnsTargetPrep
): Promise<void> {
  const beforeIds = new Set((await listSources(page)).map((s) => s.id));
  const preview = await api(page, 'POST', '/api/configlayer/sources/preview', {
    text: subUrl,
    files: []
  });
  if (preview.status !== 200 || !preview.data?.token) {
    const code = preview.code ? ` (${preview.code})` : '';
    throw new Error(`предпросмотр подписки стенда не удался: HTTP ${preview.status}${code}`);
  }
  const add = await api(page, 'POST', '/api/configlayer/sources/add', {
    revision: await draftRevision(page),
    token: preview.data.token
  });
  if (add.status !== 200) {
    const code = add.code ? ` (${add.code})` : '';
    throw new Error(`добавление подписки стенда не удалось: HTTP ${add.status}${code}`);
  }
  const added = (await listSources(page)).find((s) => !beforeIds.has(s.id));
  if (added?.id) prep.subscriptionId = added.id;
}

/**
 * Обеспечивает рабочий узел для групп и внешней пробы перехвата DNS: при заданной
 * XCP_RT_SUBSCRIPTION_URL добавляет реальную подписку стенда (без утечек URL и имён узлов),
 * иначе при пустых группах (group_empty) кладёт резервный узел из testdata. Возвращает true,
 * если в черновик добавлен источник или узел.
 */
async function ensureNodeForGroups(page: Page, prep: DnsTargetPrep): Promise<boolean> {
  let changed = false;
  const subUrl = (process.env.XCP_RT_SUBSCRIPTION_URL ?? '').trim();
  if (/^https?:\/\//.test(subUrl) && !(await hasWorkingSubscription(page))) {
    await addStandSubscription(page, subUrl, prep);
    changed = true;
  }
  if (await hasGroupEmpty(page)) {
    const name = `RtDnsNode${randomPort()}`;
    await addToDraft(page, nodeLink('vless_ws.txt', randomPort(), name));
    prep.nodeName = name;
    changed = true;
  }
  return changed;
}

/** Блокирует ли черновик «Применить» проблемой group_empty (пустые группы при взятой маршрутизации). */
async function hasGroupEmpty(page: Page): Promise<boolean> {
  const view = await api(page, 'GET', '/api/configlayer/routing');
  expect(view.status, 'GET /api/configlayer/routing').toBe(200);
  const issues = Array.isArray(view.data?.issues) ? (view.data.issues as { code?: string }[]) : [];
  return issues.some((i) => i?.code === 'group_empty');
}

/**
 * Если маршрутизацию до помощника уже держала панель, она остаётся под панелью, и без узла
 * группы «Применить» блокирует group_empty (409 apply_blocked): применённое состояние без
 * узлов недостижимо. Тогда в черновик кладётся резервный узел, причина идёт в аннотацию
 * теста, а применение проходит (D-36).
 */
async function keepFallbackNodeIfGroupEmpty(
  page: Page,
  wasRoutingTaken: boolean,
  preferredName?: string
): Promise<void> {
  if (wasRoutingTaken || !(await hasGroupEmpty(page))) return;
  const name = preferredName || `RtDnsNode${randomPort()}`;
  await addToDraft(page, nodeLink('vless_ws.txt', randomPort(), name));
  test.info().annotations.push({
    type: 'stand',
    description: `узел ${name} оставлен: маршрутизацию держала панель до прогона, без узла «Применить» блокирует group_empty`
  });
}

/** Убирает узел, положенный ensureNodeForGroups. */
async function releaseNode(page: Page, prep: DnsTargetPrep): Promise<boolean> {
  if (!prep.nodeName) return false;
  const view = await api(page, 'GET', '/api/configlayer/sources');
  expect(view.status, 'GET /api/configlayer/sources').toBe(200);
  const sources = (view.data?.sources ?? []) as {
    kind?: string;
    nodes?: { name?: string; entry_id?: string }[];
  }[];
  const entry = sources
    .filter((s) => s.kind === 'my')
    .flatMap((s) => s.nodes ?? [])
    .find((n) => n.name === prep.nodeName);
  if (!entry?.entry_id) return false;
  const del = await api(page, 'POST', '/api/configlayer/sources/nodes/delete', {
    revision: Number(view.data?.draft_revision ?? 0),
    entry_id: entry.entry_id
  });
  expect(del.status, 'удаление узла помощника').toBe(200);
  return true;
}

async function routingInfo(
  page: Page
): Promise<{ revision: number; desired: boolean; groupNames: string[] }> {
  const view = await api(page, 'GET', '/api/configlayer/routing');
  expect(view.status, 'GET /api/configlayer/routing').toBe(200);
  const groups = Array.isArray(view.data?.groups) ? (view.data.groups as { name?: string }[]) : [];
  return {
    revision: Number(view.data?.revision ?? 0),
    desired: view.data?.desired === true,
    groupNames: groups.map((g) => String(g?.name ?? ''))
  };
}

async function dnsBlocks(page: Page): Promise<{ blocks: string[]; kernel: string }> {
  const res = await api(page, 'GET', '/api/configlayer/dns');
  expect(res.status, 'GET /api/configlayer/dns').toBe(200);
  return {
    blocks: (res.data?.blocks ?? []) as string[],
    kernel: String(res.data?.active_kernel ?? '')
  };
}

async function takeDnsSection(page: Page, kernel: string, prep: DnsTargetPrep): Promise<void> {
  const take = await api(page, 'POST', '/api/configlayer/cores/take', {
    revision: await draftRevision(page),
    kernel,
    sections: ['dns'],
    ack_comments: true
  });
  expect(take.status, `взятие секции DNS ${kernel}: ${JSON.stringify(take.data)}`).toBe(200);
  prep.sectionKernel = kernel;
}

async function ensureRoutingAndGroup(page: Page, prep: DnsTargetPrep): Promise<boolean> {
  let changed = false;
  if (!(await routingInfo(page)).desired) {
    const take = await api(page, 'POST', '/api/configlayer/routing/take', {
      revision: (await routingInfo(page)).revision
    });
    expect(take.status, `взятие маршрутизации: ${JSON.stringify(take.data)}`).toBe(200);
    prep.routingTaken = true;
    changed = true;
  }
  if (!(await routingInfo(page)).groupNames.includes(DNS_TARGET_GROUP)) {
    const saved = await api(page, 'POST', '/api/configlayer/routing/groups/save', {
      revision: (await routingInfo(page)).revision,
      group: {
        id: '',
        name: DNS_TARGET_GROUP,
        mode: 'manual',
        sources: { all: true, ids: [] },
        include: [],
        exclude: [],
        regex: false,
        picks: [],
        members: [{ kind: 'direct' }],
        reserve: ''
      }
    });
    expect(saved.status, `группа-цель перехвата: ${JSON.stringify(saved.data)}`).toBe(200);
    prep.groupId = String((saved.data?.group as { id?: string } | undefined)?.id ?? '');
    changed = true;
  }
  return changed;
}

/**
 * Снимает блокировки включения section, routing и group: берёт секцию DNS (Xray) и
 * маршрутизацию, создаёт группу «Прокси», если её нет, применяет. Секции Mihomo приходят
 * вместе с маршрутизацией (mihomo_with_profile). Прочие блокировки (ядро остановлено,
 * конфликт ядер) не трогает — сценарий сам пропускается с их причиной. Сделанное пишется в
 * prep по ходу дела: при сбое на полпути уборка вернёт уже сделанное.
 */
export async function ensureDnsTarget(
  page: Page,
  prep: DnsTargetPrep = emptyDnsTargetPrep()
): Promise<DnsTargetPrep> {
  let v = await dnsBlocks(page);
  if (v.blocks.includes('draft')) {
    await resetDraft(page);
    v = await dnsBlocks(page);
  }
  const mihomoSection = v.kernel === 'mihomo' && v.blocks.includes('section');
  const needRouting = v.blocks.includes('routing') || v.blocks.includes('group') || mihomoSection;
  let changed = false;

  // Сначала источник/узел (при первом источнике хук draftExtras сам создаёт «Авто» и «Прокси»
  // с defaults_done=true), иначе ручное создание «Прокси» до sources/add приводит к дублю группы
  // при валидации Mihomo («ProxyGroup Прокси: duplicate group name»).
  const nodeAdded = await ensureNodeForGroups(page, prep);
  if (v.blocks.includes('section') && !mihomoSection) {
    await takeDnsSection(page, v.kernel, prep);
    changed = true;
  }
  if (needRouting && (await ensureRoutingAndGroup(page, prep))) {
    changed = true;
  }
  const extraNode =
    !prep.nodeName && (await hasGroupEmpty(page)) ? await ensureNodeForGroups(page, prep) : false;
  if (changed || nodeAdded || extraNode) {
    await applyAndWait(page);
  }
  return prep;
}

async function releaseDnsGroup(page: Page, groupId: string): Promise<void> {
  // Включение перехвата записывает id группы по умолчанию в параметры: без сброса после удаления
  // группы в параметрах остаётся ссылка на неё, и следующее включение блокируется (group).
  const dns = await api(page, 'GET', '/api/configlayer/dns');
  const params = (dns.data?.draft_params ?? null) as { group?: string; zones?: string[] } | null;
  if (params?.group === groupId) {
    const reset = await api(page, 'POST', '/api/configlayer/draft', {
      revision: await draftRevision(page),
      section: 'dns_takeover',
      value: { group: '', zones: params.zones ?? [] }
    });
    expect(reset.status, 'сброс группы в параметрах перехвата').toBe(200);
  }
  const del = await api(page, 'POST', '/api/configlayer/routing/groups/delete', {
    revision: (await routingInfo(page)).revision,
    id: groupId,
    cascade: { mode: '' }
  });
  expect([200, 404], 'удаление группы-цели').toContain(del.status);
}

/** Возвращает стенд к состоянию до ensureDnsTarget: группа, маршрутизация, секция. */
export async function releaseDnsTarget(page: Page, prep: DnsTargetPrep): Promise<void> {
  if (prep.groupId) {
    await releaseDnsGroup(page, prep.groupId);
    prep.groupId = '';
  }
  const wasRoutingTaken = prep.routingTaken;
  if (prep.routingTaken) {
    const rel = await api(page, 'POST', '/api/configlayer/routing/release', {
      revision: (await routingInfo(page)).revision
    });
    expect(rel.status, 'возврат маршрутизации').toBe(200);
    prep.routingTaken = false;
  }
  if (prep.sectionKernel) {
    const rel = await api(page, 'POST', '/api/configlayer/cores/release', {
      revision: await draftRevision(page),
      kernel: prep.sectionKernel,
      section: 'dns'
    });
    expect(rel.status, 'возврат секции DNS').toBe(200);
    prep.sectionKernel = '';
  }
  let removedSource = false;
  if (prep.subscriptionId) {
    const del = await api(page, 'POST', '/api/configlayer/sources/delete', {
      revision: await draftRevision(page),
      id: prep.subscriptionId
    });
    expect([200, 404], 'удаление подписки помощника').toContain(del.status);
    removedSource = del.status === 200;
    prep.subscriptionId = '';
  }
  const removedNode = await releaseNode(page, prep);
  const keptNodeName = prep.nodeName;
  prep.nodeName = '';
  if (removedSource || removedNode) {
    await keepFallbackNodeIfGroupEmpty(page, wasRoutingTaken, keptNodeName || undefined);
  }
  const st = await api(page, 'GET', '/api/configlayer/state');
  if (Number(st.data?.draft_changes ?? 0) > 0) await applyAndWait(page);
  await resetDraft(page);
  Object.assign(prep, emptyDnsTargetPrep());
}
