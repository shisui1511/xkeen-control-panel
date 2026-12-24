<script lang="ts">
  import Toggle from '../../Toggle.svelte';
  import { t, tp } from '../../../i18n';
  import { showConfirm, showToast } from '../../../stores';
  import { formatBytes } from '../../../lib/format';
  import ActionMenu, { type ActionMenuItem } from '../../ActionMenu.svelte';
  import Button from '../../Button.svelte';
  import Input from '../../Input.svelte';
  import StatusBadge from '../../StatusBadge.svelte';
  import Icon from '../../../lib/components/Icon.svelte';
  import { slide, easeOut, DURATION } from '../../../lib/motion.svelte';
  import { applyRunning, handleLayerError } from '../../../lib/configLayer';
  import {
    refreshSource,
    updateSource,
    deleteNode,
    deleteSource,
    revealUrl,
    loadSources,
    type KernelFlags,
    type KernelName,
    type SourceView
  } from '../../../lib/configSources';
  import { writeErrorText } from '../../../lib/sourceErrors';
  import { fetchImpact } from '../../../lib/configRouting';
  import {
    PAGE_FIRST,
    PAGE_STEP,
    SEARCH_THRESHOLD,
    expireDate,
    filterByName,
    formatDate,
    isDeviceRejected,
    kernelStatusView,
    minuteClock,
    nodesForKernel,
    refreshToast,
    safeHttpUrl,
    statusLabel,
    trafficLevel,
    trafficPercent,
    type NodeItem,
    type StatusVariant
  } from '../../../lib/nodesView';
  import DependentProfilesNote from '../profiles/DependentProfilesNote.svelte';
  import ImmediateMark from '../ImmediateMark.svelte';
  import NodeRow from './NodeRow.svelte';
  import NodeEditModal from './NodeEditModal.svelte';
  import SourceSettingsModal from './SourceSettingsModal.svelte';
  import SourceDiagnosticsModal from './SourceDiagnosticsModal.svelte';

  let {
    source,
    kernel,
    installed,
    expanded,
    ontoggle
  }: {
    source: SourceView;
    kernel: KernelName;
    installed: KernelFlags;
    expanded: boolean;
    ontoggle: () => void;
  } = $props();

  const uid = $props.id();
  const KERNELS: { id: KernelName; name: string }[] = [
    { id: 'xray', name: 'Xray' },
    { id: 'mihomo', name: 'Mihomo' }
  ];
  // Длинное объявление провайдера сворачивается до двух строк
  const ANNOUNCE_LONG = 120;

  let refreshing = $state(false);
  let toggling = $state(false);
  // Полный адрес подписки живёт только в состоянии карточки и только пока показан
  let revealedUrl = $state<string | null>(null);
  let urlBusy = $state(false);
  let announceOpen = $state(false);
  let query = $state('');
  let limit = $state(PAGE_FIRST);
  // Узел «Моих узлов», открытый в «Изменить»
  let editId = $state<string | null>(null);
  // Последний открытый id нужен модали, пока она закрывается: контент уже не показывается
  let lastEditId = $state('');
  let settingsOpen = $state(false);
  let diagOpen = $state(false);

  // «Сейчас» для подписей «2 ч назад» и срока подписки; обновляется раз в минуту
  const now = $derived($minuteClock);

  const isMy = $derived(source.kind === 'my');
  const displayName = $derived(isMy ? $t('cfg.nodes.my_name') : source.name);
  const kindLabel = $derived(isMy ? $t('cfg.nodes.kind_my') : $t('cfg.nodes.kind_subscription'));
  const off = $derived(!source.enabled);
  const meta = $derived(source.meta);

  // --- Сводка ---
  const summary = $derived.by(() => {
    const x = installed.xray ? (source.kernels.xray?.count ?? 0) : null;
    const m = installed.mihomo ? (source.kernels.mihomo?.count ?? 0) : null;
    const parts: string[] = [];
    if (x !== null && m !== null) parts.push($t('cfg.nodes.counts', { xray: x, mihomo: m }));
    else if (x !== null) parts.push($t('cfg.nodes.count_xray', { n: x }));
    else if (m !== null) parts.push($t('cfg.nodes.count_mihomo', { n: m }));
    // Ни одно ядро не установлено: без числа узлов свёрнутая карточка ничего не говорит о составе
    else parts.push($tp('cfg.nodes.nodes_count', source.nodes.length));
    const skipped = source.skipped + source.unsupported;
    if (skipped > 0) parts.push($tp('cfg.nodes.preview_skipped', skipped));
    if (source.stubs > 0) parts.push($tp('cfg.nodes.stubs', source.stubs));
    return parts.join(' · ');
  });

  // --- Метаданные подписки ---
  const total = $derived(meta?.total ?? 0);
  const used = $derived((meta?.upload ?? 0) + (meta?.download ?? 0));
  const hasTraffic = $derived(!isMy && total > 0);
  const level = $derived(trafficLevel(used, total));
  const percent = $derived(trafficPercent(used, total));
  const expireAt = $derived(expireDate(meta?.expire));
  const expired = $derived(expireAt !== null && expireAt.getTime() < now.getTime());
  const announce = $derived(meta?.announce?.trim() ?? '');
  const announceLong = $derived(announce.length > ANNOUNCE_LONG || announce.includes('\n'));
  const supportUrl = $derived(safeHttpUrl(meta?.support_url));
  const webUrl = $derived(safeHttpUrl(meta?.web_url));

  // Слоевые конфликты разбирает общий обработчик слоя; ошибки источников и валидации
  // переводятся через writeErrorText вместо показа сырого err.message (CFG2-02)
  const LAYER_ERROR_CODES = new Set(['draft_conflict', 'apply_busy', 'file_managed']);
  const STATUS_SEVERITY: Record<StatusVariant, number> = {
    stopped: 4,
    warning: 3,
    info: 2,
    running: 1,
    idle: 0
  };

  function reportSourceError(err: unknown): void {
    const code =
      typeof err === 'object' && err !== null ? (err as { code?: unknown }).code : undefined;
    if (typeof code === 'string' && LAYER_ERROR_CODES.has(code)) {
      handleLayerError(err);
      return;
    }
    showToast('error', writeErrorText(err, $t));
  }

  // --- Статусы по установленным ядрам ---
  const statusRows = $derived(
    KERNELS.filter((k) => installed[k.id]).map((k) => {
      const state = source.kernels[k.id];
      const v = kernelStatusView(state, source, installed[k.id], now);
      return {
        ...k,
        view: v,
        label: statusLabel(v, $t),
        count: state?.count ?? 0,
        cabinet: isDeviceRejected(state) ? webUrl : undefined
      };
    })
  );

  // Живой сводный статус для свёрнутого ряда: при двух ядрах побеждает более строгий
  // вариант (ошибка/предупреждение/черновик), при равенстве — выбранное вкладкой ядро
  const summaryStatus = $derived.by(() => {
    if (statusRows.length === 0) return null;
    let best = statusRows[0];
    let bestScore = STATUS_SEVERITY[best.view.variant];
    for (let i = 1; i < statusRows.length; i++) {
      const row = statusRows[i];
      const score = STATUS_SEVERITY[row.view.variant];
      if (score > bestScore || (score === bestScore && row.id === kernel)) {
        best = row;
        bestScore = score;
      }
    }
    return best;
  });

  // Порталируемое меню действий подписки (CFG2-02)
  const menuItems = $derived.by<ActionMenuItem[]>(() => {
    if (isMy) return [];
    const out: ActionMenuItem[] = [];
    if (source.enabled) {
      out.push({
        id: 'refresh',
        label: $t('cfg.nodes.btn_refresh'),
        icon: 'refresh',
        disabled: refreshing,
        testid: `nodes-refresh-${source.id}`,
        onclick: () => void refresh()
      });
    }
    out.push(
      {
        id: 'settings',
        label: $t('cfg.nodes.btn_settings'),
        icon: 'edit',
        testid: `nodes-settings-${source.id}`,
        onclick: () => (settingsOpen = true)
      },
      {
        id: 'diag',
        label: $t('cfg.nodes.btn_diag'),
        icon: 'info',
        testid: `nodes-diag-${source.id}`,
        onclick: () => (diagOpen = true)
      },
      { id: 'divider', divider: true },
      {
        id: 'delete',
        label: $t('cfg.nodes.btn_delete_source'),
        icon: 'delete',
        danger: true,
        testid: `nodes-delete-${source.id}`,
        onclick: () => void removeSource()
      }
    );
    return out;
  });

  // --- Узлы ---
  const items = $derived(nodesForKernel(source, kernel));
  const filtered = $derived(filterByName(items, query));
  const shown = $derived(filtered.slice(0, limit));
  const searchable = $derived(source.nodes.length > SEARCH_THRESHOLD);
  const emptyReason = $derived.by(() => {
    const v = kernelStatusView(source.kernels[kernel], source, installed[kernel], now);
    return v.variant === 'running' ? '' : statusLabel(v, $t);
  });

  async function toggleEnabled(e: Event) {
    const input = e.currentTarget as HTMLInputElement;
    const want = input.checked;
    toggling = true;
    try {
      await updateSource(source.id, { enabled: want });
    } catch (err) {
      input.checked = source.enabled;
      reportSourceError(err);
    } finally {
      toggling = false;
    }
  }

  async function refresh() {
    if (refreshing) return;
    refreshing = true;
    try {
      const outcome = await refreshSource(source.id);
      const toast = refreshToast(outcome);
      let message = $t(toast.key, toast.params);
      if (toast.extra) message += `; ${$t(toast.extra.key, toast.extra.params)}`;
      showToast(toast.kind, message);
      void loadSources();
    } catch (err) {
      reportSourceError(err);
    } finally {
      refreshing = false;
    }
  }

  async function toggleReveal() {
    if (revealedUrl !== null) {
      revealedUrl = null;
      return;
    }
    urlBusy = true;
    try {
      revealedUrl = await revealUrl(source.id);
    } catch (err) {
      reportSourceError(err);
    } finally {
      urlBusy = false;
    }
  }

  async function copyUrl() {
    urlBusy = true;
    try {
      const url = await revealUrl(source.id);
      await navigator.clipboard.writeText(url);
      showToast('success', $t('cfg.nodes.copied'));
    } catch (err) {
      reportSourceError(err);
    } finally {
      urlBusy = false;
    }
  }

  // Группы, которые станут пустыми после удаления (D-35): строка для подтверждения. Слой
  // маршрутизации недоступен (404 и любая другая ошибка) — подтверждение прежнее, без строки.
  async function emptyGroupsNote(kind: 'source' | 'node', id: string): Promise<string | undefined> {
    try {
      const impact = await fetchImpact(kind, id);
      const first = impact.empties[0];
      if (!first) return undefined;
      let note = $t('cfg.nodes.del_empty_group', { name: first.name });
      if (impact.empties.length > 1) {
        note += ' ' + $t('cfg.nodes.del_empty_more', { n: impact.empties.length - 1 });
      }
      return note;
    } catch {
      return undefined;
    }
  }

  async function removeSource() {
    const consequence = await emptyGroupsNote('source', source.id);
    const ok = await showConfirm({
      variant: 'danger',
      title: $t('cfg.nodes.delete_sub_title', { name: source.name }),
      message: $tp('cfg.nodes.delete_sub_body', source.nodes.length),
      consequence,
      extra: { component: DependentProfilesNote, props: { source: source.id } },
      confirmLabel: $t('cfg.nodes.delete_sub_btn'),
      cancelLabel: $t('cfg.nodes.cancel')
    });
    if (!ok) return;
    try {
      await deleteSource(source.id);
    } catch (err) {
      reportSourceError(err);
    }
  }

  function editNode(entryId: string) {
    lastEditId = entryId;
    editId = entryId;
  }

  async function removeNode(item: NodeItem) {
    const entryId = item.node.entry_id;
    if (!entryId) return;
    const consequence = await emptyGroupsNote('node', entryId);
    const ok = await showConfirm({
      variant: 'danger',
      title: $t('cfg.nodes.delete_node_title', { name: item.node.name }),
      message: $t('cfg.nodes.delete_node_body'),
      consequence,
      confirmLabel: $t('cfg.nodes.delete_node_btn'),
      cancelLabel: $t('cfg.nodes.cancel')
    });
    if (!ok) return;
    try {
      await deleteNode(entryId);
    } catch (err) {
      reportSourceError(err);
    }
  }

  function onQuery() {
    limit = PAGE_FIRST;
  }
