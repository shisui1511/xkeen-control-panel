<script lang="ts">
  import { t, currentLang, pluralize } from '../../i18n';
  import Icon from '../../lib/components/Icon.svelte';
  import Card from '../Card.svelte';
  import Section from '../Section.svelte';
  import type { SystemStats } from './SystemResourcesWidget.svelte';
  import { xkeenVersionLabel, type XKeenState } from '../../lib/xkeenState';

  let {
    systemStats,
    version,
    panelVersion,
    statsLastFetched,
    xkeenState = 'unknown',
    onOpenAbout
  }: {
    systemStats: SystemStats | null;
    version: string;
    panelVersion: string;
    statsLastFetched: string;
    /** Состояние XKeen: без установки вместо версии — «не установлен», вместо unknown — «—». */
    xkeenState?: XKeenState;
    onOpenAbout?: () => void;
  } = $props();

  const versionText = $derived.by(() => {
    const label = xkeenVersionLabel(xkeenState, version);
    return label.key ? $t(label.key) : (label.text ?? '');
  });

  const configLinesLabel = $derived(
    systemStats?.config_lines
      ? pluralize(
          systemStats.config_lines,
          $t('dash.info_lines_one', { count: String(systemStats.config_lines) }),
          $t('dash.info_lines_few', { count: String(systemStats.config_lines) }),
          $t('dash.info_lines_many', { count: String(systemStats.config_lines) }),
          $currentLang
        )
      : ''
  );
</script>

<div class="system-info-widget">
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
        <div class="info-row">
          <div class="lbl">{$t('dash.info_version')}</div>
          <div class="val" title={versionText}>{versionText}</div>
        </div>

        <div class="info-row">
          <div class="lbl">{$t('dash.info_version_panel')}</div>
          <div class="val" title={panelVersion}>{panelVersion}</div>
        </div>

        <div class="info-row">
          <div class="lbl">{$t('dash.info_platform')}</div>
          <div class="val" title={systemStats?.platform || '—'}>{systemStats?.platform || '—'}</div>
        </div>

        <div class="info-row">
          <div class="lbl">{$t('dash.info_kernel')}</div>
          <div class="val" title={systemStats?.kernel_version || '—'}>
            {systemStats?.kernel_version || '—'}
          </div>
        </div>

        <div class="info-row">
          <div class="lbl">{$t('dash.info_host')}</div>
          <div class="val" title={systemStats?.hostname || '—'}>{systemStats?.hostname || '—'}</div>
        </div>

        <div class="info-row">
          <div class="lbl">{$t('dash.info_ip')}</div>
          <div class="val" title={systemStats?.ip_interface || '—'}>
            {systemStats?.ip_interface || '—'}
          </div>
        </div>

        <div class="info-row">
          <div class="lbl">{$t('dash.info_timezone')}</div>
          <div class="val" title={systemStats?.timezone || '—'}>{systemStats?.timezone || '—'}</div>
        </div>

        <div class="info-row">
          <div class="lbl">{$t('dash.info_config')}</div>
          <div class="val config-val">
            <span class="config-path mono" title={systemStats?.config_path || '/opt/etc/xkeen/'}>
              {systemStats?.config_path || '/opt/etc/xkeen/'}
            </span>
            {#if systemStats?.config_lines}
              <!-- D-08: Soft muted line count badge instead of aggressive orange -->
              <span class="info-badge info-badge-muted" title={configLinesLabel}>
                {configLinesLabel}
              </span>
            {/if}
          </div>
        </div>

        <div class="info-row">
          <div class="lbl">{$t('dash.info_updated')}</div>
          <div class="val text-muted" title={statsLastFetched || '—'}>
            {statsLastFetched || '—'}
          </div>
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

  .mono {
    font-family: var(--font-family-mono);
  }

  .text-muted {
    color: var(--fg-secondary);
    font-size: var(--font-size-xs);
  }

  .config-val {
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
  }

  .config-path {
    overflow-wrap: anywhere;
  }

  /* D-08: Soft muted pill badge */
  .info-badge {
    display: inline-block;
    font-size: var(--font-size-xs);
    font-weight: 600;
    padding: var(--spacing-0-5) var(--spacing-2);
    border-radius: var(--radius-sm);
    font-family: var(--font-family-mono);
    letter-spacing: 0.02em;
    white-space: nowrap;
  }

  .info-badge-muted {
    background: var(--surface-tint);
    color: var(--fg-secondary);
    border: 1px solid var(--border);
  }
</style>
