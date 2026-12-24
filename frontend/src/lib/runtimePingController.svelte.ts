// Контроллер пачки пинга страницы «Прокси» (единый слой конфигурации, PRX2-01).
// Инкапсулирует состояние пачки, подтверждение на слабых роутерах (409 confirmation_required),
// обработку low_memory / heavy_busy / kernel_restarting и защиту от двойного запуска.
import { fromStore, get } from 'svelte/store';
import { t } from '../i18n';
import { showConfirm, showToast } from '../stores';
import {
  pingSnapshot,
  runtimeRestarting,
  loadResults,
  startPing,
  cancelPing,
  proxiesErrorText,
  type Operation,
  type PingBatch,
  type PingMemory,
  type PingProfile,
  type PingResult,
  type PingStart,
  type ProxiesTFn,
  type RuntimeGroup
} from './configProxies';

const UNKNOWN_PING_PROFILE: PingProfile = {
  class: 'unknown',
  limits: { ping: { parallel: 1, chunk: 1, mem_need_mb: 0 }, memory_reserve_mb: 0 }
};

const IDLE_HEAVY: Operation = { kind: '', id: '' };

function codeOf(err: unknown): string | undefined {
  const code = (err as { code?: unknown } | null)?.code;
  return typeof code === 'string' && code !== '' ? code : undefined;
}

// После двоеточия фраза продолжает предложение: «…проверку: проверка узлов недоступна».
// Имена и сокращения («Xray», «Mihomo», «TLS», «API») остаются как есть.
function lowerFirst(text: string): string {
  if (text === '' || /^(Xray|Mihomo|TLS|API|DNS|SSH)\b/.test(text)) return text;
  return text.charAt(0).toLowerCase() + text.slice(1);
}

function reasonText(tr: ProxiesTFn, code: string | undefined): string {
  const text = proxiesErrorText(tr, code);
  if (text === proxiesErrorText(tr, undefined)) return tr('proxies.rt.reason.unknown');
  return lowerFirst(text.replace(/\.\s*$/, ''));
}

function batchReasonText(tr: ProxiesTFn, code: string | undefined): string {
  if (code === 'start_failed') return tr('proxies.rt.ping.reason_start_failed');
  return reasonText(tr, code);
}

function setSnapshotBatch(batch: PingBatch): void {
  pingSnapshot.update((s) => ({
    ...(s ?? {}),
    profile: s?.profile ?? UNKNOWN_PING_PROFILE,
    heavy: s?.heavy ?? IDLE_HEAVY,
    results: s?.results ?? {},
    batch
  }));
  void loadResults();
}

function updateSnapshotProfile(profile: PingProfile): void {
  pingSnapshot.update((s) => ({
    ...(s ?? {}),
    profile,
    heavy: s?.heavy ?? IDLE_HEAVY,
    results: s?.results ?? {}
  }));
}

function confirmWeakPing(tr: ProxiesTFn, profile: PingProfile): Promise<boolean> {
  return showConfirm({
    variant: 'warning',
    title: tr('proxies.rt.ping.confirm_title'),
    message: tr('proxies.rt.ping.confirm_message', {
      parallel: profile.limits.ping.parallel,
      mem: profile.limits.ping.mem_need_mb
    }),
    consequence: tr('speed.confirm.consequence'),
    confirmLabel: tr('speed.confirm.confirm')
  });
}

async function startWithConfirmation(
  tr: ProxiesTFn,
  scope: 'all' | 'group',
  group: string | undefined,
  confirmed: true | undefined,
  isDisposed: () => boolean
): Promise<PingStart | undefined> {
  try {
    return await startPing(scope, group, confirmed);
  } catch (err: unknown) {
    if (isDisposed() || confirmed || codeOf(err) !== 'confirmation_required') throw err;
    const fresh = (err as { data?: PingProfile }).data;
    if (!fresh?.limits?.ping) throw err;
    updateSnapshotProfile(fresh);
    if (!(await confirmWeakPing(tr, fresh)) || isDisposed()) return undefined;
    return await startPing(scope, group, true);
  }
}

export class RuntimePingController {
  private readonly snapshotStore = fromStore(pingSnapshot);
  private readonly trStore = fromStore(t);

  joined = $state(false);
  pingError = $state('');
  pingMemoryError = $state<PingMemory | undefined>(undefined);
  retriedBatchId = $state('');
  private startingPing = false;
  private disposed = false;

