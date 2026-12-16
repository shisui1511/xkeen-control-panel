<script lang="ts">
  import { onMount } from 'svelte';
  import type { Snippet } from 'svelte';
  import { apiFetch } from '../lib/api';
  import BrandMark from './BrandMark.svelte';

  // Общий каркас экранов входа и первичной настройки: фон, карточка,
  // фирменный блок и подвал с версией панели.
  let { children }: { children: Snippet } = $props();

  let version = $state('');

  onMount(async () => {
    try {
      const res = await apiFetch('/api/version', { skip401Redirect: true });
      const data = await res.json();
      version = data.panel_version || '';
    } catch {
      // версия необязательна
    }
  });
</script>

<div class="login-screen">
  <div class="login-card">
    <!-- Brand block — same visual DNA as sidebar -->
    <div class="login-brand">
      <span class="brand-mark" aria-hidden="true"><BrandMark size={32} /></span>
      <div class="brand-names">
        <div class="b1"><span class="x">X</span>Keen</div>
        <div class="b2">Control&nbsp;Panel</div>
      </div>
    </div>

    {@render children()}

    <div class="login-footer">
      <span>{version}</span>
      <span>{window.location.hostname}</span>
    </div>
  </div>
</div>

<style>
  /* Кнопка отправки формы на всю ширину карточки */
  .login-card :global(.login-btn) {
    width: 100%;
    min-height: var(--btn-h);
  }

  /* Full-page centred layout */
  .login-screen {
    min-height: 100vh;
    min-height: 100svh;
    display: flex;
    align-items: center;
    justify-content: center;
    /* Поля по краям: на телефоне карточка не прилипает к краям экрана */
    padding: max(var(--spacing-6), var(--safe-top)) max(var(--spacing-4), var(--safe-right))
      max(var(--spacing-6), var(--safe-bottom)) max(var(--spacing-4), var(--safe-left));
    background: var(--bg-page);
  }

  /* Card */
  .login-card {
    width: 100%;
    max-width: 420px;
    background: linear-gradient(180deg, var(--surface-overlay-from), var(--surface-overlay-to));
    border: 1px solid rgba(var(--accent-rgb), 0.14);
    border-radius: var(--radius-lg);
    padding: var(--spacing-10) var(--spacing-8) var(--spacing-8);
    box-shadow:
      var(--shadow-xl),
      0 0 0 1px var(--card-highlight) inset,
      0 0 40px -20px rgba(var(--accent-rgb), 0.15);
  }

  @media (max-width: 480px) {
    .login-card {
      padding: var(--spacing-6) var(--spacing-5) var(--spacing-6);
    }
  }

  /* Brand block */
  .login-brand {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--spacing-4);
    margin-bottom: var(--spacing-8);
  }

  .login-brand .brand-mark {
    width: 58px;
    height: 58px;
    border-radius: var(--radius-xl);
    display: grid;
    place-items: center;
    background: linear-gradient(
      135deg,
      var(--accent) 0%,
      var(--accent-2) 60%,
      color-mix(in srgb, var(--accent-2) 70%, var(--bg-deep)) 100%
    );
    box-shadow:
      0 0 0 1px color-mix(in srgb, var(--accent) 30%, transparent),
      0 14px 36px -12px color-mix(in srgb, var(--accent) 70%, transparent);
    color: var(--btn-primary-text);
  }

  .login-brand .brand-names {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--spacing-1);
  }

  /* "XKeen" — mirrors sidebar .b1 */
  .login-brand .b1 {
    font-size: var(--font-size-2xl);
    font-weight: 700;
    letter-spacing: -0.01em;
    color: var(--fg-primary);
    line-height: 1;
  }
  .login-brand .b1 :global(.x),
  .login-brand .b1 .x {
    color: var(--accent);
    font-weight: 800;
    text-shadow: 0 0 16px color-mix(in srgb, var(--accent) 50%, transparent);
  }

  /* "Control Panel" — mirrors sidebar .b2 */
  .login-brand .b2 {
    font-size: var(--font-size-xs);
    letter-spacing: 0.05em;
    color: var(--fg-dim);
    font-weight: 600;
  }

  .login-footer {
    display: flex;
    justify-content: space-between;
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    font-family: var(--font-family-mono);
    margin-top: var(--spacing-5);
    padding-top: var(--spacing-4);
    border-top: 1px solid var(--border);
  }
</style>
