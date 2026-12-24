<script lang="ts">
  import { pageIn, motion } from './lib/motion.svelte';
  import { t } from './i18n';
  import { activeKernelName, capabilities } from './stores';
  import { wizardView } from './lib/configWizard';
  import { pullToRefresh } from './lib/gestures';
  import { shellTelemetry } from './lib/shellTelemetry.svelte';
  import PageHeader from './PageHeader.svelte';
  import Badge from './components/Badge.svelte';
  import Button from './components/Button.svelte';
  import Icon from './lib/components/Icon.svelte';
  import Section from './components/Section.svelte';
  import DashboardPulse from './components/dashboard/DashboardPulse.svelte';
  import SetupChecklistCard from './components/dashboard/SetupChecklistCard.svelte';
  import UpdateBanner from './components/dashboard/UpdateBanner.svelte';
  import DashboardProblems from './components/dashboard/DashboardProblems.svelte';
  import ServiceStatusGroup from './components/dashboard/ServiceStatusGroup.svelte';
  import SystemResourcesWidget from './components/dashboard/SystemResourcesWidget.svelte';
  import TrafficTelemetryWidget from './components/dashboard/TrafficTelemetryWidget.svelte';
  import QuickActionsWidget from './components/dashboard/QuickActionsWidget.svelte';
  import SystemInfoWidget from './components/dashboard/SystemInfoWidget.svelte';

  let {
    onSwitchTab,
    onOpenAbout
  }: {
    onSwitchTab: (tab: string) => void;
    onOpenAbout: () => void;
  } = $props();

  // Сокет управления Mihomo настраивается в профиле ядра: карточка «Профили» вкладки
  // секций ядер раздела «Конфигурация»
  function openCoreProfiles() {
    onSwitchTab('config/cores');
  }

  function scrollToProblems() {
    document
      .querySelector('.dash-alerts')
      ?.scrollIntoView({ behavior: motion.reduced ? 'auto' : 'smooth', block: 'start' });
  }
</script>

<div
  class="container"
  data-testid="dashboard-page"
  in:pageIn
  {@attach pullToRefresh(shellTelemetry.handleRefresh)}
