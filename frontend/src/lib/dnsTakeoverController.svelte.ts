// Реактивный контроллер карточки «Перехват DNS роутера» (CFG2-03).
// Инкапсулирует состояние перехвата, параметры черновика dns_takeover, очередь сохранения,
// вызовы enableDns/disableDns/rollbackDns/keepDns и обработку ошибок через lib/configDns.ts
// без прямого чтения .active_kernel / .activeKernel (check-kernel-guard.js).
import { createSubscriber } from 'svelte/reactivity';
import { fromStore, get } from 'svelte/store';
import { t as i18nStore } from '../i18n';
import { showConfirm, showToast } from '../stores';
import type { BadgeTone } from '../components/Badge.svelte';
import type { CoreKernel } from './configCores';
import type { RoutingView } from './configRouting';
import { currentRevision, refetchLayerState } from './configLayer';
import {
  DEFAULT_DNS_GROUP_NAME,
  disableDns,
  dnsActiveKernel,
  dnsClockOffset,
  dnsFailureText,
  dnsKernelTitle,
  dnsLoadError,
  dnsRequestErrorText,
  dnsStale,
  dnsTakeover,
  dnsWindowSeconds,
  enableDns,
  keepDns,
  loadDns,
  rollbackDns,
  saveDnsParams,
  type DnsBlock,
  type DnsFailure,
  type DnsOutcome,
  type DnsParams,
  type DnsState,
  type DnsView
} from './configDns';

// Порядок блокировок (UI-SPEC «Порядок блокировок»): первая причина идёт первой
const BLOCK_ORDER: readonly DnsBlock[] = [
  'conflict',
  'busy',
  'window',
  'draft',
  'stopped',
  'section',
  'routing',
  'group'
];
// «Выключить перехват» блокируют только строки 1–3: выключение безопасно
const DISABLE_BLOCKS: ReadonlySet<DnsBlock> = new Set(['conflict', 'busy', 'window']);
const MAX_BLOCKS = 3;
const MAX_UPSTREAMS = 4;
// Отсчёт окна в строке состояния обновляется не чаще раза в 10 с (точный — в баннере)
const WINDOW_TICK_MS = 10000;
// Состояния, в которых перехват ведёт ядро или идёт к нему
const ENGAGED: ReadonlySet<DnsState> = new Set(['applying', 'window', 'on', 'waiting']);
const ADDR_TOKEN = '\u0000addr\u0000';

// Модульное состояние переживает перемонтирование карточки при переключении вкладки ядра.
const failureSeen = $state({ key: '' });
const outcomeSeen = $state({ at: 0 });
const paramsOpenState = $state({ open: false });
const disableWatch = $state({ awaiting: false });

dnsTakeover.subscribe((v) => {
  if (v?.state === 'applying' && failureSeen.key !== '') failureSeen.key = '';
});

let offDisable: (() => void) | null = null;

function watchDisable(): { started: () => void; cancel: () => void } {
  offDisable?.();
  disableWatch.awaiting = true;
  const before = get(dnsTakeover);
  let atStart: typeof before | undefined = undefined;
  let sawApplying = false;
  const finish = (): void => {
    disableWatch.awaiting = false;
    queueMicrotask(() => {
      offDisable?.();
      offDisable = null;
    });
  };
  offDisable = dnsTakeover.subscribe((v) => {
    if (!disableWatch.awaiting || v === before) return;
    if (v === null) {
      finish();
      return;
    }
    if (v.state === 'applying') {
      sawApplying = true;
      return;
    }
    const fresh = sawApplying || (atStart !== undefined && v !== atStart);
    if (v.state === 'off') {
      finish();
      showToast('success', get(i18nStore)('cfg.dns.toast_disabled'));
    } else if (v.failure && fresh) {
      finish();
      showToast('error', dnsFailureText(v.failure), 8000);
    }
  });
  return {
    started: () => {
      atStart = get(dnsTakeover);
    },
    cancel: () => {
      if (disableWatch.awaiting) finish();
    }
  };
}

type TranslateFn = (key: string, params?: Record<string, string | number>) => string;