  readonly batch: PingBatch | undefined = $derived(this.snapshotStore.current?.batch);
  readonly results: Record<string, PingResult> = $derived(
    this.snapshotStore.current?.results ?? {}
  );
  readonly pingProfile: PingProfile | undefined = $derived(this.snapshotStore.current?.profile);
  readonly weakPingClass: 'weak' | 'minimal' | undefined = $derived.by(() => {
    const cls = this.pingProfile?.class;
    return cls === 'weak' || cls === 'minimal' ? cls : undefined;
  });
  readonly batchRunning: boolean = $derived(this.batch?.state === 'running');
  readonly speedBusy: boolean = $derived(this.snapshotStore.current?.heavy?.kind === 'speedtest');

  readonly errorReason: string = $derived.by(() => {
    const tr = this.trStore.current;
    const b = this.batch;
    if ((b?.id ?? '') === this.retriedBatchId && this.pingError !== '') {
      return this.pingError;
    }
    if (b?.state === 'failed' && b.reason_code !== 'low_memory') {
      return batchReasonText(tr, b.reason_code);
    }
    return '';
  });

  readonly memoryError: PingMemory | undefined = $derived.by(() => {
    const b = this.batch;
    if ((b?.id ?? '') === this.retriedBatchId && this.pingMemoryError) {
      return this.pingMemoryError;
    }
    if (b?.state === 'failed' && b.id !== this.retriedBatchId) {
      return b.memory_error;
    }
    return undefined;
  });

  readonly lastAt: number | undefined = $derived.by(() => {
    let max: number | undefined;
    for (const r of Object.values(this.results)) {
      const at = Date.parse(r.at);
      if (!Number.isNaN(at) && (max === undefined || at > max)) max = at;
    }
    return max;
  });

  private handleStartError(tr: ProxiesTFn, err: unknown): void {
    const code = codeOf(err);
    if (code === 'kernel_restarting' || code === 'kernel_op_in_progress') {
      runtimeRestarting.set(true);
      return;
    }
    if (code === 'low_memory') {
      const { params } = err as { params?: PingMemory };
      if (params && params.need_mb !== undefined && params.free_mb !== undefined) {
        this.pingMemoryError = params;
      } else {
        this.pingError = reasonText(tr, code);
      }
      return;
    }
    if (code === 'heavy_busy') {
      const operation = (err as { params?: { operation?: string } }).params?.operation;
      if (operation !== 'speedtest') this.pingError = reasonText(tr, 'ping_busy');
      void loadResults();
      return;
    }
    this.pingError = reasonText(tr, code);
  }

  async runPing(scope: 'all' | 'group', group?: string): Promise<void> {
    if (this.disposed || this.startingPing || this.speedBusy || this.batchRunning) return;
    this.startingPing = true;
    this.pingError = '';
    this.pingMemoryError = undefined;
    this.retriedBatchId = this.batch?.id ?? '';
    this.joined = false;
    const tr = get(t);
    try {
      let confirmed: true | undefined;
      if (this.pingProfile && this.weakPingClass) {
        if (!(await confirmWeakPing(tr, this.pingProfile)) || this.disposed) return;
        confirmed = true;
      }
      const res = await startWithConfirmation(tr, scope, group, confirmed, () => this.disposed);
      if (!res || this.disposed) return;
      this.joined = res.joined;
      setSnapshotBatch(res.batch);
      // Пачка стартовала — окно перезапуска закончилось: прежний 409 не держит строку
      runtimeRestarting.set(false);
    } catch (err) {
      if (!this.disposed) this.handleStartError(tr, err);
    } finally {
      this.startingPing = false;
    }
  }

  // Отмена общей пачки из любой вкладки (D-22); закрытие вкладки пачку не трогает
  async stopPing(): Promise<void> {
    try {
      setSnapshotBatch(await cancelPing());
    } catch (err) {
      if (!this.disposed) showToast('error', proxiesErrorText(get(t), codeOf(err)));
    }
  }

  /** Идущая пачка охватывает группу. */
  pingCovers(g: RuntimeGroup): boolean {
    const b = this.batch;
    if (!b || b.state !== 'running') return false;
    if (b.scope === 'all') return true;
    return b.group === g.id;
  }

  /** Причина блокировки запуска пинга (при остановленном ядре пинг доступен через временный процесс). */
  readonly pingBlockedTitle: string | undefined = $derived.by(() => {
    const tr = this.trStore.current;
    if (this.speedBusy) return tr('proxies.rt.ping.busy_speed');
    if (this.batchRunning) return tr('proxies.rt.ping.busy');
    return undefined;
  });

  dispose(): void {
    this.disposed = true;
  }
}

export function createRuntimePingController(): RuntimePingController {
  return new RuntimePingController();
}
