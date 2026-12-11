<script lang="ts">
  import { onMount, tick } from 'svelte';
  import { t, tp } from '../../i18n';
  import { activeKernelName, kernelKnown, showConfirm } from '../../stores';
  import type { SvelteMap } from 'svelte/reactivity';
  import type { RuntimeClock, RuntimeGroup } from '../../lib/configProxies';
  import { agoParts } from '../../lib/nodesView';
  import Button from '../Button.svelte';
  import Input from '../Input.svelte';
  import Skeleton from '../Skeleton.svelte';
  import Icon from '../../lib/components/Icon.svelte';
  import SpeedRanking from './SpeedRanking.svelte';
  import {
    cancelSpeedtest,
    loadSpeedtest,
    saveSpeedSettings,
    speedReadError,
    speedReasonKey,
    speedSnapshot,
    startSpeed,
    watchSpeedtest,
    type SpeedError,
    type SpeedLaunch,
    type SpeedProfile
  } from '../../lib/speedtest';

  let {
    kernelStopped = false,
    noSocket = false,
    groups = [],
    clock,
    selecting,
    onSelect = () => {},
    isLocked = () => false,
    focusNode = '',
    focusGroup = ''
  }: {
    kernelStopped?: boolean;
    noSocket?: boolean;
    groups?: RuntimeGroup[];
    clock?: RuntimeClock;
    selecting?: SvelteMap<string, string>;
    onSelect?: (group: RuntimeGroup, member: string) => void;
    isLocked?: (group: RuntimeGroup) => boolean;
    focusNode?: string;
    focusGroup?: string;
  } = $props();

  const addressId = 'speed-direct-url';
  const nodeId = 'speed-node-url';
  const hintId = 'speed-direct-hint';
  const statusId = 'speed-direct-status';
  const THROTTLE_MS = 1000;
  let optionsOpen = $state(false);
  let confirming = $state(false);
  let requesting = $state(false);
  let saving = $state(false);
  let cancelling = $state(false);
  let pendingKind = $state('');
  let launchTrigger = $state('');
  let ownBatch = $state('');
  let joinedId = $state('');
  let addressError = $state('');
  let nodeError = $state('');
  let startError = $state<SpeedError>();
  let cancelError = $state('');
  let shownDone = $state(0);
  let shownBytes = $state(0);
  let shownName = $state('');
  let shownAt = 0;
  const snapshot = $derived($speedSnapshot);
  const batch = $derived(snapshot?.batch);
  const running = $derived(batch?.state === 'running');
  const otherBusy = $derived(snapshot?.heavy.kind === 'ping');
  const directAllowed = $derived(Boolean(snapshot?.settings.direct_url));
  const speed = $derived(snapshot?.profile.limits.speed);
  const recent = $derived(snapshot?.results.find((result) => result.ref === 'direct'));
  const weak = $derived(isWeak(snapshot?.profile));
  const minimal = $derived(snapshot?.profile.class === 'minimal');
  const directRunning = $derived(running && batch?.scope === 'direct');
  const scopeRunning = $derived(running && !!batch && batch.scope !== 'direct');
  const unavailable = $derived(
    kernelStopped ? 'kernel_stopped' : noSocket ? 'route_unverified' : 'adapter_unverified'
  );
  const activeAdapter = $derived(
    $activeKernelName ? snapshot?.adapters[$activeKernelName] : undefined
  );
  const activeUnverified = $derived(
    activeAdapter
      ? activeAdapter.reason === 'adapter_unverified'
      : $kernelKnown &&
          Object.values(snapshot?.adapters ?? {}).some(
            (adapter) => adapter.reason === 'adapter_unverified'
          )
  );
  const joined = $derived(running && !!batch && joinedId === batch.id);

  onMount(watchSpeedtest);

  $effect(() => {
    if (confirming || requesting) return;
    const id = batch?.state === 'running' ? batch.id : '';
    if (!id || ownBatch === id || joinedId === id) return;
    joinedId = id;
  });

  $effect(() => {
    const done = batch?.done ?? 0;
    const bytes = batch?.actual_bytes ?? 0;
    const ref = batch?.current_ref ?? '';
    const active = running;
    const wait = THROTTLE_MS - (Date.now() - shownAt);
    const apply = () => {
      shownDone = done;
      shownBytes = bytes;
      shownName = targetName(ref);
      shownAt = Date.now();
    };
    if (!active || wait <= 0) {
      apply();
      return;
    }
    const timer = setTimeout(apply, wait);
    return () => clearTimeout(timer);
  });

  function isWeak(profile?: SpeedProfile) {
    return profile?.class === 'weak' || profile?.class === 'minimal';
  }

  function number(value: number, precision = 1): string {
    return new Intl.NumberFormat(undefined, { maximumFractionDigits: precision }).format(value);
  }

  function targetName(ref: string): string {
    if (!ref) return '';
    if (ref === 'direct') return $t('speed.direct.name');
    return (
      snapshot?.catalog.nodes.find((node) => node.ref === ref)?.display || $t('speed.run.node')
    );
  }

  function agoText(unit: string, n: number): string {
    const value = String(n);
    switch (unit) {
      case 'minutes':
        return $t('cfg.nodes.ago_minutes', { n: value });
      case 'hours':
        return $t('cfg.nodes.ago_hours', { n: value });
      case 'days':
        return $t('cfg.nodes.ago_days', { n: value });
      default:
        return $t('cfg.nodes.ago_now');
    }
  }

  function lastLabel(): string {
    const stamps = (snapshot?.results ?? [])
      .map((result) => Date.parse(result.at))
      .filter((value) => Number.isFinite(value));
    if (stamps.length === 0) return '';
    const ago = agoParts(new Date(Math.max(...stamps)), new Date());
    return agoText(ago.unit, ago.n);
  }

  function reasonOf(error: SpeedError): string {
    if (error.code === 'direct_url_required') return $t('speed.direct.need_url');
    if (error.code === 'invalid_url') return $t('speed.settings.url_invalid');
    if (error.code) return $t(speedReasonKey(error.code));
    return error.message || $t('proxies.rt.reason.unknown');
  }

  async function showAddress() {
    optionsOpen = true;
    await tick();
    document.getElementById(addressId)?.focus();
  }

  async function updateAddress(event: Event) {
    const input = event.currentTarget as HTMLInputElement;
    saving = true;
    addressError = '';
    try {
      const { settings } = await saveSpeedSettings({ direct_url: input.value });
      if (input.isConnected) input.value = settings.direct_url;
      await loadSpeedtest();
    } catch (error) {
      addressError =
        (error as SpeedError).code === 'invalid_url'
          ? $t('speed.settings.url_invalid')
          : $t('speed.settings.save_failed');
    } finally {
      saving = false;
    }
  }

  async function updateNode(event: Event) {
    const input = event.currentTarget as HTMLInputElement;
    saving = true;
    nodeError = '';
    try {
      const { settings } = await saveSpeedSettings({ node_url: input.value });
      if (input.isConnected) input.value = settings.node_url ?? '';
      await loadSpeedtest();
    } catch (error) {
      nodeError =
        (error as SpeedError).code === 'invalid_url'
          ? $t('speed.settings.url_invalid')
          : $t('speed.settings.save_failed');
    } finally {
      saving = false;
    }
  }

  async function resetNode() {
    if (saving) return;
    saving = true;
    nodeError = '';
    try {
      const { settings } = await saveSpeedSettings({ node_url: '' });
      const input = document.getElementById(nodeId) as HTMLInputElement | null;
      if (input) input.value = settings.node_url ?? '';
      await loadSpeedtest();
    } catch (error) {
      nodeError =
        (error as SpeedError).code === 'invalid_url'
          ? $t('speed.settings.url_invalid')
          : $t('speed.settings.save_failed');
    } finally {
      saving = false;
    }
  }

  function confirm(profile: SpeedProfile) {
    const limit = profile.limits.speed;
    const detail = $tp('routerclass.detail', profile.cpus, {
      arch: profile.arch,
      mem: profile.mem_total_mb ?? '—'
    }).slice(1, -1);
    return showConfirm({
      variant: 'warning',
      title: $t('speed.confirm.title'),
      message: $t('speed.confirm.message', {
        class: $t(`routerclass.${profile.class}`),
        detail,
        mem: limit.mem_need_mb,
        mb: number(limit.bytes / 1048576, 2)
      }),
      consequence: $t('speed.confirm.consequence'),
      confirmLabel: $t('speed.confirm.confirm')
    });
  }

  function focusCancel() {
    document.querySelector<HTMLElement>('[data-testid="speed-cancel"]')?.focus();
  }

  function focusTrigger(trigger = launchTrigger) {
    if (trigger.startsWith('node:')) {
      const ref = trigger.slice(5);
      try {
        const row = document.querySelector<HTMLElement>(`[data-speed-row="${CSS.escape(ref)}"]`);
        row?.querySelector<HTMLElement>('[data-speed-measure]')?.focus();
      } catch {
        document.querySelector<HTMLElement>('[data-testid="speed-scope-run"]')?.focus();
      }
      return;
    }
    if (trigger === 'scope') {
      document.querySelector<HTMLElement>('[data-testid="speed-scope-run"]')?.focus();
      return;
    }
    document.querySelector<HTMLElement>('[data-testid="speed-direct-run"]')?.focus();
  }

  async function launch(request: SpeedLaunch, trigger: string) {
    if (!snapshot || running || otherBusy || confirming || requesting || saving) return;
    if (request.scope === 'direct' && (!directAllowed || addressError)) {
      void showAddress();
      return;
    }
    launchTrigger = trigger;
    pendingKind = trigger;
    startError = undefined;
    confirming = true;
    try {
      let confirmed: true | undefined;
      if (weak) {
        if (!(await confirm(snapshot.profile))) return;
        confirmed = true;
      }
      confirming = false;
      requesting = true;
      const started = await startSpeed({ ...request, confirmed }).catch(
        async (error: SpeedError) => {
          if (confirmed || error.code !== 'confirmation_required' || !error.data) throw error;
          requesting = false;
          confirming = true;
          if (!(await confirm(error.data))) return;
          confirming = false;
          requesting = true;
          return startSpeed({ ...request, confirmed: true });
        }
      );
      if (!started) return;
      if (started.joined) joinedId = started.batch_id;
      else {
        ownBatch = started.batch_id;
        joinedId = '';
      }
      await loadSpeedtest();
      if (started.batch?.state === 'running') {
        await tick();
        focusCancel();
      }
    } catch (error) {
      startError = error as SpeedError;
      await loadSpeedtest();
    } finally {
      confirming = false;
      requesting = false;
      pendingKind = '';
    }
  }

  async function cancel() {
    if (!snapshot?.batch || cancelling) return;
    const scope = snapshot.batch.scope;
    const ref = snapshot.batch.current_ref ?? '';
    const trigger =
      launchTrigger ||
      (scope === 'node' && ref ? `node:${ref}` : scope === 'direct' ? 'direct' : 'scope');
    cancelling = true;
    cancelError = '';
    try {
      await cancelSpeedtest(snapshot.batch.id);
      await loadSpeedtest();
      await tick();
      focusTrigger(trigger);
    } catch {
      cancelError = $t('speed.cancel_failed');
      await loadSpeedtest();
    } finally {
      cancelling = false;
    }
  }