export interface DnsOwnerDisplay {
  prefix: string;
  addr: string;
  suffix: string;
}

export interface DnsGroupOption {
  id: string;
  name: string;
}

function waitingReasonText(tr: TranslateFn, code: string | undefined): string {
  switch (code) {
    case 'kernel_stopped':
    case 'reboot':
    case 'watchdog':
    case 'probe':
      return tr(`cfg.dns.reason_${code}`);
    default:
      return tr('cfg.dns.no_reason');
  }
}

function sectionOwnerText(tr: TranslateFn, owner: string | undefined): string {
  switch (owner) {
    case 'xkeen':
      return tr('cfg.sec.owner_xkeen');
    case 'user':
      return tr('cfg.sec.owner_user');
    case 'none':
      return tr('cfg.sec.owner_none');
    default:
      return tr('cfg.dns.owner_unknown');
  }
}

function buildStatusText(tr: TranslateFn, view: DnsView | null, windowLeft: number): string {
  if (!view) return '';
  switch (view.state) {
    case 'applying':
      return tr(
        view.steps.some((s) => s.id === 'release')
          ? 'cfg.dns.status_disabling'
          : 'cfg.dns.status_enabling'
      );
    case 'window':
      return tr('cfg.dns.status_window', { n: windowLeft });
    case 'on':
      return tr('cfg.dns.status_kernel', { kernel: dnsKernelTitle(view.kernel) });
    case 'waiting':
      if (view.waiting_reason === 'disable_failed') return tr('cfg.dns.status_disable_failed');
      return tr('cfg.dns.status_waiting', { reason: waitingReasonText(tr, view.waiting_reason) });
    default:
      return tr('cfg.dns.status_firmware');
  }
}

function buildOwnerDisplay(tr: TranslateFn, view: DnsView | null): DnsOwnerDisplay | null {
  if (!view) return null;
  const o = view.owner;
  if (o.kind === 'kernel') {
    if (!o.addr) {
      return {
        prefix: tr('cfg.dns.owner_kernel_noaddr', { kernel: dnsKernelTitle(o.kernel) }),
        addr: '',
        suffix: ''
      };
    }
    const [prefix = '', suffix = ''] = tr('cfg.dns.owner_kernel', {
      kernel: dnsKernelTitle(o.kernel),
      addr: ADDR_TOKEN
    }).split(ADDR_TOKEN);
    return { prefix, addr: o.addr, suffix };
  }
  if (o.kind === 'firmware') return { prefix: tr('cfg.dns.owner_firmware'), addr: '', suffix: '' };
  if (o.kind === 'other') {
    const text = o.process
      ? tr('cfg.dns.owner_other', { process: o.process })
      : tr('cfg.dns.owner_other_noname');
    return { prefix: text, addr: '', suffix: '' };
  }
  return { prefix: tr('cfg.dns.owner_none'), addr: '', suffix: '' };
}

function buildKernelText(tr: TranslateFn, view: DnsView | null): string {
  if (!view) return '';
  const k = dnsActiveKernel(view);
  if (k === 'none' || k === '') return tr('cfg.dns.kernel_none');
  if (k === 'both') return tr('cfg.dns.kernel_both_running');
  return tr(view.kernel_running ? 'cfg.dns.kernel_running' : 'cfg.dns.kernel_stopped', {
    kernel: dnsKernelTitle(k)
  });
}

function computeGroupTarget(
  available: DnsGroupOption[],
  routingLoaded: boolean,
  rawDraftGroup: string,
  view: DnsView | null
): { id: string; missing: string } {
  if (available.length === 0) return { id: '', missing: '' };
  if (rawDraftGroup !== '') {
    if (available.some((g) => g.id === rawDraftGroup)) {
      return { id: rawDraftGroup, missing: '' };
    }
    const name = view?.group?.id === rawDraftGroup && view.group.name ? view.group.name : '';
    return { id: '', missing: routingLoaded ? name || rawDraftGroup : '' };
  }
  const def = available.find((g) => g.name === DEFAULT_DNS_GROUP_NAME);
  if (def) return { id: def.id, missing: '' };
  if (!routingLoaded) return { id: available[0].id, missing: '' };
  return { id: '', missing: '' };
}

