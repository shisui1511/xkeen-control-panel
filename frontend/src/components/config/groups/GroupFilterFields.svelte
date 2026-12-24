<script lang="ts">
  import { t } from '../../../i18n';
  import Button from '../../Button.svelte';
  import Checkbox from '../../Checkbox.svelte';
  import Input from '../../Input.svelte';
  import Select from '../../Select.svelte';
  import type { GroupMode, GroupView, Member } from '../../../lib/configRouting';
  import { PAGE_FIRST, PAGE_STEP, SEARCH_THRESHOLD } from '../../../lib/nodesView';
  import { targetLabel } from '../../../lib/routingView';

  export interface SourceOption {
    id: string;
    label: string;
  }

  export interface NodeOption {
    ref: string;
    name: string;
    source: string;
  }

  let {
    uid,
    mode,
    groupId,
    groups,
    expert,
    allSources = $bindable(true),
    sourceIds = $bindable<string[]>([]),
    includeText = $bindable(''),
    excludeText = $bindable(''),
    picks = $bindable<string[]>([]),
    members = $bindable<Member[]>([]),
    reserve = $bindable(''),
    addValue = $bindable(''),
    pickQuery = $bindable(''),
    pickLimit = $bindable(PAGE_FIRST),
    sourceList,
    allNodes,
    filterErrors,
    cycleError,
    reserveError,
    onclearcycle,
    onclearreserve
  }: {
    uid: string;
    mode: GroupMode;
    groupId: string;
    groups: GroupView[];
    expert: boolean;
    allSources: boolean;
    sourceIds: string[];
    includeText: string;
    excludeText: string;
    picks: string[];
    members: Member[];
    reserve: string;
    addValue: string;
    pickQuery: string;
    pickLimit: number;
    sourceList: SourceOption[];
    allNodes: NodeOption[];
    filterErrors: Record<string, string>;
    cycleError: string;
    reserveError: string;
    onclearcycle: () => void;
    onclearreserve: () => void;
  } = $props();

  const filteredNodes = $derived.by(() => {
    const q = pickQuery.trim().toLowerCase();
    return q === '' ? allNodes : allNodes.filter((n) => n.name.toLowerCase().includes(q));
  });
  const shownNodes = $derived(filteredNodes.slice(0, pickLimit));
  const searchableNodes = $derived(allNodes.length > SEARCH_THRESHOLD);

  const addOptions = $derived.by(() => {
    const opts: { value: string; label: string; disabled?: boolean }[] = [
      { value: '', label: $t('cfg.groups.add_member'), disabled: true }
    ];
    for (const g of groups) {
      if (g.id === groupId) continue;
      if (members.some((m) => m.kind === 'group' && m.id === g.id)) continue;
      opts.push({ value: `group:${g.id}`, label: $t('cfg.groups.member_group', { name: g.name }) });
    }
    if (!members.some((m) => m.kind === 'direct')) opts.push({ value: 'direct', label: 'DIRECT' });
    if (!members.some((m) => m.kind === 'reject')) opts.push({ value: 'reject', label: 'REJECT' });
    return opts;
  });

  function memberName(m: Member): string {
    return targetLabel($t, m, groups);
  }

  function onAddMember(e: Event & { currentTarget: HTMLSelectElement }) {
    const v = e.currentTarget.value;
    if (v === '') return;
    const m: Member = v.startsWith('group:') ? { kind: 'group', id: v.slice(6) } : { kind: v };
    members = [...members, m];
    addValue = '';
    onclearcycle();
  }

  function moveMember(i: number, delta: number) {
    const j = i + delta;
    if (j < 0 || j >= members.length) return;
    const next = [...members];
    [next[i], next[j]] = [next[j], next[i]];
    members = next;
  }

  function removeMember(i: number) {
    members = members.filter((_, k) => k !== i);
    onclearcycle();
  }

  function toggleAllSources(e: Event) {
    const on = (e.currentTarget as HTMLInputElement).checked;
    allSources = on;
    // Снятая отметка «Все источники» начинает с полного набора, а не с пустого
    if (!on && sourceIds.length === 0) sourceIds = sourceList.map((s) => s.id);
  }

  function toggleSource(id: string, on: boolean) {
    sourceIds = on ? [...sourceIds.filter((x) => x !== id), id] : sourceIds.filter((x) => x !== id);
  }

  function togglePick(ref: string, on: boolean) {
    picks = on ? [...picks.filter((x) => x !== ref), ref] : picks.filter((x) => x !== ref);
  }

  function onPickQuery(e: Event) {
    pickQuery = (e.currentTarget as HTMLInputElement).value;
    pickLimit = PAGE_FIRST;
  }
