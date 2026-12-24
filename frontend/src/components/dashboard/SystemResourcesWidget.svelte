<script lang="ts">
  import { t } from '../../i18n';
  import { formatBytes } from '../../lib/format';
  import Card from '../Card.svelte';
  import Section from '../Section.svelte';
  import Skeleton from '../Skeleton.svelte';

  export interface SystemStats {
    memory: { total: number; used: number; free: number };
    disk: { total: number; used: number; free: number };
    ssl_cert_days?: number;
    load: [number, number, number];
    uptime: { seconds: number; days: number; hours: number; minutes: number };
    go_runtime?: {
      goroutines: number;
      heap_alloc: number;
      heap_sys: number;
      num_gc: number;
      go_version: string;
      gomaxprocs: number;
      goarch: string;
    };
    router_model?: string;
    hostname?: string;
    wan_status?: string;
    default_gateway?: string;
    dns_servers?: string[];
    dns_resolving?: boolean;
    invalid_config?: boolean;
    platform?: string;
    kernel_version?: string;
    ip_interface?: string;
    timezone?: string;
    config_path?: string;
    config_lines?: number;
    boot_time?: string;
  }

  let {
    systemStats,
    sparklineData = null
  }: {
    systemStats: SystemStats | null;
    sparklineData?: { line: string; fill: string } | null;
  } = $props();

  // Цвет несёт смысл только у порогов: в норме полоса акцентная, а процент нейтральный.
  function getUsageColor(pct: number): string {
    if (pct >= 90) return 'var(--danger)';
    if (pct >= 75) return 'var(--warning)';
    return 'var(--accent)';
  }

  function getPctColor(pct: number): string {
    if (pct >= 75) return getUsageColor(pct);
    return 'var(--fg-secondary)';
  }

  const diskUsedPct = $derived.by(() => {
    if (!systemStats?.disk || systemStats.disk.total === 0) return 0;
    return (systemStats.disk.used / systemStats.disk.total) * 100;
  });

  const diskBarColor = $derived(getUsageColor(diskUsedPct));

  const ramUsedPct = $derived.by(() => {
    if (!systemStats?.memory || systemStats.memory.total === 0) return 0;
    return (systemStats.memory.used / systemStats.memory.total) * 100;
  });

  const ramBarColor = $derived(getUsageColor(ramUsedPct));

  const ramUsedMb = $derived.by(() => {
    if (!systemStats?.memory) return '0.00';
    return (systemStats.memory.used / 1024 / 1024).toFixed(1);
  });

  const ramTotalMb = $derived.by(() => {
    if (!systemStats?.memory) return '0.00';
    return (systemStats.memory.total / 1024 / 1024).toFixed(1);
  });

  const loadGradId = $props.id();

  // Load average relative to the number of CPU cores — turns the raw figure
  // into a saturation percentage so "0.73" reads as "37% of CPU capacity".
  const loadPerCorePct = $derived.by(() => {
    const cores = systemStats?.go_runtime?.gomaxprocs ?? 0;
    if (!cores || !systemStats?.load) return null;
    return Math.min((systemStats.load[0] / cores) * 100, 999);
  });

  const loadBarPct = $derived(Math.min(Math.max(loadPerCorePct ?? 0, 0), 100));
  const loadBarColor = $derived(getUsageColor(loadPerCorePct ?? 0));

  const loadAvgLine = $derived(
    systemStats?.load
      ? $t('dash.load_avg_line', {
          v1: systemStats.load[0].toFixed(2),
          v2: systemStats.load[1].toFixed(2),
          v3: systemStats.load[2].toFixed(2)
        })
      : ''
  );

  const uptimeFootText = $derived(
    systemStats?.boot_time
      ? $t('dash.uptime_since', { time: systemStats.boot_time })
      : $t('dash.uptime_running')
  );
</script>

