<script lang="ts">
  import { t } from '../../i18n';
  import Badge from '../Badge.svelte';
  import Button from '../Button.svelte';
  import Spinner from '../Spinner.svelte';
  import Icon from '../../lib/components/Icon.svelte';
  import ProxyNodeStatus from './ProxyNodeStatus.svelte';
  import { getMissingCountryFlag } from '../../lib/countryFlags';
  import type { RuntimeGroup, RuntimeMember } from '../../lib/configProxies';
  import type { ResultView } from '../../lib/proxyRuntimeAdapter';

  // Плитка узла или подгруппы единого слоя панели (PRX2-01).
  interface Props {
    member: RuntimeMember;
    groupId: string;
    groupMode: RuntimeGroup['mode'];
    index: number;
    isCurrent: boolean;
    isBusy: boolean;
    isBlocked: boolean;
    isQuotaHeld: boolean;
    isFallback: boolean;
    isPending: boolean;
    blockTitle?: string;
    result: ResultView;
    onSelect: () => void;
    onDiagnostics: () => void;
    onHistory: (e: MouseEvent) => void;
  }

  let {
    member,
    groupId,
    groupMode,
    index,
    isCurrent,
    isBusy,
    isBlocked,
    isQuotaHeld,
    isFallback,
    isPending,
    blockTitle,
    result,
    onSelect,
    onDiagnostics,
    onHistory
  }: Props = $props();

  const PROTO_LABELS: Record<string, string> = {
    shadowsocks: 'SS',
    shadowsocksr: 'SSR',
    vmess: 'VMess',
    vless: 'VLess',
    trojan: 'Trojan',
    hysteria: 'Hysteria',
    hysteria2: 'Hysteria 2',
    tuic: 'TUIC',
    anytls: 'AnyTLS',
    socks5: 'Socks5',
    http: 'HTTP',
    wireguard: 'WG',
    amneziawg: 'AWG',
    awg: 'AWG'
  };

  function protoLabel(proto: string | undefined): string {
    if (!proto) return '';
    const key = proto.toLowerCase();
    return Object.prototype.hasOwnProperty.call(PROTO_LABELS, key) ? PROTO_LABELS[key] : proto;
  }

  const autoLike = $derived(groupMode === 'auto' || groupMode === 'fallback');
  const flag = $derived(member.kind === 'node' ? getMissingCountryFlag(member.name) : null);

  function openNodeSpeedtest(event: MouseEvent) {
    event.stopPropagation();
    const ref = member.ref ?? '';
    window.location.hash = `#/proxies?tab=speedtest&node=${encodeURIComponent(ref)}&group=${encodeURIComponent(groupId)}`;
  }
</script>

<div
  class={[
    'proxy-card pc-tile',
    {
      now: isCurrent && groupMode === 'manual',
      'pc-tile-current': isCurrent && autoLike,
      'pc-subgroup': member.kind === 'group',
      'pc-static': isBlocked || isCurrent,
      'pc-quota': isQuotaHeld
    }
  ]}
