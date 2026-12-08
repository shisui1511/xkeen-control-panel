<script lang="ts">
  import { onMount, tick } from 'svelte';
  import { t, tp } from '../../i18n';
  import { showConfirm } from '../../stores';
  import type { SvelteMap } from 'svelte/reactivity';
  import type { RuntimeClock, RuntimeGroup } from '../../lib/configProxies';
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
    speedSnapshot,
    startDirect,
    watchSpeedtest,
    type SpeedError,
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
  const hintId = 'speed-direct-hint';
  const statusId = 'speed-direct-status';
  let optionsOpen = $state(false);
  let starting = $state(false);
  let saving = $state(false);
  let cancelling = $state(false);
  let addressError = $state('');
  let startError = $state<SpeedError>();
  let cancelError = $state('');
  const snapshot = $derived($speedSnapshot);
  const batch = $derived(snapshot?.batch);
  const running = $derived(batch?.state === 'running');
  const otherBusy = $derived(snapshot?.heavy.kind === 'ping');
  const directAllowed = $derived(Boolean(snapshot?.settings.direct_url));
  const speed = $derived(snapshot?.profile.limits.speed);
  const recent = $derived(snapshot?.results.find((r) => r.ref === 'direct'));
  const weak = $derived(isWeak(snapshot?.profile));
  const unavailable = $derived(
    kernelStopped ? 'kernel_stopped' : noSocket ? 'route_unverified' : 'adapter_unverified'
  );

  onMount(watchSpeedtest);

  function isWeak(profile?: SpeedProfile) {
    return profile?.class === 'weak' || profile?.class === 'minimal';
  }

  function number(value: number, precision = 1): string {
    return new Intl.NumberFormat(undefined, { maximumFractionDigits: precision }).format(value);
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

  async function runDirect() {
    if (!snapshot || running || otherBusy || starting || saving) return;
    if (!directAllowed || addressError) {
      void showAddress();
      return;
    }
    starting = true;
    startError = undefined;
    try {
      let confirmed: true | undefined;
      if (weak) {
        if (!(await confirm(snapshot.profile))) return;
        confirmed = true;
      }
      const started = await startDirect(confirmed).catch(async (error: SpeedError) => {
        if (confirmed || error.code !== 'confirmation_required' || !error.data) throw error;
        if (!(await confirm(error.data))) return;
        return startDirect(true);
      });
      if (started) await loadSpeedtest();
    } catch (error) {
      startError = error as SpeedError;
      await loadSpeedtest();
    } finally {
      starting = false;
    }
  }

  async function cancel() {
    if (!snapshot?.batch || cancelling) return;
    cancelling = true;
    cancelError = '';
    try {
      await cancelSpeedtest(snapshot.batch.id);
      await loadSpeedtest();
      await tick();
      document.querySelector<HTMLElement>('[data-testid="speed-direct-run"]')?.focus();
    } catch {
      cancelError = $t('speed.cancel_failed');
      await loadSpeedtest();
    } finally {
      cancelling = false;
    }
  }
</script>

{#if snapshot}
  {#if startError}
    <div class="alert alert-error" role="alert" data-testid="speed-start-error">
      {#if startError.code === 'low_memory' && startError.params}
        {$t('speed.low_memory', {
          need: startError.params.need_mb,
          free: startError.params.free_mb
        })}
      {:else}
        {$t('speed.start_failed', {
          reason: startError.message || $t('proxies.rt.reason.unknown')
        })}
      {/if}
    </div>
  {/if}
  {#if cancelError}
    <div class="alert alert-error" role="alert">{cancelError}</div>
  {/if}
  {#if snapshot.recovery_error}
    <div class="alert alert-warning" role="status">{$t('speed.recovery_error')}</div>
  {/if}
  {#if weak && speed}
    <div
      class="alert alert-warning"
      data-testid="speed-class-notice"
      data-class={snapshot.profile.class}
    >
      <Icon name="warning" size={16} />
      {$t('speed.class_notice', { mb: number(speed.bytes / 1048576, 2), sec: speed.seconds })}
    </div>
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
        {#if running}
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
            loading={starting}
            aria-disabled={!directAllowed || !!addressError || otherBusy || saving
              ? 'true'
              : undefined}
            ariaDescribedby={otherBusy ? statusId : addressError ? `${addressId}-error` : hintId}
            title={otherBusy
              ? $t('speed.busy_ping')
              : !directAllowed
                ? $t('speed.direct.need_url')
                : undefined}
            onclick={runDirect}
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
    {#if otherBusy}<p id={statusId} class="muted">{$t('speed.busy_ping')}</p>{/if}
    <div role="status" aria-live="polite" data-testid="speed-status" data-state={batch?.state}>
      {#if running && batch}
        {$t('speed.progress_direct', { mb: number(batch.actual_bytes / 1048576, 2) })}
      {:else if batch?.state === 'completed'}
        {$t('speed.completed')}
      {:else if batch?.state === 'cancelled'}
        {$t('speed.cancelled', { done: batch.done, total: batch.total })}
      {:else if batch?.state === 'interrupted'}
        {$t('speed.interrupted')}
      {:else if batch?.state === 'failed'}
        {$t('speed.failed')}
      {/if}
    </div>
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
  <SpeedRanking {groups} {clock} {selecting} {onSelect} {isLocked} {focusNode} {focusGroup} />
  <div class="card speed-settings">
    <Button
      variant="ghost"
      class="tap-zone-44"
      data-testid="speed-settings-toggle"
      aria-expanded={optionsOpen}
      onclick={() => {
        optionsOpen = !optionsOpen;
        if (!optionsOpen) addressError = '';
      }}
    >
      {$t('speed.settings.title')}
    </Button>
    {#if optionsOpen}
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
  {#if kernelStopped || noSocket || Object.values(snapshot.adapters).some((adapter) => adapter.reason === 'adapter_unverified')}
    <p class="muted" data-testid="speed-nodes-unverified">{$t(`speed.reason.${unavailable}`)}</p>
  {/if}
{:else if $speedReadError}
  <div class="alert alert-error" role="alert">{$t('speed.load_error')}</div>
  <Button onclick={loadSpeedtest}>{$t('app.retry')}</Button>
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
  .speed-main p {
    margin: 0;
  }
  .speed-estimate {
    margin: 0;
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
</style>