</script>

<article
  class={['card card-rows source-card', { off, expanded }]}
  data-testid="nodes-source-{source.id}"
>
  <div class="sc-top">
    <div class="sc-head">
      <button
        type="button"
        class="sc-expand"
        aria-expanded={expanded}
        aria-controls="{uid}-list"
        data-testid="nodes-source-toggle-{source.id}"
        onclick={ontoggle}
      >
        <Icon name="chevron-right" size={16} class="chevron-turn" />
        <span class="sc-name">{displayName}</span>
      </button>
      <!-- Вид источника: у «Моих узлов» он совпадает с названием и не повторяется -->
      {#if kindLabel !== displayName}
        <span class="badge badge-neutral">{kindLabel}</span>
      {/if}
      {#if off}
        <span class="badge badge-neutral" data-testid="nodes-source-off-{source.id}">
          {$t('cfg.nodes.disabled')}
        </span>
      {/if}
      {#if expired}
        <span class="badge badge-danger" data-testid="nodes-source-expired-{source.id}">
          {$t('cfg.nodes.expired')}
        </span>
      {/if}
      <span class="sc-summary" data-testid="nodes-source-counts-{source.id}">{summary}</span>
      {#if !off && summaryStatus}
        <span class="sc-status" data-testid="nodes-source-status-{source.id}">
          <StatusBadge variant={summaryStatus.view.variant} label={summaryStatus.label} />
        </span>
      {/if}
      <div class="sc-controls">
        <Toggle
          class="sc-switch"
          checked={source.enabled}
          disabled={toggling || $applyRunning}
          aria-label={$t('cfg.nodes.source_enabled')}
          data-testid="nodes-enabled-{source.id}"
          onchange={toggleEnabled}
        />
        {#if !isMy}
          <ActionMenu
            testid="nodes-source-menu-{source.id}"
            ariaLabel={$t('cfg.nodes.source_menu_aria', { name: source.name })}
            items={menuItems}
          />
        {/if}
      </div>
    </div>
  </div>

  {#if expanded}
    <div
      class="sc-expanded"
      transition:slide={{ duration: DURATION.move, easing: easeOut }}
      id="{uid}-list"
    >
      {#if (!isMy && (meta || source.url_masked)) || statusRows.length > 0}
        <div class="sc-details">
          {#if !isMy && meta}
            <div class="sc-meta">
              {#if hasTraffic}
                <div class="sc-traffic" data-testid="nodes-traffic-{source.id}">
                  <span class="sc-meta-text">
                    {$t('cfg.nodes.traffic_used', {
                      used: formatBytes(used),
                      total: formatBytes(total)
                    })}
                  </span>
                  <div
                    class="sc-bar"
                    role="progressbar"
                    aria-label={$t('cfg.nodes.traffic_aria')}
                    aria-valuemin={0}
                    aria-valuemax={total}
                    aria-valuenow={Math.min(used, total)}
                    data-level={level}
                  >
                    <div class="sc-bar-fill level-{level}" style:width="{percent}%"></div>
                  </div>
                </div>
              {/if}
              {#if expireAt}
                <span
                  class={['sc-meta-text', { 'sc-expired': expired }]}
                  data-testid="nodes-expire-{source.id}"
                >
                  {$t('cfg.nodes.expires_on', { date: formatDate(expireAt) })}
                </span>
              {/if}
              {#if supportUrl || webUrl}
                <div class="sc-links">
                  {#if supportUrl}
                    <a
                      class="sc-link"
                      href={supportUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                      data-testid="nodes-support-{source.id}"
                    >
                      {$t('cfg.nodes.support')}
                    </a>
                  {/if}
                  {#if webUrl}
                    <a
                      class="sc-link"
                      href={webUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                      data-testid="nodes-cabinet-{source.id}"
                    >
                      {$t('cfg.nodes.cabinet')}
                    </a>
                  {/if}
                </div>
              {/if}
            </div>
          {/if}

          {#if !isMy && source.url_masked}
            <div class="sc-url-row">
              <code class="sc-url" data-testid="nodes-url-{source.id}">
                {revealedUrl ?? source.url_masked}
              </code>
              <div class="sc-url-actions">
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={urlBusy}
                  aria-pressed={revealedUrl !== null}
                  testid="nodes-url-reveal-{source.id}"
                  onclick={toggleReveal}
                >
                  <Icon name={revealedUrl !== null ? 'eye-off' : 'eye'} size={14} />
                  {revealedUrl !== null ? $t('cfg.nodes.hide') : $t('cfg.nodes.reveal')}
                </Button>
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={urlBusy}
                  testid="nodes-url-copy-{source.id}"
                  onclick={copyUrl}
                >
                  <Icon name="copy" size={14} />
                  {$t('cfg.nodes.copy')}
                </Button>
              </div>
            </div>
          {/if}

          {#if statusRows.length > 0}
            <ul class="sc-kernels" aria-label={$t('cfg.nodes.status_aria')}>
              {#each statusRows as row (row.id)}
                <li class="sc-kernel" data-testid="nodes-status-{source.id}-{row.id}">
                  <span class="sc-kernel-name">{row.name}</span>
                  <StatusBadge variant={row.view.variant} label={row.label} />
                  <span class={['sc-kernel-count', { 'sc-dim': off }]}>
                    · {$tp('cfg.nodes.nodes_count', row.count)}
                  </span>
                  {#if row.cabinet}
                    <a
                      class="sc-link"
                      href={row.cabinet}
                      target="_blank"
                      rel="noopener noreferrer"
                      data-testid="source-status-cabinet"
                    >
                      {$t('cfg.nodes.cabinet')}
                    </a>
                  {/if}
                </li>
              {/each}
            </ul>
          {/if}

          {#if !isMy && source.enabled}
            <div class="sc-immediate">
              <ImmediateMark />
            </div>
          {/if}
        </div>
      {/if}

      {#if !isMy && announce}
        <div class="sc-announce" data-testid="nodes-announce-{source.id}">
          <Icon name="info" size={16} class="sc-announce-icon" />
          <div class="sc-announce-body">
            <p class={['sc-announce-text', { clamped: announceLong && !announceOpen }]}>
              {announce}
            </p>
            {#if announceLong}
              <button
                type="button"
                class="sc-link-btn"
                onclick={() => (announceOpen = !announceOpen)}
              >
                {announceOpen ? $t('cfg.nodes.show_less') : $t('cfg.nodes.show_full')}
              </button>
            {/if}
          </div>
        </div>
      {/if}

      <div class="sc-list" data-testid="nodes-list-{source.id}">
        {#if source.nodes.length === 0}
          <p class="sc-empty" data-testid="nodes-empty-{source.id}">
            {#if isMy}
              {$t('cfg.nodes.my_empty')}
            {:else}
              {$t('cfg.nodes.no_nodes')}{emptyReason ? ` · ${emptyReason}` : ''}
            {/if}
          </p>
        {:else}
          {#if searchable}
            <Input
              type="search"
              bare
              clearable
              size="sm"
              class="sc-search"
              wrapperClass="sc-search-wrap"
              bind:value={query}
              placeholder={$t('cfg.nodes.search_placeholder')}
              ariaLabel={$t('cfg.nodes.search_placeholder')}
              testid="nodes-search-{source.id}"
              oninput={onQuery}
              onclear={onQuery}
            />
          {/if}
          {#if filtered.length === 0}
            <p class="sc-empty" data-testid="nodes-search-empty-{source.id}">
              {$t('cfg.nodes.search_empty')}
            </p>
          {:else}
            <ul class="sc-nodes">
              {#each shown as item (item.node.key)}
                <NodeRow
                  {item}
                  onedit={isMy ? editNode : undefined}
                  ondelete={isMy ? removeNode : undefined}
                />
              {/each}
            </ul>
            {#if filtered.length > limit}
              <div class="sc-more">
                <Button
                  variant="secondary"
                  size="sm"
                  testid="nodes-more-{source.id}"
                  onclick={() => (limit += PAGE_STEP)}
                >
                  {$t('cfg.nodes.show_more', { n: PAGE_STEP })}
                </Button>
              </div>
            {/if}
          {/if}
          {#if source.stubs > 0}
            <p class="sc-stubs">{$tp('cfg.nodes.stubs_unused', source.stubs)}</p>
          {/if}
        {/if}
      </div>
    </div>
  {/if}
</article>

{#if isMy}
  <NodeEditModal open={editId !== null} entryId={lastEditId} onclose={() => (editId = null)} />
{:else}
  <SourceSettingsModal open={settingsOpen} {source} onclose={() => (settingsOpen = false)} />
  <SourceDiagnosticsModal
    open={diagOpen}
    name={source.name}
    sourceId={source.id}
    {installed}
    initialKernel={kernel}
    onclose={() => (diagOpen = false)}
  />
{/if}

<style>
  .source-card {
    min-width: 0;
  }

  .source-card.expanded {
    grid-column: 1 / -1;
  }

  .sc-top {
    display: flex;
    align-items: center;
    min-width: 0;
    min-height: 56px;
    padding: var(--spacing-2-5) var(--card-pad);
  }

  .sc-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
    flex: 1 1 auto;
    min-width: 0;
  }

  .sc-expand {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-2);
    flex: 1 1 160px;
    min-width: 0;
    min-height: 32px;
    padding: 0;
    border: 0;
    background: transparent;
    color: var(--fg-primary);
    font: inherit;
    font-size: var(--font-size-base);
    font-weight: 600;
    line-height: 1.25;
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
  }

  .sc-expand :global(svg) {
    flex-shrink: 0;
  }

  .sc-name {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .source-card.off .sc-name {
    color: var(--fg-dim);
  }

  .sc-summary {
    font-size: var(--font-size-xs);
    line-height: 1.4;
    font-variant-numeric: tabular-nums;
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  .sc-status {
    display: inline-flex;
    align-items: center;
    min-width: 0;
  }

  .sc-controls {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-2);
    flex-shrink: 0;
    margin-left: auto;
  }

  :global(.sc-switch) {
    flex-shrink: 0;
  }

  .source-card.off .sc-summary,
  .sc-dim {
    color: var(--fg-dim);
  }

  .sc-expanded {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }

  .sc-details {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-3);
    min-width: 0;
    padding: var(--spacing-3) var(--card-pad);
    border-top: 1px solid var(--border);
  }

  .sc-immediate {
    display: flex;
    align-items: center;
    min-width: 0;
  }

  .sc-meta {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .sc-meta-text {
    font-size: var(--font-size-base);
    font-variant-numeric: tabular-nums;
    color: var(--fg-secondary);
  }

  .sc-expired {
    color: var(--danger);
  }

  .sc-traffic {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
  }

  .sc-bar {
    height: 6px;
    border-radius: var(--radius-full);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    overflow: hidden;
  }

  .sc-bar-fill {
    height: 100%;
    border-radius: var(--radius-full);
  }

  .level-normal {
    background: var(--accent);
  }

  .level-warning {
    background: var(--warning);
  }

  .level-full {
    background: var(--danger);
  }

  /* Объявление провайдера — полоса между деталями и списком, а не рамка внутри карточки */
  .sc-announce {
    display: flex;
    gap: var(--spacing-2);
    min-width: 0;
    padding: var(--spacing-3) var(--card-pad);
    border-top: 1px solid var(--border);
    background: var(--surface-tint);
    color: var(--fg-secondary);
  }

  .sc-announce :global(.sc-announce-icon) {
    flex-shrink: 0;
    margin-top: var(--spacing-0-5);
  }

  .sc-announce-body {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--spacing-1);
    min-width: 0;
  }

  .sc-announce-text {
    margin: 0;
    font-size: var(--font-size-base);
    overflow-wrap: anywhere;
    white-space: pre-line;
  }

  .sc-announce-text.clamped {
    display: -webkit-box;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    overflow: hidden;
  }

  .sc-links {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-2) var(--spacing-4);
  }

  .sc-link,
  .sc-link-btn {
    color: var(--accent);
    font-size: var(--font-size-base);
    text-decoration: none;
  }

  @media (hover: hover) {
    .sc-link:hover,
    .sc-link-btn:hover {
      text-decoration: underline;
    }
  }

  .sc-link-btn {
    padding: 0;
    border: 0;
    background: transparent;
    font: inherit;
    font-size: var(--font-size-xs);
    font-weight: 600;
    cursor: pointer;
    touch-action: manipulation;
  }

  .sc-url-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .sc-url {
    flex: 1 1 200px;
    min-width: 0;
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    overflow-wrap: anywhere;
    word-break: break-word;
  }

  .sc-url-actions {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-2);
  }

  .sc-kernels {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
  }

  .sc-kernel {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-1) var(--spacing-2);
    min-width: 0;
    font-size: var(--font-size-base);
    color: var(--fg-secondary);
  }

  .sc-kernel-name {
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-primary);
    min-width: 56px;
  }

  .sc-kernel-count {
    font-variant-numeric: tabular-nums;
  }

  /* Узлы — строки на всю ширину карточки, отделены от шапки линией */
  .sc-list {
    display: flex;
    flex-direction: column;
    min-width: 0;
    border-top: 1px solid var(--border);
  }

  .sc-list :global(.sc-search-wrap) {
    width: calc(100% - 2 * var(--card-pad));
    max-width: 360px;
    margin: var(--spacing-3) var(--card-pad) var(--spacing-1);
  }

  .sc-nodes :global(.node-row) {
    padding: var(--spacing-2-5) var(--card-pad);
  }

  .sc-nodes {
    list-style: none;
    margin: 0;
    padding: 0;
    min-width: 0;
  }

  .sc-empty,
  .sc-stubs {
    margin: 0;
    padding: var(--spacing-3) var(--card-pad);
    font-size: var(--font-size-base);
    color: var(--fg-dim);
    overflow-wrap: anywhere;
  }

  .sc-stubs {
    border-top: 1px solid var(--border);
    font-variant-numeric: tabular-nums;
  }

  .sc-more {
    display: flex;
    padding: var(--spacing-1) var(--card-pad) var(--spacing-3);
  }

  @media (pointer: coarse), (max-width: 768px) {
    .sc-expand,
    .sc-link-btn {
      min-height: 44px;
    }

    .sc-link {
      display: inline-flex;
      align-items: center;
      min-height: 44px;
    }
  }
</style>
