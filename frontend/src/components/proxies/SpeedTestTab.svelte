<script lang="ts">
  import { onMount, tick } from 'svelte';
  import { t, tp } from '../../i18n';
  import { activeKernelName, kernelKnown, showConfirm } from '../../stores';
  import type { SvelteMap } from 'svelte/reactivity';
  import type { RuntimeClock, RuntimeGroup } from '../../lib/configProxies';
  import { ageTick } from '../../lib/clockTick';
  import { agoParts } from '../../lib/nodesView';
  import Button from '../Button.svelte';
  import EmptyState from '../EmptyState.svelte';
  import Input from '../Input.svelte';
  import Select from '../Select.svelte';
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

  const ALL = '__all__';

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
  const settingsBodyId = 'speed-settings-body';
  const THROTTLE_MS = 1000;

  let picked = $state('');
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
  const catalog = $derived(snapshot?.catalog ?? { sources: [], groups: [], nodes: [] });
  const batch = $derived(snapshot?.batch ?? null);
  const running = $derived(batch?.state === 'running');
  const otherBusy = $derived(snapshot?.heavy.kind === 'ping');
  const directAllowed = $derived(Boolean(snapshot?.settings.direct_url));
  const speed = $derived(snapshot?.profile.limits.speed);
  const perBytes = $derived(speed?.bytes ?? 0);
  const weak = $derived(isWeak(snapshot?.profile));
  const minimal = $derived(snapshot?.profile.class === 'minimal');
  const directRunning = $derived(running && batch?.scope === 'direct');
  const scopeRunning = $derived(running && !!batch && batch.scope !== 'direct');
  const launchLocked = $derived(running || otherBusy || confirming || requesting);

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
  const unverifiedReason = $derived(
    kernelStopped || noSocket || activeUnverified ? unavailable : ''
  );
  const joined = $derived(running && !!batch && joinedId === batch.id);

  const runtimeGroups = $derived(
    groups.filter(
      (group) => group.mode === 'manual' || group.mode === 'auto' || group.mode === 'fallback'
    )
  );

  const options = $derived.by(() => {
    const list =
      runtimeGroups.length > 0
        ? runtimeGroups.map((group) => ({
            value: group.id,
            label: $t('speed.source.group_option', {
              name: group.name,
              mode: modeText(group.mode)
            })
          }))
        : catalog.groups.map((group) => ({
            value: group.id,
            label: $t('speed.source.group_option', {
              name: group.name,
              mode: modeText(group.mode)
            })
          }));
    list.push({ value: ALL, label: $t('speed.source.all') });
    return list;
  });

  const selected = $derived.by(() => {
    const values = new Set(options.map((option) => option.value));
    if (picked !== '' && values.has(picked)) return picked;
    if (focusGroup !== '' && values.has(focusGroup)) return focusGroup;
    return options.find((option) => option.value !== ALL)?.value ?? ALL;
  });

  const catalogNodes = $derived(catalog.nodes.filter((node) => node.ref !== ''));
  const scopeNodes = $derived(
    selected === ALL ? catalogNodes : catalogNodes.filter((node) => node.groups.includes(selected))
  );
  const eligibleCount = $derived(scopeNodes.filter((node) => node.availability.available).length);
  const plannedTargets = $derived(
    eligibleCount > 0 ? eligibleCount + (snapshot?.settings.direct_url ? 1 : 0) : 0
  );
  const batchForList = $derived.by(() => {
    if (!batch || (batch.scope !== 'group' && batch.scope !== 'all')) return null;
    if (batch.scope === 'all') return selected === ALL ? batch : null;
    return batch.group === selected ? batch : null;
  });
  const dominantReason = $derived.by(() => {
    const counts = new Map<string, number>();
    for (const node of scopeNodes) {
      if (node.availability.available) continue;
      const reason = node.availability.reason || 'adapter_unverified';
      counts.set(reason, (counts.get(reason) ?? 0) + 1);
    }
    let best = 'adapter_unverified';
    let seen = 0;
    for (const [reason, count] of counts) {
      if (count > seen) {
        best = reason;
        seen = count;
      }
    }
    return best;
  });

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

  function modeText(mode: string): string {
    switch (mode) {
      case 'manual':
        return $t('speed.source.mode.manual');
      case 'auto':
        return $t('speed.source.mode.auto');
      case 'fallback':
        return $t('speed.source.mode.fallback');
      default:
        return mode;
    }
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

  const lastAgo = $derived.by(() => {
    void $ageTick;
    const stamps = (snapshot?.results ?? [])
      .map((result) => Date.parse(result.at))
      .filter((value) => Number.isFinite(value));
    if (stamps.length === 0) return '';
    const ago = agoParts(new Date(Math.max(...stamps)), new Date());
    return agoText(ago.unit, ago.n);
  });

  function reasonOf(error: SpeedError): string {
    const text =
      error.code === 'direct_url_required'
        ? $t('speed.direct.need_url')
        : error.code === 'invalid_url'
          ? $t('speed.settings.url_invalid')
          : error.code
            ? $t(speedReasonKey(error.code))
            : error.message || $t('proxies.rt.reason.unknown');
    return text.replace(/\.+$/, '');
  }

  function choose(event: Event) {
    const value = (event.currentTarget as HTMLSelectElement).value;
    if (!options.some((option) => option.value === value)) return;
    picked = value;
    startError = undefined;
  }

  function scopeLabel(): string {
    if (eligibleCount < scopeNodes.length) {
      return $t('speed.run.available', { eligible: eligibleCount, total: scopeNodes.length });
    }
    if (scopeNodes.length === 1) return $t('speed.run.node');
    return selected === ALL ? $t('speed.run.list') : $t('speed.run.group');
  }

  function measureScope() {
    if (launchLocked || eligibleCount === 0) return;
    if (selected === ALL) void launch({ scope: 'all' }, 'scope');
    else void launch({ scope: 'group', group: selected }, 'scope');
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
  <div class="speed-tab">
    {#if $speedReadError}
      <div class="alert alert-error speed-alert-row" role="alert" data-testid="speed-load-error">
        <span class="icon-first-line" aria-hidden="true"><Icon name="warning" size={16} /></span>
        <span class="speed-alert-text">
          <strong class="speed-alert-lead">{$t('speed.load_error.title')}.</strong>
          {$t('speed.load_error.body')}
        </span>
        <Button
          variant="secondary"
          size="sm"
          class="tap-zone-44"
          onclick={() => void loadSpeedtest()}
        >
          {$t('speed.load_error.retry')}
        </Button>
      </div>
    {/if}
    {#if startError}
      <div class="alert alert-error" role="alert" data-testid="speed-start-error">
        <span class="icon-first-line" aria-hidden="true"><Icon name="warning" size={16} /></span>
        <span>
          {#if startError.code === 'low_memory' && startError.params}
            {$t('speed.low_memory', {
              need: startError.params.need_mb,
              free: startError.params.free_mb
            })}
          {:else if startError.code === 'kernel_op_in_progress'}
            {$t('cfg.geo.err.kernel_op_in_progress')}
          {:else if startError.code === 'heavy_busy'}
            {startError.params?.operation === 'speedtest'
              ? $t('speed.joined')
              : $t('speed.busy_ping')}
          {:else}
            {$t('speed.start_failed', { reason: reasonOf(startError) })}
          {/if}
        </span>
      </div>
    {/if}
    {#if cancelError}
      <div class="alert alert-error" role="alert">
        <span class="icon-first-line" aria-hidden="true"><Icon name="warning" size={16} /></span>
        <span>{cancelError}</span>
      </div>
    {/if}
    {#if snapshot.recovery_error}
      <div class="alert alert-warning speed-class-notice" role="status">
        <span class="icon-first-line" aria-hidden="true"><Icon name="warning" size={16} /></span>
        <span class="speed-class-body">{$t('speed.recovery_error')}</span>
      </div>
    {/if}
    {#if minimal && speed}
      <div
        class="alert alert-warning speed-class-notice"
        data-testid="speed-class-notice"
        data-class="minimal"
      >
        <span class="icon-first-line" aria-hidden="true"><Icon name="warning" size={16} /></span>
        <span class="speed-class-body">
          <strong class="speed-class-lead">{$t('speed.class_notice_minimal_title')}</strong>
          {$t('speed.class_notice_minimal', {
            mb: number(speed.bytes / 1048576, 2),
            sec: speed.seconds
          })}
        </span>
      </div>
    {:else if weak && speed}
      <div
        class="alert alert-warning speed-class-notice"
        data-testid="speed-class-notice"
        data-class={snapshot.profile.class}
      >
        <span class="icon-first-line" aria-hidden="true"><Icon name="warning" size={16} /></span>
        <span class="speed-class-body">
          <strong class="speed-class-lead">{$t('speed.class_notice_title')}</strong>
          {$t('speed.class_notice', {
            mb: number(speed.bytes / 1048576, 2),
            sec: speed.seconds
          })}
        </span>
      </div>
    {/if}

    <section class="card speed-launch-card" aria-labelledby="speed-launch-title">
      <h2 id="speed-launch-title" class="speed-card-title">{$t('speed.launch.title')}</h2>

      <div class="speed-source-field">
        <label id="speed-source-label" class="speed-source-label" for="speed-source">
          {$t('speed.source.label')}
        </label>
        <Select
          id="speed-source"
          data-testid="speed-source"
          value={selected}
          {options}
          ariaLabel={$t('speed.source.label')}
          onchange={choose}
        />
      </div>

      {#if scopeRunning || eligibleCount > 0 || scopeNodes.length > 0}
        <div class="speed-launch-controls">
          {#if scopeRunning}
            <Button
              variant="secondary"
              class="tap-zone-44"
              testid="speed-cancel"
              loading={cancelling}
              onclick={cancel}
            >
              {$t('speed.cancel')}
            </Button>
          {:else if eligibleCount > 0}
            <Button
              variant="primary"
              class="tap-zone-44"
              testid="speed-scope-run"
              loading={requesting && pendingKind === 'scope'}
              aria-disabled={launchLocked ? 'true' : undefined}
              title={otherBusy
                ? $t('speed.busy_ping')
                : running
                  ? $t('speed.busy.status')
                  : undefined}
              onclick={measureScope}
            >
              {scopeLabel()}
            </Button>
          {:else if scopeNodes.length > 0}
            <p class="speed-dense-note" data-testid="speed-none-eligible">
              {$t('speed.none_eligible', { reason: $t(speedReasonKey(dominantReason)) })}
            </p>
          {/if}

          {#if eligibleCount > 0 && (snapshot.settings.direct_url || perBytes > 0)}
            <div class="speed-launch-notes">
              {#if snapshot.settings.direct_url}
                <p class="speed-dense-note" data-testid="speed-queue-direct">
                  {$t('speed.queue.direct_quota')}
                </p>
              {/if}
              {#if batchForList && batchForList.expected_bytes > 0 && perBytes > 0}
                <p class="speed-dense-note" data-testid="speed-scope-estimate">
                  {batchForList.expected_bytes > perBytes
                    ? $t('speed.estimate.many', {
                        mb: number(perBytes / 1048576, 2),
                        total: number(batchForList.expected_bytes / 1048576, 2)
                      })
                    : $t('speed.estimate.one', {
                        mb: number(batchForList.expected_bytes / 1048576, 2)
                      })}
                </p>
              {:else if perBytes > 0}
                <p class="speed-dense-note" data-testid="speed-scope-estimate">
                  {plannedTargets > 1
                    ? $t('speed.estimate.many', {
                        mb: number(perBytes / 1048576, 2),
                        total: number((plannedTargets * perBytes) / 1048576, 2)
                      })
                    : $t('speed.estimate.one', { mb: number(perBytes / 1048576, 2) })}
                </p>
              {/if}
            </div>
          {/if}
        </div>
      {/if}

      <div class="speed-status-row">
        <div
          id={statusId}
          class="speed-status"
          role="status"
          aria-live="polite"
          data-testid="speed-status"
          data-state={batch?.state}
          data-scope={batch?.scope}
        >
          {#if running && batch}
            {#if joined}{$t('speed.joined')}
            {/if}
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
        {#if lastAgo}
          <p class="speed-age" data-testid="speed-last">
            {$t('speed.last', { ago: lastAgo })}
          </p>
        {/if}
      </div>

      <div class="speed-settings">
        <div class="speed-settings-head">
          <Button
            variant="ghost"
            size="sm"
            class="tap-zone-44"
            testid="speed-settings-toggle"
            aria-expanded={optionsOpen}
            aria-controls={settingsBodyId}
            onclick={() => {
              optionsOpen = !optionsOpen;
              if (!optionsOpen) {
                addressError = '';
                nodeError = '';
              }
            }}
          >
            <Icon name={optionsOpen ? 'chevron-up' : 'chevron-down'} size={14} />
            <span>{$t('speed.settings.title')}</span>
          </Button>
        </div>
        <div id={settingsBodyId} class="speed-settings-body" hidden={!optionsOpen}>
          {#if optionsOpen}
            <Input
              id={nodeId}
              testid="speed-node-url"
              size="sm"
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
            <div class="speed-settings-actions">
              <Button
                variant="ghost"
                size="sm"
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
              size="sm"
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
      </div>
    </section>

    <SpeedRanking
      {selected}
      {groups}
      {clock}
      {selecting}
      {onSelect}
      {isLocked}
      {focusNode}
      {confirming}
      {requesting}
      {pendingKind}
      {cancelling}
      {directAllowed}
      {directRunning}
      {scopeRunning}
      {otherBusy}
      {saving}
      {addressError}
      {eligibleCount}
      {hintId}
      {statusId}
      {addressId}
      {unverifiedReason}
      onMeasureDirect={() => void launch({ scope: 'direct' }, 'direct')}
      onShowAddress={() => void showAddress()}
      onMeasureNode={(ref) => void launch({ scope: 'node', node: ref }, `node:${ref}`)}
      onCancel={() => void cancel()}
    />
  </div>
{:else if $speedReadError}
  <div data-testid="speed-load-error">
    <EmptyState
      tone="warning"
      title={$t('speed.load_error.title')}
      description={$t('speed.load_error.body')}
      ctaText={$t('speed.load_error.retry')}
      oncta={() => void loadSpeedtest()}
    />
  </div>
{:else}
  <div class="speed-tab" aria-busy="true">
    <Skeleton type="card" height="120px" />
    <Skeleton type="card" height="120px" />
  </div>
{/if}

<style>
  .speed-tab {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-4);
    min-width: 0;
  }
  .speed-tab > .alert {
    margin-bottom: 0;
  }
  .speed-alert-row {
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: var(--spacing-2);
  }
  .speed-alert-text {
    flex: 1 1 auto;
    min-width: 0;
  }
  .speed-alert-lead,
  .speed-class-lead {
    font-weight: 600;
  }
  .speed-class-body {
    color: var(--fg-primary);
    font-size: var(--font-size-base);
    line-height: 1.5;
  }
  .speed-launch-card {
    display: grid;
    gap: var(--spacing-4);
    min-width: 0;
  }
  .speed-card-title {
    margin: 0;
    color: var(--fg-primary);
    font-size: var(--font-size-lg);
    font-weight: 600;
    line-height: 1.2;
  }
  .speed-source-field {
    display: grid;
    gap: var(--spacing-2);
    min-width: 0;
  }
  .speed-source-label {
    margin: 0;
    color: var(--fg-secondary);
    font-size: var(--font-size-xs);
    font-weight: 600;
    line-height: 1.35;
  }
  .speed-launch-controls {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-4);
    min-width: 0;
  }
  .speed-launch-notes {
    display: grid;
    gap: var(--spacing-1);
    min-width: 0;
  }
  .speed-dense-note {
    margin: 0;
    color: var(--fg-secondary);
    font-size: var(--font-size-sm);
    line-height: 1.35;
    overflow-wrap: anywhere;
  }
  .speed-status-row {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--spacing-2);
    min-width: 0;
  }
  .speed-status {
    color: var(--fg-primary);
    font-size: var(--font-size-sm);
    line-height: 1.35;
    min-width: 0;
    overflow-wrap: anywhere;
  }
  .speed-status:empty {
    position: absolute;
  }
  .speed-age {
    margin: 0;
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
    line-height: 1.35;
  }
  .speed-settings {
    display: grid;
    gap: var(--spacing-4);
    padding-top: var(--spacing-4);
    border-top: 1px solid var(--border);
  }
  .speed-settings-head,
  .speed-settings-actions {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-2);
  }
  .speed-settings-body {
    display: grid;
    gap: var(--spacing-4);
  }
  .speed-settings-body[hidden] {
    display: none;
  }

  @media (min-width: 769px) {
    .speed-tab {
      gap: var(--spacing-6);
    }
  }

  @media (max-width: 768px), (pointer: coarse) {
    .speed-tab {
      --input-h: 44px;
      --btn-h: 44px;
    }
  }

  @media (max-width: 768px) {
    .speed-launch-controls :global(button),
    .speed-settings-actions :global(button) {
      flex: 1 1 auto;
    }
  }
</style>
