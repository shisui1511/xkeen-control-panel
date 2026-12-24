<script lang="ts">
  import { tick } from 'svelte';
  import { t, tp } from '../../i18n';
  import Badge from '../Badge.svelte';
  import Button from '../Button.svelte';
  import ChevronDown from '../../lib/components/icons/ChevronDown.svelte';
  import Icon from '../../lib/components/Icon.svelte';
  import HealthBar from './HealthBar.svelte';
  import GroupStateLine from './GroupStateLine.svelte';
  import GroupSchedule from './GroupSchedule.svelte';
  import GroupQuota from './GroupQuota.svelte';
  import GroupNodeFilterChips from './GroupNodeFilterChips.svelte';
  import PanelProxyTile from './PanelProxyTile.svelte';
  import ScheduleWindowModal from './ScheduleWindowModal.svelte';
  import { computeGroupHealthStats } from '../../lib/proxyStats';
  import { trafficLimits } from '../../lib/trafficLimits';
  import {
    splitMembers,
    nowLine,
    noReply,
    isFallbackNode,
    resultView,
    historyView,
    proxyLike,
    sortByPing,
    kernelLabel,
    otherKernel,
    quotaHoldParams,
    quotaHeld,
    type PanelCard,
    type NowLine,
    type ResultView
  } from '../../lib/proxyRuntimeAdapter';
  import type { RuntimeGroup, RuntimeMember } from '../../lib/configProxies';

  // Карточка группы единого слоя панели (PRX2-01, PRX2-04).
  // Пустые расписания и лимиты скрыты за компактными триггерами; при наличии правил
  // отображаются плоскими секциями внутри карточки без вложенных рамок.
  interface Props {
    group: RuntimeGroup;
    panel: PanelCard;
    isCollapsed?: boolean;
    groupFilter?: string;
    renderLimit?: number;
    cardEl?: HTMLElement | null;
    onToggleCollapse?: (groupId: string) => void;
    onSetGroupFilter?: (groupId: string, filter: string) => void;
    onIncreaseRenderLimit?: (groupId: string, total: number) => void;
  }

  let {
    group,
    panel,
    isCollapsed = false,
    groupFilter = 'all',
    renderLimit = 60,
    cardEl = $bindable(),
    onToggleCollapse,
    onSetGroupFilter,
    onIncreaseRenderLimit
  }: Props = $props();

  const MODE_KEYS: Record<RuntimeGroup['mode'], string> = {
    manual: 'proxies.rt.mode.manual',
    auto: 'proxies.rt.mode.auto',
    fallback: 'proxies.rt.mode.fallback',
    source: 'proxies.rt.mode.source'
  };

  let hiddenOpen = $state(false);
  let creatingSchedule = $state(false);
  let scheduleTriggerEl: HTMLElement | null = null;

  const pSplit = $derived(splitMembers(group, panel.kernel));
  const pIndex = $derived(new Map(group.members.map((m, i) => [m.member, i])));
  const pEmpty = $derived(pSplit.visible.length === 0);
  const pNoReply = $derived(!pEmpty && noReply(group, panel.results, panel.kernel));
  const pNow: NowLine = $derived(nowLine(group, panel.now, pNoReply));
  const pAutoLike = $derived(group.mode === 'auto' || group.mode === 'fallback');

  const pFallbackName = $derived.by(() => {
    if (group.mode !== 'fallback' || !group.fallback) return '';
    const m = group.members.find((x) => isFallbackNode(group, x));
    return m?.name || group.fallback || '';
  });

  // Progressive Disclosure (PRX2-04)
  const hasScheduleWindows = $derived(group.mode === 'manual' && (group.schedule?.length ?? 0) > 0);
  const applicableLimits = $derived(
    ($trafficLimits?.limits ?? []).filter(
      (l) => l.target_type === 'all' || (l.target_type === 'group' && l.target_id === group.id)
    )
  );
  const hasQuotaRows = $derived(group.mode !== 'source' && applicableLimits.length > 0);
  const showScheduleTrigger = $derived(group.mode === 'manual' && !hasScheduleWindows);
  const showQuotaTrigger = $derived(
    group.mode !== 'source' && $trafficLimits !== null && !hasQuotaRows
  );
  const hasTriggers = $derived(showScheduleTrigger || showQuotaTrigger);

  /** Замер узла: пинг панели, для авто и резерва без него — история ядра Mihomo (D-05). */
  function pResult(m: RuntimeMember): ResultView {
    const v = resultView(panel.results, m.ref, panel.kernel);
    if (v.state !== 'none' || group.mode === 'manual' || !m.ref) return v;
    const delay = Object.prototype.hasOwnProperty.call(panel.history, m.ref)
      ? panel.history[m.ref]
      : undefined;
    return historyView(delay);
  }

  const pOrdered = $derived.by(() => {
    const list = panel.sorted
      ? sortByPing(pSplit.visible, panel.results, panel.kernel)
      : pSplit.visible;
    if (groupFilter !== 'working' && groupFilter !== 'timeouts') return list;
    return list.filter((m) => {
      const v = pResult(m);
      if (m.kind !== 'node' || v.otherKernel !== undefined) return false;
      return groupFilter === 'working'
        ? v.state === 'ok'
        : v.state === 'timeout' || v.state === 'error';
    });
  });

  const pRendered = $derived(pOrdered.slice(0, renderLimit));

  const pHealth = $derived.by(() => {
    const snaps = new Map<string, ReturnType<typeof proxyLike>>();
    for (const m of pSplit.visible) {
      if (m.kind === 'node') snaps.set(m.member, proxyLike(m.name, pResult(m)));
    }
    return computeGroupHealthStats([...snaps.keys()], (name) => {
      const s = snaps.get(name);
      return s && s.delay !== undefined ? s : undefined;
    });
  });

  const pStoppedHint = $derived(
    panel.view.state === 'stopped' &&
      pSplit.visible.some((m) => m.kind === 'node') &&
      pSplit.visible.some((m) => m.kind === 'node' && pResult(m).state === 'none')
  );

  const canSelect = $derived(group.mode === 'manual' && group.selectable);
  const isQuotaHeld = $derived(quotaHeld(group.hold));
  const isBlocked = $derived(
    !canSelect || group.unconfirmed || panel.selecting !== '' || panel.locked || isQuotaHeld
  );

  const blockTitle = $derived.by((): string | undefined => {
    if (pAutoLike) return $t('proxies.rt.auto_hint');
    if (group.unconfirmed) return $t('proxies.rt.unconfirmed_title');
    if (panel.selecting !== '' || panel.locked) return $t('proxies.rt.locked_title');
    if (group.hold && isQuotaHeld) {
      return $t('proxies.rt.quota.tile_title', quotaHoldParams(group.hold, panel.view.clock));
    }
    if (group.mode === 'source') return $t('proxies.rt.source_title');
    if (!canSelect) return $t('proxies.rt.select_unavailable_title');
    return undefined;
  });

  function isPending(m: RuntimeMember, v: ResultView): boolean {
    if (!panel.pinging || m.kind !== 'node') return false;
    const since = panel.pingSince ? Date.parse(panel.pingSince) : NaN;
    if (Number.isNaN(since)) return v.state === 'none';
    return v.at === undefined || v.at < since || v.otherKernel !== undefined;
  }

  function isCurrent(m: RuntimeMember): boolean {
    if (group.unconfirmed) return false;
    if (group.mode === 'manual') return group.current === m.member;
    return !!panel.now?.ref && m.ref === panel.now.ref;
  }

  function handleSelect(m: RuntimeMember) {
    if (canSelect && isQuotaHeld) {
      panel.onSelect(m.member);
      return;
    }
    if (isBlocked || isCurrent(m)) return;
    panel.onSelect(m.member);
  }

  function handleHeadClick(e: MouseEvent) {
    const target = e.target as HTMLElement;
    if (target.closest('[data-stop-head-click]')) return;
    onToggleCollapse?.(group.id);
  }

  function aroundName(text: (name: string) => string): [string, string] {
    const mark = '\u0000';
    const parts = text(mark).split(mark);
    return [parts[0] ?? '', parts.slice(1).join('')];
  }

  function openFirstScheduleModal(e: MouseEvent) {
    scheduleTriggerEl = e.currentTarget as HTMLElement;
    creatingSchedule = true;
  }

  async function closeFirstScheduleModal() {
    creatingSchedule = false;
    await tick();
    if (scheduleTriggerEl?.isConnected) {
      scheduleTriggerEl.focus();
    } else {
      document
        .querySelector<HTMLElement>(
          `[data-testid="proxy-group-schedule-add-${CSS.escape(group.id)}"]`
        )
        ?.focus();
    }
    scheduleTriggerEl = null;
  }