<div class="system-resources-card" data-testid="system-resources-widget">
  <Section title={$t('dash.system_stats')}>
    <Card flush>
      {#if !systemStats}
        <div class="res-grid">
          {#each [1, 2, 3, 4] as _, i (i)}
            <div class="res-cell">
              <Skeleton type="rect" width="80px" height="14px" />
              <Skeleton type="rect" width="120px" height="28px" />
              <div class="res-foot">
                <Skeleton type="rect" width="100%" height="6px" />
              </div>
            </div>
          {/each}
        </div>
      {:else}
        <div class="res-grid">
          <!-- 1. CPU Load Average -->
          <div class="res-cell" data-metric="cpu">
            <div class="res-head">
              <span class="res-label">{$t('dash.load')}</span>
              {#if loadPerCorePct !== null}
                <span
                  class="res-pct"
                  style="color: {getPctColor(loadPerCorePct)};"
                  title={$t('dash.load_pct_title')}
                >
                  {loadPerCorePct.toFixed(0)}%
                </span>
              {/if}
            </div>
            <div class="res-value">
              {systemStats.load[0].toFixed(2)}
            </div>
            <div class="res-note res-note-mono" title={loadAvgLine}>
              {loadAvgLine}
            </div>
            <div class="res-foot">
              {#if sparklineData}
                <div class="sparkline-container">
                  <svg
                    class="sparkline"
                    viewBox="0 0 200 42"
                    preserveAspectRatio="none"
                    aria-hidden="true"
                  >
                    <defs>
                      <linearGradient id={loadGradId} x1="0" y1="0" x2="0" y2="1">
                        <stop class="sparkline-grad-from" offset="0%" />
                        <stop class="sparkline-grad-to" offset="100%" />
                      </linearGradient>
                    </defs>
                    <path d={sparklineData.fill} fill="url(#{loadGradId})" />
                    <path
                      class="sparkline-line"
                      d={sparklineData.line}
                      vector-effect="non-scaling-stroke"
                    />
                  </svg>
                </div>
              {:else}
                <div class="res-bar" aria-hidden="true">
                  <div
                    class="res-bar-fill"
                    style="width: {loadBarPct.toFixed(1)}%; background: {loadBarColor};"
                  ></div>
                </div>
              {/if}
            </div>
          </div>

          <!-- 2. RAM -->
          <div class="res-cell" data-metric="ram">
            <div class="res-head">
              <span class="res-label">{$t('dash.ram')}</span>
              <span class="res-pct" style="color: {getPctColor(ramUsedPct)};">
                {ramUsedPct.toFixed(0)}%
              </span>
            </div>
            <div class="res-value">
              {ramUsedMb}
              <span class="res-unit">{$t('dash.unit_mb')}</span>
            </div>
            <div class="res-note" title={$t('dash.ram_of_total', { total: ramTotalMb })}>
              {$t('dash.ram_of_total', { total: ramTotalMb })}
            </div>
            <div class="res-foot">
              <div class="res-bar" aria-hidden="true">
                <div
                  class="res-bar-fill"
                  style="width: {Math.min(ramUsedPct, 100).toFixed(1)}%; background: {ramBarColor};"
                ></div>
              </div>
            </div>
          </div>

          <!-- 3. Storage (Disk) -->
          <div class="res-cell" data-metric="disk">
            {#if systemStats.disk}
              <div class="res-head">
                <span class="res-label">{$t('dash.disk')}</span>
                <span class="res-pct" style="color: {getPctColor(diskUsedPct)};">
                  {diskUsedPct.toFixed(0)}%
                </span>
              </div>
              <!-- Как у ОЗУ: крупно — занятое (к нему же относятся процент и полоса),
                   свободное место — в подписи -->
              <div class="res-value">
                {formatBytes(systemStats.disk.used)}
              </div>
              <div
                class="res-note"
                title={$t('dash.disk_of_total_free', {
                  total: formatBytes(systemStats.disk.total),
                  free: formatBytes(systemStats.disk.free)
                })}
              >
                {$t('dash.disk_of_total_free', {
                  total: formatBytes(systemStats.disk.total),
                  free: formatBytes(systemStats.disk.free)
                })}
              </div>
              <div class="res-foot">
                <div class="res-bar" aria-hidden="true">
                  <div
                    class="res-bar-fill"
                    style="width: {Math.min(diskUsedPct, 100).toFixed(
                      1
                    )}%; background: {diskBarColor};"
                  ></div>
                </div>
              </div>
            {:else}
              <div class="res-head">
                <span class="res-label">{$t('dash.disk')}</span>
              </div>
              <div class="res-value">—</div>
              <div class="res-foot">
                <div class="res-bar" aria-hidden="true"></div>
              </div>
            {/if}
          </div>

          <!-- 4. Uptime -->
          <div class="res-cell" data-metric="uptime">
            <div class="res-head">
              <span class="res-label">{$t('dash.uptime')}</span>
            </div>
            <div class="res-value">
              {$t('dash.uptime_dhm', {
                days: systemStats.uptime?.days ?? 0,
                hours: systemStats.uptime?.hours ?? 0,
                minutes: systemStats.uptime?.minutes ?? 0
              })}
            </div>
            <div class="res-foot">
              <div class="uptime-foot" title={uptimeFootText}>
                <span class="uptime-dot" aria-hidden="true"></span>
                <span class="uptime-text">{uptimeFootText}</span>
              </div>
            </div>
          </div>
        </div>
      {/if}
    </Card>
  </Section>
</div>

<style>
  .system-resources-card {
    width: 100%;
    container: sysres / inline-size;
  }

  /* Четыре метрики в общей карточке: 2×2 от 281px до 979px (смартфоны 390px,
     промежуточные окна 820–1100px и левая колонка 1.4fr на 1440–1920px),
     1 колонка на экстремально узких контейнерах и 4 колонки с усиленной
     первой ячейкой ЦП от 980px. Линии-разделители рисуются тенью и обрезаются
     overflow карточки по внешним краям. */
  .res-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  @container sysres (max-width: 280px) {
    .res-grid {
      grid-template-columns: minmax(0, 1fr);
    }
  }

  @container sysres (min-width: 980px) {
    .res-grid {
      grid-template-columns: minmax(240px, 1.25fr) repeat(3, minmax(0, 1fr));
    }
  }

  .res-cell {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-1);
    min-width: 0;
    min-height: 128px;
    padding: var(--spacing-4) var(--card-pad);
    box-shadow:
      1px 0 0 var(--border),
      0 1px 0 var(--border);
  }

  .res-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--spacing-2);
    margin-bottom: var(--spacing-1);
  }

  .res-label {
    font-size: var(--font-size-sm);
    font-weight: 500;
    color: var(--fg-secondary);
  }

  .res-pct {
    font-size: var(--font-size-xs);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
  }

  .res-value {
    display: flex;
    align-items: baseline;
    gap: var(--spacing-1);
    font-size: var(--font-size-2xl);
    font-weight: 600;
    line-height: 1.2;
    letter-spacing: -0.02em;
    color: var(--fg-primary);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }

  .res-unit {
    font-size: var(--font-size-sm);
    font-weight: 500;
    letter-spacing: 0;
    color: var(--fg-dim);
  }

  .res-note {
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    line-height: 1.4;
    font-variant-numeric: tabular-nums;
    overflow-wrap: anywhere;
  }

  .res-note-mono {
    font-family: var(--font-family-mono);
  }

  .res-foot {
    margin-top: auto;
    min-height: 24px;
    display: flex;
    align-items: flex-end;
  }

  .res-bar {
    width: 100%;
    height: 6px;
    border-radius: var(--radius-full);
    background: var(--border);
    overflow: hidden;
  }

  .res-bar-fill {
    height: 100%;
    border-radius: var(--radius-full);
    transition:
      width var(--duration-slow) var(--ease-out),
      background-color var(--transition-normal);
  }

  .sparkline-container {
    width: 100%;
    height: 24px;
    position: relative;
    overflow: hidden;
  }

  .sparkline {
    width: 100%;
    height: 100%;
    display: block;
  }

  .sparkline-grad-from {
    stop-color: var(--accent);
    stop-opacity: 0.22;
  }

  .sparkline-grad-to {
    stop-color: var(--accent);
    stop-opacity: 0;
  }

  .sparkline-line {
    fill: none;
    stroke: var(--accent);
    stroke-width: 1.5;
    stroke-linecap: round;
    stroke-linejoin: round;
  }

  .uptime-foot {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1-5);
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    line-height: 1.3;
    font-variant-numeric: tabular-nums;
    min-width: 0;
  }

  .uptime-dot {
    width: 6px;
    height: 6px;
    border-radius: var(--radius-full);
    background: var(--success);
    flex-shrink: 0;
  }

  .uptime-text {
    overflow-wrap: anywhere;
  }

  /* Телефон: сетка 2×2 остаётся, ячейки плотнее */
  @container sysres (max-width: 440px) {
    .res-cell {
      min-height: 0;
      padding: var(--spacing-3) var(--spacing-4);
    }

    .res-value {
      font-size: var(--font-size-xl);
    }
  }
</style>