</script>

<fieldset class="gm-set">
  <legend class="form-label">
    {mode === 'fallback' ? $t('cfg.groups.field_primary') : $t('cfg.groups.members_title')}
  </legend>

  <div class="gm-field">
    <Checkbox
      testid="group-sources-all"
      checked={allSources}
      onchange={toggleAllSources}
      label={$t('cfg.groups.sources_all')}
      class="gm-check"
    />
    {#if !allSources}
      <div
        class="gm-checks"
        role="group"
        aria-label={$t('cfg.groups.field_sources')}
        data-testid="group-sources"
      >
        {#each sourceList as s (s.id)}
          <Checkbox
            checked={sourceIds.includes(s.id)}
            onchange={(e) => toggleSource(s.id, e.currentTarget.checked)}
            label={s.label}
            class="gm-check"
          />
        {/each}
      </div>
    {/if}
  </div>

  <div class="gm-field">
    <label class="form-label" for="{uid}-include">
      {$t('cfg.groups.field_include')}
      {#if expert}<span class="gm-tag">{$t('cfg.groups.regex_label')}</span>{/if}
    </label>
    <textarea
      id="{uid}-include"
      name="{uid}-include"
      class="input input-mono gm-mono"
      rows="2"
      spellcheck="false"
      autocomplete="off"
      autocapitalize="off"
      bind:value={includeText}
      aria-describedby={filterErrors.include ? `${uid}-include-error` : `${uid}-subs-hint`}
      data-testid="group-include"></textarea>
    {#if filterErrors.include}
      <span class="error-text" id="{uid}-include-error">{filterErrors.include}</span>
    {/if}
  </div>

  <div class="gm-field">
    <label class="form-label" for="{uid}-exclude">
      {$t('cfg.groups.field_exclude')}
      {#if expert}<span class="gm-tag">{$t('cfg.groups.regex_label')}</span>{/if}
    </label>
    <textarea
      id="{uid}-exclude"
      name="{uid}-exclude"
      class="input input-mono gm-mono"
      rows="2"
      spellcheck="false"
      autocomplete="off"
      autocapitalize="off"
      bind:value={excludeText}
      aria-describedby={filterErrors.exclude ? `${uid}-exclude-error` : `${uid}-subs-hint`}
      data-testid="group-exclude"></textarea>
    {#if filterErrors.exclude}
      <span class="error-text" id="{uid}-exclude-error">{filterErrors.exclude}</span>
    {/if}
    {#if !expert}
      <p class="gm-hint" id="{uid}-subs-hint">{$t('cfg.groups.subs_hint')}</p>
    {:else}
      <p class="gm-hint" id="{uid}-subs-hint">{$t('cfg.groups.regex_label')}</p>
    {/if}
  </div>

  <div class="gm-field">
    <span class="form-label" id="{uid}-picks-label">{$t('cfg.groups.field_picks')}</span>
    {#if searchableNodes}
      <Input
        id="{uid}-picks-search"
        name="{uid}-picks-search"
        bare
        clearable
        type="search"
        wrapperClass="gm-search"
        bind:value={pickQuery}
        placeholder={$t('cfg.groups.picks_search')}
        ariaLabel={$t('cfg.groups.picks_search')}
        testid="group-picks-search"
        oninput={onPickQuery}
        onclear={() => (pickLimit = PAGE_FIRST)}
      />
    {/if}
    <div
      class="gm-checks gm-scroll"
      role="group"
      aria-labelledby="{uid}-picks-label"
      data-testid="group-picks"
    >
      {#each shownNodes as n (n.ref)}
        <Checkbox
          checked={picks.includes(n.ref)}
          onchange={(e) => togglePick(n.ref, e.currentTarget.checked)}
          label={n.name}
          class="gm-check"
        />
      {/each}
      {#if filteredNodes.length > pickLimit}
        <div>
          <Button variant="secondary" size="sm" onclick={() => (pickLimit += PAGE_STEP)}>
            {$t('cfg.groups.show_more', { n: PAGE_STEP })}
          </Button>
        </div>
      {/if}
    </div>
    {#if picks.length === 0}
      <p class="gm-hint">{$t('cfg.groups.picks_none')}</p>
    {/if}
  </div>

  {#if mode === 'manual'}
    <div class="gm-field" data-testid="group-members">
      <span class="form-label" id="{uid}-members-label">{$t('cfg.groups.field_members')}</span>
      {#if members.length > 0}
        <ul class="gm-members" aria-labelledby="{uid}-members-label">
          {#each members as m, i (`${m.kind}:${m.id ?? ''}`)}
            {@const label = memberName(m)}
            <li class="gm-member">
              <span class="gm-wrap gm-member-name">{label}</span>
              <span class="gm-member-actions">
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={i === 0}
                  ariaLabel={$t('cfg.groups.member_up_aria', { name: label })}
                  onclick={() => moveMember(i, -1)}
                >
                  {$t('cfg.groups.member_up')}
                </Button>
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={i === members.length - 1}
                  ariaLabel={$t('cfg.groups.member_down_aria', { name: label })}
                  onclick={() => moveMember(i, 1)}
                >
                  {$t('cfg.groups.member_down')}
                </Button>
                <Button
                  variant="secondary"
                  size="sm"
                  ariaLabel={$t('cfg.groups.member_remove_aria', { name: label })}
                  onclick={() => removeMember(i)}
                >
                  {$t('cfg.groups.member_remove')}
                </Button>
              </span>
            </li>
          {/each}
        </ul>
      {/if}
      <Select
        bind:value={addValue}
        options={addOptions}
        ariaLabel={$t('cfg.groups.add_member')}
        data-testid="group-member-add"
        onchange={onAddMember}
      />
      {#if cycleError}
        <span class="error-text" role="alert" data-testid="group-cycle-error">
          {cycleError}
        </span>
      {/if}
    </div>
  {/if}

  {#if mode === 'fallback'}
    <div
      class="gm-field"
      role="group"
      aria-labelledby="{uid}-reserve-label"
      aria-describedby={reserveError ? `${uid}-reserve-error` : undefined}
    >
      <span class="form-label" id="{uid}-reserve-label">{$t('cfg.groups.field_reserve')}</span>
      <Select
        bind:value={reserve}
        options={[
          { value: '', label: '—', disabled: true },
          ...allNodes.map((n) => ({ value: n.ref, label: n.name }))
        ]}
        ariaLabel={$t('cfg.groups.field_reserve')}
        data-testid="group-reserve"
        onchange={onclearreserve}
      />
      {#if reserveError}
        <span class="error-text" id="{uid}-reserve-error" data-testid="group-reserve-error">
          {reserveError}
        </span>
      {/if}
    </div>
  {/if}
</fieldset>

<style>
  .gm-field {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .gm-set {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-3);
    min-width: 0;
    margin: 0;
    padding: var(--spacing-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
  }

  .gm-set > legend {
    padding: 0 var(--spacing-2);
  }

  .gm-hint {
    margin: 0;
    font-size: var(--font-size-xs);
    font-weight: 400;
    line-height: var(--leading-normal);
    color: var(--fg-dim);
    overflow-wrap: anywhere;
  }

  .gm-tag {
    margin-left: var(--spacing-2);
    font-size: var(--font-size-xs);
    font-weight: 400;
    color: var(--fg-dim);
  }

  .gm-wrap {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  textarea.gm-mono {
    width: 100%;
    height: auto;
    min-height: 0;
    padding: var(--spacing-2) var(--spacing-3);
    resize: vertical;
    overflow-y: auto;
    font-size: var(--font-size-xs);
    font-weight: 400;
    line-height: var(--leading-mono);
    overflow-wrap: anywhere;
    word-break: break-word;
    white-space: pre-wrap;
  }

  .gm-field :global(.gm-search) {
    width: 100%;
    max-width: 360px;
  }

  .gm-checks {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
    min-width: 0;
  }

  .gm-scroll {
    max-height: 220px;
    overflow-y: auto;
    padding: var(--spacing-2);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    scrollbar-width: thin;
  }

  .gm-set :global(.gm-check) {
    display: flex;
    min-width: 0;
    font-size: var(--font-size-base);
  }

  .gm-set :global(.gm-check > span) {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .gm-members {
    display: flex;
    flex-direction: column;
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .gm-member {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-1) var(--spacing-2);
    min-width: 0;
    padding: var(--spacing-2) 0;
    border-top: 1px solid var(--border);
  }

  .gm-member:first-child {
    border-top: 0;
  }

  .gm-member-name {
    font-size: var(--font-size-base);
    font-weight: 600;
  }

  .gm-member-actions {
    display: inline-flex;
    flex-wrap: wrap;
    gap: var(--spacing-1);
  }

  @media (pointer: coarse), (max-width: 768px) {
    .gm-member-actions :global(button) {
      min-height: 44px;
    }
  }
</style>
