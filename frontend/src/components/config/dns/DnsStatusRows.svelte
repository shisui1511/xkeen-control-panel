<script lang="ts">
  import { t } from '../../../i18n';
  import type { DnsView } from '../../../lib/configDns';
  import type { DnsOwnerDisplay } from '../../../lib/dnsTakeoverController.svelte';

  let {
    view,
    ownerDisplay,
    kernelText,
    noGroups,
    upstreamsShown,
    upstreamsMore,
    showNodes
  }: {
    view: DnsView;
    ownerDisplay: DnsOwnerDisplay | null;
    kernelText: string;
    noGroups: boolean;
    upstreamsShown: string[];
    upstreamsMore: number;
    showNodes: boolean;
  } = $props();
</script>

<dl class="dns-grid">
  <div class="dns-row" data-testid="dns-row-owner">
    <dt class="form-label">{$t('cfg.dns.row_owner')}</dt>
    <dd>
      {#if ownerDisplay}
        <span>
          {ownerDisplay.prefix}{#if ownerDisplay.addr}<span class="dns-mono">
              {ownerDisplay.addr}
            </span>{ownerDisplay.suffix}{/if}
        </span>
      {/if}
    </dd>
  </div>
  <div class="dns-row" data-testid="dns-row-kernel">
    <dt class="form-label">{$t('cfg.dns.row_kernel')}</dt>
    <dd>{kernelText}</dd>
  </div>
  {#if view.group}
    <div class="dns-row" data-testid="dns-row-group">
      <dt class="form-label">{$t('cfg.dns.row_group')}</dt>
      <dd>
        {#if view.group.missing}
          <span class="warning-text dns-inline-warning">
            {$t('cfg.dns.group_missing', { name: view.group.name || view.group.id })}
          </span>
        {:else if !view.group.id}
          <span>
            {noGroups || view.blocks.includes('routing')
              ? $t('cfg.dns.group_none')
              : $t('cfg.dns.group_not_selected')}
          </span>
        {:else}
          <span class="dns-mono">{view.group.name || view.group.id}</span>
        {/if}
        <a class="dns-link" href="#/config/groups">{$t('cfg.dns.open_groups')}</a>
      </dd>
    </div>
  {/if}
  {#if view.upstreams.length > 0}
    <div class="dns-row" data-testid="dns-row-upstreams">
      <dt class="form-label">{$t('cfg.dns.row_upstreams')}</dt>
      <dd>
        <ul class="dns-list">
          {#each upstreamsShown as u, i (i)}
            <li class="dns-mono">{u}</li>
          {/each}
        </ul>
        {#if upstreamsMore > 0}
          <p class="dns-caption">{$t('cfg.dns.and_more', { n: upstreamsMore })}</p>
        {/if}
        {#if view.group && !view.group.missing && view.group.id}
          <p class="dns-caption">
            {$t('cfg.dns.upstreams_via', { group: view.group.name || view.group.id })}
          </p>
        {/if}
      </dd>
    </div>
  {/if}
  {#if showNodes}
    <div class="dns-row" data-testid="dns-row-nodes">
      <dt class="form-label">{$t('cfg.dns.row_nodes')}</dt>
      <dd>{$t('cfg.dns.nodes_value')}</dd>
    </div>
  {/if}
  <div class="dns-row" data-testid="dns-row-ipv6">
    <dt class="form-label">{$t('cfg.sec.f.ipv6')}</dt>
    <dd>{$t(view.ipv6 ? 'cfg.dns.ipv6_on' : 'cfg.dns.ipv6_off')}</dd>
  </div>
  <!-- Итог последней проверки показывает блок проверки резолва сразу под сеткой; строка
       сетки остаётся только для пустого состояния, чтобы итог и время не шли дважды -->
  {#if !view.last_check}
    <div class="dns-row" data-testid="dns-row-last-check">
      <dt class="form-label">{$t('cfg.dns.row_last_check')}</dt>
      <dd>{$t('cfg.dns.check_none')}</dd>
    </div>
  {/if}
</dl>

<style>
  /* Между заголовочной частью и сеткой — lg 24px: зазор карточки 16 + 8 */
  .dns-grid {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-4);
    margin: var(--spacing-2) 0 0;
    min-width: 0;
  }

  .dns-row {
    display: grid;
    grid-template-columns: minmax(0, 1.1fr) minmax(0, 2fr);
    gap: var(--spacing-2);
    min-width: 0;
  }

  .dns-row dt {
    margin: 0;
    min-width: 0;
  }

  .dns-row dd {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--spacing-1);
    margin: 0;
    min-width: 0;
    font-size: var(--font-size-base);
    line-height: 1.5;
    color: var(--fg-primary);
    overflow-wrap: anywhere;
  }

  .dns-mono {
    font-family: var(--font-family-mono);
    font-variant-numeric: tabular-nums;
    overflow-wrap: anywhere;
  }

  .dns-caption {
    margin: 0;
    font-size: var(--font-size-xs);
    line-height: 1.5;
    font-variant-numeric: tabular-nums;
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  .dns-link {
    display: inline;
    margin: 0;
    padding: 0;
    border: 0;
    background: none;
    font: inherit;
    color: var(--accent-text);
    text-decoration: underline;
    cursor: pointer;
  }

  .dns-inline-warning {
    margin: 0;
  }

  .dns-list {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
    margin: 0;
    padding: 0;
    list-style: none;
    min-width: 0;
  }

  @media (max-width: 768px) {
    .dns-row {
      grid-template-columns: minmax(0, 1fr);
    }
  }

  @media (pointer: coarse), (max-width: 768px) {
    .dns-link {
      display: inline-flex;
      align-items: center;
      min-height: 44px;
    }
  }
</style>
