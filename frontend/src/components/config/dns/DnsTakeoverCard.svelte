<script lang="ts">
  import { onDestroy } from 'svelte';
  import { t } from '../../../i18n';
  import Badge from '../../Badge.svelte';
  import Button from '../../Button.svelte';
  import Skeleton from '../../Skeleton.svelte';
  import Icon from '../../../lib/components/Icon.svelte';
  import DnsTakeoverSteps from './DnsTakeoverSteps.svelte';
  import DnsResolveCheck from './DnsResolveCheck.svelte';
  import DnsOutcomeNote from './DnsOutcomeNote.svelte';
  import DnsLegacyNote from './DnsLegacyNote.svelte';
  import DnsStatusRows from './DnsStatusRows.svelte';
  import DnsParamsSection from './DnsParamsSection.svelte';
  import ImmediateMark from '../ImmediateMark.svelte';
  import { dnsKernelTitle, type DnsBlock } from '../../../lib/configDns';
  import { createDnsTakeoverController } from '../../../lib/dnsTakeoverController.svelte';
  import { routingView, loadRouting } from '../../../lib/configRouting';
  import type { CoreKernel } from '../../../lib/configCores';

  // Карточка «Перехват DNS роутера» (DNSF-02, CFG2-03): одна на оба ядра, ограничена
  // var(--form-max-w). Вся реактивная логика и вызовы перехвата живут в
  // dnsTakeoverController.svelte.ts; строки состояния — в DnsStatusRows, параметры
  // черновика — в DnsParamsSection.
  let {
    currentKernel,
    onopenform
  }: {
    /** Ядро выбранной вкладки. */
    currentKernel: CoreKernel;
    /** Открыть карточку секции DNS выбранного ядра (ссылка «К форме DNS»). */
    onopenform?: () => void;
  } = $props();

  const uid = $props.id();
  const titleId = `${uid}-title`;

  const ctrl = createDnsTakeoverController({
    getCurrentKernel: () => currentKernel,
    getRoutingView: () => $routingView,
    onLoadRouting: () => void loadRouting()
  });

  onDestroy(() => {
    ctrl.dispose();
  });

  // Список групп загружается при открытых параметрах, если вкладка «Группы» ещё не открывалась
  $effect(() => {
    if (ctrl.paramsOpen && $routingView === null) {
      ctrl.ensureRoutingLoaded();
    }
  });

  const blockId = (b: DnsBlock): string => `${uid}-block-${b}`;
  const describedBy = $derived(
    ctrl.blocks.length > 0 ? ctrl.blocks.map(blockId).join(' ') : undefined
  );

  let checkRef = $state<ReturnType<typeof DnsResolveCheck>>();
</script>

