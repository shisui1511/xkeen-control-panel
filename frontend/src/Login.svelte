<script lang="ts">
  import { t } from './i18n';
  import { apiFetch } from './lib/api';
  import { markAuthenticated } from './lib/authState';
  import { showToast } from './stores';
  import Button from './components/Button.svelte';
  import Checkbox from './components/Checkbox.svelte';
  import AuthLayout from './components/AuthLayout.svelte';
  import PasswordField from './components/PasswordField.svelte';
  import Icon from './lib/components/Icon.svelte';

  const RESET_PASSWORD_COMMAND = 'xcp --reset-password';

  let password = $state('');
  let rememberMe = $state(false);
  let error = $state('');
  let loading = $state(false);
  async function handleLogin() {
    if (!password) {
      error = $t('auth.enter_password');
      return;
    }

    loading = true;
    error = '';

    try {
      const res = await apiFetch('/api/auth/login', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ password, remember_me: rememberMe }),
        skip401Redirect: true
      });

      if (!res.ok) {
        let payload: any = null;
        try {
          payload = await res.json();
        } catch {
          // response body wasn't JSON
        }

        if (res.status === 429) {
          const seconds = payload?.retry_after;
          throw new Error(
            seconds
              ? $t('auth.too_many_attempts', { seconds: String(seconds) })
              : $t('auth.login_error')
          );
        }

        throw new Error($t('auth.login_error'));
      }

      const data = await res.json();
      localStorage.setItem('csrf_token', data.csrf_token);

      // Switch to the dashboard in place (D-19) — no navigation, so the
      // current #/route and any restored drafts survive the re-login.
      markAuthenticated();
    } catch (e: any) {
      if (e?.status === 401) {
        error = $t('auth.invalid_password');
      } else {
        error = e.message;
      }
    } finally {
      loading = false;
    }
  }

  // Настоящая форма: Enter, кнопка «Перейти» на мобильной клавиатуре и
  // менеджеры паролей работают через submit без ручного перехвата клавиш.
  function handleSubmit(e: SubmitEvent) {
    e.preventDefault();
    if (!loading) handleLogin();
  }

  // Старая ошибка уходит, как только пользователь исправляет пароль.
  $effect(() => {
    void password;
    error = '';
  });

  async function copyResetCommand() {
    try {
      await navigator.clipboard.writeText(RESET_PASSWORD_COMMAND);
      showToast('success', $t('auth.forgot_password_copied'));
    } catch {
      showToast('error', $t('auth.forgot_password_copy_failed'));
    }
  }
</script>

<AuthLayout>
  <form class="login-form" aria-label={$t('auth.login')} onsubmit={handleSubmit} novalidate>
    <h1 class="login-title">{$t('auth.login')}</h1>
    <div class="form-group">
      <label class="form-label" for="password">{$t('auth.password')}</label>
      <PasswordField
        id="password"
        bind:value={password}
        invalid={!!error}
        ariaDescribedby={error ? 'login-error' : undefined}
        placeholder={$t('auth.enter_password')}
        disabled={loading}
        autocomplete="current-password"
        autofocus
      />
      <Checkbox
        bind:checked={rememberMe}
        label={$t('auth.remember_me')}
        ariaLabel={$t('auth.remember_me')}
        class="remember-me"
      />
      {#if error}
        <div id="login-error" class="alert alert-error" role="alert">{error}</div>
      {/if}
    </div>

    <Button type="submit" variant="primary" class="login-btn" {loading} disabled={!password}>
      {loading ? $t('auth.logging_in') : $t('auth.login_btn')}
    </Button>
  </form>

  <details class="forgot-password">
    <summary>
      {$t('auth.forgot_password')}
      <Icon name="chevron-down" size={14} class="chevron" />
    </summary>
    <div class="forgot-password-content">
      <p class="forgot-password-instructions">{$t('auth.forgot_password_instructions')}</p>
      <div class="forgot-password-cmd">
        <code>{RESET_PASSWORD_COMMAND}</code>
        <button type="button" class="btn btn-secondary btn-sm" onclick={copyResetCommand}>
          <Icon name="copy" size={14} />
          {$t('auth.forgot_password_copy')}
        </button>
      </div>
    </div>
  </details>
</AuthLayout>

<style>
  .login-title {
    margin: 0 0 var(--spacing-4);
    font-size: var(--font-size-2xl);
    font-weight: 600;
    line-height: 1.2;
    text-align: center;
    color: var(--fg-primary);
  }

  .forgot-password {
    margin-top: var(--spacing-4);
    text-align: center;
  }

  .forgot-password summary {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1);
    list-style: none;
    cursor: pointer;
    font-size: var(--font-size-sm);
    color: var(--accent);
  }

  .forgot-password summary::-webkit-details-marker {
    display: none;
  }

  .forgot-password summary :global(.chevron) {
    transition: transform var(--transition-fast);
  }

  .forgot-password[open] summary :global(.chevron) {
    transform: rotate(180deg);
  }

  .forgot-password-content {
    margin-top: var(--spacing-2-5);
    text-align: left;
  }

  .forgot-password-instructions {
    margin: 0 0 var(--spacing-2);
    font-size: var(--font-size-base);
    color: var(--fg-secondary);
  }

  .forgot-password-cmd {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-2);
  }

  .forgot-password-cmd code {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    padding: 0 var(--spacing-1);
    border-radius: var(--radius-xs);
    background: var(--surface-tint);
  }

  .login-form :global(.remember-me) {
    margin-top: var(--spacing-2);
    color: var(--fg-secondary);
  }

  .alert-error {
    margin-top: var(--spacing-2-5);
    margin-bottom: 0;
  }

  @media (max-width: 768px), (pointer: coarse) {
    .forgot-password summary {
      min-height: 44px;
      display: inline-flex;
      align-items: center;
    }
  }
</style>
