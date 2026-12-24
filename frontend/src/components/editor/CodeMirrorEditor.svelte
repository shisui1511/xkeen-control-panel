<script module lang="ts">
  import { disableErrorLogging } from 'best-effort-json-parser';

  // Неверный JSON — ввод пользователя, его показывает диагностика линтера разбора. Библиотека
  // разбора не должна писать в console.error ни текст после значения, ни значение без парсера
  // («no parser registered» при `{"a": }` или слове без кавычек): её вывод содержал текст документа
  // с ключами и адресами. Выключатель штатный и действует на все вызовы логгера библиотеки, в том
  // числе на обработчик лишних токенов по умолчанию. Модуль выполняется один раз при первом
  // импорте Редактора, до запуска линтеров; копия пакета одна, её же импортирует
  // codemirror-json-schema. WR-02 ревью 19.10; заменяет решение T-142-33.
  disableErrorLogging();
</script>

<script lang="ts">
  import { onMount, onDestroy, untrack } from 'svelte';
  import type { Attachment } from 'svelte/attachments';
  import { t as translate, currentLang, type Lang } from '../../i18n';
  import Icon from '../../lib/components/Icon.svelte';
  import Button from '../Button.svelte';
  import {
    EditorView,
    keymap,
    lineNumbers,
    highlightActiveLineGutter,
    highlightSpecialChars,
    drawSelection,
    dropCursor,
    rectangularSelection,
    crosshairCursor,
    highlightActiveLine
  } from '@codemirror/view';
  import { EditorState, Compartment } from '@codemirror/state';
  import { defaultKeymap, history, historyKeymap } from '@codemirror/commands';
  import { searchKeymap, highlightSelectionMatches } from '@codemirror/search';
  import {
    autocompletion,
    completionKeymap,
    closeBrackets,
    closeBracketsKeymap
  } from '@codemirror/autocomplete';
  import {
    foldGutter,
    indentOnInput,
    syntaxHighlighting,
    HighlightStyle,
    bracketMatching,
    foldKeymap,
    ensureSyntaxTree
  } from '@codemirror/language';
  import { lintKeymap, linter, type Diagnostic } from '@codemirror/lint';
  import { json, jsonParseLinter, jsonLanguage } from '@codemirror/lang-json';
  import { yaml, yamlLanguage } from '@codemirror/lang-yaml';
  import { hoverTooltip } from '@codemirror/view';
  import { tags as t } from '@lezer/highlight';

  // Schema support
  import {
    jsonSchemaLinter,
    jsonSchemaHover,
    jsonCompletion,
    stateExtensions,
    handleRefresh,
    parseJSONDocumentState
  } from 'codemirror-json-schema';
  import { yamlSchemaLinter, yamlSchemaHover, yamlCompletion } from 'codemirror-json-schema/yaml';
  import { createSchemaHoverOptions, createEnhancedTooltip } from './schemaTooltip';

  // Schema definitions
  import { xraySchema } from '../../schemas/xray';
  import { mihomoSchema } from '../../schemas/mihomo';
  import { localizeSchema } from '../../schemas/localize';
  import { blankJsonComments } from '../../lib/editor-utils';
  import { xraySnippetSource, mihomoSnippetSource } from '../../lib/snippets';

  const customHighlightStyle = HighlightStyle.define([
    { tag: t.keyword, color: 'var(--cm-keyword)' },
    { tag: t.string, color: 'var(--cm-string)' },
    { tag: t.number, color: 'var(--cm-number)' },
    { tag: t.comment, color: 'var(--cm-comment)' },
    { tag: t.propertyName, color: 'var(--cm-property)' },
    { tag: t.variableName, color: 'var(--cm-variable)' },
    { tag: t.operator, color: 'var(--cm-operator)' },
    { tag: t.bool, color: 'var(--cm-boolean)' },
    { tag: t.null, color: 'var(--cm-null)' },
    { tag: t.bracket, color: 'var(--cm-bracket)' },
    { tag: t.className, color: 'var(--cm-variable)' },
    { tag: t.typeName, color: 'var(--cm-keyword)' }
  ]);

  let {
    content = '',
    path = '',
    expertMode = false,
    schemaEnabled = true,
    readOnly = false,
    dirty = false,
    saving = false,
    view = $bindable(null),
    onContentChange,
    onCursorChange,
    onSave
  }: {
    content: string;
    path: string;
    expertMode: boolean;
    schemaEnabled: boolean;
    /** Файл панели: ввод с клавиатуры, вставка и перетаскивание не меняют документ */
    readOnly?: boolean;
    /** Есть ли несохранённые правки для кнопки во fullscreen-панели */
    dirty?: boolean;
    /** Индикатор сохранения для кнопки во fullscreen-панели */
    saving?: boolean;
    view: EditorView | null;
    onContentChange: (newContent: string) => void;
    onCursorChange: (line: number, col: number, pos: number, state: EditorState) => void;
    onSave?: () => void;
  } = $props();

  const schemaCompartment = new Compartment();
  const readOnlyCompartment = new Compartment();
  let lastPath = '';

  // Copy of the document with comments blanked out (same length, same line
  // breaks), parsed by the JSON grammar: positions match the real document.
  function blankedJsonState(state: EditorState) {
    return EditorState.create({
      doc: blankJsonComments(state.doc.toString()),
      extensions: [json()]
    });
  }

  /**
   * Linter for JSONC (files Xray reads with comments). Same as the strict
   * jsonParseLinter, but parses the text with comments blanked out, so error
   * positions point at the original text. Newer engines do not put a position
   * into the JSON.parse message; then the first error node of the syntax tree
   * is used.
   */
  function jsoncParseLinter() {
    return (view: EditorView): Diagnostic[] => {
      const doc = view.state.doc;
      const blanked = blankedJsonState(view.state);
      try {
        JSON.parse(blanked.doc.toString());
      } catch (e) {
        if (!(e instanceof SyntaxError)) throw e;
        let pos: number | null = null;
        let m: RegExpMatchArray | null;
        if ((m = e.message.match(/at position (\d+)/))) {
          pos = Math.min(+m[1], doc.length);
        } else if ((m = e.message.match(/at line (\d+) column (\d+)/))) {
          pos = Math.min(doc.line(Math.min(+m[1], doc.lines)).from + +m[2] - 1, doc.length);
        } else {
          ensureSyntaxTree(blanked, blanked.doc.length, 200)?.iterate({
            enter(node) {
              if (pos !== null) return false;
              if (node.type.isError) {
                pos = Math.min(node.from, doc.length);
                return false;
              }
            }
          });
        }
        const at = pos ?? 0;
        return [{ from: at, to: at, severity: 'error', message: e.message }];
      }
      return [];
    };
  }

  // Document parser for the schema linter: comments are blanked in a copy of
  // the state, so pointers (positions) still match the real document.
  function jsoncDocumentParser(state: EditorState) {
    return parseJSONDocumentState(blankedJsonState(state));
  }

  function getSchemaExtensions(filePath: string, expert: boolean = false, lang: Lang = 'ru') {
    if (!schemaEnabled) return [];

    const isYaml = filePath.endsWith('.yaml') || filePath.endsWith('.yml');
    const isJson = filePath.endsWith('.json');
    const isXray = filePath.includes('xray');

    let schema: any = null;
    if (isXray) {
      schema = xraySchema;
    } else if (filePath.includes('mihomo') || filePath.includes('config.yaml')) {
      schema = mihomoSchema;
    }

    if (!schema) return [];
    schema = localizeSchema(schema, lang);

    const snippetSource = isXray ? xraySnippetSource : mihomoSnippetSource;

    const hoverOpts = createSchemaHoverOptions(lang);
    const jsonHover = jsonSchemaHover(hoverOpts);
    const yamlHover = yamlSchemaHover(hoverOpts);

    const enhancedJsonHover = async (v: EditorView, pos: number, side: -1 | 1) => {
      const tt = await jsonHover(v, pos, side);
      return createEnhancedTooltip(tt, v, pos);
    };

    const enhancedYamlHover = async (v: EditorView, pos: number, side: -1 | 1) => {
      const tt = await yamlHover(v, pos, side);
      return createEnhancedTooltip(tt, v, pos);
    };

    if (isJson) {
      // Xray reads JSONC: comments are not errors there; other JSON stays strict
      const parseLinter = isXray ? jsoncParseLinter() : jsonParseLinter();
      const schemaLinter = isXray
        ? jsonSchemaLinter({ jsonParser: jsoncDocumentParser })
        : jsonSchemaLinter();
      if (expert) {
        return [
          linter(parseLinter, { delay: 300 }),
          jsonLanguage.data.of({ autocomplete: jsonCompletion() }),
          jsonLanguage.data.of({ autocomplete: snippetSource }),
          hoverTooltip(enhancedJsonHover),
          stateExtensions(schema)
        ];
      }
      return [
        linter(parseLinter, { delay: 300 }),
        linter(schemaLinter, { needsRefresh: handleRefresh }),
        jsonLanguage.data.of({ autocomplete: jsonCompletion() }),
        jsonLanguage.data.of({ autocomplete: snippetSource }),
        hoverTooltip(enhancedJsonHover),
        stateExtensions(schema)
      ];
    }

    if (isYaml) {
      if (expert) {
        return [
          yamlLanguage.data.of({ autocomplete: yamlCompletion() }),
          yamlLanguage.data.of({ autocomplete: snippetSource }),
          hoverTooltip(enhancedYamlHover),
          stateExtensions(schema)
        ];
      }
      return [
        linter(yamlSchemaLinter(), { needsRefresh: handleRefresh }),
        yamlLanguage.data.of({ autocomplete: yamlCompletion() }),
        yamlLanguage.data.of({ autocomplete: snippetSource }),
        hoverTooltip(enhancedYamlHover),
        stateExtensions(schema)
      ];
    }

    return [];
  }

  // readOnly: EditorState.readOnly отклоняет изменения документа от ввода, а
  // EditorView.editable выключает contenteditable (нет каретки и экранной клавиатуры).
  function readOnlyExtensions(ro: boolean) {
    return [EditorState.readOnly.of(ro), EditorView.editable.of(!ro)];
  }

  // Create the EditorView in the container, or reset its state when the file path changes.
  // Reads `path` only; everything else is untracked, so typing or option changes never rebuild it.
  const mountEditor: Attachment<HTMLDivElement> = (node) => {
    const currentPath = path;
    if (!currentPath) return;

    untrack(() => {
      if (view && view.dom.isConnected && lastPath === currentPath) return;

      lastPath = currentPath;
      const lang = currentPath.endsWith('.yaml') || currentPath.endsWith('.yml') ? yaml() : json();
      const schemaExts = getSchemaExtensions(currentPath, expertMode, $currentLang);

      const state = EditorState.create({
        doc: content,
        extensions: [
          lineNumbers(),
          highlightActiveLineGutter(),
          highlightSpecialChars(),
          history(),
          foldGutter(),
          drawSelection(),
          dropCursor(),
          EditorState.allowMultipleSelections.of(true),
          indentOnInput(),
          syntaxHighlighting(customHighlightStyle),
          bracketMatching(),
          closeBrackets(),
          autocompletion(),
          rectangularSelection(),
          crosshairCursor(),
          highlightActiveLine(),
          highlightSelectionMatches(),
          keymap.of([
            {
              key: 'Mod-s',
              run: () => {
                if (!readOnly) onSave?.();
                return true;
              }
            },
            ...closeBracketsKeymap,
            ...defaultKeymap,
            ...searchKeymap,
            ...historyKeymap,
            ...foldKeymap,
            ...completionKeymap,
            ...lintKeymap
          ]),
          lang,
          EditorView.lineWrapping,
          EditorView.updateListener.of((update) => {
            if (update.docChanged) {
              const currentContent = update.state.doc.toString();
              onContentChange(currentContent);
            }
            if (update.selectionSet || update.docChanged) {
              const pos = update.state.selection.main.head;
              const line = update.state.doc.lineAt(pos);
              onCursorChange(line.number, pos - line.from + 1, pos, update.state);
            }
          }),
          schemaCompartment.of(schemaExts),
          readOnlyCompartment.of(readOnlyExtensions(readOnly))
        ]
      });

      if (view) {
        if (view.dom.isConnected) {
          view.setState(state);
        } else {
          view.destroy();
          view = new EditorView({ state, parent: node });
        }
      } else {
        view = new EditorView({ state, parent: node });
      }
    });
  };

  // Schema/expert mode/language change for the same file: reconfigure the compartment in place
  const syncSchema: Attachment<HTMLDivElement> = () => {
    const currentExpertMode = expertMode;
    const currentLang_ = $currentLang;
    const currentView = untrack(() => view);
    const currentPath = untrack(() => path);
    if (!currentView || !currentPath || !currentView.dom.isConnected) return;
    currentView.dispatch({
      effects: schemaCompartment.reconfigure(
        getSchemaExtensions(currentPath, currentExpertMode, currentLang_)
      )
    });
  };

  // Смена readOnly без пересоздания состояния (как у schemaCompartment): история и курсор целы
  const syncReadOnly: Attachment<HTMLDivElement> = () => {
    const ro = readOnly;
    const currentView = untrack(() => view);
    if (!currentView || !currentView.dom.isConnected) return;
    currentView.dispatch({ effects: readOnlyCompartment.reconfigure(readOnlyExtensions(ro)) });
  };

  // Keep editor content in sync with external updates if path is unchanged
  const syncContent: Attachment<HTMLDivElement> = () => {
    const next = content;
    const currentView = untrack(() => view);
    if (currentView && next !== currentView.state.doc.toString()) {
      currentView.dispatch({
        changes: { from: 0, to: currentView.state.doc.length, insert: next }
      });
    }
  };

  let isFullscreen = $state(false);

  function toggleFullscreen(e: MouseEvent) {
    const wrapper = (e.currentTarget as HTMLElement).closest<HTMLElement>('.editor-cm-wrapper');
    isFullscreen = !isFullscreen;
    if (isFullscreen) {
      if (wrapper?.requestFullscreen) {
        wrapper.requestFullscreen().catch(() => {});
      } else if (document.documentElement.requestFullscreen) {
        document.documentElement.requestFullscreen().catch(() => {});
      }
    } else {
      if (document.fullscreenElement) {
        document.exitFullscreen().catch(() => {});
      }
    }
  }

  function handleFullscreenChange() {
    isFullscreen = !!document.fullscreenElement;
  }

  function handleKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape') {
      // Modal.svelte's own exit-fullscreen call is asynchronous, so
      // `fullscreenchange` may not have reset `isFullscreen` yet when Escape
      // arrives here. While a dialog is open it owns Escape — yield instead
      // of double-acting on the same keypress (G-71-29).
      const target = e.target as HTMLElement | null;
      if (target?.closest?.('[role="dialog"][aria-modal="true"]')) return;
    }
    if (e.key === 'Escape' && isFullscreen) {
      isFullscreen = false;
      if (document.fullscreenElement) {
        document.exitFullscreen().catch(() => {});
      }
    }
  }

  onMount(() => {
    document.addEventListener('fullscreenchange', handleFullscreenChange);
  });

  onDestroy(() => {
    document.removeEventListener('fullscreenchange', handleFullscreenChange);
    if (view) {
      view.destroy();
      view = null;
    }
  });