>
  <!-- Page header -->
  <PageHeader title={$t('dash.title')} subtitle={$t('dash.welcome')}>
    <Button
      variant="secondary"
      onclick={shellTelemetry.handleRefresh}
      loading={shellTelemetry.isRefreshing}
      disabled={shellTelemetry.isRefreshing}
      title={$t('app.refresh')}
    >
      <Icon name="refresh" size={14} />
      {$t('app.refresh')}
    </Button>
  </PageHeader>

  <DashboardPulse
    kernel={$activeKernelName ?? ''}
    kernelStatus={$activeKernelName === 'mihomo'
      ? shellTelemetry.serviceStatus.mihomo
      : $activeKernelName === 'xray'
        ? shellTelemetry.serviceStatus.xray
        : shellTelemetry.statusLoading
          ? 'loading'
          : 'not_installed'}
    xkeenInstalled={shellTelemetry.serviceStatus.xkeen !== 'not_installed'}
    problemCount={shellTelemetry.problemCount - (shellTelemetry.pulseCoversStep ? 1 : 0)}
    onShowProblems={scrollToProblems}
    {onSwitchTab}
  />

  <!-- Чек-лист первого запуска (149 D-27): карточка «Настроить VPN» для любого ядра по
       ответу сервера. До первого ответа, при сбое запроса, после «пройдено» и «Скрыть»
       card_visible нет, и не рисуется ничего -->
  {#if $wizardView?.card_visible}
    <SetupChecklistCard />
  {/if}

  <UpdateBanner />

  <DashboardProblems
    invalidConfig={shellTelemetry.systemStats?.invalid_config === true}
    diskFree={shellTelemetry.systemStats?.disk?.free ?? null}
    sslCertDays={shellTelemetry.systemStats?.ssl_cert_days ?? null}
    watchdogStatus={shellTelemetry.watchdogStatus}
    isWatchdogIncident={shellTelemetry.isWatchdogIncident}
    isResettingWatchdog={shellTelemetry.isResettingWatchdog}
    statusStale={shellTelemetry.statusError}
    isKernelCrashed={shellTelemetry.isKernelCrashed}
    isDiskLow={shellTelemetry.isDiskLow}
    isSSLExpiring={shellTelemetry.isSSLExpiring}
    nextStep={shellTelemetry.currentNextStep}
    nextStepKernelName={shellTelemetry.nextStepKernelName}
    pulseCoversStep={shellTelemetry.pulseCoversStep}
    setupActive={Boolean($wizardView?.card_visible || $wizardView?.auto_open)}
    onResetWatchdog={shellTelemetry.handleResetWatchdog}
    onRestartXkeen={shellTelemetry.restartXkeen}
    onMigrateMihomo={openCoreProfiles}
    {onSwitchTab}
  />

  <!-- Live Service Status cards (DASH-03) -->
  <!-- Dashboard 60/40 Layout Grid (DASH-01) -->
  <div class="dashboard-grid-scope">
    <div class="dashboard-layout-grid">
      <!-- Left Column (60%): Service Status, System Resources, Traffic Telemetry -->
      <div class="dash-col-left">
        <!-- Service Status Group (DASH-03) -->
        <div class="dash-section">
          <Section title={$t('dash.service_status')}>
            {#snippet meta()}
              {#if shellTelemetry.watchdogBadge}
                <div class="dash-watchdog-meta" title={$t(shellTelemetry.watchdogBadge.hintKey)}>
                  <span class="dash-watchdog-label">{$t('watchdog.section_title')}</span>
                  <Badge variant="tag" tone={shellTelemetry.watchdogBadge.tone}>
                    {$t(shellTelemetry.watchdogBadge.labelKey)}
                  </Badge>
                </div>
              {/if}
            {/snippet}
            <ServiceStatusGroup
              serviceStatus={shellTelemetry.serviceStatus}
              capabilities={$capabilities}
              xkeenVersion={shellTelemetry.xkeenVersion}
              statusLoading={shellTelemetry.statusLoading}
              statusError={shellTelemetry.statusError}
              staleLabel={shellTelemetry.staleBadgeText}
              staleTitle={shellTelemetry.staleBadgeTitle}
              onRefresh={shellTelemetry.fetchLiveStatus}
              onShowMihomoMigrateModal={openCoreProfiles}
            />
          </Section>
        </div>

        <!-- System Resources (DASH-01, DASH-04) -->
        <div class="dash-section">
          <SystemResourcesWidget
            systemStats={shellTelemetry.systemStats}
            sparklineData={shellTelemetry.sparklineData}
          />
        </div>

        <!-- Traffic & Network Telemetry (DASH-01) -->
        <div class="dash-section">
          <TrafficTelemetryWidget {onSwitchTab} />
        </div>
      </div>

      <!-- Right Column (40%): Quick Actions, System Info -->
      <div class="dash-col-right">
        <!-- Quick Actions (DASH-02) -->
        <div class="dash-section">
          <QuickActionsWidget />
        </div>

        <!-- System Info (DASH-04, D-08) -->
        <div class="dash-section">
          <SystemInfoWidget
            systemStats={shellTelemetry.systemStats}
            version={shellTelemetry.version}
            panelVersion={shellTelemetry.panelVersion}
            statsLastFetched={shellTelemetry.statsLastFetched}
            xkeenState={shellTelemetry.xkeenStateValue}
            {onOpenAbout}
          />
        </div>
      </div>
    </div>
  </div>
</div>

<style>
  /* Dashboard 60/40 Layout Grid (DASH-01) */
  /* Раскладка переключается по фактической ширине области контента
     (container query), а не по ширине окна браузера. Порог 940px:
     левой колонке нужно ~520px (виджеты используют minmax(180px,1fr)),
     правой — ~360px, плюс gap 24px. */
  .dashboard-grid-scope {
    container: dashgrid / inline-size;
  }

  .dashboard-layout-grid {
    display: grid;
    grid-template-columns: minmax(0, 1.4fr) minmax(0, 1fr);
    gap: var(--spacing-8) var(--spacing-6);
    align-items: start;
  }

  @container dashgrid (max-width: 940px) {
    .dashboard-layout-grid {
      grid-template-columns: 1fr;
      gap: var(--spacing-8);
    }
  }

  /* Fallback для движков без поддержки container queries: при окне
     <=1024px область контента заведомо уже 940px, оба правила совпадают. */
  @media (max-width: 1024px) {
    .dashboard-layout-grid {
      grid-template-columns: 1fr;
      gap: var(--spacing-8);
    }
  }

  /* Секции отделяются воздухом и заголовком, а не рамкой — отступ между ними больше. */
  .dash-col-left,
  .dash-col-right {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-8);
    min-width: 0;
  }

  .dash-section {
    width: 100%;
    min-width: 0;
  }

  .dash-watchdog-meta {
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
  }

  .dash-watchdog-label {
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-dim);
  }
</style>
