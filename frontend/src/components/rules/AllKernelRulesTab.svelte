<script lang="ts">
  import { t } from '../../i18n';
  import type { Attachment } from 'svelte/attachments';
  import {
    clampToViewport,
    observeViewportReposition,
    portalFocus,
    portalToBody
  } from '../../lib/portal';
  import Select from '../Select.svelte';
  import Spinner from '../Spinner.svelte';
  import EmptyState from '../EmptyState.svelte';
  import RulesIcon from '../../lib/components/icons/Rules.svelte';
  import { showToast } from '../../stores';

  export interface KernelRule {
    type: string;
    payload: string;
    proxy: string;
  }

  interface Props {
    rules: KernelRule[];
    loading?: boolean;
  }

  let { rules = [], loading = false }: Props = $props();

  let searchQuery = $state('');
  let typeFilter = $state('');
  let proxyFilter = $state('');
  let activeDropdownKey = $state<string | null>(null);
  let dropdownOpensUp = $state(false);
  let activeAnchorEl: HTMLElement | null = null;
  let activeMenuEl: HTMLElement | null = null;

  // Dynamic filter options
  let availableTypes = $derived.by(() => {
    const list = Array.from(new Set(rules.map((r) => r.type).filter(Boolean))).sort();
    return [
      { value: '', label: $t('rules.all_types') },
      ...list.map((type) => ({ value: type, label: type }))
    ];
  });

  let availableProxies = $derived.by(() => {
    const list = Array.from(new Set(rules.map((r) => r.proxy).filter(Boolean))).sort();
    return [
      { value: '', label: $t('rules.all_targets') },
      ...list.map((proxy) => ({ value: proxy, label: proxy }))
    ];
  });

  let filteredRules = $derived.by(() => {
    return rules.filter((rule) => {
      if (searchQuery.trim()) {
        const q = searchQuery.toLowerCase().trim();
        const inPayload = rule.payload ? rule.payload.toLowerCase().includes(q) : false;
        const inProxy = rule.proxy ? rule.proxy.toLowerCase().includes(q) : false;
        const inType = rule.type ? rule.type.toLowerCase().includes(q) : false;
        if (!inPayload && !inProxy && !inType) return false;
      }
      if (typeFilter && rule.type !== typeFilter) return false;
      if (proxyFilter && rule.proxy !== proxyFilter) return false;
      return true;
    });
  });

  let nonMatchRules = $derived(filteredRules.filter((r) => r.type.toUpperCase() !== 'MATCH'));
  let matchRules = $derived(filteredRules.filter((r) => r.type.toUpperCase() === 'MATCH'));

  function getRuleBadgeClass(type: string): string {
    const tLower = (type || '').toLowerCase();
    if (tLower.includes('domain')) return 'badge-info';
    if (tLower.includes('geo')) return 'badge-success';
    if (tLower.includes('ip') || tLower.includes('cidr')) return 'badge-warning';
    return 'badge-neutral';
  }

  function getTargetBadgeClass(target: string): string {
    const tUpper = (target || '').toUpperCase();
    if (tUpper === 'DIRECT') return 'badge-success';
    if (tUpper === 'REJECT') return 'badge-danger';
    return 'badge-info';
  }

  function fallbackCopyText(text: string): boolean {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    ta.style.pointerEvents = 'none';
    document.body.appendChild(ta);
    ta.select();
    let ok = false;
    try {
      ok = document.execCommand('copy');
    } catch {
      ok = false;
    }
    document.body.removeChild(ta);
    return ok;
  }

  async function writeClipboard(text: string): Promise<boolean> {
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(text);
        return true;
      }
    } catch {
      // Резервный путь для LAN HTTP / отказа доступа
    }
    return fallbackCopyText(text);
  }

  async function copyPayload(payload: string) {
    closeDropdown();
    if (await writeClipboard(payload)) {
      showToast('success', $t('app.copied'));
    } else {
      showToast('error', $t('rules.clipboard_error'));
    }
  }

  async function copyFullRule(rule: KernelRule) {
    closeDropdown();
    const text = `${rule.type},${rule.payload},${rule.proxy}`;
    if (await writeClipboard(text)) {
      showToast('success', $t('app.copied'));
    } else {
      showToast('error', $t('rules.clipboard_error'));
    }
  }

  function closeDropdown() {
    activeDropdownKey = null;
    activeAnchorEl = null;
  }

  function toggleDropdown(e: MouseEvent, key: string) {
    e.stopPropagation();
    if (activeDropdownKey === key) {
      closeDropdown();
    } else {
      activeAnchorEl = e.currentTarget as HTMLElement;
      activeDropdownKey = key;
    }
  }

  function handleWindowClick(e: MouseEvent) {
    if (!activeDropdownKey) return;
    if (activeMenuEl?.contains(e.target as Node)) return;
    closeDropdown();
  }

  function handleWindowKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape' && activeDropdownKey) {
      closeDropdown();
    }
  }

  const positionDropdown: Attachment<HTMLElement> = (menu) => {
    activeMenuEl = menu;
    const place = () => {
      if (!activeAnchorEl) return;
      const anchor = activeAnchorEl.getBoundingClientRect();
      const rect = menu.getBoundingClientRect();
      const width = rect.width || 160;
      const height = rect.height || 80;
      let desiredTop = anchor.bottom + 4;
      const opensUp = desiredTop + height > window.innerHeight - 8 && anchor.top - height - 4 >= 8;
      if (opensUp) {
        desiredTop = anchor.top - height - 4;
      }
      dropdownOpensUp = opensUp;
      const pos = clampToViewport(anchor.right - width, desiredTop, width, height, 8);
      menu.style.left = `${pos.left}px`;
      menu.style.top = `${pos.top}px`;
    };
    const stop = observeViewportReposition(place);
    return () => {
      stop();
      if (activeMenuEl === menu) activeMenuEl = null;
    };
  };

  function resetFilters() {
    searchQuery = '';
    typeFilter = '';
    proxyFilter = '';
  }
