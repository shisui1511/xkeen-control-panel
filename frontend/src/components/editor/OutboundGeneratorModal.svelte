<script lang="ts">
  import Modal from '../Modal.svelte';
  import Input from '../Input.svelte';
  import Select from '../Select.svelte';
  import Icon from '../../lib/components/Icon.svelte';
  import { t } from '../../i18n';

  interface Props {
    open: boolean;
    onGenerate: (content: string) => void;
    onclose: () => void;
  }

  let { open: isOpen, onGenerate, onclose: onClose }: Props = $props();

  // crypto.randomUUID отсутствует вне защищённого контекста (панель роутера по LAN HTTP)
  function randomUUID(): string {
    if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
      return crypto.randomUUID();
    }
    const bytes = new Uint8Array(16);
    crypto.getRandomValues(bytes);
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
  }

  let genProtocol = $state('vless');
  let genAddress = $state('');
  let genPort = $state(443);
  let genUUID = $state(randomUUID());
  let genSNI = $state('');
  let genFlow = $state('xtls-rprx-vision');
  let genSecurity = $state('reality');
  let genPublicKey = $state('');
  let genShortId = $state('');

  function handleGenerate() {
    let config: Record<string, unknown> = {};
    if (genProtocol === 'vless') {
      const flow = genSecurity === 'none' ? '' : genFlow;
      const sni = genSNI.trim();
      config = {
        protocol: 'vless',
        settings: {
          vnext: [
            {
              address: genAddress.trim(),
              port: genPort,
              users: [{ id: genUUID.trim(), encryption: 'none', ...(flow ? { flow } : {}) }]
            }
          ]
        },
        streamSettings: {
          network: 'tcp',
          security: genSecurity,
          tlsSettings: genSecurity === 'tls' && sni ? { serverName: sni } : undefined,
          realitySettings:
            genSecurity === 'reality'
              ? {
                  serverName: sni,
                  fingerprint: 'chrome',
                  publicKey: genPublicKey.trim(),
                  shortId: genShortId.trim()
                }
              : undefined
        }
      };
    } else if (genProtocol === 'shadowsocks') {
      config = {
        protocol: 'shadowsocks',
        settings: {
          servers: [
            {
              address: genAddress,
              port: genPort,
              method: 'aes-256-gcm',
              password: genUUID
            }
          ]
        }
      };
    }

    const content = JSON.stringify(config, null, 2);
    onGenerate(content);
    onClose();
  }
</script>

<Modal open={isOpen} title={$t('editor.generator')} onclose={onClose}>
  <div class="form-group gen-group">
    <label for="gen-protocol" class="gen-label">
      {$t('editor.protocol')}
    </label>
    <Select id="gen-protocol" class="input" bind:value={genProtocol}>
      <option value="vless">VLESS</option>
      <option value="shadowsocks">Shadowsocks</option>
    </Select>
  </div>

  <div class="gen-form-grid">
    <div class="form-group">
      <label for="gen-address" class="gen-label">
        {$t('editor.address')}
      </label>
      <input
        id="gen-address"
        type="text"
        bind:value={genAddress}
        placeholder="example.com"
        class="input"
      />
    </div>
    <div class="form-group">
      <label for="gen-port" class="gen-label">
        {$t('editor.port')}
      </label>
      <input id="gen-port" type="number" bind:value={genPort} class="input" />
    </div>
  </div>

  <div class="form-group gen-group">
    <label for="gen-uuid" class="gen-label">
      {genProtocol === 'vless' ? 'UUID' : $t('editor.gen_password')}
    </label>
    <div class="input-group gen-input-group">
      <input id="gen-uuid" type="text" bind:value={genUUID} class="input gen-uuid-input" />
      <button
        type="button"
        class="btn btn-secondary gen-uuid-btn"
        onclick={() => (genUUID = randomUUID())}
        title={$t('editor.generate_uuid')}
        aria-label={$t('editor.generate_uuid')}
      >
        <Icon name="refresh" size={14} />
      </button>
    </div>
  </div>

  {#if genProtocol === 'vless'}
    <div class="form-group gen-group">
      <label for="gen-sni" class="gen-label">SNI</label>
      <input
        id="gen-sni"
        type="text"
        bind:value={genSNI}
        placeholder="sni.example.com"
        class="input"
      />
    </div>

    <div class="gen-form-grid gen-form-grid-half">
      <div class="form-group">
        <label for="gen-security" class="gen-label">{$t('editor.gen_security')}</label>
        <Select id="gen-security" class="input" bind:value={genSecurity}>
          <option value="reality">Reality</option>
          <option value="tls">TLS</option>
          <option value="none">{$t('editor.gen_security_none')}</option>
        </Select>
      </div>
      {#if genSecurity === 'reality'}
        <div class="form-group">
          <label for="gen-shortid" class="gen-label">{$t('editor.gen_short_id')}</label>
          <input
            id="gen-shortid"
            type="text"
            bind:value={genShortId}
            placeholder="a1b2c3d4"
            class="input"
          />
        </div>
      {/if}
    </div>

    {#if genSecurity === 'reality'}
      <div class="form-group gen-group">
        <label id="gen-publickey-label" for="gen-publickey" class="gen-label">
          {$t('editor.gen_public_key')}
        </label>
        <Input
          id="gen-publickey"
          aria-labelledby="gen-publickey-label"
          bare
          mono
          bind:value={genPublicKey}
        />
      </div>
    {/if}
  {/if}

  <div class="confirm-modal-actions gen-actions">
    <button type="button" onclick={onClose} class="btn btn-secondary">
      {$t('app.cancel')}
    </button>
    <button type="button" onclick={handleGenerate} class="btn btn-primary">
      {$t('app.generate')}
    </button>
  </div>
</Modal>

<style>
  .gen-group {
    margin-bottom: var(--spacing-3);
  }

  .gen-label {
    display: block;
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
    margin-bottom: var(--spacing-1);
  }

  .gen-input-group {
    display: flex;
    gap: var(--spacing-2);
  }

  .gen-uuid-input {
    flex: 1;
  }

  .gen-uuid-btn {
    padding: 0 var(--spacing-3);
  }

  .gen-actions {
    margin-top: var(--spacing-4);
  }

  .gen-form-grid {
    margin-bottom: var(--spacing-3);
    display: grid;
    grid-template-columns: 2fr 1fr;
    gap: var(--spacing-3);
  }

  .gen-form-grid-half {
    grid-template-columns: 1fr 1fr;
  }

  @media (max-width: 480px) {
    .gen-form-grid,
    .gen-form-grid-half {
      grid-template-columns: 1fr;
    }
  }
</style>