</script>

{#snippet ruleTriggers()}
  <div class="pc-triggers">
    {#if showScheduleTrigger}
      <Button
        variant="ghost"
        size="sm"
        class="pc-trigger-btn"
        title={$t('proxies.rt.sched.add')}
        testid="proxy-group-schedule-add-{group.id}"
        onclick={openFirstScheduleModal}
      >
        <Icon name="add" size={14} />
        {$t('proxies.rt.sched.trigger_add')}
      </Button>
    {/if}
    {#if showQuotaTrigger}
      <a
        class="pc-trigger-link"
        title={$t('proxies.rt.quota.set')}
        href="#/traffic?tab=limits&new=1&group={encodeURIComponent(group.id)}"
        data-testid="proxy-group-quota-set-{group.id}"
      >
        <Icon name="add" size={14} />
        {$t('proxies.rt.quota.trigger_add')}
      </a>
    {/if}
  </div>
{/snippet}

<div
  class={['group-card pc-card', { expanded: !isCollapsed }]}
  data-group={group.id}
  data-testid="proxy-group-{group.id}"
  bind:this={cardEl}
>
  <!-- Шапка кликается мышью для удобства; с клавиатуры и читалкой группу сворачивает
       кнопка с именем (aria-expanded), а действия шапки — её соседи, не вложены в неё -->
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
  <div class="gc-head collapsible" onclick={handleHeadClick}>
    <div class="gc-head-row1 pc-head-row1">
      <button
        type="button"
        class="pc-toggle"
        aria-expanded={!isCollapsed}
        data-stop-head-click
        onclick={(e) => {
          e.stopPropagation();
          onToggleCollapse?.(group.id);
        }}
      >
        <span class="pc-name">{group.name}</span>
      </button>
      <Badge tone="neutral">{$t(MODE_KEYS[group.mode])}</Badge>

      <div class="gc-head-actions pc-head-actions">
        {#if !pEmpty}
          <Button
            variant="secondary"
            size="sm"
            class="tap-zone-44"
            data-testid="proxy-group-ping-{group.id}"
            data-stop-head-click
            ariaLabel={$t('proxies.rt.ping.group_aria', { name: group.name })}
            aria-disabled={panel.pingBlockedTitle ? 'true' : undefined}
            title={panel.pingBlockedTitle}
            onclick={(e: MouseEvent) => {
              e.stopPropagation();
              if (!panel.pingBlockedTitle) panel.onPing();
            }}
          >
            {$t('proxies.rt.ping.group')}
          </Button>
        {/if}
        <button
          type="button"
          class="gc-chevron-btn"
          data-stop-head-click
          tabindex="-1"
          aria-hidden="true"
          onclick={(e) => {
            e.stopPropagation();
            onToggleCollapse?.(group.id);
          }}
        >
          <span class={['chevron-wrap', { rotated: !isCollapsed }]} aria-hidden="true">
            <ChevronDown size={14} color={isCollapsed ? 'var(--fg-dim)' : 'var(--accent)'} />
          </span>
        </button>
      </div>
    </div>

    {#if pNow.kind !== 'none'}
      <div class="pc-now" data-testid="proxy-group-now-{group.id}">
        {#if pNow.kind === 'chain'}
          {@const [before, after] = aroundName((name) => $t('proxies.rt.now', { name }))}
          {@const links = pNow.links}
          {@const full = links.map((l) => l.name).join(' › ')}
          {@const shown = links.length > 2 ? [links[0], links[links.length - 1]] : links}
          <span class="pc-now-text" title={full}>
            {before}{#each shown as link, i (i)}
              {#if i > 0}
                <span class="gc-arrow" aria-hidden="true">›</span>
                {#if links.length > 2}
                  <span class="gc-chain-ellipsis" title={full}>…</span>
                  <span class="gc-arrow" aria-hidden="true">›</span>
                {/if}
              {/if}
              {#if link.kind === 'group' && link.id}
                {@const linkId = link.id}
                <button
                  type="button"
                  class="pc-now-link"
                  data-stop-head-click
                  aria-label={$t('proxies.rt.now_chain_aria', { name: link.name })}
                  onclick={(e) => {
                    e.stopPropagation();
                    panel.onFocusGroup(linkId);
                  }}
                >
                  {link.name}
                </button>
              {:else}
                <span class="pc-now-node">{link.name}</span>
              {/if}
            {/each}{after}
          </span>
        {:else if pNow.kind === 'reject'}
          <span class="pc-now-text">{$t('proxies.rt.now_reject')}</span>
        {:else if pNow.kind === 'direct'}
          <span class="pc-now-text">{$t('proxies.rt.now_direct')}</span>
        {:else if pNow.kind === 'fastest'}
          <span class="pc-now-text">{$t('proxies.rt.now_fastest')}</span>
        {:else}
          <span class="pc-now-text">{$t('proxies.rt.now_unknown')}</span>
        {/if}
        {#if pFallbackName}
          <span class="pc-now-fallback">
            {$t('proxies.rt.fallback_node', { name: pFallbackName })}
          </span>
        {/if}
      </div>
    {/if}
    <!-- UI-SPEC 1.1: состояние удержания группы арбитром, видно и в свёрнутом виде -->
    <GroupStateLine {group} clock={panel.view.clock} />
  </div>

  {#if group.unconfirmed}
    <!-- D-16: фактический выбор неизвестен — ошибка и повтор -->
    <div
      class="alert alert-error pc-alert"
      role="alert"
      data-testid="proxy-group-unconfirmed-{group.id}"
    >
      <span class="pc-alert-text">{$t('proxies.rt.unconfirmed')}</span>
      <Button
        variant="secondary"
        size="sm"
        class="tap-zone-44"
        data-testid="proxy-group-retry-{group.id}"
        loading={panel.confirming}
        aria-disabled={panel.locked ? 'true' : undefined}
        title={panel.locked ? $t('proxies.rt.locked_title') : undefined}
        onclick={() => {
          if (!panel.locked) panel.onRetry();
        }}
      >
        {$t('proxies.rt.retry')}
      </Button>
    </div>
  {/if}

  {#if isCollapsed}
    {#if !pEmpty}
      <HealthBar stats={pHealth} />
    {/if}
  {:else}
    <div class="gc-body">
      <div class="gc-body-inner">
        {#if hasScheduleWindows}
          <GroupSchedule {group} clock={panel.view.clock} />
        {/if}
        {#if hasQuotaRows}
          <GroupQuota {group} limits={$trafficLimits} clock={panel.view.clock} />
        {/if}

        {#if pEmpty}
          {#if hasTriggers}
            <div class="pc-empty-triggers">
              {@render ruleTriggers()}
            </div>
          {/if}
          <!-- D-23: совместимых участников нет — вместо сетки сообщение и ссылка на группу -->
          <div class="pc-state" data-testid="proxy-group-empty-{group.id}">
            <span class="pc-state-text">
              {$t('proxies.rt.no_nodes', { kernel: kernelLabel(panel.kernel) || 'Xray / Mihomo' })}
            </span>
            <a class="pc-link" href="#/config/groups?group={encodeURIComponent(group.id)}">
              {$t('proxies.rt.open_in_config')}
            </a>
          </div>
        {:else}
          <GroupNodeFilterChips
            mode="panel"
            activeFilter={groupFilter}
            totalCount={pSplit.visible.length}
            sorted={panel.sorted}
            sortTestid="proxy-group-sort-{group.id}"
            onFilterChange={(f) => onSetGroupFilter?.(group.id, f)}
            onToggleSort={panel.onToggleSort}
            trailing={hasTriggers ? ruleTriggers : undefined}
          />

          {#if pNoReply}
            <!-- D-24: узлы есть, но ни один не ответил — выбор остаётся доступен -->
            <div class="pc-state pc-noreply" data-testid="proxy-group-noreply-{group.id}">
              <span class="pc-state-text">
                <Icon name="info" size={14} />
                {$t('proxies.rt.no_reply')}
              </span>
              <Button
                variant="secondary"
                size="sm"
                class="tap-zone-44"
                aria-disabled={panel.pingBlockedTitle ? 'true' : undefined}
                title={panel.pingBlockedTitle}
                onclick={() => {
                  if (!panel.pingBlockedTitle) panel.onPing();
                }}
              >
                {$t('proxies.rt.ping_again')}
              </Button>
            </div>
          {/if}

          <div class="proxy-grid pc-grid">
            {#each pRendered as m (m.member)}
              {@const idx = pIndex.get(m.member) ?? 0}
              {@const v = pResult(m)}
              <PanelProxyTile
                member={m}
                groupId={group.id}
                groupMode={group.mode}
                index={idx}
                isCurrent={isCurrent(m)}
                isBusy={panel.selecting === m.member}
                {isBlocked}
                {isQuotaHeld}
                isFallback={isFallbackNode(group, m)}
                isPending={isPending(m, v)}
                {blockTitle}
                result={v}
                onSelect={() => handleSelect(m)}
                onDiagnostics={() => panel.onDiagnostics(m)}
                onHistory={(e) => panel.onHistory(e, m.ref ?? '')}
              />
            {/each}
          </div>

          {#if pAutoLike}
            <p class="pc-hint">{$t('proxies.rt.auto_hint')}</p>
          {/if}
          {#if pStoppedHint}
            <p class="pc-hint" data-testid="proxy-group-stopped-hint-{group.id}">
              {$t('proxies.rt.node.stopped_hint')}
            </p>
          {/if}

          {#if pOrdered.length > renderLimit}
            {@const remaining = pOrdered.length - renderLimit}
            <div class="proxy-grid-footer">
              <button
                type="button"
                class="proxy-grid-more"
                onclick={() => onIncreaseRenderLimit?.(group.id, pOrdered.length)}
              >
                {$t('proxies.show_more_nodes')}
                {remaining}
                {$tp('proxies.nodes', remaining)}
              </button>
              <span class="rendered-nodes-hint">
                {$t('proxies.rendered_nodes_hint', {
                  shown: renderLimit,
                  total: pOrdered.length
                })}
              </span>
            </div>
          {/if}
        {/if}

        {#if pSplit.hidden.length > 0}
          <div class="pc-hidden">
            <button
              type="button"
              class="pc-hidden-toggle"
              aria-expanded={hiddenOpen}
              data-testid="proxy-group-hidden-{group.id}"
              onclick={() => (hiddenOpen = !hiddenOpen)}
            >
              <Icon name={hiddenOpen ? 'chevron-down' : 'chevron-right'} size={12} />
              {$tp('proxies.rt.hidden', pSplit.hidden.length, {
                kernel: kernelLabel(otherKernel(panel.kernel))
              })}
            </button>
            {#if hiddenOpen}
              <p class="pc-hidden-hint">{$t('proxies.rt.hidden_hint')}</p>
              <ul class="pc-hidden-list">
                {#each pSplit.hidden as m (m.member)}
                  <li>{m.name}</li>
                {/each}
              </ul>
            {/if}
          </div>
        {/if}
      </div>
    </div>
  {/if}
</div>

{#if creatingSchedule}
  <ScheduleWindowModal
    {group}
    window={null}
    onclose={closeFirstScheduleModal}
    onsaved={closeFirstScheduleModal}
  />
{/if}

<style>
  .group-card {
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    overflow: hidden;
    box-shadow: var(--shadow-sm);
    transition: box-shadow var(--transition-normal);
  }

  .group-card.expanded {
    grid-column: 1 / -1;
  }

  @media (hover: hover) {
    .group-card:hover {
      box-shadow: var(--shadow-md);
    }

    .gc-head.collapsible:hover {
      background: var(--hover);
    }

    .pc-now-link:hover,
    .pc-link:hover {
      text-decoration: underline;
    }

    .pc-trigger-link:hover {
      background: var(--hover);
      color: var(--fg-primary);
    }

    .proxy-grid-more:hover {
      background: var(--bg-elevated);
      border-color: var(--accent);
    }

    .pc-hidden-toggle:hover {
      color: var(--fg-secondary);
    }
  }

  .gc-head {
    background: linear-gradient(135deg, var(--bg-group-head-from), var(--bg-group-head-to));
    padding: var(--spacing-3-5) var(--spacing-4);
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    border-bottom: 1px solid var(--border-strong);
    position: relative;
    overflow: hidden;
    width: 100%;
    text-align: left;
  }

  .gc-head::before {
    content: '';
    position: absolute;
    inset: 0;
    background: radial-gradient(
      ellipse at top left,
      color-mix(in srgb, var(--accent) 5%, transparent),
      transparent 60%
    );
    pointer-events: none;
  }

  .gc-head.collapsible {
    cursor: pointer;
    user-select: none;
  }

  .gc-head-row1 {
    display: flex;
    align-items: center;
    width: 100%;
    gap: var(--spacing-2);
  }

  .pc-head-row1 {
    flex-wrap: wrap;
  }

  .pc-toggle {
    flex: 1 1 auto;
    min-width: 0;
    padding: 0;
    background: none;
    border: 0;
    font: inherit;
    text-align: left;
    cursor: pointer;
  }

  .pc-toggle:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
    border-radius: var(--radius-sm);
  }

  .pc-name {
    display: block;
    min-width: 0;
    color: var(--fg-primary);
    font-size: var(--font-size-lg);
    font-weight: 600;
    line-height: 1.2;
    overflow-wrap: anywhere;
  }

  .gc-head-actions {
    margin-left: auto;
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
  }

  .pc-head-actions {
    flex-wrap: wrap;
    justify-content: flex-end;
  }

  .gc-chevron-btn {
    background: none;
    border: none;
    padding: var(--spacing-0-5);
    cursor: pointer;
    border-radius: var(--radius-sm);
    display: inline-flex;
    align-items: center;
    justify-content: center;
  }

  .chevron-wrap {
    display: inline-flex;
    align-items: center;
    transition: transform var(--transition-move);
  }

  .chevron-wrap.rotated {
    transform: rotate(180deg);
  }

  .pc-now {
    font-size: var(--font-size-sm);
    line-height: 1.5;
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  .gc-arrow {
    color: var(--fg-dim);
    margin: 0 var(--spacing-0-5);
  }

  .gc-chain-ellipsis {
    color: var(--fg-dim);
  }

  .pc-now-link {
    background: none;
    border: 0;
    padding: 0;
    font: inherit;
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    color: var(--accent);
    cursor: pointer;
    text-align: left;
    overflow-wrap: anywhere;
  }

  .pc-now-link:focus-visible {
    text-decoration: underline;
    outline: 2px solid var(--accent);
    outline-offset: 1px;
    border-radius: var(--radius-sm);
  }

  .pc-now-node {
    color: var(--fg-primary);
  }

  .pc-now-fallback {
    display: block;
    color: var(--fg-secondary);
  }

  .pc-alert {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2);
    margin: var(--spacing-2) var(--spacing-4) 0;
  }

  .pc-alert-text {
    flex: 1 1 auto;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .pc-triggers {
    display: inline-flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
  }

  .pc-empty-triggers {
    padding: var(--spacing-2) var(--spacing-4);
    border-bottom: 1px solid var(--border);
  }

  .pc-trigger-link {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: var(--spacing-1-5);
    min-height: var(--btn-h);
    padding: 0 var(--spacing-3);
    border-radius: var(--radius-md);
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-secondary);
    text-decoration: none;
    transition:
      background var(--transition-fast),
      color var(--transition-fast);
  }

  .pc-trigger-link:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }

  .pc-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 180px), 1fr));
    gap: var(--spacing-2);
    padding: var(--spacing-4);
    content-visibility: auto;
    contain-intrinsic-size: 80px;
  }

  .pc-state {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
    padding: var(--spacing-2) var(--spacing-4);
    font-size: var(--font-size-sm);
    color: var(--fg-secondary);
  }

  .pc-state-text {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1);
    flex: 1 1 auto;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .pc-noreply {
    border-bottom: 1px solid var(--border);
  }

  .pc-link {
    color: var(--accent);
    text-decoration: none;
  }

  .pc-link:focus-visible {
    text-decoration: underline;
    outline: 2px solid var(--accent);
    outline-offset: 1px;
    border-radius: var(--radius-sm);
  }

  .pc-hint {
    margin: 0;
    padding: 0 var(--spacing-4) var(--spacing-2);
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-dim);
  }

  .proxy-grid-footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2);
    padding: var(--spacing-2) var(--spacing-4) var(--spacing-3);
    border-top: 1px solid var(--border);
  }

  .proxy-grid-more {
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    color: var(--accent);
    padding: var(--spacing-1-5) var(--spacing-3);
    font: inherit;
    font-size: var(--font-size-xs);
    font-variant-numeric: tabular-nums;
    cursor: pointer;
    transition:
      background var(--transition-fast),
      border-color var(--transition-fast);
  }

  .proxy-grid-more:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }

  .rendered-nodes-hint {
    font-size: var(--font-size-xs);
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
  }

  .pc-hidden {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
    padding: var(--spacing-2) var(--spacing-4);
    border-top: 1px solid var(--border);
  }

  .pc-hidden-toggle {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1);
    align-self: flex-start;
    background: none;
    border: 0;
    padding: var(--spacing-1) 0;
    font: inherit;
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-dim);
    cursor: pointer;
    text-align: left;
  }

  .pc-hidden-toggle:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
    border-radius: var(--radius-sm);
  }

  .pc-hidden-hint {
    margin: 0;
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
  }

  .pc-hidden-list {
    margin: 0;
    padding: 0;
    list-style: none;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
    max-height: 40dvh;
    overflow-y: auto;
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    overflow-wrap: anywhere;
  }

  @media (max-width: 480px) {
    .pc-grid {
      grid-template-columns: 1fr;
    }

    .pc-state {
      display: grid;
    }
  }

  @media (max-width: 768px) {
    .group-card {
      box-shadow: none;
    }
  }

  @media (max-width: 768px), (pointer: coarse) {
    .pc-toggle {
      min-height: 44px;
      display: inline-flex;
      align-items: center;
    }

    .gc-chevron-btn {
      min-width: 44px;
      min-height: 44px;
    }

    .pc-now-link,
    .pc-link {
      min-height: 44px;
      min-width: 44px;
      display: inline-flex;
      align-items: center;
    }

    .pc-trigger-link,
    .pc-triggers :global(.pc-trigger-btn) {
      min-height: 44px;
      min-width: 44px;
    }

    .proxy-grid-more,
    .pc-hidden-toggle {
      min-height: 44px;
    }
  }
</style>