function badgeToneFor(state: DnsState | null): BadgeTone {
  switch (state) {
    case 'on':
      return 'success';
    case 'window':
    case 'waiting':
      return 'warning';
    case 'applying':
      return 'info';
    default:
      return 'neutral';
  }
}

async function saveParamsWithConflictRetry(next: DnsParams): Promise<void> {
  try {
    await saveDnsParams(currentRevision(), next);
  } catch (err) {
    if ((err as { code?: string })?.code === 'draft_conflict') {
      await refetchLayerState();
      await saveDnsParams(currentRevision(), next);
    } else {
      throw err;
    }
  }
  await loadDns();
}

export interface DnsTakeoverControllerOptions {
  getCurrentKernel: () => CoreKernel;
  getRoutingView: () => RoutingView | null;
  onLoadRouting: () => void;
}

export class DnsTakeoverController {
  private readonly viewStore = fromStore(dnsTakeover);
  private readonly loadErrorStore = fromStore(dnsLoadError);
  private readonly staleStore = fromStore(dnsStale);
  private readonly clockOffsetStore = fromStore(dnsClockOffset);
  private readonly windowSecondsStore = fromStore(dnsWindowSeconds);
  private readonly trStore = fromStore(i18nStore);

  private readonly subscribeTick = createSubscriber((update) => {
    const id = setInterval(update, WINDOW_TICK_MS);
    return () => clearInterval(id);
  });

  pending = $state(false);
  private disposed = false;
  private queuedParams: DnsParams | null = null;
  private flushingParams = false;

  constructor(private readonly options: DnsTakeoverControllerOptions) {}

  readonly view: DnsView | null = $derived(this.viewStore.current);
  readonly loadError: boolean = $derived(this.loadErrorStore.current);
  readonly stale: boolean = $derived(this.staleStore.current);
  readonly windowSeconds: number = $derived(this.windowSecondsStore.current);
  readonly dnsState: DnsState | null = $derived(this.view?.state ?? null);
  readonly paramsOpen: boolean = $derived(paramsOpenState.open);

  readonly badgeKey: string | null = $derived(
    this.dnsState === 'waiting' && this.view?.waiting_reason === 'disable_failed'
      ? 'disable_failed'
      : this.dnsState
  );

  readonly badgeTone: BadgeTone = $derived(badgeToneFor(this.dnsState));

  private now(): number {
    this.subscribeTick();
    return Date.now();
  }

  readonly windowLeft: number = $derived(
    this.view?.window
      ? Math.max(
          0,
          Math.ceil(
            (this.view.window.deadline_ms - (this.now() + this.clockOffsetStore.current)) / 1000
          )
        )
      : 0
  );

  readonly statusText: string = $derived(
    buildStatusText(this.trStore.current, this.view, this.windowLeft)
  );

  readonly blocks: DnsBlock[] = $derived.by(() => {
    const v = this.view;
    if (!v || v.state === 'unavailable') return [];
    const all = BLOCK_ORDER.filter((b) => v.blocks.includes(b));
    const shown = v.state === 'off' ? all : all.filter((b) => DISABLE_BLOCKS.has(b));
    return shown.slice(0, MAX_BLOCKS);
  });

  readonly enableBlocked: boolean = $derived(this.pending || (this.view?.blocks.length ?? 1) > 0);

  readonly disableBlocked: boolean = $derived(
    this.pending ||
      disableWatch.awaiting ||
      (this.view?.blocks.some((b) => DISABLE_BLOCKS.has(b)) ?? true)
  );

  readonly showKernelBadge: boolean = $derived(
    this.view !== null &&
      this.dnsState !== null &&
      this.view.kernel !== '' &&
      ENGAGED.has(this.dnsState)
  );

  readonly otherKernel: boolean = $derived.by(
    () =>
      this.view !== null &&
      this.dnsState !== null &&
      ENGAGED.has(this.dnsState) &&
      this.view.kernel !== '' &&
      this.view.kernel !== this.options.getCurrentKernel()
  );

