<script lang="ts">
  import Modal from '../Modal.svelte';
  import Button from '../Button.svelte';
  import FormField from '../FormField.svelte';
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

  const formId = $props.id();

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
  let genPort = $state<number | null>(443);
  let genUUID = $state(randomUUID());
  let genSNI = $state('');
  let genFlow = $state('xtls-rprx-vision');
  let genSecurity = $state('reality');
  let genPublicKey = $state('');
  let genShortId = $state('');
  let submitted = $state(false);

  function handleClose() {
    submitted = false;
    onClose();
  }

  const secretActionLabel = $derived(
    genProtocol === 'vless' ? $t('editor.generate_uuid') : $t('editor.generate_password')
  );

  const portNum = $derived(typeof genPort === 'number' ? genPort : Number(genPort));
  const isAddressValid = $derived(genAddress.trim().length > 0);
  const isPortValid = $derived(
    genPort !== null && Number.isInteger(portNum) && portNum >= 1 && portNum <= 65535
  );
  const addressError = $derived(
    submitted && !isAddressValid ? $t('editor.gen_address_required') : ''
  );
  const portError = $derived(submitted && !isPortValid ? $t('editor.gen_port_invalid') : '');

  function handleSubmit(event: SubmitEvent) {
    event.preventDefault();
    submitted = true;
    if (!isAddressValid) {
      document.getElementById('gen-address')?.focus();
      return;
    }
    if (!isPortValid) {
      document.getElementById('gen-port')?.focus();
      return;
    }

    let config: Record<string, unknown> = {};
    if (genProtocol === 'vless') {
      const flow = genSecurity === 'none' ? '' : genFlow;
      const sni = genSNI.trim();
      config = {
        protocol: 'vless',
        settings: {
          address: genAddress.trim(),
          port: portNum,
          id: genUUID.trim(),
          encryption: 'none',
          ...(flow ? { flow } : {})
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
          address: genAddress.trim(),
          port: portNum,
          method: 'aes-256-gcm',
          password: genUUID.trim()
        }
      };
    }

    const content = JSON.stringify(config, null, 2);
    onGenerate(content);
    handleClose();
  }
</script>

<Modal open={isOpen} title={$t('editor.generator')} onclose={handleClose}>
  <form id={formId} class="gen-form" onsubmit={handleSubmit} novalidate>
    <FormField id="gen-protocol" label={$t('editor.protocol')}>
      {#snippet children({ id, name, describedBy })}
        <Select {id} {name} bind:value={genProtocol} aria-describedby={describedBy}>
          <option value="vless">VLESS</option>
          <option value="shadowsocks">Shadowsocks</option>
        </Select>
      {/snippet}
    </FormField>

    <div class="gen-form-grid">
      <FormField id="gen-address" label={$t('editor.address')} error={addressError}>
        {#snippet children({ id, name, describedBy, invalid })}
          <Input
            {id}
            {name}
            bare
            mono
            type="text"
            bind:value={genAddress}
            placeholder="example.com"
            data-initial-focus
            {invalid}
            aria-describedby={describedBy}
          />
        {/snippet}
      </FormField>

      <FormField id="gen-port" label={$t('editor.port')} error={portError}>
        {#snippet children({ id, name, describedBy, invalid })}
          <Input
            {id}
            {name}
            bare
            mono
            type="number"
            min={1}
            max={65535}
            inputmode="numeric"
            bind:value={genPort}
            {invalid}
            aria-describedby={describedBy}
          />
        {/snippet}
      </FormField>
    </div>

    <FormField id="gen-uuid" label={genProtocol === 'vless' ? 'UUID' : $t('editor.gen_password')}>
      {#snippet children({ id, name, describedBy })}
        <div class="gen-input-group">
          <Input
            {id}
            {name}
            bare
            mono
            type="text"
            class="gen-uuid-input"
            bind:value={genUUID}
            aria-describedby={describedBy}
          />
          <Button
            variant="secondary"
            iconOnly
            onclick={() => (genUUID = randomUUID())}
            title={secretActionLabel}
            ariaLabel={secretActionLabel}
          >
            <Icon name="refresh" size={14} />
          </Button>
        </div>
      {/snippet}
    </FormField>

    {#if genProtocol === 'vless'}
      <FormField id="gen-sni" label="SNI">
        {#snippet children({ id, name, describedBy })}
          <Input
            {id}
            {name}
            bare
            mono
            type="text"
            bind:value={genSNI}
            placeholder="sni.example.com"
            aria-describedby={describedBy}
          />
        {/snippet}
      </FormField>

      <div class={['gen-form-grid', { 'gen-form-grid-half': genSecurity === 'reality' }]}>
        <FormField id="gen-security" label={$t('editor.gen_security')}>
          {#snippet children({ id, name, describedBy })}
            <Select {id} {name} bind:value={genSecurity} aria-describedby={describedBy}>
              <option value="reality">Reality</option>
              <option value="tls">TLS</option>
              <option value="none">{$t('editor.gen_security_none')}</option>
            </Select>
          {/snippet}
        </FormField>

        {#if genSecurity === 'reality'}
          <FormField id="gen-shortid" label={$t('editor.gen_short_id')}>
            {#snippet children({ id, name, describedBy })}
              <Input
                {id}
                {name}
                bare
                mono
                type="text"
                bind:value={genShortId}
                placeholder="a1b2c3d4"
                aria-describedby={describedBy}
              />
            {/snippet}
          </FormField>
        {/if}
      </div>

      {#if genSecurity === 'reality'}
        <FormField id="gen-publickey" label={$t('editor.gen_public_key')}>
          {#snippet children({ id, name, describedBy })}
            <Input
              {id}
              {name}
              bare
              mono
              type="text"
              bind:value={genPublicKey}
              aria-describedby={describedBy}
            />
          {/snippet}
        </FormField>
      {/if}
    {/if}
  </form>

  {#snippet footer()}
    <Button variant="secondary" onclick={handleClose}>
      {$t('app.cancel')}
    </Button>
    <Button variant="primary" type="submit" form={formId}>
      {$t('app.generate')}
    </Button>
  {/snippet}
</Modal>

<style>
  .gen-form > :global(:last-child) {
    margin-bottom: 0;
  }

  .gen-input-group {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    min-width: 0;
  }

  .gen-input-group :global(.gen-uuid-input) {
    flex: 1;
    min-width: 0;
  }

  .gen-form-grid {
    margin-bottom: var(--spacing-4);
    display: grid;
    grid-template-columns: 2fr 1fr;
    gap: var(--spacing-3);
    align-items: start;
  }

  .gen-form-grid:not(.gen-form-grid-half):last-child {
    grid-template-columns: 1fr;
    margin-bottom: 0;
  }

  .gen-form-grid :global(.form-group) {
    margin-bottom: 0;
    min-width: 0;
  }

  .gen-form-grid-half {
    grid-template-columns: 1fr 1fr;
  }

  @media (max-width: 480px) {
    .gen-form-grid,
    .gen-form-grid-half {
      grid-template-columns: 1fr;
      margin-bottom: var(--spacing-3);
    }
  }
</style>
