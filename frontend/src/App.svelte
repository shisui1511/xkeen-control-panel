<script lang="ts">
  import { onMount } from 'svelte';
  import { t, i18nReady } from './i18n';
  import { apiFetch } from './lib/api';
  import { authStatus } from './lib/authState';
  import Login from './Login.svelte';
  import Setup from './Setup.svelte';
  import AppShell from './components/shell/AppShell.svelte';
  import Button from './components/Button.svelte';
  import Card from './components/Card.svelte';
  import Spinner from './components/Spinner.svelte';
  import Toast from './components/Toast.svelte';

  let authError = $state('');

  async function checkAuth() {
    await i18nReady;
    try {
      const controller = new AbortController();
      const timeoutId = setTimeout(() => controller.abort(), 10000);
      const res = await apiFetch('/api/auth/me', {
        signal: controller.signal,
        skip401Redirect: true
      });
      clearTimeout(timeoutId);

      if (!res.ok) {
        throw new Error(`HTTP ${res.status}`);
      }

      const data = await res.json();

      // Сохранить CSRF-токен при автологине через checkAuth (при перезагрузке страницы)
      if (data.csrf_token) {
        localStorage.setItem('csrf_token', data.csrf_token);
      }

      if (data.setup_required) {
        authStatus.set('setup');
      } else if (data.authenticated) {
        authStatus.set('authenticated');
      } else {
        authStatus.set('login');
      }
    } catch (e: unknown) {
      authStatus.set('error');
      const err = e as { name?: string; message?: string } | null;
      authError =
        err?.name === 'AbortError'
          ? $t('app.request_timeout')
          : err?.message || $t('app.network_error');
    }
  }

  onMount(() => {
    checkAuth();
  });
</script>

{#if $authStatus === 'loading'}
  <div class="center-container">
    <Card>
      <div class="auth-loading" role="status" aria-live="polite">
        <Spinner size={16} />
        <span>{$t('app.loading')}</span>
      </div>
    </Card>
  </div>
{:else if authError}
  <div class="center-container">
    <Card class="auth-error-card">
      <div class="auth-error">
        <h1>{$t('app.conn_error')}</h1>
        <p class="auth-error__reason" role="alert">{authError}</p>
        <p class="auth-error__desc">{$t('app.conn_error_desc')}</p>
        <Button variant="primary" class="reload-btn" onclick={() => location.reload()}>
          {$t('app.reload')}
        </Button>
      </div>
    </Card>
  </div>
{:else if $authStatus === 'setup'}
  <Setup />
{:else if $authStatus === 'login'}
  <Login />
{:else}
  <AppShell />
{/if}

<Toast />

<style>
  .auth-loading {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-2-5);
  }

  .auth-error {
    display: flex;
    flex-direction: column;
    align-items: center;
    text-align: center;
    gap: var(--spacing-3);
  }

  .auth-error h1 {
    margin: 0;
  }

  .auth-error__reason,
  .auth-error__desc {
    margin: 0;
    line-height: var(--leading-normal);
    overflow-wrap: anywhere;
  }

  .auth-error__reason {
    font-size: var(--font-size-sm);
    font-weight: 500;
    color: var(--danger);
  }

  .auth-error__desc {
    color: var(--fg-secondary);
  }

  :global(.auth-error-card) {
    width: 100%;
    max-width: var(--modal-max-w);
  }

  :global(.auth-error-card .reload-btn) {
    width: 100%;
    margin-top: var(--spacing-1);
  }
</style>
