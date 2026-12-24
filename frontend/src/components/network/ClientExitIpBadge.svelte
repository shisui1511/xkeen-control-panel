<script lang="ts">
  import { onMount } from 'svelte';
  import type { Attachment } from 'svelte/attachments';
  import { t, currentLang } from '../../i18n';
  import { showToast, capabilities } from '../../stores';
  import { clientExitIpStore, fetchClientExitIP, type ClientExitIPInfo } from '../../lib/clientIp';
  import { observeViewportReposition, portalFocus, portalToBody } from '../../lib/portal';

  let isOpen = $state(false);

  const info = $derived<ClientExitIPInfo>($clientExitIpStore);
  const isLoading = $derived(info.status === 'loading');

  // An exit IP that differs from the router's WAN only means "our proxy" when
  // a core is installed; otherwise the device or the router itself tunnels it
  // (a VPN app, the router firmware's own WireGuard policy).
  const noCore = $derived(
    $capabilities !== null &&
      !$capabilities.kernels?.mihomo?.installed &&
      !$capabilities.kernels?.xray?.installed
  );
  const route = $derived<'proxy' | 'other' | 'direct' | null>(
    info.isProxied === undefined ? null : !info.isProxied ? 'direct' : noCore ? 'other' : 'proxy'
  );
  const routeLabel = $derived(
    route === 'proxy'
      ? $t('net.status_proxied')
      : route === 'other'
        ? $t('net.status_other')
        : $t('net.status_direct')
  );
  const routeDesc = $derived(
    route === 'proxy'
      ? $t('net.status_proxied_desc')
      : route === 'other'
        ? $t('net.status_other_desc')
        : $t('net.status_direct_desc')
  );

  function toggleOpen() {
    isOpen = !isOpen;
    if (isOpen && info.status === 'idle') {
      fetchClientExitIP(false, $currentLang);
    }
  }

  function handleRefresh(e?: MouseEvent) {
    if (e) e.stopPropagation();
    fetchClientExitIP(true, $currentLang);
  }

  function fallbackCopyText(text: string): boolean {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    ta.style.pointerEvents = 'none';
    document.body.appendChild(ta);
    ta.select();
    let ok = false;
    try {
      ok = document.execCommand('copy');
    } catch {
      ok = false;
    }
    document.body.removeChild(ta);
    return ok;
  }

  async function handleCopy(text: string, e?: MouseEvent) {
    if (e) e.stopPropagation();
    if (!text) return;
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(text);
        showToast('success', $t('app.copied'));
        return;
      }
    } catch {
      // Переходим на резервный путь для LAN HTTP / отказа доступа
    }
    if (fallbackCopyText(text)) {
      showToast('success', $t('app.copied'));
    } else {
      showToast('error', $t('rules.clipboard_error'));
    }
  }

  let wrapperEl: HTMLDivElement | null = null;
  const trackWrapper: Attachment<HTMLDivElement> = (el) => {
    wrapperEl = el;
    return () => {
      wrapperEl = null;
    };
  };

  // Позиционирование поповера поверх оболочки и закрытие по клику вне якоря/поповера или Escape.
  const positionPopover: Attachment<HTMLElement> = (popover) => {
    const place = () => {
      if (!wrapperEl) return;
      const margin = 12;
      const vw = document.documentElement.clientWidth || window.innerWidth;
      const vh = document.documentElement.clientHeight || window.innerHeight;
      const maxW = Math.max(200, Math.min(320, vw - margin * 2));
      popover.style.maxWidth = `${maxW}px`;

      const anchor = wrapperEl.getBoundingClientRect();
      const rect = popover.getBoundingClientRect();
      const width = Math.min(rect.width || 290, maxW);
      const height = rect.height || 220;

      let desiredTop = anchor.bottom + 6;
      if (desiredTop + height > vh - margin && anchor.top - height - 6 >= margin) {
        desiredTop = anchor.top - height - 6;
      }

      const left = Math.min(
        Math.max(margin, anchor.right - width),
        Math.max(margin, vw - width - margin)
      );
      const top = Math.min(Math.max(margin, desiredTop), Math.max(margin, vh - height - margin));
      popover.style.left = `${left}px`;
      popover.style.top = `${top}px`;
    };

    function handlePointerDown(event: PointerEvent) {
      const target = event.target as Node | null;
      if (!popover.contains(target) && !wrapperEl?.contains(target)) {
        isOpen = false;
      }
    }

    function handleKeyDown(event: KeyboardEvent) {
      if (event.key === 'Escape') {
        isOpen = false;
      }
    }

    let resizeObserver: ResizeObserver | null = null;
    if (typeof ResizeObserver === 'function') {
      resizeObserver = new ResizeObserver(() => {
        place();
      });
      resizeObserver.observe(popover);
      if (wrapperEl) resizeObserver.observe(wrapperEl);
    }

    const stopReposition = observeViewportReposition(place);
    window.addEventListener('pointerdown', handlePointerDown, true);
    window.addEventListener('keydown', handleKeyDown);
    return () => {
      resizeObserver?.disconnect();
      resizeObserver = null;
      stopReposition();
      window.removeEventListener('pointerdown', handlePointerDown, true);
      window.removeEventListener('keydown', handleKeyDown);
    };
  };

  onMount(() => {
    if (info.status === 'idle') {
      fetchClientExitIP(false, $currentLang);
    }
  });
