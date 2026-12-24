<script lang="ts">
  import { t, tp } from '../../i18n';
  import Badge from '../Badge.svelte';
  import Button from '../Button.svelte';
  import Pin from '../../lib/components/icons/Pin.svelte';
  import ChevronDown from '../../lib/components/icons/ChevronDown.svelte';
  import Icon, { type IconName } from '../../lib/components/Icon.svelte';
  import HealthBar from './HealthBar.svelte';
  import GroupNodeFilterChips from './GroupNodeFilterChips.svelte';
  import { getMissingCountryFlag } from '../../lib/countryFlags';
  import { isSystemProxy, type GroupRole } from '../../lib/proxyClassification';
  import { computeGroupHealthStats, type NodeSnapshot } from '../../lib/proxyStats';
  import type { ProxiesViewMode } from '../../lib/proxyViewPrefs';
  import type { BatchProgressState } from '../../lib/batchLatencyTester';
  import type { ClashProxy, ClashProxyGroup } from '../../lib/clashProxiesStore.svelte';

  // Карточка группы Clash API для пользовательского профиля Mihomo (Proxies.svelte, PRX2-01).
  // Грузится лениво через loadChunk, чтобы не попадать в чанк ProxiesRuntime.svelte.
  interface ChainItem {
    name: string;
    isGroup: boolean;
  }

  interface Props {
    group: ClashProxyGroup;
    role: GroupRole;
    groups?: ClashProxyGroup[];
    proxies?: Record<string, ClashProxy>;
    isCollapsed?: boolean;
    viewMode?: ProxiesViewMode;
    searchQuery?: string;
    isPinned?: boolean;
    isAutoCore?: boolean;
    testingGroup?: boolean;
    testingProxy?: string;
    batchProgress?: BatchProgressState | null;
    groupFilter?: string;
    renderLimit?: number;
    quickSelectGroupName?: string | null;
    cardEl?: HTMLElement | null;
    onToggleCollapse?: (groupName: string) => void;
    onTogglePin?: (groupName: string) => void;
    onSelectProxy?: (groupName: string, proxyName: string) => void;
    onTestGroupLatency?: (group: ClashProxyGroup) => void;
    onTestProxyLatency?: (proxyName: string) => void;
    onOpenQuickSelect?: (anchorEl: HTMLElement, groupName: string) => void;
    onFocusGroupCard?: (groupName: string) => void;
    onSetGroupFilter?: (groupName: string, filter: string) => void;
    onIncreaseRenderLimit?: (groupName: string, total: number) => void;
    onBadgeMouseEnter?: (e: MouseEvent, name: string) => void;
    onBadgeMouseLeave?: () => void;
    onBadgeClick?: (e: MouseEvent | KeyboardEvent, name: string) => void;
    resolveNodeSnapshot?: (name: string) => NodeSnapshot | undefined;
    getLatencyClass?: (name: string) => string;
    getLatencyText?: (name: string) => string;
    getLatencyTitle?: (name: string) => string;
    getFilteredNodes?: (group: ClashProxyGroup, query: string) => string[];
    getFilteredGroupNodes?: (groupName: string, nodes: string[]) => string[];
  }

  let {
    group,
    role,
    groups = [],
    proxies = {},
    isCollapsed = false,
    viewMode = 'grid',
    searchQuery = '',
    isPinned = false,
    isAutoCore = false,
    testingGroup = false,
    testingProxy = '',
    batchProgress = null,
    groupFilter = 'all',
    renderLimit = 60,
    quickSelectGroupName = null,
    cardEl = $bindable(),
    onToggleCollapse,
    onTogglePin,
    onSelectProxy,
    onTestGroupLatency,
    onTestProxyLatency,
    onOpenQuickSelect,
    onFocusGroupCard,
    onSetGroupFilter,
    onIncreaseRenderLimit,
    onBadgeMouseEnter,
    onBadgeMouseLeave,
    onBadgeClick,
    resolveNodeSnapshot = () => undefined,
    getLatencyClass = () => '',
    getLatencyText = () => '',
    getLatencyTitle = () => '',
    getFilteredNodes = (g) => g?.all || [],
    getFilteredGroupNodes = (_, n) => n
  }: Props = $props();

  const PROTO_LABELS: Record<string, string> = {
    shadowsocks: 'SS',
    shadowsocksr: 'SSR',
    vmess: 'VMess',
    vless: 'VLess',
    trojan: 'Trojan',
    hysteria: 'Hysteria',
    hysteria2: 'Hysteria 2',
    tuic: 'TUIC',
    anytls: 'AnyTLS',
    socks5: 'Socks5',
    http: 'HTTP',
    wireguard: 'WG',
    amneziawg: 'AWG',
    awg: 'AWG'
  };

  const GROUP_TYPE_KEYS: Record<string, string> = {
    selector: 'proxies.group_type_selector',
    urltest: 'proxies.group_type_urltest',
    fallback: 'proxies.group_type_fallback',
    loadbalance: 'proxies.group_type_loadbalance',
    relay: 'proxies.group_type_relay'
  };

  const GROUP_TYPE_ICONS: Record<string, IconName> = {
    selector: 'check',
    urltest: 'refresh',
    fallback: 'refresh',
    loadbalance: 'connections',
    relay: 'activity'
  };

  function ownLookup<T>(table: Record<string, T>, key: string): T | undefined {
    return Object.prototype.hasOwnProperty.call(table, key) ? table[key] : undefined;
  }

  function getProxyTypeLabel(proxy: ClashProxy | undefined): string {
    if (!proxy) return '';
    const raw = proxy.type || '';
    return ownLookup(PROTO_LABELS, raw.toLowerCase()) ?? raw;
  }

  function getGroupTypeLabel(type: string): string {
    const key = ownLookup(GROUP_TYPE_KEYS, (type || '').toLowerCase());
    return key ? $t(key) : type;
  }

  function getGroupTypeIcon(type: string): IconName | null {
    return ownLookup(GROUP_TYPE_ICONS, (type || '').toLowerCase()) ?? null;
  }

  function getSelectionChain(groupName: string): ChainItem[] {
    const chain: ChainItem[] = [];
    let current = groupName;
    const visited: string[] = [];
    while (current && !visited.includes(current)) {
      visited.push(current);
      const grp = groups.find((g) => g.name === current);
      if (!grp?.now) break;
      const selected = grp.now;
      chain.push({ name: selected, isGroup: groups.some((g) => g.name === selected) });
      current = selected;
    }
    return chain;
  }

  function getGroupProviderName(grp: ClashProxyGroup): string | null {
    if (!Array.isArray(grp.all) || grp.all.length === 0) return null;
    const counts: Record<string, number> = Object.create(null);
    let topProv: string | null = null;
    let topCount = 0;
    for (const nodeName of grp.all) {
      const proxy = Object.prototype.hasOwnProperty.call(proxies, nodeName)
        ? proxies[nodeName]
        : undefined;
      const prov = proxy?.provider?.trim();
      if (!prov) continue;
      const next = (counts[prov] ?? 0) + 1;
      counts[prov] = next;
      if (next > topCount) {
        topCount = next;
        topProv = prov;
      }
    }
    return topProv;
  }

  const nodes = $derived(getFilteredNodes(group, searchQuery));
  const isMini = $derived(role === 'system');
  const nowUpper = $derived((group.now || '').toUpperCase());
  const typeIcon = $derived(getGroupTypeIcon(group.type));
  const typeLabel = $derived(getGroupTypeLabel(group.type));
  const providerName = $derived(getGroupProviderName(group));

  const displayChain = $derived.by(() => {
    const fullChain = getSelectionChain(group.name);
    const fullText = fullChain.map((item) => item.name).join(' › ');
    if (fullChain.length <= 2) {
      return { items: fullChain, truncated: false, fullText };
    }
    return {
      items: [fullChain[0], fullChain[fullChain.length - 1]],
      truncated: true,
      fullText
    };
  });

  const filteredNodesList = $derived(getFilteredGroupNodes(group.name, nodes));
  const renderedNodes = $derived(filteredNodesList.slice(0, renderLimit));

  function handleHeadClick(e: MouseEvent) {
    const target = e.target as HTMLElement;
    if (target.closest('[data-stop-head-click]')) return;
    onToggleCollapse?.(group.name);
  }
