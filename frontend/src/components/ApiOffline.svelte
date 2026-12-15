<script lang="ts">
  import { t } from '../i18n';
  import Icon from '../lib/components/Icon.svelte';
  import Button from './Button.svelte';

  // Плашка «Mihomo API оффлайн»: причина по состоянию ядер, без адреса контроллера и без
  // таймера повтора (опрос capabilities и так идёт сам). Действие зависит от причины:
  //   xray        — работает Xray: ссылка на «Службы», запуск Mihomo не предлагается;
  //   not_running — Mihomo остановлен: «Запустить Mihomo», только если не запущено другое ядро;
  //   api_down    — процесс есть, API молчит: «Перезапустить Mihomo».
  type Reason = 'xray' | 'not_running' | 'api_down';

  let {
    reason,
    canStart = false,
    onStart,
    onRestart
  }: {
    reason: Reason;
    canStart: boolean;
    onStart?: () => void | Promise<void>;
    onRestart?: () => void | Promise<void>;
  } = $props();

  let busy = $state(false);

  const text = $derived(
    reason === 'xray'
      ? $t('apioffline.reason_xray')
      : reason === 'not_running'
        ? $t('apioffline.reason_not_running')
        : $t('apioffline.reason_api_down')
  );

  async function run(action: (() => void | Promise<void>) | undefined) {
    if (!action || busy) return;
    busy = true;
    try {
      await action();
    } finally {
      busy = false;
    }
  }
</script>

<div class="api-offline" role="status" aria-live="polite" data-reason={reason}>
  <span class="api-offline-led" aria-hidden="true"></span>

  <div class="api-offline-body">
    <div class="api-offline-title">
      <Icon name="wifi-off" size={14} />
      {$t('apioffline.title')}
    </div>
    <div class="api-offline-desc">{text}</div>
  </div>

  {#if reason === 'xray'}
    <a
      class="btn btn-secondary api-offline-action"
      href="#/services"
      data-testid="api-offline-services"
    >
      {$t('apioffline.services_link')}
    </a>
  {:else if reason === 'not_running'}
    {#if canStart && onStart}
      <Button
        variant="primary"
        class="api-offline-action"
        data-testid="api-offline-start"
        loading={busy}
        disabled={busy}
        onclick={() => run(onStart)}
      >
        {$t('apioffline.start_mihomo')}
      </Button>
    {/if}
  {:else if onRestart}
    <Button
      variant="secondary"
      class="api-offline-action"
      data-testid="api-offline-restart"
      loading={busy}
      disabled={busy}
      onclick={() => run(onRestart)}
    >
      {$t('apioffline.restart_mihomo')}
    </Button>
  {/if}
</div>