  readonly ownerDisplay: DnsOwnerDisplay | null = $derived(
    buildOwnerDisplay(this.trStore.current, this.view)
  );

  readonly kernelText: string = $derived(buildKernelText(this.trStore.current, this.view));

  readonly upstreamsShown: string[] = $derived(
    this.view ? this.view.upstreams.slice(0, MAX_UPSTREAMS) : []
  );

  readonly upstreamsMore: number = $derived(
    this.view ? Math.max(0, this.view.upstreams.length - MAX_UPSTREAMS) : 0
  );

  readonly showNodes: boolean = $derived(
    this.view !== null &&
      (this.view.state === 'on' ||
        this.view.state === 'window' ||
        (this.view.state === 'off' && this.view.blocks.length === 0))
  );

  readonly stepsKind: 'enable' | 'disable' = $derived(
    this.view?.steps.some((s) => s.id === 'release') ? 'disable' : 'enable'
  );

  readonly failureKey: string = $derived(
    this.view?.failure ? JSON.stringify(this.view.failure) : ''
  );

  readonly stepsFailure: DnsFailure | undefined = $derived(
    this.view?.failure && this.dnsState !== 'applying' && failureSeen.key !== this.failureKey
      ? this.view.failure
      : undefined
  );

  readonly showSteps: boolean = $derived(
    this.dnsState === 'applying' || this.stepsFailure !== undefined
  );

  readonly shownOutcome: DnsOutcome | undefined = $derived(
    this.view?.outcome && outcomeSeen.at !== this.view.outcome.at_ms ? this.view.outcome : undefined
  );

  readonly draftParams: DnsParams = $derived(
    this.view?.draft_params ?? { group: '', zones: this.view?.zones ?? [] }
  );

  readonly draftZones: string[] = $derived(this.draftParams.zones ?? []);
  readonly rawDraftGroup: string = $derived(this.draftParams.group ?? '');

  readonly availableGroups: DnsGroupOption[] = $derived.by(() => {
    const rv = this.options.getRoutingView();
    const list = rv?.groups ?? [];
    if (list.length > 0) return list.map((g) => ({ id: g.id, name: g.name }));
    const v = this.view;
    if (rv === null && v?.group && !v.group.missing && v.group.id) {
      return [{ id: v.group.id, name: v.group.name || v.group.id }];
    }
    return [];
  });

  readonly groupTarget: { id: string; missing: string } = $derived.by(() =>
    computeGroupTarget(
      this.availableGroups,
      this.options.getRoutingView() !== null,
      this.rawDraftGroup,
      this.view
    )
  );

  readonly selectedGroupId: string = $derived(this.groupTarget.id);
  readonly groupMissing: boolean = $derived(this.groupTarget.missing !== '');
  readonly noGroups: boolean = $derived.by(
    () => this.options.getRoutingView() !== null && this.availableGroups.length === 0
  );
  readonly groupNotSelected: boolean = $derived.by(
    () =>
      this.options.getRoutingView() !== null &&
      !this.noGroups &&
      !this.groupMissing &&
      this.selectedGroupId === ''
  );

  readonly paramsLocked: boolean = $derived(
    this.dnsState === 'applying' || (this.view?.blocks.some((b) => DISABLE_BLOCKS.has(b)) ?? false)
  );

  readonly showEditWindowHint: boolean = $derived(
    Boolean(
      this.view?.params_changed &&
      (this.view.state === 'on' || this.view.state === 'window' || this.view.state === 'waiting')
    )
  );

  blockText(b: DnsBlock, v: DnsView): string {
    const tr = this.trStore.current;
    switch (b) {
      case 'conflict':
        return tr('kernel.conflict_blocked');
      case 'busy':
        return tr('cfg.routing.apply_busy_hint');
      case 'section':
        return tr('cfg.dns.block_section', { owner: sectionOwnerText(tr, v.section_owner) });
      case 'group':
        if (!v.blocks.includes('routing') && !this.noGroups && !v.group?.missing) {
          return tr('cfg.dns.group_not_selected');
        }
        return tr('cfg.dns.block_group');
      default:
        return tr(`cfg.dns.block_${b}`);
    }
  }