</script>

{#if snapshot}
  {#if $speedReadError}
    <div class="alert alert-error" role="alert" data-testid="speed-load-error">
      {$t('speed.load_error')}
    </div>
    <Button class="tap-zone-44" onclick={() => loadSpeedtest()}>{$t('app.retry')}</Button>
  {/if}
  {#if startError}
    <div class="alert alert-error" role="alert" data-testid="speed-start-error">
      {#if startError.code === 'low_memory' && startError.params}
        {$t('speed.low_memory', {
          need: startError.params.need_mb,
          free: startError.params.free_mb
        })}
      {:else if startError.code === 'kernel_op_in_progress'}
        {$t('cfg.geo.err.kernel_op_in_progress')}
      {:else if startError.code === 'heavy_busy'}
        {startError.params?.operation === 'speedtest' ? $t('speed.joined') : $t('speed.busy_ping')}
      {:else}
        {$t('speed.start_failed', { reason: reasonOf(startError) })}
      {/if}
    </div>
  {/if}
  {#if cancelError}
    <div class="alert alert-error" role="alert">{cancelError}</div>
  {/if}
  {#if snapshot.recovery_error}
    <div class="alert alert-warning" role="status">{$t('speed.recovery_error')}</div>
  {/if}
  {#if minimal && speed}
    <div class="alert alert-warning" data-testid="speed-class-notice" data-class="minimal">
      <Icon name="warning" size={16} />
      {$t('speed.class_notice_minimal', {
        mb: number(speed.bytes / 1048576, 2),
        sec: speed.seconds
      })}
    </div>
  {:else if weak && speed}
    <div
      class="alert alert-warning"
      data-testid="speed-class-notice"
      data-class={snapshot.profile.class}
    >
      <Icon name="warning" size={16} />
      {$t('speed.class_notice', { mb: number(speed.bytes / 1048576, 2), sec: speed.seconds })}
    </div>
  {/if}
  <div
    id={statusId}
    role="status"
    aria-live="polite"
    data-testid="speed-status"
    data-state={batch?.state}
    data-scope={batch?.scope}
  >
    {#if running && batch}
      {#if joined}{$t('speed.joined')}{/if}
      {#if batch.scope === 'direct'}
        {$t('speed.progress_direct', { mb: number(shownBytes / 1048576, 2) })}
      {:else}
        {$t('speed.progress', { done: shownDone, total: batch.total, name: shownName })}
      {/if}
    {:else if otherBusy}
      {$t('speed.busy_ping')}
    {:else if batch?.state === 'completed'}
      {batch.scope === 'direct' ? $t('speed.completed') : $tp('speed.done', batch.done)}
    {:else if batch?.state === 'cancelled'}
      {$t('speed.cancelled', { done: batch.done, total: batch.total })}
    {:else if batch?.state === 'interrupted'}
      {$t('speed.interrupted')}
    {:else if batch?.state === 'failed'}
      {$t('speed.failed')}
    {/if}
  </div>
  {#if lastLabel()}
    <p class="muted speed-age" data-testid="speed-last">{$t('speed.last', { ago: lastLabel() })}</p>
  {/if}
  <div class="card speed-direct" data-testid="speed-direct">
    <div class="speed-main">
      <div>
        <strong>{$t('speed.direct.name')}</strong>
        <p id={hintId} class="muted">
          {#if !directAllowed}{$t('speed.direct.need_url')}
          {/if}
          {$t('speed.direct.maybe_proxied')}. {$t('speed.direct.unfair_note')}
          {$t('speed.direct.quota_unknown')}.
        </p>
      </div>
      <div class="speed-actions">
        {#if directRunning}
          <Button
            variant="secondary"
            class="tap-zone-44"
            data-testid="speed-cancel"
            loading={cancelling}
            onclick={cancel}
          >
            {$t('speed.cancel')}
          </Button>
        {:else}
          <Button
            class="tap-zone-44"
            variant="primary"
            data-testid="speed-direct-run"
            loading={requesting && pendingKind === 'direct'}
            aria-disabled={!directAllowed ||
            !!addressError ||
            otherBusy ||
            scopeRunning ||
            confirming ||
            saving
              ? 'true'
              : undefined}
            ariaDescribedby={otherBusy || scopeRunning
              ? statusId
              : addressError
                ? `${addressId}-error`
                : hintId}
            title={otherBusy
              ? $t('speed.busy_ping')
              : scopeRunning
                ? $t('speed.busy.status')
                : !directAllowed
                  ? $t('speed.direct.need_url')
                  : undefined}
            onclick={() => launch({ scope: 'direct' }, 'direct')}
          >
            {$t('speed.direct.run')}
          </Button>
          {#if !directAllowed}
            <Button
              variant="secondary"
              class="tap-zone-44"
              data-testid="speed-set-url"
              onclick={showAddress}
            >
              {$t('speed.direct.set_url')}
            </Button>
          {/if}
        {/if}
      </div>
    </div>
    {#if speed && directAllowed}
      <p class="muted speed-estimate" data-testid="speed-direct-estimate">
        {$t('speed.direct.limits', { mb: number(speed.bytes / 1048576, 2), sec: speed.seconds })}
      </p>
    {/if}
    {#if recent && !running}
      <dl class="speed-metrics" data-testid="speed-direct-result">
        <div>
          <dt>{$t('speed.download')}</dt>
          <dd>
            {recent.mbps == null ? '—' : $t('speed.unit.mbps', { value: number(recent.mbps) })}
          </dd>
        </div>
        <div>
          <dt>{$t('speed.latency')}</dt>
          <dd>
            {recent.latency_ms == null
              ? '—'
              : $t('speed.unit.ms', { value: number(recent.latency_ms, 0) })}
          </dd>
        </div>
        <div>
          <dt>CPU</dt>
          <dd>{recent.cpu_peak_pct == null ? '—' : `${number(recent.cpu_peak_pct, 0)}%`}</dd>
        </div>
        <div>
          <dt>{$t('speed.traffic')}</dt>
          <dd>{$t('speed.unit.mb', { value: number(recent.bytes / 1048576, 2) })}</dd>
        </div>
      </dl>
      {#if recent.stale}<p class="muted">{$t('speed.stale')}</p>{/if}
      {#if recent.cpu_bound}<p class="muted">{$t('speed.cpu_bound.hint')}</p>{/if}
    {/if}
  </div>
  <SpeedRanking
    {groups}
    {clock}
    {selecting}
    {onSelect}
    {isLocked}
    {focusNode}
    {focusGroup}
    {confirming}
    {requesting}
    {pendingKind}
    onMeasureNode={(ref) => launch({ scope: 'node', node: ref }, `node:${ref}`)}
    onMeasureScope={(request) => launch(request, 'scope')}
    onCancel={cancel}
    {cancelling}
  />
  <div class="card speed-settings">
    <div class="speed-actions">
      <Button
        variant="ghost"
        class="tap-zone-44"
        data-testid="speed-settings-toggle"
        aria-expanded={optionsOpen}
        onclick={() => {
          optionsOpen = !optionsOpen;
          if (!optionsOpen) {
            addressError = '';
            nodeError = '';
          }
        }}
      >
        {$t('speed.settings.title')}
      </Button>
    </div>
    {#if optionsOpen}
      <Input
        id={nodeId}
        testid="speed-node-url"
        type="url"
        label={$t('speed.settings.url')}
        hint={$t('speed.settings.url_hint')}
        value={snapshot.settings.node_url ?? ''}
        error={nodeError}
        readonly={saving}
        onchange={updateNode}
        mono
        autocomplete="off"
        spellcheck={false}
      />
      <div class="speed-actions">
        <Button
          variant="ghost"
          class="tap-zone-44"
          testid="speed-node-reset"
          disabled={saving}
          onclick={resetNode}
        >
          {$t('speed.settings.url_reset')}
        </Button>
      </div>
      <Input
        id={addressId}
        testid="speed-direct-url"
        type="url"
        label={$t('speed.settings.direct_url')}
        hint={$t('speed.settings.direct_hint')}
        value={snapshot.settings.direct_url}
        error={addressError}
        readonly={saving}
        onchange={updateAddress}
        mono
        autocomplete="off"
        spellcheck={false}
      />
    {/if}
  </div>
  {#if kernelStopped || noSocket || activeUnverified}
    <p class="muted" data-testid="speed-nodes-unverified">{$t(`speed.reason.${unavailable}`)}</p>
  {/if}
{:else if $speedReadError}
  <div class="alert alert-error" role="alert" data-testid="speed-load-error">
    {$t('speed.load_error')}
  </div>
  <Button class="tap-zone-44" onclick={() => loadSpeedtest()}>{$t('app.retry')}</Button>
{:else}
  <Skeleton type="card" height="120px" />
{/if}

<style>
  .speed-direct,
  .speed-settings {
    display: grid;
    gap: var(--spacing-4);
  }
  .speed-main {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-start;
    justify-content: space-between;
    gap: var(--spacing-3);
  }
  .speed-main p,
  .speed-estimate,
  .speed-age {
    margin: 0;
  }
  .speed-age {
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
  }
  [role='status']:empty {
    position: absolute;
  }
  .speed-actions {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-2);
  }
  .speed-metrics {
    display: flex;
    flex-wrap: wrap;
    column-gap: var(--spacing-6);
    row-gap: var(--spacing-2);
    margin: 0;
  }
  .speed-metrics dt {
    color: var(--fg-dim);
    font-size: var(--font-size-sm);
  }
  .speed-metrics dd {
    margin: 0;
    font-variant-numeric: tabular-nums;
  }

  @media (max-width: 768px) {
    .speed-direct,
    .speed-settings,
    .speed-actions {
      --input-h: 44px;
      --btn-h: 44px;
    }
    .speed-actions :global(button) {
      flex: 1 1 auto;
    }
  }
</style>