</script>

{#snippet clashTestButton()}
  <Button
    variant="ghost"
    size="sm"
    class="cgc-group-test"
    onclick={() => onTestGroupLatency?.(group)}
    disabled={testingGroup}
    title={$t('proxies.test_group')}
  >
    <Icon name="play" size={12} />
    {$t('proxies.test_group')}
  </Button>
{/snippet}

<div
  class={[
    'group-card',
    {
      expanded: !isCollapsed,
      'gc-mini': isMini,
      'out-direct': isMini && nowUpper === 'DIRECT',
      'out-reject': isMini && (nowUpper === 'REJECT' || nowUpper === 'REJECT-DROP'),
      'out-pass': isMini && nowUpper === 'PASS'
    }
  ]}
  data-group={group.name}
  data-role={role}
  bind:this={cardEl}
>
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
  <div class={['gc-head', { collapsible: !isMini }]} onclick={isMini ? undefined : handleHeadClick}>
    <div class="gc-head-row1">
      {#if group.icon}
        <span class="group-icon-wrap" aria-hidden="true">
          <img
            src={group.icon}
            alt=""
            loading="lazy"
            referrerpolicy="no-referrer"
            class="brand-icon"
            onerror={(e) => {
              const target = e.currentTarget as HTMLElement;
              if (target) target.style.display = 'none';
            }}
          />
        </span>
      {/if}
      {#if isMini}
        <span class="name">{group.name}</span>
      {:else}
        <button
          type="button"
          class="pc-toggle"
          aria-expanded={!isCollapsed}
          data-stop-head-click
          onclick={(e) => {
            e.stopPropagation();
            onToggleCollapse?.(group.name);
          }}
        >
          <span class="name">{group.name}</span>
        </button>
      {/if}

      <Badge variant="tag" tone="neutral" class="cgc-type" title={typeLabel}>
        {#if typeIcon}
          <span class="cgc-type-icon" aria-hidden="true">
            <Icon name={typeIcon} size={11} />
          </span>
        {/if}
        <span class="cgc-type-label">{typeLabel}</span>
      </Badge>

      <div class="gc-head-actions">
        {#if role === 'core' || role === 'service'}
          {@const pinLabel = isAutoCore
            ? $t('proxies.pin_auto_core')
            : isPinned
              ? $t('proxies.unpin_from_core')
              : $t('proxies.pin_to_core')}
          <button
            type="button"
            class="gc-pin-btn"
            data-stop-head-click
            aria-pressed={isPinned}
            title={pinLabel}
            aria-label={pinLabel}
            disabled={isAutoCore}
            onclick={(e) => {
              e.stopPropagation();
              onTogglePin?.(group.name);
            }}
          >
            <Pin size={13} />
          </button>
        {/if}

        {#if isMini}
          <span class="gc-static-out" title={$t('proxies.static_output')}>{group.now}</span>
        {:else if group.now}
          {@const latencyClass = getLatencyClass(group.now)}
          {@const latencyText = getLatencyText(group.now)}
          <button
            type="button"
            class="gc-lat-box {latencyClass}"
            data-stop-head-click
            title={getLatencyTitle(group.now)}
            onmouseenter={(e) => onBadgeMouseEnter?.(e, group.now)}
            onmouseleave={() => onBadgeMouseLeave?.()}
            onclick={(e) => {
              e.stopPropagation();
              onBadgeClick?.(e, group.now);
            }}
          >
            {latencyText}
          </button>
          <button
            type="button"
            class="gc-ping-btn"
            data-stop-head-click
            title={$t('proxies.test_group')}
            aria-label={$t('proxies.test_group')}
            aria-busy={testingGroup}
            disabled={testingGroup}
            onclick={(e) => {
              e.stopPropagation();
              onTestGroupLatency?.(group);
            }}
          >
            {#if testingGroup}
              <span class="spinner gc-inline-spinner"></span>
            {:else}
              <Icon name="activity" size={12} />
            {/if}
          </button>
        {/if}

        {#if viewMode === 'list' && !isMini}
          <HealthBar compact={true} stats={computeGroupHealthStats(nodes, resolveNodeSnapshot)} />
        {/if}

        {#if !isMini}
          <button
            type="button"
            class="gc-chevron-btn"
            data-stop-head-click
            aria-expanded={!isCollapsed}
            aria-label={$t('proxies.toggle_group_nodes')}
            onclick={(e) => {
              e.stopPropagation();
              onToggleCollapse?.(group.name);
            }}
          >
            <span class={['chevron-wrap', { rotated: !isCollapsed }]} aria-hidden="true">
              <ChevronDown size={14} color={isCollapsed ? 'var(--fg-dim)' : 'var(--accent)'} />
            </span>
          </button>
        {/if}
      </div>
    </div>

    {#if !isMini}
      <div class="gc-head-row2" title={displayChain.fullText || undefined}>
        <span class="gc-count-text">
          {group.all.length}
          {$tp('proxies.nodes', group.all.length)}
        </span>
        {#if providerName}
          <Badge variant="tag" tone="info" class="cgc-provider" title={$t('proxies.from_provider')}>
            <Icon name="activity" size={10} />
            {providerName}
          </Badge>
        {/if}
        <span class="gc-separator" aria-hidden="true">·</span>
        <span class="gc-active-label">{$t('proxies.active')}:</span>

        {#snippet chainItem(item: ChainItem)}
          {@const itemFlag = !item.isGroup ? getMissingCountryFlag(item.name) : null}
          {@const itemLatencyClass = getLatencyClass(item.name)}
          {#if item.isGroup}
            <button
              type="button"
              class={[
                'gc-now-node gc-now-link tap-zone-44',
                {
                  'lat-ok': itemLatencyClass === 'lat ok',
                  'lat-mid': itemLatencyClass === 'lat mid',
                  'lat-bad': itemLatencyClass === 'lat bad'
                }
              ]}
              title={$t('proxies.goto_parent_group')}
              data-stop-head-click
              onclick={(e) => {
                e.stopPropagation();
                onFocusGroupCard?.(item.name);
              }}
            >
              <span
                class={[
                  'gc-now-dot',
                  {
                    'lat-ok': itemLatencyClass === 'lat ok',
                    'lat-mid': itemLatencyClass === 'lat mid',
                    'lat-bad': itemLatencyClass === 'lat bad'
                  }
                ]}
                aria-hidden="true"
              ></span>
              {#if itemFlag}
                <span class="flag-icon" aria-hidden="true">{itemFlag}</span>
              {/if}{item.name}
            </button>
          {:else}
            <button
              type="button"
              class={[
                'gc-now-node is-leaf gc-now-trigger tap-zone-44',
                {
                  'lat-ok': itemLatencyClass === 'lat ok',
                  'lat-mid': itemLatencyClass === 'lat mid',
                  'lat-bad': itemLatencyClass === 'lat bad'
                }
              ]}
              data-stop-head-click
              aria-haspopup="listbox"
              aria-expanded={quickSelectGroupName === group.name}
              title={$t('proxies.quick_select_title')}
              onclick={(e) => {
                e.stopPropagation();
                onOpenQuickSelect?.(e.currentTarget as HTMLElement, group.name);
              }}
            >
              <span
                class={[
                  'gc-now-dot is-leaf',
                  {
                    'lat-ok': itemLatencyClass === 'lat ok',
                    'lat-mid': itemLatencyClass === 'lat mid',
                    'lat-bad': itemLatencyClass === 'lat bad'
                  }
                ]}
                aria-hidden="true"
              ></span>
              {#if itemFlag}
                <span class="flag-icon" aria-hidden="true">{itemFlag}</span>
              {/if}{item.name}
            </button>
          {/if}
        {/snippet}

        {#if displayChain.truncated}
          {@render chainItem(displayChain.items[0])}
          <span class="gc-arrow" aria-hidden="true">›</span>
          <span class="gc-chain-ellipsis" title={displayChain.fullText}>…</span>
          <span class="gc-arrow" aria-hidden="true">›</span>
          {@render chainItem(displayChain.items[1])}
        {:else if displayChain.items.length > 0}
          {#each displayChain.items as item, index (index)}
            {#if index > 0}
              <span class="gc-arrow" aria-hidden="true">›</span>
            {/if}
            {@render chainItem(item)}
          {/each}
        {:else}
          <span class="gc-not-tested" aria-label={$t('proxies.not_tested')}>—</span>
        {/if}
      </div>
    {/if}
  </div>

  {#if !isMini}
    {#if viewMode === 'grid' && isCollapsed}
      <HealthBar stats={computeGroupHealthStats(nodes, resolveNodeSnapshot)} />
    {:else if !isCollapsed}
      <div class="gc-body">
        <div class="gc-body-inner">
          <GroupNodeFilterChips
            mode="clash"
            activeFilter={groupFilter}
            totalCount={nodes.length}
            onFilterChange={(f) => onSetGroupFilter?.(group.name, f)}
            trailing={clashTestButton}
          />

          <div class="proxy-grid">
            {#each renderedNodes as proxyName, i (i)}
              {@const proxy = proxies[proxyName]}
              {@const isActive = group.now === proxyName}
              {@const flag = getMissingCountryFlag(proxyName)}
              {@const healthClass = getLatencyClass(proxyName)}
              {@const healthText = getLatencyText(proxyName)}
              {@const isSelector = group.type === 'Selector'}
              <div class={['proxy-card', { now: isActive }]}>
                <button
                  type="button"
                  class="proxy-select-btn"
                  aria-pressed={isSelector ? isActive : undefined}
                  aria-disabled={!isSelector ? 'true' : undefined}
                  title={!isSelector ? $t('proxies.managed_automatically') : undefined}
                  onclick={() => isSelector && onSelectProxy?.(group.name, proxyName)}
                >
                  <span class="p-header">
                    <span class="p-name" title={proxyName}>
                      {#if flag}
                        <span class="flag-icon" aria-hidden="true">{flag}</span>
                      {/if}
                      {proxyName}
                    </span>
                    <span class="p-type">{getProxyTypeLabel(proxy)}</span>
                  </span>
                </button>

                <div class="p-footer">
                  {#if (batchProgress?.running && batchProgress?.currentNode === proxyName) || testingProxy === proxyName}
                    <span class="lat dim">
                      <span class="lat-spinner"></span>
                    </span>
                  {:else}
                    <button
                      type="button"
                      class="lat {healthClass} tap-zone-44"
                      title={getLatencyTitle(proxyName)}
                      onmouseenter={(e) => onBadgeMouseEnter?.(e, proxyName)}
                      onmouseleave={() => onBadgeMouseLeave?.()}
                      onclick={(e) => onBadgeClick?.(e, proxyName)}
                    >
                      {healthText}
                    </button>
                  {/if}

                  <div class="p-actions-wrap">
                    {#if !isSystemProxy(proxyName, proxy?.type)}
                      <button
                        type="button"
                        class="cgc-lat-test tap-zone-44"
                        onclick={() => onTestProxyLatency?.(proxyName)}
                        disabled={testingProxy === proxyName}
                        title={$t('proxies.test_single')}
                        aria-label={$t('proxies.test_single')}
                      >
                        {#if testingProxy === proxyName}
                          <span class="spinner gc-inline-spinner"></span>
                        {:else}
                          <Icon name="activity" size={12} />
                        {/if}
                      </button>
                    {/if}

                    {#if isSelector}
                      <span class={['selector-dot', { active: isActive }]} aria-hidden="true">
                        {isActive ? '●' : '○'}
                      </span>
                    {/if}
                  </div>
                </div>
              </div>
            {/each}
          </div>

          {#if filteredNodesList.length > renderLimit}
            {@const remaining = filteredNodesList.length - renderLimit}
            <div class="proxy-grid-footer">
              <button
                type="button"
                class="proxy-grid-more"
                onclick={() => onIncreaseRenderLimit?.(group.name, filteredNodesList.length)}
              >
                {$t('proxies.show_more_nodes')}
                {remaining}
                {$tp('proxies.nodes', remaining)}
              </button>
              <span class="rendered-nodes-hint">
                {$t('proxies.rendered_nodes_hint', {
                  shown: renderLimit,
                  total: filteredNodesList.length
                })}
              </span>
            </div>
          {/if}
        </div>
      </div>
    {/if}
  {/if}
</div>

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

    .gc-pin-btn:hover:not(:disabled),
    .gc-ping-btn:hover:not(:disabled) {
      color: var(--accent);
      background: var(--hover);
    }

    .gc-now-trigger:hover {
      box-shadow: inset 0 0 0 1px var(--accent);
    }

    .proxy-card:hover {
      border-color: var(--border-strong);
      transform: translateY(-1px);
      background: var(--hover);
    }

    .proxy-card:hover::after {
      opacity: 1;
    }

    button.lat:hover {
      opacity: 0.85;
    }

    .cgc-lat-test:hover:not(:disabled) {
      color: var(--fg-primary);
      background: var(--hover);
    }

    .proxy-grid-more:hover {
      background: var(--bg-elevated);
      border-color: var(--accent);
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

  .gc-head-row2 {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--spacing-1-5);
    font-size: var(--font-size-xs);
    color: var(--fg-secondary);
    width: 100%;
    margin-top: var(--spacing-0-5);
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

  .gc-head .name {
    font-weight: 600;
    color: var(--fg-primary);
    font-size: var(--font-size-lg);
    letter-spacing: -0.01em;
  }

  .gc-head-row1 .name {
    flex: 1 1 auto;
    min-width: 0;
    overflow-wrap: anywhere;
    display: -webkit-box;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    overflow: hidden;
  }

  .gc-head-row1 :global(.cgc-type) {
    flex-shrink: 0;
    gap: var(--spacing-1);
    text-transform: none;
  }

  .cgc-type-icon {
    display: inline-flex;
  }

  .gc-head-actions {
    margin-left: auto;
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
  }

  .gc-pin-btn {
    background: none;
    border: none;
    padding: var(--spacing-1);
    cursor: pointer;
    color: var(--fg-dim);
    border-radius: var(--radius-sm);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    transition:
      color var(--transition-fast),
      background var(--transition-fast),
      opacity var(--transition-fast);
  }

  .gc-pin-btn[aria-pressed='true'] {
    color: var(--accent);
  }

  .gc-pin-btn:disabled {
    opacity: 0.3;
    cursor: default;
  }

  .gc-pin-btn:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }

  .gc-static-out {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    font-weight: 600;
    padding: var(--spacing-0-5) var(--spacing-2);
    border-radius: var(--radius-sm);
    background: var(--surface-tint);
    color: var(--fg-secondary);
  }

  .gc-lat-box {
    padding: var(--spacing-1) var(--spacing-2-5);
    border-radius: var(--radius-full);
    font-family: var(--font-family-sans);
    font-variant-numeric: tabular-nums;
    font-size: var(--font-size-xs);
    font-weight: 600;
    background: none;
    border: none;
    cursor: pointer;
    display: inline-flex;
    align-items: center;
  }

  .gc-lat-box:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }

  .gc-lat-box.lat.ok {
    color: var(--success);
    background: color-mix(in srgb, var(--success) 15%, transparent);
    border: 1px solid color-mix(in srgb, var(--success) 35%, transparent);
  }

  .gc-lat-box.lat.mid {
    color: var(--warning);
    background: color-mix(in srgb, var(--warning) 15%, transparent);
    border: 1px solid color-mix(in srgb, var(--warning) 35%, transparent);
  }

  .gc-lat-box.lat.bad {
    color: var(--danger);
    background: color-mix(in srgb, var(--danger) 15%, transparent);
    border: 1px solid color-mix(in srgb, var(--danger) 35%, transparent);
  }

  .gc-lat-box.lat.dim {
    color: var(--fg-dim);
    background: var(--badge-surface);
    border: 1px solid var(--border);
  }

  .gc-ping-btn {
    background: none;
    border: none;
    padding: var(--spacing-0-5) var(--spacing-1);
    cursor: pointer;
    color: var(--fg-dim);
    border-radius: var(--radius-sm);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    transition:
      color var(--transition-fast),
      background var(--transition-fast),
      opacity var(--transition-fast);
  }

  .gc-ping-btn:disabled {
    opacity: 0.5;
    cursor: default;
  }

  .gc-ping-btn:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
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

  .gc-count-text {
    color: var(--fg-dim);
    font-variant-numeric: tabular-nums;
  }

  .gc-head-row2 :global(.cgc-provider) {
    gap: var(--spacing-1);
    text-transform: none;
  }

  .gc-separator {
    color: var(--fg-dim);
  }

  .gc-active-label {
    color: var(--fg-secondary);
    font-size: var(--font-size-xs);
  }

  .gc-arrow {
    color: var(--fg-dim);
    margin: 0 var(--spacing-0-5);
  }

  .gc-chain-ellipsis,
  .gc-not-tested {
    color: var(--fg-dim);
  }

  .gc-inline-spinner {
    --spinner-size: 12px;
    --spinner-track: currentColor;
    --spinner-color: transparent;
  }

  .gc-now-node {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
    padding: var(--spacing-0-5) var(--spacing-2-5);
    border-radius: var(--radius-lg);
    background: var(--surface-tint);
    border: 1px solid var(--border);
    color: var(--fg-primary);
    font-size: var(--font-size-xs);
    font-weight: 600;
    transition:
      color var(--transition-normal),
      background var(--transition-normal),
      border-color var(--transition-normal);
    text-align: left;
    font-family: inherit;
    cursor: pointer;
  }

  .gc-now-node.is-leaf {
    background: color-mix(in srgb, var(--accent) 8%, transparent);
    border-color: color-mix(in srgb, var(--accent) 20%, transparent);
    color: var(--accent);
  }

  .gc-now-node.lat-ok {
    background: color-mix(in srgb, var(--success) 8%, transparent);
    border-color: color-mix(in srgb, var(--success) 20%, transparent);
    color: var(--success);
  }

  .gc-now-node.lat-mid {
    background: color-mix(in srgb, var(--warning) 8%, transparent);
    border-color: color-mix(in srgb, var(--warning) 20%, transparent);
    color: var(--warning);
  }

  .gc-now-node.lat-bad {
    background: color-mix(in srgb, var(--danger) 8%, transparent);
    border-color: color-mix(in srgb, var(--danger) 20%, transparent);
    color: var(--danger);
  }

  .gc-now-node:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }

  .gc-now-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--fg-dim);
  }

  .gc-now-dot.is-leaf {
    background: var(--accent);
  }

  .gc-now-dot.lat-ok {
    background: var(--success);
  }

  .gc-now-dot.lat-mid {
    background: var(--warning);
  }

  .gc-now-dot.lat-bad {
    background: var(--danger);
  }

  .group-icon-wrap {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 26px;
    height: 26px;
    flex: 0 0 26px;
    border-radius: var(--radius);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    overflow: hidden;
  }

  .group-icon-wrap .brand-icon {
    width: 18px;
    height: 18px;
    object-fit: contain;
    display: block;
  }

  .proxy-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 180px), 1fr));
    gap: var(--spacing-2);
    padding: var(--spacing-3);
    content-visibility: auto;
    contain-intrinsic-size: 80px;
  }

  .proxy-card {
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: 0;
    display: flex;
    flex-direction: column;
    justify-content: space-between;
    position: relative;
    transition:
      background var(--transition-fast),
      border-color var(--transition-fast),
      box-shadow var(--transition-fast),
      transform var(--transition-fast);
    min-height: 84px;
  }

  .proxy-card::after {
    content: '';
    position: absolute;
    inset: 0;
    border-radius: var(--radius-md);
    background: linear-gradient(
      135deg,
      color-mix(in srgb, var(--accent) 3%, transparent),
      transparent
    );
    opacity: 0;
    transition: opacity var(--transition-fast);
    pointer-events: none;
  }

  .proxy-card.now {
    background: linear-gradient(
      135deg,
      color-mix(in srgb, var(--accent) 12%, transparent),
      color-mix(in srgb, var(--accent) 4%, transparent)
    );
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    box-shadow:
      inset 0 0 0 1px color-mix(in srgb, var(--accent) 8%, transparent),
      0 2px 8px color-mix(in srgb, var(--accent) 8%, transparent);
  }

  .proxy-select-btn {
    display: flex;
    flex-direction: column;
    width: 100%;
    background: none;
    border: 0;
    padding: var(--spacing-2-5) var(--spacing-3) 0;
    color: inherit;
    font: inherit;
    text-align: left;
    cursor: pointer;
    border-radius: var(--radius-md) var(--radius-md) 0 0;
    flex: 1;
  }

  .proxy-select-btn[aria-disabled='true'] {
    cursor: default;
  }

  .proxy-select-btn:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }

  .p-header {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-0-5);
    margin-bottom: var(--spacing-2);
  }

  .p-name {
    font-weight: 600;
    color: var(--fg-primary);
    font-size: var(--font-size-sm);
    overflow-wrap: anywhere;
  }

  .p-type {
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
    font-family: var(--font-family-mono);
  }

  .p-footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-1-5);
    padding: var(--spacing-1) var(--spacing-3) var(--spacing-2-5);
    margin-top: auto;
  }

  .p-actions-wrap {
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
  }

  .cgc-lat-test {
    background: transparent;
    border: none;
    padding: var(--spacing-1);
    width: 24px;
    height: 24px;
    color: var(--fg-dim);
    cursor: pointer;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    transition:
      color var(--transition-normal),
      background var(--transition-normal);
    border-radius: var(--radius-sm);
    flex-shrink: 0;
  }

  .cgc-lat-test:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }

  .selector-dot {
    font-size: var(--font-size-base);
    color: var(--fg-dim);
    font-weight: 600;
  }

  .selector-dot.active {
    color: var(--accent);
  }

  .lat {
    font-family: var(--font-family-mono);
    font-variant-numeric: tabular-nums;
    font-size: var(--font-size-xs);
    font-weight: 600;
    padding: var(--spacing-0-5) var(--spacing-1-5);
    border-radius: var(--radius-sm);
    white-space: nowrap;
  }

  button.lat {
    border: none;
    cursor: pointer;
    font: inherit;
    font-family: var(--font-family-mono);
    font-variant-numeric: tabular-nums;
    font-size: var(--font-size-xs);
    font-weight: 600;
    line-height: 1.2;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    transition: opacity var(--transition-fast);
  }

  button.lat:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }

  .lat.ok {
    color: var(--success);
    background: color-mix(in srgb, var(--success) 10%, transparent);
  }

  .lat.mid {
    color: var(--warning);
    background: color-mix(in srgb, var(--warning) 10%, transparent);
  }

  .lat.bad {
    color: var(--danger);
    background: color-mix(in srgb, var(--danger) 10%, transparent);
  }

  .lat.dim {
    color: var(--fg-dim);
    background: var(--badge-surface);
  }

  .proxy-grid-footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2);
    padding: var(--spacing-2) var(--spacing-3) var(--spacing-3);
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

  /* Group List View (D-18, D-19) */
  :global(.group-grid.group-list) .group-card {
    border-radius: var(--radius-sm);
  }

  :global(.group-grid.group-list) .group-card.expanded {
    grid-column: auto;
  }

  :global(.group-list) .gc-head {
    flex-direction: row;
    align-items: center;
    height: 40px;
    padding: 0 var(--spacing-3);
    gap: var(--spacing-2-5);
  }

  :global(.group-list) .gc-head-row1 {
    flex: 0 1 auto;
    width: auto;
    gap: var(--spacing-2);
  }

  :global(.group-list) .gc-head-row2 {
    width: auto;
    margin-top: 0;
    flex: 1 1 auto;
    min-width: 0;
    justify-content: flex-end;
    gap: var(--spacing-1-5);
  }

  :global(.group-list) .gc-count-text,
  :global(.group-list) .gc-active-label,
  :global(.group-list) :global(.cgc-provider) {
    display: none;
  }

  :global(.group-list) .gc-head .name {
    font-size: var(--font-size-sm);
    max-width: 220px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  :global(.group-list) .proxy-grid {
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 200px), 1fr));
    gap: var(--spacing-1-5);
    padding: var(--spacing-2) var(--spacing-3);
  }

  :global(.group-list) .gc-body {
    display: grid;
    grid-template-rows: 0fr;
    transition: grid-template-rows var(--transition-move);
  }

  :global(.group-list) .expanded .gc-body,
  :global(.group-list .group-card.expanded) .gc-body {
    grid-template-rows: 1fr;
  }

  :global(.group-list) .gc-body-inner {
    overflow: hidden;
    min-height: 0;
  }

  @media (max-width: 480px) {
    .proxy-grid {
      grid-template-columns: 1fr;
    }

    .cgc-type-label {
      position: absolute;
      width: 1px;
      height: 1px;
      padding: 0;
      margin: -1px;
      overflow: hidden;
      clip: rect(0, 0, 0, 0);
      white-space: nowrap;
      border: 0;
    }
  }

  @media (max-width: 768px) {
    .group-card {
      box-shadow: none;
    }
  }

  @media (max-width: 768px), (pointer: coarse) {
    .proxy-grid-more {
      min-height: 44px;
    }

    :global(.group-list) .gc-head {
      height: auto;
      min-height: 44px;
    }

    .pc-toggle {
      min-height: 44px;
      display: inline-flex;
      align-items: center;
    }

    .gc-lat-box {
      min-width: 44px;
      min-height: 44px;
      display: inline-flex;
      align-items: center;
      justify-content: center;
    }

    .gc-chevron-btn,
    .gc-ping-btn,
    .gc-pin-btn {
      min-width: 44px;
      min-height: 44px;
      justify-content: center;
    }

    .gc-body :global(.cgc-group-test) {
      min-height: 44px;
    }
  }
</style>