</script>

<svelte:window onkeydown={handleKeydown} />

<div
  class={['editor-cm-wrapper', { 'is-fullscreen': isFullscreen }]}
  {@attach mountEditor}
  {@attach syncSchema}
  {@attach syncReadOnly}
  {@attach syncContent}
>
  <div class={['editor-cm-toolbar', { 'is-fullscreen': isFullscreen }]}>
    {#if isFullscreen && !readOnly && onSave}
      <Button
        variant="primary"
        size="xs"
        loading={saving}
        disabled={!dirty}
        testid="cm-fullscreen-save"
        class="cm-fullscreen-save-btn"
        onclick={() => onSave?.()}
      >
        {#if !saving}
          <Icon name="save" size={14} />
        {/if}
        {$translate('app.save')}
      </Button>
    {/if}
    <button
      type="button"
      class="editor-cm-tool-btn tap-zone-44"
      onclick={toggleFullscreen}
      title={isFullscreen ? $translate('editor.exit_fullscreen') : $translate('editor.fullscreen')}
      aria-label={isFullscreen
        ? $translate('editor.exit_fullscreen')
        : $translate('editor.fullscreen')}
    >
      {#if isFullscreen}
        <svg
          width="14"
          height="14"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="2"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          <path
            d="M8 3v3a2 2 0 0 1-2 2H3m18 0h-3a2 2 0 0 1-2-2V3m0 18v-3a2 2 0 0 1 2-2h3M3 16h3a2 2 0 0 1 2 2v3"
          />
        </svg>
      {:else}
        <svg
          width="14"
          height="14"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="2"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          <path d="M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7" />
        </svg>
      {/if}
    </button>
  </div>
</div>

<style>
  /* .editor-cm-wrapper geometry is owned by layout.css (unconditional
     !important rule) — keeping a second copy here risks silent drift. */
  :global(.cm-editor) {
    flex: 1 !important;
    display: flex !important;
    flex-direction: column !important;
    height: 100% !important;
    font-size: var(--font-size-base);
    background: var(--cm-bg) !important;
    color: var(--fg-primary) !important;
  }
  :global(.cm-scroller) {
    flex: 1 !important;
    overflow: auto !important;
    scrollbar-width: thin;
    scrollbar-color: var(--border) transparent;
  }
  :global(.cm-gutters) {
    background: var(--cm-bg) !important;
    border-right: 1px solid var(--cm-border) !important;
    color: var(--fg-dim) !important;
  }
  :global(.cm-gutter) {
    background: var(--cm-bg) !important;
    color: var(--fg-dim) !important;
  }
  :global(.cm-activeLineGutter) {
    background-color: var(--cm-active-line) !important;
    color: var(--accent) !important;
  }
  :global(.cm-activeLine) {
    background-color: var(--cm-active-line) !important;
  }
  :global(.cm-selectionBackground) {
    background: var(--hover) !important;
  }
  :global(.cm-content) {
    font-family: var(--font-family-mono) !important;
    font-variant-ligatures: none;
    hyphens: none;
  }
  :global(.cm-scroller::-webkit-scrollbar) {
    width: 6px;
    height: 6px;
  }
  :global(.cm-scroller::-webkit-scrollbar-track) {
    background: transparent;
  }
  :global(.cm-scroller::-webkit-scrollbar-thumb) {
    background: var(--border);
    border-radius: var(--radius-sm);
  }
  :global(.cm-scroller::-webkit-scrollbar-thumb:hover) {
    background: var(--fg-dim);
  }

  /* Schema hover tooltip — modern IDE-grade layout matching Keenetic/Netcraze design system */
  :global(.cm-tooltip) {
    z-index: var(--z-dropdown);
    max-width: min(580px, calc(100vw - var(--spacing-8)));
    overflow-wrap: anywhere;
  }

  :global(.cm-tooltip:has(.cm-schema-tooltip)),
  :global(.cm-tooltip:has(.cm6-json-schema-hover)) {
    background: var(--bg-elevated) !important;
    border: 1px solid var(--border-strong) !important;
    border-radius: var(--radius-lg) !important;
    box-shadow:
      var(--shadow-md),
      0 0 0 1px var(--border) !important;
    padding: 0 !important;
    min-width: min(320px, calc(100vw - var(--spacing-8)));
    max-width: min(580px, calc(100vw - var(--spacing-8))) !important;
    max-height: min(480px, 75vh) !important;
    overflow: hidden !important;
  }

  /* Tooltip arrow integration */
  :global(.cm-tooltip.cm-tooltip-above > .cm-tooltip-arrow:after) {
    border-top-color: var(--bg-elevated) !important;
  }
  :global(.cm-tooltip.cm-tooltip-below > .cm-tooltip-arrow:after) {
    border-bottom-color: var(--bg-card) !important;
  }
  :global(.cm-tooltip.cm-tooltip-above > .cm-tooltip-arrow:before) {
    border-top-color: var(--border-strong) !important;
  }
  :global(.cm-tooltip.cm-tooltip-below > .cm-tooltip-arrow:before) {
    border-bottom-color: var(--border-strong) !important;
  }

  /* Root container */
  :global(.cm-schema-tooltip) {
    display: flex;
    flex-direction: column;
    max-height: inherit;
    font-family: var(--font-family-sans);
    color: var(--fg-secondary);
  }

  /* 1. Header */
  :global(.cm-schema-tooltip-header) {
    padding: var(--spacing-3) var(--spacing-4);
    background: var(--bg-card);
    border-bottom: 1px solid var(--border);
    flex-shrink: 0;
  }
  :global(.cm-schema-tooltip-title-row) {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-2);
    flex-wrap: wrap;
  }
  :global(.cm-schema-tooltip-name-group) {
    display: flex;
    align-items: baseline;
    gap: var(--spacing-1);
    font-family: var(--font-family-mono);
    font-size: var(--font-size-sm);
    min-width: 0;
  }
  :global(.cm-schema-tooltip-path) {
    color: var(--fg-dim);
    font-size: var(--font-size-xs);
  }
  :global(.cm-schema-tooltip-name) {
    color: var(--fg-primary);
    font-weight: 600;
    letter-spacing: -0.01em;
  }
  :global(.cm-schema-tooltip-badges) {
    display: flex;
    align-items: center;
    gap: var(--spacing-1-5);
    flex-wrap: wrap;
  }
  :global(.cm-schema-badge-type) {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-2xs);
    font-weight: 600;
    padding: var(--spacing-0-5) var(--spacing-2);
    border-radius: var(--radius-full);
    background: color-mix(in srgb, var(--accent) 15%, transparent);
    color: var(--accent);
    border: 1px solid color-mix(in srgb, var(--accent) 30%, transparent);
  }
  :global(.cm-schema-badge-required) {
    font-size: var(--font-size-2xs);
    font-weight: 600;
    padding: var(--spacing-0-5) var(--spacing-1-5);
    border-radius: var(--radius-full);
    background: color-mix(in srgb, var(--danger) 15%, transparent);
    color: var(--danger);
    border: 1px solid color-mix(in srgb, var(--danger) 30%, transparent);
  }
  :global(.cm-schema-badge-default) {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1);
    font-size: var(--font-size-2xs);
    padding: var(--spacing-0-5) var(--spacing-2);
    border-radius: var(--radius-full);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    color: var(--fg-secondary);
  }
  :global(.cm-schema-badge-default code) {
    color: var(--fg-primary);
    font-family: var(--font-family-mono);
    font-weight: 600;
  }

  /* 2. Body */
  :global(.cm-schema-tooltip-body) {
    padding: var(--spacing-3) var(--spacing-4);
    font-size: var(--font-size-sm);
    line-height: 1.6;
    overflow-y: auto;
    scrollbar-width: thin;
    scrollbar-color: var(--border-strong) transparent;
  }
  :global(.cm-schema-tooltip-body::-webkit-scrollbar) {
    width: 6px;
  }
  :global(.cm-schema-tooltip-body::-webkit-scrollbar-track) {
    background: transparent;
  }
  :global(.cm-schema-tooltip-body::-webkit-scrollbar-thumb) {
    background: var(--border-strong);
    border-radius: var(--radius-sm);
  }
  :global(.cm-schema-tooltip-description p) {
    margin: 0 0 var(--spacing-2) 0;
  }
  :global(.cm-schema-tooltip-description p:last-child) {
    margin-bottom: 0;
  }
  :global(.cm-schema-tooltip-description strong) {
    color: var(--fg-primary);
    font-weight: 600;
  }
  :global(.cm-schema-tooltip-description code) {
    background: var(--bg-card);
    color: var(--accent);
    border: 1px solid var(--border);
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    padding: var(--spacing-0-5) var(--spacing-1-5);
    border-radius: var(--radius-xs);
  }

  /* Option cards for bullet lists */
  :global(.cm-schema-tooltip-description ul) {
    list-style: none;
    padding: 0;
    margin: var(--spacing-2) 0;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
  }
  :global(.cm-schema-tooltip-description li) {
    position: relative;
    padding: var(--spacing-2) var(--spacing-3);
    background: var(--bg-card);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    font-size: var(--font-size-xs);
    line-height: 1.5;
    transition:
      border-color var(--transition-fast),
      background var(--transition-fast);
  }
  :global(.cm-schema-tooltip-description li:hover) {
    border-color: var(--border-strong);
    background: var(--bg-elevated);
  }
  :global(.cm-schema-tooltip-description li p) {
    margin: 0;
  }
  :global(.cm-schema-tooltip-description li strong) {
    color: var(--accent);
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    background: color-mix(in srgb, var(--accent) 10%, transparent);
    padding: var(--spacing-0-5) var(--spacing-1-5);
    border-radius: var(--radius-xs);
    display: inline-block;
    margin-right: var(--spacing-1);
  }

  /* Warning / tip callouts for blockquotes */
  :global(.cm-schema-tooltip-description blockquote) {
    margin: var(--spacing-3) 0 var(--spacing-1) 0;
    padding: var(--spacing-3) var(--spacing-3);
    background: color-mix(in srgb, var(--warning) 12%, var(--bg-card));
    border: 1px solid color-mix(in srgb, var(--warning) 30%, transparent);
    border-left: 3px solid var(--warning);
    border-radius: var(--radius-sm);
    color: var(--fg-primary);
    font-size: var(--font-size-xs);
    line-height: 1.5;
  }
  :global(.cm-schema-tooltip-description blockquote p) {
    margin: 0;
  }

  /* 3. Enum Pills Section */
  :global(.cm-schema-tooltip-enums) {
    padding: var(--spacing-3) var(--spacing-4);
    background: color-mix(in srgb, var(--bg-card) 60%, transparent);
    border-top: 1px solid var(--border);
    display: flex;
    flex-direction: column;
    gap: var(--spacing-2);
    flex-shrink: 0;
  }
  :global(.cm-schema-tooltip-enums-header) {
    display: flex;
    align-items: center;
    gap: var(--spacing-2);
    font-size: var(--font-size-2xs);
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.05em;
    color: var(--fg-dim);
  }
  :global(.cm-schema-enums-icon) {
    color: var(--accent);
    flex-shrink: 0;
  }
  :global(.cm-schema-tooltip-enums-list) {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-1-5);
  }
  :global(.cm-schema-enum-pill) {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1);
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    padding: var(--spacing-0-5) var(--spacing-2);
    border-radius: var(--radius-sm);
    background: var(--bg-card);
    border: 1px solid var(--border);
    color: var(--fg-primary);
    transition:
      color var(--transition-fast),
      background-color var(--transition-fast),
      border-color var(--transition-fast),
      box-shadow var(--transition-fast),
      opacity var(--transition-fast),
      transform var(--transition-fast);
  }
  :global(.cm-schema-enum-pill:hover) {
    border-color: var(--accent);
    color: var(--accent);
  }
  :global(.cm-schema-enum-pill.is-default) {
    border-color: color-mix(in srgb, var(--accent) 40%, transparent);
    background: color-mix(in srgb, var(--accent) 8%, var(--bg-card));
  }
  :global(.cm-schema-enum-default-tag) {
    font-size: var(--font-size-2xs);
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    padding: 0 var(--spacing-1);
    border-radius: var(--radius-xs);
    background: color-mix(in srgb, var(--accent) 12%, var(--bg-card));
    color: var(--accent-text);
  }

  /* 4. Footer Constraints */
  :global(.cm-schema-tooltip-footer) {
    padding: var(--spacing-2) var(--spacing-4);
    background: var(--bg-card);
    border-top: 1px solid var(--border);
    display: flex;
    align-items: center;
    gap: var(--spacing-3);
    flex-wrap: wrap;
    font-size: var(--font-size-xs);
    flex-shrink: 0;
  }
  :global(.cm-schema-constraint) {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-1);
  }
  :global(.cm-constraint-label) {
    color: var(--fg-dim);
  }
  :global(.cm-schema-constraint code) {
    color: var(--fg-primary);
    font-family: var(--font-family-mono);
    font-weight: 600;
  }

  /* Fallback library styles for any third-party hover */
  :global(.cm6-json-schema-hover) {
    font-family: var(--font-family-sans);
    color: var(--fg-secondary);
  }
  :global(.cm6-json-schema-hover--description) {
    padding: var(--spacing-3) var(--spacing-4);
    font-size: var(--font-size-sm);
    line-height: 1.5;
  }
  :global(.cm6-json-schema-hover--code-wrapper) {
    border-top: 1px solid var(--border);
    padding: var(--spacing-2) var(--spacing-4);
    background: var(--bg-card);
    border-radius: 0 0 var(--radius-md) var(--radius-md);
  }
  :global(.cm6-json-schema-hover--code) {
    font-family: var(--font-family-mono);
    font-size: var(--font-size-xs);
    color: var(--fg-dim);
  }
  :global(.cm6-json-schema-hover--code code) {
    background: transparent;
    color: var(--accent);
    padding: 0;
  }

  @media (max-width: 768px) {
    :global(.cm-gutters) {
      display: none !important;
    }

    :global(.cm-panel.cm-search) {
      flex-wrap: wrap;
    }

    :global(.cm-panel.cm-search input[name='search']),
    :global(.cm-panel.cm-search input[name='replace']) {
      width: 100% !important;
      max-width: 100% !important;
    }

    :global(.cm-content > .cm-line:nth-child(-n + 2)) {
      padding-right: var(--spacing-12);
    }

    :global(.cm-content.cm-lineWrapping) {
      white-space: break-spaces;
      word-break: normal;
      overflow-wrap: anywhere;
    }
  }

  /* 16px anti-zoom для полотна кода только на узких экранах и touch-устройствах без мыши */
  @media (max-width: 768px), (hover: none) and (pointer: coarse) {
    :global(.cm-editor) {
      font-size: var(--font-size-lg);
    }
  }

  /* Сенсорные метрики: кнопки/поля панели поиска >=44px с зазором >=8px без мобильной перестройки раскладки */
  @media (max-width: 768px), (pointer: coarse) {
    :global(.cm-panel.cm-search) {
      padding: var(--spacing-2);
      gap: var(--spacing-2);
      background: var(--bg-card);
      border-bottom: 1px solid var(--border);
    }

    :global(.cm-panel.cm-search input[name='search']),
    :global(.cm-panel.cm-search input[name='replace']) {
      font-size: var(--font-size-lg);
      min-height: 44px;
    }

    :global(.cm-panel.cm-search button) {
      min-width: 44px;
      min-height: 44px;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      touch-action: manipulation;
    }

    :global(.cm-panel.cm-search label) {
      min-height: 44px;
      display: inline-flex;
      align-items: center;
      gap: var(--spacing-2);
    }

    .editor-cm-toolbar :global(.cm-fullscreen-save-btn) {
      min-height: 44px;
      padding: 0 var(--spacing-3);
      touch-action: manipulation;
    }
  }
</style>
