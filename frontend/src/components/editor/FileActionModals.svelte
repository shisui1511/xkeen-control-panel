<script lang="ts">
  import Modal from '../Modal.svelte';
  import Button from '../Button.svelte';
  import FormField from '../FormField.svelte';
  import Input from '../Input.svelte';
  import { t } from '../../i18n';
  import { isXrayRootPath, matchXKeenStoplist, XKEEN_PAREN_WORD } from '../../lib/xkeenStoplist';

  interface Props {
    createOpen: boolean;
    renameOpen: boolean;
    initialRenameValue?: string;
    /** Каталог, в котором создаётся файл (для подсказки стоп-списка XKeen). */
    createDir?: string;
    /** Каталог переименовываемого файла. */
    renameDir?: string;
    xrayDir: string;
    onCreate: (fileName: string) => void;
    onRename: (newName: string) => void;
    onCloseCreate: () => void;
    onCloseRename: () => void;
  }

  let {
    createOpen,
    renameOpen,
    initialRenameValue = '',
    createDir = '',
    renameDir = '',
    xrayDir,
    onCreate,
    onRename,
    onCloseCreate,
    onCloseRename
  }: Props = $props();

  // Поля сбрасываются при каждой смене createOpen / renameOpen и при смене initialRenameValue;
  // присваивание (ввод пользователя) действует до следующей такой смены.
  let newFileName = $derived.by(() => {
    void createOpen;
    return '';
  });
  let renameTarget = $derived(renameOpen ? initialRenameValue : '');

  // XKeen отменяет запуск Xray из-за таких имён только в корне каталога Xray.
  function stoplistWord(dir: string, name: string): string | null {
    const trimmed = name.trim();
    if (!trimmed || !dir || !isXrayRootPath(`${dir.replace(/\/$/, '')}/${trimmed}`, xrayDir)) {
      return null;
    }
    return matchXKeenStoplist(trimmed);
  }

  let createWord = $derived(stoplistWord(createDir, newFileName));
  let renameWord = $derived(stoplistWord(renameDir, renameTarget));

  function stoplistHint(word: string | null): string | undefined {
    if (!word) return undefined;
    return word === XKEEN_PAREN_WORD ? $t('stoplist.hint_parens') : $t('stoplist.hint', { word });
  }

  function handleCreate() {
    if (!newFileName.trim()) return;
    onCreate(newFileName.trim());
  }

  function handleRename() {
    if (!renameTarget.trim()) return;
    onRename(renameTarget.trim());
  }
</script>

<Modal open={createOpen} title={$t('editor.create_file')} onclose={onCloseCreate}>
  <FormField
    id="new-file-name"
    name="new_file_name"
    label={$t('editor.file_name')}
    srOnlyLabel
    warning={stoplistHint(createWord)}
  >
    {#snippet children({ id, name, describedBy, warned })}
      <Input
        {id}
        {name}
        {warned}
        bare
        data-initial-focus
        bind:value={newFileName}
        placeholder={$t('editor.file_name')}
        aria-describedby={describedBy}
        onkeydown={(e) => e.key === 'Enter' && handleCreate()}
      />
    {/snippet}
  </FormField>

  {#snippet footer()}
    <div class="confirm-modal-actions">
      <Button variant="secondary" onclick={onCloseCreate}>
        {$t('app.cancel')}
      </Button>
      <Button variant="primary" disabled={!newFileName.trim()} onclick={handleCreate}>
        {$t('editor.create_file')}
      </Button>
    </div>
  {/snippet}
</Modal>

<Modal open={renameOpen} title={$t('editor.rename_file')} onclose={onCloseRename}>
  <FormField
    id="rename-target"
    name="rename_target"
    label={$t('editor.new_name')}
    srOnlyLabel
    warning={stoplistHint(renameWord)}
  >
    {#snippet children({ id, name, describedBy, warned })}
      <Input
        {id}
        {name}
        {warned}
        bare
        data-initial-focus
        bind:value={renameTarget}
        placeholder={$t('editor.new_name')}
        aria-describedby={describedBy}
        onkeydown={(e) => e.key === 'Enter' && handleRename()}
      />
    {/snippet}
  </FormField>

  {#snippet footer()}
    <div class="confirm-modal-actions">
      <Button variant="secondary" onclick={onCloseRename}>
        {$t('app.cancel')}
      </Button>
      <Button variant="primary" disabled={!renameTarget.trim()} onclick={handleRename}>
        {$t('editor.rename_file')}
      </Button>
    </div>
  {/snippet}
</Modal>
