<script lang="ts">
  import { t } from '../../i18n';
  import { capabilities, conflictVisible, isConflict, panelUnreachable } from '../../stores';
  import { panelNewVersion } from '../../lib/panelHealth';
  import { isServiceRestarting } from '../../lib/serviceGrace';
  import { dnsWindowActive } from '../../lib/configDns';
  import Button from '../Button.svelte';
  import ApiOffline from '../ApiOffline.svelte';
  import KernelConflictBanner from '../KernelConflictBanner.svelte';
  import DnsConfirmBanner from '../DnsConfirmBanner.svelte';

  let {
    currentTab,
    mihomoDependentTabs,
    apiOfflineReason,
    apiOfflineCanStart,
    onStartMihomo,
    onRestartMihomo
  }: {
    currentTab: string;
    mihomoDependentTabs: readonly string[];
    apiOfflineReason: 'xray' | 'not_running' | 'api_down';
    apiOfflineCanStart: boolean;
    onStartMihomo?: () => void | Promise<void>;
    onRestartMihomo?: () => void | Promise<void>;
  } = $props();
</script>

<!-- Единый приоритетный слот глобальных баннеров (<= 1 видимого баннера одновременно):
     1) $panelUnreachable  2) $conflictVisible  3) $dnsWindowActive (DnsConfirmBanner ниже)
     4) $panelNewVersion   5) операционный (serviceRestarting | ApiOffline) -->
{#if $panelUnreachable}
  <div
    class="panel-reconnect-banner"
    data-testid="panel-reconnect-banner"
    role="status"
    aria-live="polite"
  >
    <span class="spinner" aria-hidden="true"></span>
    <span>{$t('service.panel_unreachable')}</span>
  </div>
{:else if $conflictVisible}
  <KernelConflictBanner />
{:else if !$dnsWindowActive && $panelNewVersion}
  <div
    class="panel-reconnect-banner"
    data-testid="panel-reconnect-banner"
    role="status"
    aria-live="polite"
  >
    <span>{$t('service.panel_new_version')}</span>
    <Button variant="secondary" size="sm" onclick={() => window.location.reload()}>
      {$t('service.panel_reload')}
    </Button>
  </div>
{:else if !$dnsWindowActive && mihomoDependentTabs.includes(currentTab) && $capabilities !== null && !$capabilities?.mihomo?.reachable && $capabilities?.kernels?.mihomo?.installed !== false && !$isConflict}
  {#if $isServiceRestarting}
    <div class="service-restarting-banner" role="status" aria-live="polite">
      <span class="spinner" aria-hidden="true"></span>
      <span>{$t('service.restarting_wait')}</span>
    </div>
  {:else if currentTab !== 'rules' && currentTab !== 'proxies'}
    <!-- «Правила» работают без API Mihomo (пометка на странице), «Прокси» сама объясняет
         состояние ядра плашкой, «Трафика» под Xray нет в mihomoDependentTabs -->
    <div class="shell-banner-slot">
      <ApiOffline
        reason={apiOfflineReason}
        canStart={apiOfflineCanStart}
        onStart={onStartMihomo}
        onRestart={onRestartMihomo}
      />
    </div>
  {/if}
{/if}

<!-- Постоянно смонтирован вне веток {#if}: подписка startDns()/SSE и защита скрытой вкладки
     (docHidden + visibilitychange + отложенный outcomeSeenDns()) никогда не прерываются -->
<DnsConfirmBanner suppressed={$panelUnreachable || $conflictVisible} />

<style>
  .shell-banner-slot {
    margin: var(--spacing-3) var(--spacing-4) 0;
  }

  .service-restarting-banner,
  .panel-reconnect-banner {
    margin: var(--spacing-3) var(--spacing-4) 0;
    padding: var(--spacing-3) var(--spacing-4);
    background: var(--accent-soft);
    border: 1px solid var(--accent);
    border-radius: var(--radius-md);
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--spacing-3);
    font-size: var(--font-size-base);
    color: var(--fg-primary);
    overflow-wrap: anywhere;
  }
</style>