>
  <button
    type="button"
    class="proxy-select-btn pc-select"
    data-testid="proxy-node-{groupId}-{index}"
    aria-pressed={groupMode === 'manual' ? isCurrent : undefined}
    aria-disabled={isBlocked ? 'true' : undefined}
    aria-busy={isBusy ? 'true' : undefined}
    title={blockTitle}
    onclick={onSelect}
  >
    <span class="p-header">
      <span class="p-name">
        {#if flag}
          <span class="flag-icon" aria-hidden="true">{flag}</span>
        {/if}
        {member.name}
      </span>
      {#if member.kind === 'group'}
        <Badge tone="neutral" class="pc-tag">{$t('proxies.rt.chip.group')}</Badge>
      {:else if member.proto}
        <span class="p-type">{protoLabel(member.proto)}</span>
      {/if}
      {#if isFallback}
        <Badge tone="neutral" class="pc-tag">{$t('proxies.rt.chip.fallback')}</Badge>
      {/if}
    </span>
  </button>

  <div class="p-footer">
    {#if isPending}
      <span class="lat dim"><span class="lat-spinner"></span></span>
    {:else if member.kind === 'node'}
      <ProxyNodeStatus {result} {groupId} {index} {onDiagnostics} {onHistory} />
    {:else}
      <span></span>
    {/if}

    <span class="p-tail">
      {#if member.kind === 'node' && member.ref}
        <Button
          variant="ghost"
          size="xs"
          iconOnly
          class="pc-speed-btn"
          ariaLabel={$t('speed.tile.aria', { name: member.name })}
          title={$t('speed.tile.aria', { name: member.name })}
          testid="proxy-node-speed-{groupId}-{index}"
          onclick={openNodeSpeedtest}
        >
          <Icon name="gauge" size={14} />
        </Button>
      {/if}
      {#if isBusy}
        <Spinner size={12} tone="current" />
      {:else if groupMode === 'manual'}
        <span class={['selector-dot', { active: isCurrent }]} aria-hidden="true">
          {isCurrent ? '●' : '○'}
        </span>
      {:else if autoLike && isCurrent}
        <span class="selector-dot pc-auto-dot" aria-hidden="true">●</span>
      {/if}
    </span>
  </div>
</div>

<style>
  .proxy-card {
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: 0;
    display: flex;
    flex-direction: column;
    justify-content: space-between;
    position: relative;
    transition:
      background var(--transition-fast),
      border-color var(--transition-fast),
      box-shadow var(--transition-fast),
      transform var(--transition-fast);
    min-height: 84px;
  }

  .proxy-card::after {
    content: '';
    position: absolute;
    inset: 0;
    border-radius: var(--radius-md);
    background: linear-gradient(
      135deg,
      color-mix(in srgb, var(--accent) 3%, transparent),
      transparent
    );
    opacity: 0;
    transition: opacity var(--transition-fast);
    pointer-events: none;
  }

  @media (hover: hover) {
    .proxy-card:hover {
      border-color: var(--border-strong);
      transform: translateY(-1px);
      background: var(--hover);
    }

    .proxy-card:hover::after {
      opacity: 1;
    }

    /* Плитка без действия (выбор недоступен или узел уже выбран): не «приподнимается» под курсором */
    .pc-tile.pc-static:hover {
      transform: none;
    }

    .pc-tile.pc-static:not(.now):not(.pc-tile-current):hover {
      border-color: var(--border);
      background: var(--bg-elevated);
    }

    .pc-tile.pc-static.pc-tile-current:hover {
      border-color: var(--border-strong);
      background: var(--bg-elevated);
    }

    .pc-tile.pc-static:hover::after {
      opacity: 0;
    }
  }

  .proxy-card.now {
    background: linear-gradient(
      135deg,
      color-mix(in srgb, var(--accent) 12%, transparent),
      color-mix(in srgb, var(--accent) 4%, transparent)
    );
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    box-shadow:
      inset 0 0 0 1px color-mix(in srgb, var(--accent) 8%, transparent),
      0 2px 8px color-mix(in srgb, var(--accent) 8%, transparent);
  }

  /* Текущий узел авто и резерва: тот же индикатор, без акцентной рамки (D-09) */
  .pc-tile-current {
    border-color: var(--border-strong);
  }

  /* Вложенная группа среди участников — строка на всю ширину сетки (D-10) */
  .pc-subgroup {
    grid-column: 1 / -1;
    min-height: 0;
  }

  .proxy-select-btn {
    display: flex;
    flex-direction: column;
    width: 100%;
    background: none;
    border: 0;
    padding: var(--spacing-2-5) var(--spacing-3) 0;
    color: inherit;
    font: inherit;
    text-align: left;
    cursor: pointer;
    border-radius: var(--radius-md) var(--radius-md) 0 0;
  }

  /* Кнопка выбора растянута на всю плитку; кнопки нижней строки лежат поверх неё */
  .pc-select {
    flex: 0 0 auto;
  }

  .pc-select::before {
    content: '';
    position: absolute;
    inset: 0;
    border-radius: var(--radius-md);
  }

  .pc-select:focus-visible {
    outline: none;
  }

  .pc-select:focus-visible::before {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
  }

  .pc-select[aria-disabled='true'],
  .pc-tile.pc-static .pc-select {
    cursor: default;
  }

  /* Квота держит группу (D-05): выбор недоступен до сброса или правки лимита */
  .pc-tile.pc-quota .pc-select {
    cursor: not-allowed;
  }

  .p-header {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-0-5);
    margin-bottom: var(--spacing-2);
  }

  .p-name {
    font-weight: 600;
    color: var(--fg-primary);
    font-size: var(--font-size-sm);
    overflow-wrap: anywhere;
  }

  .p-type {
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
    font-family: var(--font-family-mono);
  }

  .pc-tile :global(.pc-tag) {
    align-self: flex-start;
  }

  .p-footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-3);
    padding: var(--spacing-1) var(--spacing-3) var(--spacing-2-5);
    margin-top: auto;
    position: relative;
    z-index: 1;
    pointer-events: none;
  }

  .p-footer > :global(*) {
    pointer-events: auto;
  }

  .p-tail {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-2);
    margin-left: auto;
  }

  .lat {
    font-family: var(--font-family-mono);
    font-variant-numeric: tabular-nums;
    font-size: var(--font-size-xs);
    font-weight: 600;
    padding: var(--spacing-0-5) var(--spacing-1-5);
    border-radius: var(--radius-sm);
    white-space: nowrap;
  }

  .lat.dim {
    color: var(--fg-dim);
    background: var(--badge-surface);
  }

  .selector-dot {
    font-size: var(--font-size-base);
    color: var(--fg-dim);
    font-weight: 600;
  }

  .selector-dot.active {
    color: var(--accent);
  }

  .selector-dot.pc-auto-dot {
    color: var(--fg-secondary);
  }

  @media (pointer: coarse), (max-width: 768px) {
    .pc-tile :global(.pc-speed-btn) {
      min-width: 44px;
      min-height: 44px;
    }
  }
</style>