</script>

<div class="client-ip-wrapper" {@attach trackWrapper}>
  <div
    class={[
      'client-ip-pill',
      {
        'is-loading': isLoading,
        'is-open': isOpen,
        'is-proxied': route === 'proxy',
        'is-direct': route === 'direct'
      }
    ]}
  >
    <button
      type="button"
      class="pill-main"
      onclick={toggleOpen}
      title={$t('net.client_exit_ip_desc')}
      aria-expanded={isOpen}
      aria-haspopup="dialog"
    >
      <svg
        class="icon-globe"
        width="13"
        height="13"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="2"
        aria-hidden="true"
      >
        <circle cx="12" cy="12" r="10" />
        <line x1="2" y1="12" x2="22" y2="12" />
        <path
          d="M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z"
        />
      </svg>

      {#if info.status === 'loading' && !info.ip}
        <span class="pill-label">{$t('net.checking_ip')}</span>
      {:else if info.ip}
        <span class="pill-ip">{info.ip}</span>
        {#if info.flag}
          <span class="flag-icon" aria-hidden="true">{info.flag}</span>
        {/if}
        {#if route}
          <span
            class={[
              'badge routing-badge',
              {
                'badge-success': route === 'proxy',
                'badge-info': route === 'direct',
                'badge-neutral': route === 'other'
              }
            ]}
          >
            <span class="dot" aria-hidden="true"></span>
            <span class="badge-text">{routeLabel}</span>
          </span>
        {/if}
      {:else}
        <span class="pill-label">{$t('net.check_client_ip')}</span>
      {/if}
    </button>

    <button
      type="button"
      class={['refresh-icon-btn', { spinning: isLoading }]}
      onclick={handleRefresh}
      title={$t('app.refresh')}
      aria-label={$t('app.refresh')}
    >
      <svg
        width="11"
        height="11"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="2.5"
        aria-hidden="true"
      >
        <path d="M21.5 2v6h-6M2.5 22v-6h6" />
        <path d="M2 11.5a10 10 0 0 1 18.8-4.3M22 12.5a10 10 0 0 1-18.8 4.2" />
      </svg>
    </button>
  </div>

  {#if isOpen}
    <div
      {@attach portalToBody}
      {@attach positionPopover}
      {@attach portalFocus(() => wrapperEl?.querySelector<HTMLElement>('.pill-main'))}
      class="client-ip-popover"
      role="dialog"
      tabindex="-1"
      aria-label={$t('net.ip_diag_title')}
    >
      <div class="popover-header">
        <div class="popover-title-row">
          <span class="popover-title">{$t('net.ip_diag_title')}</span>
          {#if route}
            <span
              class={[
                'badge popover-status-chip',
                {
                  'badge-success': route === 'proxy',
                  'badge-info': route === 'direct',
                  'badge-neutral': route === 'other'
                }
              ]}
            >
              {routeLabel}
            </span>
          {/if}
        </div>
        <p class="popover-subtitle">{$t('net.client_exit_ip_desc')}</p>
      </div>

      <div class="popover-body">
        <!-- Client Exit IP row -->
        <div class="detail-row">
          <div class="detail-meta">
            <span class="detail-label">{$t('net.client_exit_ip')}</span>
            <div class="detail-val-copy">
              <span class="detail-value mono">{info.ip || '—'}</span>
              {#if info.ip}
                <button
                  type="button"
                  class="btn-copy-val tap-zone-44"
                  onclick={(e) => handleCopy(info.ip, e)}
                  title={$t('app.copy')}
                  aria-label={$t('app.copy')}
                >
                  <svg
                    width="11"
                    height="11"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    stroke-width="2"
                    aria-hidden="true"
                  >
                    <rect x="9" y="9" width="13" height="13" rx="2" ry="2" />
                    <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
                  </svg>
                </button>
              {/if}
            </div>
          </div>
        </div>

        <!-- Location -->
        {#if info.countryName || info.city || info.countryCode}
          <div class="detail-row">
            <span class="detail-label">{$t('net.location')}</span>
            <span class="detail-value">
              {#if info.flag}<span class="flag-icon">{info.flag}</span>{/if}
              {[info.city, info.countryName || info.countryCode].filter(Boolean).join(', ')}
            </span>
          </div>
        {/if}

        <!-- ISP / ASN -->
        {#if info.isp || info.asn}
          <div class="detail-row">
            <span class="detail-label">{$t('net.isp_asn')}</span>
            <span class="detail-value text-muted truncate">
              {info.isp}
              {#if info.asn && info.isp !== info.asn}({info.asn}){/if}
            </span>
          </div>
        {/if}

        <!-- Router WAN IP (comparison) -->
        {#if info.routerWanIp}
          <div class="detail-row">
            <div class="detail-meta">
              <span class="detail-label">{$t('net.router_wan_ip')}</span>
              <span class="detail-value mono text-muted">{info.routerWanIp}</span>
            </div>
          </div>
        {/if}

        <!-- Routing description box -->
        {#if route}
          <div
            class={[
              'routing-explainer',
              { 'is-proxy': route === 'proxy', 'is-direct': route !== 'proxy' }
            ]}
          >
            <div class="explainer-icon">
              {#if route === 'proxy'}
                <svg
                  width="14"
                  height="14"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="2"
                  aria-hidden="true"
                >
                  <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
                  <path d="m9 12 2 2 4-4" />
                </svg>
              {:else}
                <svg
                  width="14"
                  height="14"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="2"
                  aria-hidden="true"
                >
                  <circle cx="12" cy="12" r="10" />
                  <line x1="12" y1="8" x2="12" y2="12" />
                  <line x1="12" y1="16" x2="12.01" y2="16" />
                </svg>
              {/if}
            </div>
            <div class="explainer-text">
              {routeDesc}
            </div>
          </div>
        {/if}

        {#if info.error || info.errorCode}
          <div class="error-msg">
            {info.errorCode === 'ip_detect_unavailable'
              ? $t('net.ip_detect_unavailable')
              : info.errorCode === 'ip_detect_failed'
                ? $t('net.ip_detect_failed')
                : info.error}
          </div>
        {/if}
      </div>

      <div class="popover-footer">
        <button
          type="button"
          class="btn btn-secondary btn-sm popover-refresh-btn"
          disabled={isLoading}
          onclick={handleRefresh}
        >
          <svg
            class={{ spinning: isLoading }}
            width="12"
            height="12"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2.5"
            aria-hidden="true"
          >
            <path d="M21.5 2v6h-6M2.5 22v-6h6" />
            <path d="M2 11.5a10 10 0 0 1 18.8-4.3M22 12.5a10 10 0 0 1-18.8 4.2" />
          </svg>
          <span>{isLoading ? $t('net.checking_ip') : $t('app.refresh')}</span>
        </button>
      </div>
    </div>
  {/if}
</div>

<style>
  .client-ip-wrapper {
    position: relative;
    display: inline-flex;
    align-items: center;
  }

  .client-ip-pill {
    --btn-h: 28px;
    display: inline-flex;
    align-items: center;
    height: 32px;
    padding: 0 var(--spacing-1) 0 0;
    background: var(--bg-card);
    border: 1px solid var(--border-control);
    border-radius: var(--radius-full);
    font-size: var(--font-size-xs);
    color: var(--fg-primary);
    transition:
      background var(--transition-fast),
      border-color var(--transition-fast),
      box-shadow var(--transition-fast);
    user-select: none;
    box-shadow: var(--shadow-sm);
  }

  .pill-main {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
    min-width: 44px;
    min-height: var(--btn-h);
    height: 100%;
    padding: 0 var(--spacing-1-5) 0 var(--spacing-2-5);
    background: transparent;
    border: none;
    font: inherit;
    color: inherit;
    cursor: pointer;
  }

  @media (hover: hover) {
    .client-ip-pill:hover {
      border-color: var(--accent);
      background: var(--bg-elevated);
    }
  }

  .client-ip-pill.is-open {
    border-color: var(--accent);
    box-shadow: var(--shadow-focus);
  }

  .icon-globe {
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .pill-ip {
    font-family: var(--font-family-mono);
    font-variant-numeric: tabular-nums;
    font-weight: 600;
    font-size: var(--font-size-xs);
    letter-spacing: -0.2px;
  }

  .pill-label {
    font-size: var(--font-size-xs);
    color: var(--fg-secondary);
  }

  .flag-icon {
    font-size: var(--font-size-sm);
    line-height: 1;
    display: inline-flex;
    align-items: center;
  }

  .routing-badge {
    gap: var(--spacing-1);
    padding: var(--spacing-0-5) var(--spacing-1-5);
    border-radius: var(--radius-full);
    font-size: var(--font-size-2xs);
    border: none;
  }

  .routing-badge .dot {
    width: 5px;
    height: 5px;
    border-radius: 50%;
    background: currentColor;
  }

  .refresh-icon-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 18px;
    height: 18px;
    border: none;
    background: transparent;
    color: var(--fg-dim);
    border-radius: 50%;
    cursor: pointer;
    padding: 0;
    transition:
      color var(--transition-fast),
      transform var(--transition-fast);
  }

  @media (hover: hover) {
    .refresh-icon-btn:hover {
      color: var(--fg-primary);
      background: var(--hover);
    }
  }

  .spinning {
    animation: spin var(--duration-spin) linear infinite;
  }

  /* Popover */
  .client-ip-popover {
    position: fixed;
    width: 290px;
    max-width: min(320px, calc(100% - var(--spacing-6)));
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-lg);
    z-index: var(--z-popover);
    animation: popoverFadeIn var(--duration-fast) var(--ease-out);
    overflow: hidden;
  }

  @keyframes popoverFadeIn {
    from {
      opacity: 0;
      transform: translateY(-4px);
    }
    to {
      opacity: 1;
      transform: translateY(0);
    }
  }

  .popover-header {
    padding: var(--spacing-3) var(--spacing-3-5) var(--spacing-2-5);
    border-bottom: 1px solid var(--border);
    background: var(--bg-elevated);
  }

  .popover-title-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2);
  }

  .popover-title {
    font-size: var(--font-size-sm);
    font-weight: 600;
    color: var(--fg-primary);
  }

  .popover-subtitle {
    font-size: var(--font-size-2xs);
    color: var(--fg-dim);
    margin: var(--spacing-0-5) 0 0;
    line-height: 1.35;
  }

  .popover-status-chip {
    padding: var(--spacing-0-5) var(--spacing-2);
    border-radius: var(--radius-full);
    font-size: var(--font-size-2xs);
  }

  .popover-body {
    padding: var(--spacing-2-5) var(--spacing-3-5);
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
  }

  .detail-row {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-0-5);
  }

  .detail-meta {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-1-5);
  }

  .detail-label {
    font-size: var(--font-size-2xs);
    letter-spacing: 0;
    font-weight: 600;
    color: var(--fg-dim);
  }

  .detail-val-copy {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1);
  }

  .detail-value {
    font-size: var(--font-size-xs);
    font-weight: 600;
    color: var(--fg-primary);
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
  }

  .detail-value.mono {
    font-family: var(--font-family-mono);
    font-variant-numeric: tabular-nums;
  }

  .detail-value.text-muted {
    color: var(--fg-secondary);
  }

  .btn-copy-val {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 18px;
    height: 18px;
    padding: 0;
    background: transparent;
    border: none;
    color: var(--fg-dim);
    border-radius: var(--radius-sm);
    cursor: pointer;
    transition:
      color var(--transition-fast),
      background var(--transition-fast);
  }

  @media (hover: hover) {
    .btn-copy-val:hover {
      color: var(--fg-primary);
      background: var(--hover);
    }
  }

  .routing-explainer {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-2);
    padding: var(--spacing-2) var(--spacing-2-5);
    border-radius: var(--radius-md);
    font-size: var(--font-size-2xs);
    line-height: 1.4;
    margin-top: var(--spacing-1);
  }

  .routing-explainer.is-proxy {
    background: color-mix(in srgb, var(--success) 10%, transparent);
    border: 1px solid color-mix(in srgb, var(--success) 25%, transparent);
    color: var(--fg-primary);
  }

  .routing-explainer.is-proxy .explainer-icon {
    color: var(--success);
  }

  .routing-explainer.is-direct {
    background: color-mix(in srgb, var(--accent) 10%, transparent);
    border: 1px solid color-mix(in srgb, var(--accent) 25%, transparent);
    color: var(--fg-primary);
  }

  .routing-explainer.is-direct .explainer-icon {
    color: var(--accent);
  }

  .explainer-icon {
    flex-shrink: 0;
    margin-top: 1px;
  }

  .error-msg {
    font-size: var(--font-size-2xs);
    color: var(--danger);
  }

  .popover-footer {
    display: flex;
    justify-content: flex-end;
    padding: var(--spacing-2) var(--spacing-3-5);
    border-top: 1px solid var(--border);
    background: var(--surface-tint);
  }

  .popover-refresh-btn {
    --btn-h: 28px;
    padding: var(--spacing-1) var(--spacing-2-5);
    gap: var(--spacing-1-5);
  }

  @media (max-width: 768px), (pointer: coarse) {
    .client-ip-pill {
      --btn-h: 44px;
      height: auto;
      min-height: var(--spacing-12);
      gap: var(--spacing-2);
      padding-right: 0;
    }

    .refresh-icon-btn {
      min-width: 44px;
      min-height: 44px;
      width: 44px;
      height: 44px;
    }

    .popover-refresh-btn {
      --btn-h: max(var(--btn-h-base), 44px);
    }
  }

  @media (max-width: 768px) {
    .routing-badge {
      display: none;
    }

    .client-ip-popover {
      width: min(320px, calc(100% - var(--spacing-6)));
      max-width: min(320px, calc(100% - var(--spacing-6)));
    }
  }
</style>