  setParamsOpen(open: boolean): void {
    paramsOpenState.open = open;
    if (open && this.options.getRoutingView() === null) {
      this.options.onLoadRouting();
    }
  }

  ensureRoutingLoaded(): void {
    if (paramsOpenState.open && this.options.getRoutingView() === null) {
      this.options.onLoadRouting();
    }
  }

  markFailureSeen(): void {
    failureSeen.key = this.failureKey;
    if (this.view?.outcome) outcomeSeen.at = this.view.outcome.at_ms;
  }

  retryLoad(): void {
    void loadDns();
  }

  private async drainParamsQueue(): Promise<void> {
    if (this.flushingParams) return;
    this.flushingParams = true;
    try {
      while (this.queuedParams !== null) {
        const next = this.queuedParams;
        this.queuedParams = null;
        try {
          await saveParamsWithConflictRetry(next);
        } catch (err) {
          if (!this.disposed) {
            showToast('error', dnsRequestErrorText(err), 8000);
          }
          void loadDns();
        }
      }
    } finally {
      this.flushingParams = false;
    }
  }

  private enqueueParams(patch: Partial<DnsParams>): void {
    if (this.disposed || this.paramsLocked) return;
    const base = this.queuedParams ?? { group: this.rawDraftGroup, zones: this.draftZones };
    this.queuedParams = { ...base, ...patch };
    void this.drainParamsQueue();
  }

  updateGroup(nextId: string): void {
    if (nextId === '') return;
    this.enqueueParams({ group: nextId });
  }

  updateZones(nextZones: string[]): void {
    this.enqueueParams({ zones: nextZones });
  }

  async enable(): Promise<void> {
    if (this.disposed || this.enableBlocked) return;
    this.markFailureSeen();
    this.pending = true;
    try {
      await enableDns();
    } catch (err) {
      if (!this.disposed) {
        showToast('error', dnsRequestErrorText(err), 8000);
        void loadDns();
      }
    } finally {
      if (!this.disposed) this.pending = false;
    }
  }

  async disable(): Promise<void> {
    const v = this.view;
    if (this.disposed || this.disableBlocked || !v) return;
    const tr = get(i18nStore);
    const waiting = v.state === 'waiting' && v.waiting_reason !== 'disable_failed';
    const ok = await showConfirm({
      title: tr(waiting ? 'cfg.dns.cancel_wait_title' : 'cfg.dns.disable_title'),
      message: tr(waiting ? 'cfg.dns.cancel_wait_body' : 'cfg.dns.disable_body'),
      confirmLabel: tr('cfg.dns.disable_btn'),
      cancelLabel: tr('app.cancel'),
      variant: 'warning'
    });
    if (!ok || this.disposed) return;
    this.markFailureSeen();
    this.pending = true;
    const watch = watchDisable();
    try {
      await disableDns();
      watch.started();
    } catch (err) {
      watch.cancel();
      if (!this.disposed) {
        showToast('error', dnsRequestErrorText(err), 8000);
        void loadDns();
      }
    } finally {
      if (!this.disposed) this.pending = false;
    }
  }

  async rollback(): Promise<void> {
    if (this.disposed || this.pending) return;
    this.pending = true;
    try {
      await rollbackDns();
    } catch (err) {
      if (!this.disposed) showToast('error', dnsRequestErrorText(err), 8000);
    } finally {
      if (!this.disposed) this.pending = false;
    }
  }

  async keep(): Promise<void> {
    if (this.disposed || this.pending) return;
    this.pending = true;
    try {
      await keepDns();
    } catch (err) {
      if (!this.disposed) showToast('error', dnsRequestErrorText(err), 8000);
    } finally {
      if (!this.disposed) this.pending = false;
    }
  }

  dispose(): void {
    this.disposed = true;
  }
}

export function createDnsTakeoverController(
  options: DnsTakeoverControllerOptions
): DnsTakeoverController {
  return new DnsTakeoverController(options);
}