</script>

<svelte:window onclick={handleWindowClick} onkeydown={handleWindowKeydown} />

<div class="kernel-rules-container">
  <!-- Filter Toolbar -->
  <div class="card toolbar-card filters">
    <div class="toolbar-row">
      <div class="search-field">
        <input
          type="text"
          class="input search-input filter-input input-mono"
          placeholder={$t('rules.all_rules_search_placeholder')}
          bind:value={searchQuery}
        />
        {#if searchQuery}
          <button
            type="button"
            class="clear-search-btn tap-zone-44"
            onclick={() => (searchQuery = '')}
            aria-label={$t('app.clear')}
            title={$t('app.clear')}
          >
            ×
          </button>
        {/if}
      </div>

      <div class="filter-fields-row">
        <div class="filter-field">
          <Select
            class="source-select"
            bind:value={typeFilter}
            options={availableTypes}
            ariaLabel={$t('rules.all_types')}
          />
        </div>

        <div class="filter-field">
          <Select
            class="source-select"
            bind:value={proxyFilter}
            options={availableProxies}
            ariaLabel={$t('rules.all_targets')}
          />
        </div>
      </div>
    </div>

    <div class="toolbar-stats">
      <span class="stats-text">
        {$t('rules.shown', { count: filteredRules.length })}
        {#if filteredRules.length !== rules.length}
          <span class="stats-total">({$t('rules.total', { count: rules.length })})</span>
        {/if}
      </span>
    </div>
  </div>

  <!-- Loading State -->
  {#if loading}
    <div class="card loading-card">
      <Spinner size={28} />
      <span>{$t('app.loading')}</span>
    </div>
  {:else if rules.length === 0}
    <EmptyState
      icon={RulesIcon}
      title={$t('rules.no_rules')}
      description={$t('rules.all_rules_subtitle')}
    />
  {:else if filteredRules.length === 0}
    <EmptyState
      icon={RulesIcon}
      title={$t('rules.all_rules_empty')}
      description={$t('rules.all_rules_subtitle')}
      ctaText={$t('rules.reset_filters')}
      oncta={resetFilters}
    />
  {:else}
    <!-- Rules Table -->
    <div class="card table-card">
      <div class="table-responsive">
        <table class="rules-table">
          <thead>
            <tr>
              <th class="col-num">#</th>
              <th class="col-type">{$t('rules.type_col')}</th>
              <th class="col-payload">Payload</th>
              <th class="col-target">{$t('rules.target')}</th>
              <th class="col-actions"></th>
            </tr>
          </thead>
          <tbody>
            {#each nonMatchRules as rule, i (i + '_' + rule.type + '_' + rule.payload)}
              <tr>
                <td class="col-num mono">{String(i + 1).padStart(3, '0')}</td>
                <td class="col-type">
                  <span class="badge badge--tag {getRuleBadgeClass(rule.type)}">{rule.type}</span>
                </td>
                <td class="col-payload mono text-break">{rule.payload}</td>
                <td class="col-target">
                  <span class="badge badge--tag {getTargetBadgeClass(rule.proxy)}">
                    {rule.proxy}
                  </span>
                </td>
                <td class="col-actions">
                  <button
                    type="button"
                    class="btn-more"
                    onclick={(e) => toggleDropdown(e, 'rule_' + i)}
                    aria-label={$t('rules.actions_col')}
                    aria-haspopup="menu"
                    aria-expanded={activeDropdownKey === 'rule_' + i}
                    title={$t('rules.actions_col')}
                  >
                    ⋯
                  </button>
                  {#if activeDropdownKey === 'rule_' + i}
                    <div
                      {@attach portalToBody}
                      {@attach positionDropdown}
                      {@attach portalFocus(() => activeAnchorEl)}
                      class="dropdown-menu"
                      class:dropdown-menu-up={dropdownOpensUp}
                      role="menu"
                      tabindex="-1"
                    >
                      <button
                        type="button"
                        role="menuitem"
                        onclick={() => copyPayload(rule.payload)}
                      >
                        {$t('rules.copy_payload')}
                      </button>
                      <button type="button" role="menuitem" onclick={() => copyFullRule(rule)}>
                        {$t('rules.copy_rule')}
                      </button>
                    </div>
                  {/if}
                </td>
              </tr>
            {/each}

            {#if matchRules.length > 0}
              {#each matchRules as rule, j ('match_' + j)}
                <tr class="match-row">
                  <td class="col-num mono">—</td>
                  <td class="col-type">
                    <span class="badge badge--tag {getRuleBadgeClass(rule.type)}">{rule.type}</span>
                  </td>
                  <td class="col-payload mono match-payload">{$t('rules.match_fallback')}</td>
                  <td class="col-target">
                    <span class="badge badge--tag {getTargetBadgeClass(rule.proxy)}">
                      {rule.proxy}
                    </span>
                  </td>
                  <td class="col-actions">
                    <button
                      type="button"
                      class="btn-more"
                      onclick={(e) => toggleDropdown(e, 'match_' + j)}
                      aria-label={$t('rules.actions_col')}
                      aria-haspopup="menu"
                      aria-expanded={activeDropdownKey === 'match_' + j}
                      title={$t('rules.actions_col')}
                    >
                      ⋯
                    </button>
                    {#if activeDropdownKey === 'match_' + j}
                      <div
                        {@attach portalToBody}
                        {@attach positionDropdown}
                        class="dropdown-menu"
                        class:dropdown-menu-up={dropdownOpensUp}
                        role="menu"
                      >
                        <button
                          type="button"
                          role="menuitem"
                          onclick={() => copyPayload(rule.proxy)}
                        >
                          {$t('rules.copy_payload')}
                        </button>
                        <button type="button" role="menuitem" onclick={() => copyFullRule(rule)}>
                          {$t('rules.copy_rule')}
                        </button>
                      </div>
                    {/if}
                  </td>
                </tr>
              {/each}
            {/if}
          </tbody>
        </table>
      </div>
    </div>
  {/if}
</div>

<style>
  .kernel-rules-container {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-3-5);
  }

  .toolbar-card {
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: var(--spacing-3-5) var(--spacing-4);
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2-5);
  }

  .toolbar-row {
    display: flex;
    gap: var(--spacing-2-5);
    align-items: center;
    flex-wrap: wrap;
  }

  .search-field {
    flex: 2;
    min-width: 220px;
    position: relative;
    display: flex;
    align-items: center;
  }

  .search-input {
    width: 100%;
    padding: var(--spacing-2) var(--spacing-8) var(--spacing-2) var(--spacing-3);
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    color: var(--fg-primary);
    font-size: var(--font-size-sm);
    box-sizing: border-box;
    transition: border-color var(--transition-fast);
  }

  .clear-search-btn {
    position: absolute;
    right: 8px;
    background: transparent;
    border: none;
    color: var(--fg-dim);
    cursor: pointer;
    font-size: var(--font-size-base);
    line-height: 1;
    padding: var(--spacing-1);
    border-radius: var(--radius-sm);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    transition: color var(--transition-fast);
  }

  .clear-search-btn:hover {
    color: var(--fg-primary);
  }

  .search-input:focus {
    outline: 2px solid transparent;
    border-color: var(--accent);
    box-shadow: 0 0 0 2px var(--accent-soft);
  }

  .filter-field {
    flex: 1;
    min-width: 140px;
  }

  .toolbar-stats {
    display: flex;
    justify-content: flex-end;
  }

  .stats-text {
    font-size: var(--font-size-xs);
    color: var(--fg-secondary);
    font-family: var(--font-family-mono);
  }

  .stats-total {
    color: var(--fg-dim);
    margin-left: var(--spacing-1);
  }

  .loading-card {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    padding: var(--spacing-12);
    gap: var(--spacing-3);
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    color: var(--fg-secondary);
  }

  .table-card {
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    overflow: hidden;
  }

  .table-responsive {
    overflow-x: auto;
  }

  .rules-table {
    width: 100%;
    border-collapse: collapse;
    font-size: var(--font-size-sm);
    text-align: left;
  }

  th {
    padding: var(--spacing-2-5) var(--spacing-3-5);
    font-weight: 600;
    color: var(--fg-secondary);
    border-bottom: 1px solid var(--border);
    background: var(--bg-elevated);
    white-space: nowrap;
    font-size: var(--font-size-xs);
    letter-spacing: 0.02em;
  }

  td {
    padding: var(--spacing-2-5) var(--spacing-3-5);
    border-bottom: 1px solid var(--border-light);
    color: var(--fg-primary);
    vertical-align: middle;
  }

  tr:last-child td {
    border-bottom: 0;
  }

  tr:hover td {
    background: var(--hover);
  }

  .match-row td {
    background: color-mix(in srgb, var(--fg-dim) 5%, transparent);
    border-top: 1px solid var(--border);
  }

  .col-num {
    width: 48px;
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
    text-align: center;
  }

  .col-type {
    width: 140px;
  }

  .col-target {
    width: 160px;
  }

  .col-actions {
    width: 44px;
    text-align: right;
    position: relative;
  }

  .mono {
    font-family: var(--font-family-mono);
  }

  .text-break {
    overflow-wrap: anywhere;
  }

  .match-payload {
    color: var(--fg-dim);
    font-style: italic;
  }

  .btn-more {
    background: none;
    border: none;
    color: var(--fg-dim);
    cursor: pointer;
    font-size: var(--font-size-lg);
    line-height: 1;
    padding: var(--spacing-1) var(--spacing-2);
    min-width: 32px;
    min-height: 32px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border-radius: var(--radius-sm);
    transition:
      color var(--transition-fast),
      background var(--transition-fast);
  }

  .btn-more:hover {
    background: var(--hover);
    color: var(--fg-primary);
  }

  .dropdown-menu {
    position: fixed;
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    box-shadow: var(--shadow-md);
    z-index: var(--z-popover);
    min-width: 160px;
    display: flex;
    flex-direction: column;
    padding: var(--spacing-1) 0;
    animation: menuPop var(--duration-fast) var(--ease-out);
  }

  .dropdown-menu-up {
    animation-name: menuPopUp;
  }

  .dropdown-menu button {
    background: none;
    border: none;
    color: var(--fg-primary);
    padding: var(--spacing-2) var(--spacing-3);
    text-align: left;
    font-size: var(--font-size-xs);
    cursor: pointer;
    width: 100%;
    transition: background-color var(--transition-fast);
  }

  .dropdown-menu button:hover {
    background: var(--hover);
  }

  .filter-fields-row {
    display: flex;
    gap: var(--spacing-2-5);
    flex: 1.5;
    min-width: 240px;
  }

  .filter-field {
    flex: 1;
    min-width: 0;
  }

  @media (max-width: 768px) {
    .search-input {
      font-size: var(--font-size-lg);
    }

    .toolbar-row {
      flex-direction: column;
      align-items: stretch;
    }

    .search-field {
      width: 100%;
    }

    .filter-fields-row {
      width: 100%;
      min-width: 0;
    }

    .dropdown-menu {
      min-width: 140px;
    }
  }

  @media (max-width: 768px), (pointer: coarse) {
    .btn-more {
      min-width: 44px;
      min-height: 44px;
    }

    .dropdown-menu button {
      min-height: 44px;
    }
  }
</style>
