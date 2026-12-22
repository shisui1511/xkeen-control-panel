<script lang="ts">
  import { t } from '../../i18n';
  import {
    capabilities,
    fetchCapabilities,
    showToast,
    mihomoOfflineReason,
    panelUnreachable,
    conflictVisible,
    isConflict,
    activeKernelName,
    runningKernels
  } from '../../stores';
  import { isServiceRestarting } from '../../lib/serviceGrace';
  import { serviceAction, switchKernel, notifySwitchOutcome } from '../../lib/serviceControl';
  import { panelNewVersion } from '../../lib/panelHealth';
  import { dnsWindowActive } from '../../lib/configDns';
  import ApiOffline from '../ApiOffline.svelte';
  import KernelConflictBanner from '../KernelConflictBanner.svelte';
  import DnsConfirmBanner from '../DnsConfirmBanner.svelte';
  import Button from '../Button.svelte';
  import Spinner from '../Spinner.svelte';

  type ActiveBanner =
    | 'panel-unreachable'
    | 'dns'
    | 'conflict'
    | 'panel-new-version'
    | 'service-restarting'
    | 'api-offline'
    | null;

  let { currentTab }: { currentTab: string } = $props();

  // Вкладки, которым нужен API Mihomo. «Трафик» под Xray показывает статистику Xray и сам
  // объясняет блоки только для Mihomo, поэтому при активном Xray в список не входит.
  const mihomoDependentTabs = $derived(
    $activeKernelName === 'xray'
      ? ['proxies', 'connections', 'rules']
      : ['proxies', 'connections', 'rules', 'traffic']
  );

  // Mihomo не установлен — страницы сами говорят об этом пустым состоянием со ссылкой на «Службы»
  const mihomoBannerEligible = $derived(
    mihomoDependentTabs.includes(currentTab) &&
      $capabilities !== null &&
      !$capabilities?.mihomo?.reachable &&
      $capabilities?.kernels?.mihomo?.installed !== false &&
      !$isConflict
  );

  const apiOfflineReason = $derived(
    $activeKernelName === 'xray' ? 'xray' : ($mihomoOfflineReason ?? 'api_down')
  );
  const apiOfflineCanStart = $derived($runningKernels.length === 0);

  // Единый приоритетный слот системных баннеров (<= 1 видимого баннера одновременно, шкала 1..6):
  // 1) panel-unreachable — связь с панелью потеряна;
  // 2) dns — тикающее окно подтверждения перехвата DNS;
  // 3) conflict — одновременно запущены два ядра;
  // 4) panel-new-version — панель обновилась, нужно перезагрузить страницу;
  // 5) service-restarting — идёт перезапуск службы на Mihomo-зависимой вкладке;
  // 6) api-offline — API Mihomo недоступен (кроме «Маршруты» и «Прокси», у которых своя плашка).
  const activeBanner = $derived.by<ActiveBanner>(() => {
    if ($panelUnreachable) return 'panel-unreachable';
    if ($dnsWindowActive) return 'dns';
    if ($conflictVisible) return 'conflict';
    if ($panelNewVersion) return 'panel-new-version';
    if (mihomoBannerEligible && $isServiceRestarting) return 'service-restarting';
    if (mihomoBannerEligible && currentTab !== 'rules' && currentTab !== 'proxies') {
      return 'api-offline';
    }
    return null;
  });

  async function startMihomoFromBanner() {
    try {
      const res = await switchKernel('mihomo');
      if (res.outcome !== 'switched') notifySwitchOutcome(res);
      await fetchCapabilities();
    } catch (e: unknown) {
      const err = e as { status?: number; message?: string } | null;
      if (err?.status === 401) return;
      showToast('error', err?.message || $t('app.error'));
    }
  }

  async function restartMihomoFromBanner() {
    try {
      await serviceAction('restart');
      showToast('success', $t('app.restart') + ' Mihomo...');
      await fetchCapabilities();
    } catch (e: unknown) {
      const err = e as { status?: number; message?: string } | null;
      if (err?.status === 401) return;
      showToast('error', err?.message || $t('app.error'));
    }
  }
</script>

<div
  class="system-banners-slot"
  data-testid="system-banners-slot"
  data-active-banner={activeBanner ?? 'none'}
>
  <!-- Постоянно смонтирован: сохраняет подписку startDns() и отложенный toast_pending на скрытой вкладке -->
  <DnsConfirmBanner visible={activeBanner === 'dns'} />

  {#if activeBanner === 'panel-unreachable'}
    <div class="panel-reconnect-banner" role="status" aria-live="polite">
      <Spinner size={16} />
      <span>{$t('service.panel_unreachable')}</span>
    </div>
  {:else if activeBanner === 'conflict'}
    <KernelConflictBanner />
  {:else if activeBanner === 'panel-new-version'}
    <div class="panel-reconnect-banner" role="status" aria-live="polite">
      <span>{$t('service.panel_new_version')}</span>
      <Button variant="secondary" size="sm" onclick={() => window.location.reload()}>
        {$t('service.panel_reload')}
      </Button>
    </div>
  {:else if activeBanner === 'service-restarting'}
    <div class="service-restarting-banner" role="status" aria-live="polite">
      <Spinner size={16} />
      <span>{$t('service.restarting_wait')}</span>
    </div>
  {:else if activeBanner === 'api-offline'}
    <div class="shell-banner-slot">
      <ApiOffline
        reason={apiOfflineReason}
        canStart={apiOfflineCanStart}
        onStart={startMihomoFromBanner}
        onRestart={restartMihomoFromBanner}
      />
    </div>
  {/if}
</div>

<style>
  .system-banners-slot[data-active-banner='dns'] {
    position: sticky;
    top: 0;
    z-index: calc(var(--z-sticky-banner) + 5);
  }

  .shell-banner-slot {
    margin: var(--spacing-4) max(var(--spacing-4), var(--safe-right)) 0
      max(var(--spacing-4), var(--safe-left));
  }

  .service-restarting-banner,
  .panel-reconnect-banner {
    margin: var(--spacing-4) max(var(--spacing-4), var(--safe-right)) 0
      max(var(--spacing-4), var(--safe-left));
    padding: var(--spacing-4);
    background: var(--accent-soft);
    border: 1px solid var(--accent);
    border-radius: var(--radius-md);
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--spacing-3);
    font-size: var(--font-size-base);
    line-height: var(--leading-normal);
    color: var(--fg-primary);
  }

  @media (max-width: 768px) {
    .system-banners-slot[data-active-banner='dns'] {
      top: var(--mhdr-total);
    }
  }
</style>
