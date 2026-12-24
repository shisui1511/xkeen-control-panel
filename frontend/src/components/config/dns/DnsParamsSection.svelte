<script lang="ts">
  import { t } from '../../../i18n';
  import Badge from '../../Badge.svelte';
  import Select from '../../Select.svelte';
  import Icon from '../../../lib/components/Icon.svelte';
  import DnsLocalZones from './DnsLocalZones.svelte';
  import type { DnsGroupOption } from '../../../lib/dnsTakeoverController.svelte';

  let {
    uid,
    open,
    paramsChanged,
    showEditWindowHint,
    windowSeconds,
    paramsLocked,
    availableGroups,
    selectedGroupId,
    groupMissing,
    missingGroupName,
    noGroups,
    groupNotSelected,
    zonesBuiltin,
    draftZones,
    ontoggle,
    onupdategroup,
    onupdatezones
  }: {
    uid: string;
    open: boolean;
    paramsChanged: boolean;
    showEditWindowHint: boolean;
    windowSeconds: number;
    paramsLocked: boolean;
    availableGroups: DnsGroupOption[];
    selectedGroupId: string;
    groupMissing: boolean;
    missingGroupName: string;
    noGroups: boolean;
    groupNotSelected: boolean;
    zonesBuiltin: string[];
    draftZones: string[];
    ontoggle: (open: boolean) => void;
    onupdategroup: (nextId: string) => void;
    onupdatezones: (nextZones: string[]) => void;
  } = $props();

  const groupSelectId = $derived(`${uid}-group`);
  const groupErrorId = $derived(`${uid}-group-error`);
  const groupNoneId = $derived(`${uid}-group-none`);
  const groupNotSelectedId = $derived(`${uid}-group-not-selected`);
  const groupHintId = $derived(`${uid}-group-hint`);

  const groupDescribedBy = $derived(
    [
      groupMissing
        ? groupErrorId
        : noGroups
          ? groupNoneId
          : groupNotSelected
            ? groupNotSelectedId
            : '',
      groupHintId
    ]
      .filter(Boolean)
      .join(' ')
  );
</script>

<details
  class="dns-params"
  data-testid="dns-params"
  {open}
  ontoggle={(e) => ontoggle(e.currentTarget.open)}
>
  <summary class="dns-params-summary" data-testid="dns-params-summary">
    <span class="dns-summary-label">
      <span class="dns-summary-chevron" aria-hidden="true">
        <Icon name="chevron-right" size={14} />
      </span>
      <span>{$t('cfg.dns.params')}</span>
    </span>
    {#if paramsChanged}
      <Badge tone="warning" variant="tag" testid="dns-params-changed">
        {$t('cfg.dns.changed_badge')}
      </Badge>
    {/if}
  </summary>

  <div class="dns-params-body">
    {#if showEditWindowHint}
      <p class="warning-text dns-params-warn" data-testid="dns-params-window-hint">
        <span class="icon-first-line" aria-hidden="true">
          <Icon name="warning" size={14} />
        </span>
        <span>{$t('cfg.dns.edit_window_hint', { seconds: String(windowSeconds) })}</span>
      </p>
    {/if}

    <div class="dns-field">
      <label class="form-label" for={groupSelectId}>{$t('cfg.dns.group_label')}</label>
      <Select
        id={groupSelectId}
        class={groupMissing ? 'input input-error' : 'input'}
        value={selectedGroupId}
        disabled={paramsLocked || availableGroups.length === 0}
        ariaDescribedby={groupDescribedBy}
        ariaInvalid={groupMissing}
        data-testid="dns-group-select"
        onchange={(e) => onupdategroup(e.currentTarget.value)}
      >
        {#if selectedGroupId === ''}
          <option value="" disabled>{$t('cfg.dns.group_not_selected')}</option>
        {/if}
        {#each availableGroups as g (g.id)}
          <option value={g.id}>{g.name}</option>
        {/each}
      </Select>
      {#if groupMissing}
        <p
          class="error-text dns-field-error"
          id={groupErrorId}
          role="alert"
          data-testid="dns-group-missing"
        >
          {$t('cfg.dns.group_missing', { name: missingGroupName })}
        </p>
      {:else if noGroups}
        <p class="warning-text dns-field-error" id={groupNoneId} data-testid="dns-group-none">
          {$t('cfg.dns.group_none')}
        </p>
      {:else if groupNotSelected}
        <p
          class="dns-caption dns-field-error"
          id={groupNotSelectedId}
          data-testid="dns-group-not-selected"
        >
          {$t('cfg.dns.group_not_selected')}
        </p>
      {/if}
      <p class="dns-caption" id={groupHintId} data-testid="dns-group-hint">
        {$t('cfg.dns.group_hint')}
        <a class="dns-link" href="#/config/groups">{$t('cfg.dns.open_groups')}</a>
      </p>
    </div>

    <DnsLocalZones
      builtin={zonesBuiltin}
      zones={draftZones}
      readonly={paramsLocked}
      onchange={onupdatezones}
    />
  </div>
</details>

<style>
  .dns-params {
    min-width: 0;
  }

  /* У summary с display: flex штатного маркера нет: признак раскрытия — свой шеврон,
     повёрнутый при [open]; маркер WebKit скрыт, чтобы не было двух */
  .dns-params-summary {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
    min-height: var(--spacing-8);
    font-size: var(--font-size-sm);
    font-weight: 600;
    line-height: 1.4;
    color: var(--fg-secondary);
    cursor: pointer;
    list-style: none;
  }

  .dns-params-summary::-webkit-details-marker {
    display: none;
  }

  /* Шеврон и подпись — одна группа с зазором xs 4px (одинаково у всех раскрытий) */
  .dns-summary-label {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1);
    min-width: 0;
  }

  .dns-summary-chevron {
    display: inline-flex;
    flex: none;
  }

  .dns-params[open] .dns-summary-chevron {
    transform: rotate(90deg);
  }

  @media (prefers-reduced-motion: no-preference) {
    .dns-summary-chevron {
      transition: transform var(--transition-fast);
    }
  }

  .dns-params-body {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-4);
    padding-top: var(--spacing-2);
    min-width: 0;
  }

  .warning-text.dns-params-warn {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-2);
    margin: 0;
    line-height: 1.5;
    font-variant-numeric: tabular-nums;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .dns-field {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
  }

  /* Подпись ↔ поле — sm 8px зазором колонки, как у поля проверки резолва */
  .dns-field .form-label {
    margin: 0;
  }

  .dns-field-error {
    margin: 0;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .dns-caption {
    margin: 0;
    font-size: var(--font-size-xs);
    line-height: 1.5;
    color: var(--fg-secondary);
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

  @media (pointer: coarse), (max-width: 768px) {
    .dns-params-summary,
    .dns-params :global(select),
    .dns-params :global(input:not([type='checkbox']):not([type='radio'])),
    .dns-params :global(button) {
      min-height: 44px;
    }

    .dns-link {
      display: inline-flex;
      align-items: center;
      min-height: 44px;
    }
  }
</style>