<section class="card dns-card" aria-labelledby={titleId} data-testid="dns-takeover-card">
  <div class="dns-head">
    <div class="dns-head-text">
      <div class="dns-title-row">
        <h3 class="dns-title" id={titleId}>{$t('cfg.dns.title')}</h3>
        <ImmediateMark />
      </div>
      <p class="dns-caption">{$t('cfg.dns.subtitle')}</p>
    </div>
    {#if ctrl.view && ctrl.dnsState && ctrl.badgeKey}
      <div class="dns-tags">
        <Badge
          tone={ctrl.badgeTone}
          variant="tag"
          testid="dns-state-badge"
          data-badge={ctrl.badgeKey}
        >
          {$t(`cfg.dns.state.${ctrl.badgeKey}`)}
        </Badge>
        {#if ctrl.showKernelBadge}
          <Badge tone="emphasis" variant="tag" testid="dns-kernel-badge">
            {dnsKernelTitle(ctrl.view.kernel)}
          </Badge>
        {/if}
      </div>
    {/if}
  </div>

  {#if ctrl.view === null && ctrl.loadError}
    <div class="alert alert-error dns-alert" role="alert" data-testid="dns-load-error">
      <span class="icon-first-line" aria-hidden="true"><Icon name="warning" size={16} /></span>
      <div class="dns-alert-body">
        <span>{$t('cfg.dns.load_error')}</span>
        <Button
          variant="secondary"
          ariaLabel={$t('cfg.dns.load_retry_aria')}
          data-testid="dns-load-retry"
          onclick={() => ctrl.retryLoad()}
        >
          {$t('cfg.load_error_retry')}
        </Button>
      </div>
    </div>
  {:else if ctrl.view === null}
    <div class="dns-skeleton" aria-hidden="true">
      <Skeleton type="rect" height="56px" />
      <Skeleton type="rect" height="56px" />
    </div>
  {:else}
    <!-- Зоны role="status" стоят постоянно, меняется только содержимое: область, вставленная
         в DOM сразу с текстом, часть скринридеров не объявляет -->
    <p
      class={['warning-text dns-stale', { 'sr-only': !ctrl.stale }]}
      role="status"
      data-testid="dns-stale"
    >
      {#if ctrl.stale}
        <span class="icon-first-line" aria-hidden="true"><Icon name="warning" size={14} /></span>
        <span>
          {$t('cfg.dns.stale_error')}
          <button
            type="button"
            class="dns-link"
            aria-label={$t('cfg.dns.stale_retry_aria')}
            data-testid="dns-stale-retry"
            onclick={() => ctrl.retryLoad()}
          >
            {$t('cfg.load_error_retry')}
          </button>
        </span>
      {/if}
    </p>
    <p
      class={['dns-caption', { 'sr-only': !ctrl.otherKernel }]}
      role="status"
      data-testid="dns-other-kernel"
    >
      {ctrl.otherKernel
        ? $t('cfg.dns.other_kernel', {
            kernel: dnsKernelTitle(ctrl.view.kernel),
            current: dnsKernelTitle(currentKernel)
          })
        : ''}
    </p>

    <p
      class="dns-status"
      role="status"
      aria-live={ctrl.view.state === 'window' ? 'off' : 'polite'}
      data-testid="dns-state"
      data-state={ctrl.view.state}
    >
      {ctrl.statusText}
    </p>

    {#if ctrl.blocks.length > 0}
      <ul class="dns-blocks">
        {#each ctrl.blocks as b (b)}
          <li class="warning-text dns-block" id={blockId(b)} data-testid="dns-block-{b}">
            <span class="icon-first-line" aria-hidden="true">
              <Icon name="warning" size={14} />
            </span>
            <span class="dns-block-text">
              {ctrl.blockText(b, ctrl.view)}
              {#if b === 'section' && onopenform}
                <button
                  type="button"
                  class="dns-link"
                  data-testid="dns-open-form"
                  onclick={() => onopenform?.()}
                >
                  {$t('cfg.dns.open_dns_form')}
                </button>
              {:else if b === 'group' || b === 'routing'}
                <a class="dns-link" href="#/config/groups" data-testid="dns-open-groups">
                  {$t('cfg.dns.open_groups')}
                </a>
              {/if}
            </span>
          </li>
        {/each}
      </ul>
    {/if}

    {#if ctrl.view.state !== 'unavailable' && ctrl.view.state !== 'applying'}
      <DnsLegacyNote view={ctrl.view} onaction={() => ctrl.markFailureSeen()} />
      <DnsOutcomeNote
        outcome={ctrl.shownOutcome}
        state={ctrl.view.state}
        waitingReason={ctrl.view.waiting_reason}
        kernel={ctrl.view.kernel}
      />
    {/if}

    {#if ctrl.showSteps && ctrl.view.state !== 'unavailable'}
      <DnsTakeoverSteps
        steps={ctrl.view.steps}
        failure={ctrl.stepsFailure}
        kind={ctrl.stepsKind}
        oncheck={() => checkRef?.focus()}
      />
    {/if}

    {#if ctrl.view.state === 'unavailable'}
      <div class="dns-unavailable" data-testid="dns-unavailable">
        <span class="icon-first-line" aria-hidden="true"><Icon name="info" size={16} /></span>
        <div class="dns-unavailable-text">
          <p class="dns-body">{$t('cfg.dns.unavailable_body')}</p>
          {#if ctrl.view.unavailable_reason}
            <p class="dns-caption dns-mono" data-testid="dns-unavailable-reason">
              {ctrl.view.unavailable_reason}
            </p>
          {/if}
        </div>
      </div>
    {:else}
      <DnsStatusRows
        view={ctrl.view}
        ownerDisplay={ctrl.ownerDisplay}
        kernelText={ctrl.kernelText}
        noGroups={ctrl.noGroups}
        upstreamsShown={ctrl.upstreamsShown}
        upstreamsMore={ctrl.upstreamsMore}
        showNodes={ctrl.showNodes}
      />

      <DnsResolveCheck bind:this={checkRef} view={ctrl.view} />

      <DnsParamsSection
        {uid}
        open={ctrl.paramsOpen}
        paramsChanged={Boolean(ctrl.view.params_changed)}
        showEditWindowHint={ctrl.showEditWindowHint}
        windowSeconds={ctrl.windowSeconds}
        paramsLocked={ctrl.paramsLocked}
        availableGroups={ctrl.availableGroups}
        selectedGroupId={ctrl.selectedGroupId}
        groupMissing={ctrl.groupMissing}
        missingGroupName={ctrl.groupTarget.missing}
        noGroups={ctrl.noGroups}
        groupNotSelected={ctrl.groupNotSelected}
        zonesBuiltin={ctrl.view.zones_builtin}
        draftZones={ctrl.draftZones}
        ontoggle={(isOpen) => ctrl.setParamsOpen(isOpen)}
        onupdategroup={(nextId) => ctrl.updateGroup(nextId)}
        onupdatezones={(nextZones) => ctrl.updateZones(nextZones)}
      />

      <div class="dns-foot">
        {#if ctrl.view.state === 'off'}
          <div class="dns-actions">
            <Button
              variant="primary"
              disabled={ctrl.enableBlocked}
              loading={ctrl.pending}
              ariaDescribedby={describedBy}
              data-testid="dns-enable"
              onclick={() => void ctrl.enable()}
            >
              {$t('cfg.dns.enable_btn')}
            </Button>
          </div>
        {:else if ctrl.view.state === 'on' || ctrl.view.state === 'waiting'}
          <div class="dns-actions">
            <Button
              variant="secondary"
              disabled={ctrl.disableBlocked}
              loading={ctrl.pending}
              ariaDescribedby={describedBy}
              data-testid="dns-disable"
              onclick={() => void ctrl.disable()}
            >
              {$t('cfg.dns.disable_btn')}
            </Button>
          </div>
        {/if}
        <p class="dns-note">
          <span class="icon-first-line" aria-hidden="true"><Icon name="info" size={14} /></span>
          <span>{$t('cfg.dns.firmware_note')}</span>
        </p>
        <p class="dns-note">
          <span class="icon-first-line" aria-hidden="true"><Icon name="info" size={14} /></span>
          <span>{$t('cfg.dns.scope_note')}</span>
        </p>
      </div>
    {/if}
  {/if}
</section>

<style>
  .dns-card {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-4);
    width: 100%;
    max-width: var(--form-max-w);
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .dns-head {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-start;
    justify-content: space-between;
    gap: var(--spacing-2) var(--spacing-4);
    min-width: 0;
  }

  .dns-head-text {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
    flex: 1 1 240px;
    min-width: 0;
  }

  .dns-title-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .dns-title {
    margin: 0;
    font-size: var(--font-size-lg);
    font-weight: 600;
    line-height: 1.2;
    color: var(--fg-primary);
  }

  .dns-tags {
    display: inline-flex;
    flex-wrap: wrap;
    gap: var(--spacing-1);
  }

  .dns-caption {
    margin: 0;
    font-size: var(--font-size-xs);
    line-height: 1.5;
    color: var(--fg-secondary);
    overflow-wrap: anywhere;
  }

  .dns-status,
  .dns-body {
    margin: 0;
    font-size: var(--font-size-base);
    line-height: 1.5;
    font-variant-numeric: tabular-nums;
    color: var(--fg-primary);
    overflow-wrap: anywhere;
  }

  .dns-mono {
    font-family: var(--font-family-mono);
    overflow-wrap: anywhere;
  }

  .dns-skeleton {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
  }

  /* Текст в .alert — Body 14/400 (у .alert проекта 13px) */
  .dns-alert {
    margin: 0;
    min-width: 0;
    gap: var(--spacing-2);
    padding: var(--spacing-2) var(--spacing-4);
    font-size: var(--font-size-base);
    line-height: 1.5;
  }

  .dns-alert-body {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .dns-blocks {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .warning-text.dns-block {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-2);
    margin: 0;
    line-height: 1.5;
  }

  .dns-block-text {
    min-width: 0;
    overflow-wrap: anywhere;
    line-height: 1.5;
  }

  .dns-block-text .dns-link {
    line-height: inherit;
  }

  .warning-text.dns-stale {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-2);
    margin: 0;
    line-height: 1.5;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .dns-link {
    display: inline;
    margin: 0 0 0 var(--spacing-1);
    padding: 0;
    border: 0;
    background: none;
    font: inherit;
    color: var(--accent-text);
    text-decoration: underline;
    cursor: pointer;
  }

  .dns-unavailable {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-2);
    padding: var(--spacing-8) 0;
    color: var(--fg-secondary);
    min-width: 0;
  }

  .dns-unavailable-text {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .dns-foot {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    padding-top: var(--spacing-2);
    min-width: 0;
  }

  .dns-actions {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-2);
  }

  .dns-note {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-1);
    margin: 0;
    font-size: var(--font-size-xs);
    line-height: 1.5;
    color: var(--fg-secondary);
    min-width: 0;
    overflow-wrap: anywhere;
  }

  @media (max-width: 768px) {
    .dns-actions :global(button) {
      flex: 1 1 auto;
    }
  }

  @media (pointer: coarse), (max-width: 768px) {
    .dns-actions :global(button),
    .dns-alert-body :global(button) {
      min-height: 44px;
    }

    .dns-link {
      display: inline-flex;
      align-items: center;
      min-height: 44px;
    }
  }

  @media (max-width: 480px) {
    .dns-actions :global(button) {
      flex: 1 1 100%;
    }

    .dns-block-text .dns-link {
      display: block;
      margin: var(--spacing-1) 0 0 0;
      line-height: inherit;
    }
  }
</style>
