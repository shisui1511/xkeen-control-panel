<script lang="ts">
  import { t } from '../../i18n';
  import Icon from '../../lib/components/Icon.svelte';
  import Badge from '../Badge.svelte';
  import Card from '../Card.svelte';
  import Section from '../Section.svelte';
  import type { SystemStats } from './SystemResourcesWidget.svelte';
  import { xkeenVersionLabel, type XKeenState } from '../../lib/xkeenState';

  let {
    systemStats,
    version,
    panelVersion,
    statsLastFetched: _statsLastFetched = '',
    xkeenState = 'unknown',
    onOpenAbout
  }: {
    systemStats: SystemStats | null;
    version: string;
    panelVersion: string;
    statsLastFetched?: string;
    /** Состояние XKeen: без установки вместо версии — «не установлен», вместо unknown — «—». */
    xkeenState?: XKeenState;
    onOpenAbout?: () => void;
  } = $props();

  const versionText = $derived.by(() => {
    const label = xkeenVersionLabel(xkeenState, version);
    return label.key ? $t(label.key) : (label.text ?? '—');
  });

  const deviceText = $derived(
    systemStats?.router_model || systemStats?.hostname || systemStats?.platform || '—'
  );
</script>

<div class="system-info-widget" data-testid="system-info-widget">
  <Section title={$t('dash.system_info')}>
    {#snippet meta()}
      {#if onOpenAbout}
        <button
          type="button"
          class="about-link"
          onclick={onOpenAbout}
          title={$t('dash.system_about_title')}
        >
          <Icon name="info" size={14} />
          <span>{$t('dash.system_about_btn')}</span>
        </button>
      {/if}
    {/snippet}

    <Card>
      <div class="info-rows">
        <div class="info-row" data-info-key="device">
          <div class="lbl">{$t('dash.info_device')}</div>
          <div class="val" title={deviceText}>{deviceText}</div>
        </div>

        <div class="info-row" data-info-key="wan">
          <div class="lbl">{$t('dash.info_wan_platform')}</div>
          <div class="val wan-val">
            {#if systemStats?.wan_status}
              <Badge
                variant="tag"
                tone={systemStats.wan_status === 'online' ? 'success' : 'neutral'}
              >
                {systemStats.wan_status}
              </Badge>
            {/if}
            {#if systemStats?.platform}
              <span class="mono" title={systemStats.platform}>{systemStats.platform}</span>
            {:else if !systemStats?.wan_status}
              <span>—</span>
            {/if}
          </div>
        </div>

        <div class="info-row" data-info-key="xkeen">
          <div class="lbl">{$t('dash.info_version')}</div>
          <div class="val" title={versionText}>{versionText}</div>
        </div>

        <div class="info-row" data-info-key="panel">
          <div class="lbl">{$t('dash.info_version_panel')}</div>
          <div class="val" title={panelVersion || '—'}>{panelVersion || '—'}</div>
        </div>
      </div>
    </Card>
  </Section>
</div>

<style>
  .system-info-widget {
    width: 100%;
  }

  /* Тихое действие в шапке секции: текст акцентного цвета без рамки */
  .about-link {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
    padding: var(--spacing-1) var(--spacing-2);
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--accent-text);
    font-family: inherit;
    font-size: var(--font-size-sm);
    font-weight: 600;
    cursor: pointer;
    transition: background-color var(--transition-fast);
  }

  @media (hover: hover) {
    .about-link:hover {
      background: var(--hover);
    }
  }

  .about-link:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }

  @media (max-width: 768px), (pointer: coarse) {
    .about-link {
      min-height: 44px;
      display: inline-flex;
      align-items: center;
    }
  }

  .info-rows {
    display: grid;
    grid-template-columns: 1fr;
    gap: 0;
  }

  .info-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-3);
    padding: var(--spacing-2-5) 0;
    border-bottom: 1px solid var(--border-light);
    border-right: 0;
    font-size: var(--font-size-sm);
  }

  .info-row:last-child {
    border-bottom: none;
    padding-bottom: 0;
  }

  .info-row:first-child {
    padding-top: 0;
  }

  .lbl {
    color: var(--fg-secondary);
    font-weight: 400;
    flex-shrink: 0;
  }

  .val {
    color: var(--fg-primary);
    font-weight: 400;
    text-align: right;
    font-variant-numeric: tabular-nums;
    word-break: break-word;
    overflow-wrap: anywhere;
    min-width: 0;
  }

  .wan-val {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    flex-wrap: wrap;
    gap: var(--spacing-1-5);
  }

  .mono {
    font-family: var(--font-family-mono);
  }
</style>
