# Дизайн-система панели (3.0)

Один источник правды для вида панели: 4-слойный CSS в `src/styles/`, компоненты в
`src/components/` и `src/lib/components/`, общие хелперы в `src/lib/` и 12 стражей в
`scripts/check-*.cjs`. Стражи запускаются командами `npm run check:contrast`,
`npm run check:bundle-size`, `npm run check:i18n` и работают в CI на каждой сборке.

Правило по умолчанию: **сначала токен и компонент, потом свой CSS.** Если нужного варианта
нет, добавьте его в систему (токен, модификатор, проп), а не локальный класс в компоненте.

## 4-слойная архитектура CSS

Точка входа — `src/main.ts`: `import './styles/fonts.css'` и `import './styles/global.css'`
подключаются строго **до** `import App from './App.svelte'`, чтобы базовые слои всегда
предшествовали scoped-правилам `.svelte-*` в собранном бандле.

`src/styles/global.css` — плоский манифест без `@layer` и собственных правил, ровно 4 `@import`:

1. `src/styles/tokens.css` — **0 цветов, 0 теней**: типографика, отступы, радиусы,
   11-ступенчатая лестница слоёв, движение, метрики каркаса, safe-area, весь контракт
   плотности `[data-density='comfortable'|'compact']`, сенсорный пол `>=44px`,
   `:root[data-theme-switching]` и симметричная редукция движения (`prefers-reduced-motion` и
   `:root[data-motion='reduced']`).
2. `src/styles/themes.css` — **единственный слой цветовых литералов и теней**: матрица
   `5 тем × 4 акцента` (`dark`, `charcoal`, `dusk`, `amber`, `light` × `blue`, `indigo`,
   `steel`, `graphite`), калибровка WCAG AA (`>= 4.5:1` для текста, включая 15% self-tint;
   `>= 3.0:1` для `--border-control`), инвариантно тёмная палитра терминала, тени, свечения
   тостов, CodeMirror, цветовая последовательность графиков и `@media print`.
3. `src/styles/primitives.css` — **0 цветовых литералов, 0 `[data-theme/scheme/accent/density]`**:
   низкоспецифичный reset, типографика, двухъярусные кольца фокуса, `@media (forced-colors: active)`,
   `@media (hover: hover)`, `.card` (включая `.card.card-flat`, `.card.card-rows`, `.card.card-flush`,
   `.card-row`, `.card-section`, `.card-footer` и нормализацию вложенных `.card .card`),
   `.disclosure*`, `.btn*`, `.input*` (включая `.input-frameless`, `.input-search-wrap` и
   `.input-clear-btn`), `.field-row`, `.checkbox`, `.toggle-switch`, `.badge*`, `.table-container` и
   `table.data-table`, `.alert*` (включая `.alert-info`), унифицированные `.diff-line*`,
   `.code-block`, `.stat-bar`, `.spinner`, `.toolbar*`, `.filters`, `.confirm-modal-actions`,
   `.floating-progress-bar`, утилиты, сенсорный пол `:where([role='menu'] [role^='menuitem'])` и
   `.tap-zone-44`.
4. `src/styles/layout.css` — **0 цветовых литералов, 0 `[data-theme/scheme/accent/density]`**,
   **0 переопределений `.btn*`/`.input*`/`.badge*`**: `scrollbar-gutter: stable`,
   `overflow-x: clip`, `100svh`, `.dashboard-layout`, `.center-container`, `.container`,
   `.sidebar`, `.mobile-header`, единое правило экранной клавиатуры `:root:has(...)`,
   `.api-offline`, `.page-header*`, `.page-sections`, `.page-sections-grid` (`>= 1440px` +
   `.span-full`), обёртки редактора без `isolation: isolate`, `.ptr-indicator` и `@media print`.

Бюджет критического CSS проверяется `check-bundle-size.cjs`: `<= 32 KB` gzip, 0 неинлайненных
`@import`, 0 внешних `url(http/https/...)` и встроенных `url(data:...)`, монотонный порядок
якорей `@font-face < --spacing-4 < --bg-card < .btn < .sidebar < .svelte-`.

## Токены

Все не-цветовые токены объявлены в `tokens.css`, все цветовые и теневые — в `themes.css`.
У токена из `:root` запасное значение не пишется: `var(--spacing-2)`, а не
`var(--spacing-2, 8px)` — `check-css-tokens.cjs` запрещает лишние fallback-значения,
устаревшие алиасы и сверяет все упомянутые здесь имена токенов с `tokens.css` + `themes.css`.

### Цвет (`themes.css`)

| Роль                     | Токены                                                                                                                                                                                                                                                                                                                           |
| ------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Поверхности              | `--bg`, `--bg-page`, `--bg-card`, `--bg-elevated`, `--bg-deep` (тёмный хром во всех темах), `--bg-group-head-from`, `--bg-group-head-to`, `--surface-overlay-from`, `--surface-overlay-to`                                                                                                                                       |
| Текст                    | `--fg-primary`, `--fg-secondary`, `--fg-dim` (подписи 12px, `>= 4.5:1`), `--fg-faint` (**только декор/линии**, `color: var(--fg-faint)` запрещён)                                                                                                                                                                                |
| Линии и скроллбары       | `--border`, `--border-light`, `--border-strong`, `--border-control` (рамка контролов, `>= 3.0:1`), `--scrollbar-thumb`, `--scrollbar-thumb-hover`                                                                                                                                                                                |
| Акцент                   | `--accent`, `--accent-hover`, `--accent-2`, `--accent-rgb`, `--accent-text`, `--accent-soft`, `--accent-line`, `--hover`                                                                                                                                                                                                         |
| Статусы                  | `--success`, `--warning`, `--danger`, `--purple`, `--success-soft`, `--warning-soft`, `--danger-soft`                                                                                                                                                                                                                            |
| Наложения и хром         | `--card-highlight`, `--badge-surface`, `--scrim`, `--surface-tint-faint`, `--surface-tint`, `--surface-tint-strong`                                                                                                                                                                                                              |
| Текст на заливке и хроме | `--btn-primary-text`, `--on-danger`, `--on-warning`, `--on-deep`, `--on-deep-dim`, `--on-deep-line`, `--on-deep-led`, `--on-deep-accent`, `--on-deep-warning`                                                                                                                                                                    |
| Свотчи акцентов          | `--swatch-check`, `--swatch-blue`, `--swatch-indigo`, `--swatch-steel`, `--swatch-graphite`                                                                                                                                                                                                                                      |
| Терминал (всегда тёмный) | `--bg-terminal`, `--fg-terminal`, `--fg-terminal-info`, `--fg-terminal-success`, `--fg-terminal-warning`, `--fg-terminal-danger`, `--fg-terminal-dim`, `--fg-terminal-magenta`, `--fg-terminal-black`, `--fg-terminal-selection`, `--scrollbar-terminal-thumb`, `--scrollbar-terminal-thumb-hover`, `--scrollbar-terminal-track` |
| CodeMirror               | `--cm-bg`, `--cm-keyword`, `--cm-string`, `--cm-number`, `--cm-comment`, `--cm-property`, `--cm-variable`, `--cm-operator`, `--cm-boolean`, `--cm-null`, `--cm-bracket`, `--cm-active-line`, `--cm-border`                                                                                                                       |
| Ряды данных              | `--seq-1`, `--seq-2`, `--seq-3`, `--seq-4`, `--seq-5`, `--seq-6`, `--seq-7`, `--seq-8` (цвет по индексу элемента, `>= 4.5:1` включая 15% self-tint)                                                                                                                                                                              |

Полупрозрачность цвета из токена — через `color-mix(in srgb, var(--success) 14%, transparent)`
или `rgba(var(--accent-rgb), 0.2)`. Сырые hex/rgba-литералы запрещены вне `themes.css`
(`check-hardcoded-colors.cjs` и `check-css-tokens.cjs` с пустыми белыми списками). Контраст
во всех 20 комбинациях (`5 тем × 4 акцента`) проверяет `check-contrast.cjs`
(`scripts/contrast-pairs.json`).

Использование `--fg-faint` в свойстве `color` запрещено — любой читаемый текст и декоративные
подписи используют `--fg-dim` (или `--fg-terminal-dim` на тёмном терминале).

### Отступы (`tokens.css`)

Шаг 4px: номер × 4px, полушаги — через дефис.

| Токен           | px  |     | Токен          | px  |
| --------------- | --- | --- | -------------- | --- |
| `--spacing-0-5` | 2   |     | `--spacing-4`  | 16  |
| `--spacing-1`   | 4   |     | `--spacing-5`  | 20  |
| `--spacing-1-5` | 6   |     | `--spacing-6`  | 24  |
| `--spacing-2`   | 8   |     | `--spacing-8`  | 32  |
| `--spacing-2-5` | 10  |     | `--spacing-10` | 40  |
| `--spacing-3`   | 12  |     | `--spacing-12` | 48  |
| `--spacing-3-5` | 14  |     | `--spacing-16` | 64  |

Для `padding`, `margin` и `gap` литералом допустимы только `0` и `±1px` (оптическая подгонка).
Отрицательный отступ — `calc(-1 * var(--spacing-2))`.

### Типографика (`tokens.css`, `fonts.css`)

- **Размеры:** `--font-size-2xs` (11px) · `--font-size-xs` (12px) · `--font-size-sm` (13px) ·
  `--font-size-base` (14px) · `--font-size-lg` (16px) · `--font-size-xl` (18px) ·
  `--font-size-2xl` (22px) · `--font-size-3xl` (24px). На `@media (max-width: 768px), (pointer: coarse)`
  все поля ввода используют `--font-size-lg` (16px) против авто-зума iOS. Литералы в `px`/`rem`
  запрещены (`check-font-sizes.cjs`).
- **Интерлиньяж:** `--leading-tight` (1.25) · `--leading-normal` (1.5) · `--leading-mono` (1.55).
- **Шрифты:** `--font-family-sans` (`Manrope` + метрический локальный fallback + `TwemojiMozilla`),
  `--font-family-mono` (`JetBrains Mono` + метрический локальный fallback + `TwemojiMozilla`).
  Тема `amber` переводит интерфейс на моноширинный шрифт и включает `font-synthesis-weight: none`.
- **Начертания:** ровно **3 рабочих начертания** — `400` (обычный текст), `500` (вторичные
  контролы, метаданные) и `600` (заголовки `h1..h3`, кнопки, `form-label`, `thead th`,
  `.badge--tag`, `.nav-group summary`). Вес `700`/`800` допустим **только** у логотипного слова
  `.brand-text`.
- **Числа и код:** `font-variant-numeric: tabular-nums` на `.num`, `.stat-value`, `.mono`, `td`;
  `font-variant-ligatures: none; hyphens: none` на коде, редакторах и терминалах.

### Радиусы и тени

- **Радиусы (`tokens.css`):** `--radius-xs` (3px) · `--radius-sm` (4px) · `--radius-md` (6px) ·
  `--radius` (8px) · `--radius-lg` (10px) · `--radius-xl` (12px) · `--radius-full` (9999px).
  Круг — литерал `50%`. Тема `amber` сжимает всю шкалу в `themes.css`.
- **Тени (`themes.css`):** `--shadow-sm` · `--shadow` · `--shadow-md` · `--shadow-lg` ·
  `--shadow-xl`, семантические кольца, свечения и тени хрома `--shadow-autofill`,
  `--shadow-focus`, `--shadow-focus-danger`, `--shadow-focus-warning`, `--shadow-glow-success`,
  `--shadow-glow-accent`, `--shadow-brand-mark`, `--shadow-nav-active`, `--shadow-offline-bar`,
  `--shadow-offline-led`, плюс свечения уведомлений `--toast-glow-success`, `--toast-glow-error`,
  `--toast-glow-warning`, `--toast-glow-info`. В `styles/primitives.css` и `styles/layout.css`
  разрешены только `none`, `inherit`, `var(--shadow)` и `var(--shadow-*)`, а сырые цвета в
  `box-shadow` запрещены везде (`check-scales.cjs` в режиме zero-tolerance).

### 11-ступенчатая лестница слоёв (`tokens.css`)

| Ступень | Токен               | Значение | Назначение                                                                                                            |
| ------- | ------------------- | -------- | --------------------------------------------------------------------------------------------------------------------- |
| 1       | `--z-sticky`        | 20       | липкие заголовки таблиц/фильтров, тулбар редактора                                                                    |
| 2       | `--z-sticky-banner` | 40       | `DraftBar`; мобильный лист бэкапов редактора = `+2`; `DnsConfirmBanner` = `calc(var(--z-sticky-banner) + 5)`          |
| 3       | `--z-dock`          | 90       | `BottomDock`; `.ptr-indicator` = `calc(var(--z-header) - 5)`                                                          |
| 4       | `--z-header`        | 100      | `.mobile-header`                                                                                                      |
| 5       | `--z-dropdown`      | 120      | локальные выпадающие списки и подсказки (`.cm-tooltip`)                                                               |
| 6       | `--z-sidebar`       | 200      | десктопный `Sidebar`                                                                                                  |
| 7       | `--z-drawer`        | 250      | `ResponsiveSidebarPanel`, инспектор `Connections` (подложка = `calc(var(--z-drawer) - 1)`)                            |
| 8       | `--z-fullscreen`    | 900      | полноэкранные `CodeMirror` и `Terminal` (строго ниже модальных окон)                                                  |
| 9       | `--z-modal`         | 1000     | порталируемые `Modal`, `ConfirmDialog`, `.floating-progress-bar`                                                      |
| 10      | `--z-popover`       | 1100     | порталируемые меню и поповеры (`ActionMenu`, `QuickSelectPopover`, `SystemQuickMenu`, `PingTargetQuickMenu`, тултипы) |
| 11      | `--z-toast`         | 9999     | контейнер уведомлений `Toast`                                                                                         |

Внутри одного компонента допустимы литералы от `-1` до `10`. Любой `z-index > 10` и ненулевой
`z-index` на `position: sticky|fixed` обязан использовать токен лестницы (`check-scales.cjs`
в режиме zero-tolerance).

### Плотность, сенсорный пол `>=44px`, каркас и safe-area (`tokens.css`)

- **Метрики каркаса:** `--sidebar-w` (252px), `--rail-w` (64px), `--dock-h` (58px; 44px на
  landscape `<=768×480`), `--dock-space`, `--mhdr-h` (53px), `--mhdr-total`, `--form-max-w`
  (880px), `--container-max-w` (2400px), `--modal-max-w` (520px), `--blur-chrome` (12px).
- **Safe-area и экранная клавиатура:** `--safe-top`, `--safe-right`, `--safe-bottom`,
  `--safe-left`, `--vv-height` (92dvh), `--vv-kb-inset` (0px) и `--vv-offset-top` (0px). Потоковые обёртки используют
  `min-height: 100vh; min-height: 100svh`, фиксированные и полноэкранные слои — `100vh; 100dvh` и
  `overscroll-behavior: contain`.
- **Контракт плотности:** `[data-density='comfortable']` и `[data-density='compact']` меняют
  **только** отступы и высоту десктопных строк таблицы: `--card-pad`, `--card-title-pad`,
  `--card-row-pad-y`, `--grid-gap`, `--section-gap`, `--table-row-h-base`. Десктопные базовые
  высоты `--btn-h-base` (38px) и `--input-h-base` (38px) от режима плотности не зависят.
- **Сенсорный пол `>=44×44px`:** на `@media (max-width: 768px), (pointer: coarse)` в обоих
  режимах плотности (`comfortable` и `compact`) принудительно действуют
  `--btn-h: max(var(--btn-h-base), 44px)`, `--input-h: max(var(--input-h-base), 44px)` и
  `--table-row-h: max(var(--table-row-h-base), 44px)`. Мелкие кнопки и иконки расширяют зону
  касания через `.tap-zone-44` / `::after`.
- **Брейкпоинты (`check-breakpoints.cjs`):** `max-width` 480 · 768 · 1024, `min-width`
  769 · 1024 · 1440 · 2401, `max-height` 480.
- **Гидратация без CLS:** `public/theme-init.js` (ES5, `complexity <= 6`) до первого кадра
  выставляет `data-theme`, `data-scheme`, `data-accent`, `data-density`, `data-motion` и `lang`;
  логика синхронизирована с `src/lib/theme.ts`, `src/stores.ts` и `src/lib/motion.svelte.ts`.

### Движение и GPU-композитинг (`tokens.css`, `src/lib/motion.svelte.ts`)

- **Длительности:** `--duration-instant` (80ms) · `--duration-fast` (140ms) · `--duration-exit`
  (160ms) · `--duration-enter` (200ms) · `--duration-move` (260ms) · `--duration-slow` (400ms) ·
  `--duration-spin` (800ms) · `--duration-pulse` (1600ms). Зеркало в JS — `DURATION` в
  `src/lib/motion.svelte.ts` (автосверка в `check-motion.cjs`).
- **Кривые и шорткаты:** `--ease-standard`, `--ease-out`, `--ease-in`, `--ease-spring`,
  `--transition-fast`, `--transition-normal`, `--transition-move`.
- **Инварианты GPU (`check-motion.cjs`):**
  - Внутри всех `@keyframes` по всему `src/` разрешены **только** `opacity` и `transform`.
  - Запрещены `transition: all`, безымянный `transition: var(--transition-*)`, `will-change`,
    `translateZ(0)`/`translate3d(0, 0, 0)`/`backface-visibility: hidden`, сырые `cubic-bezier`
    вне `tokens.css`, прямой `matchMedia('(prefers-reduced-motion'` и прямой импорт
    `svelte/transition` вне `src/lib/motion.svelte.ts`, а также незащищённый `behavior: 'smooth'`.
  - Любое правило `@media (prefers-reduced-motion: reduce)` должно иметь симметричное
    `:root[data-motion='reduced']`.
- **Containment и blur (`check-css-tokens.cjs`):** на каркасных обёртках (`.dashboard-layout`,
  `.main-content`, `.container`, `.page-sections`, `.card`) запрещены `container-type`,
  `content-visibility: auto`, `contain: layout|paint`, `transform`, `filter`, `backdrop-filter`.
  Безопасные `contain: content` применяются на `.code-block` и `.logs-console`, `contain: paint`
  — на `.stat-bar` и `.progress-track`. `--blur-chrome` допустим только на компактном плавающем
  хроме с непрозрачным fallback и сбросом в `forced-colors: active`.

## Порталы (`src/lib/portal.ts`) и экранная клавиатура (`src/lib/visualViewport.ts`)

Все всплывающие слои поверх прокручиваемых контейнеров и карточек используют единый модуль
`src/lib/portal.ts`:

- `portalToBody` — Svelte 5 `Attachment<HTMLElement>`, переносящий узел в `document.body` с
  очисткой `node.remove()` при размонтировании.
- `portalFocus(getTrigger?, options?)` — управление начальным фокусом порталируемого слоя,
  циклической навигацией `ArrowDown`/`ArrowUp`/`Home`/`End` для `role="menu"` и возвратом фокуса на
  триггер при закрытии.
- `acquireBodyScrollLock` / `releaseBodyScrollLock` / `resetBodyScrollLockPosition` — стековый
  счётчик блокировки прокрутки фона вокруг класса `body.drawer-locked` (общий для `Modal`,
  `AppShell` и `ResponsiveSidebarPanel`; снимает блокировку и восстанавливает `scrollY` только при
  возврате счётчика к `0`).
- `observeViewportReposition(place)` — пассивный rAF-коалесер (`scroll` с `{ capture: true,
passive: true }`, `resize` с `{ passive: true }`, не чаще 1 `requestAnimationFrame` на кадр).
- `clampToViewport` — зажим координат поповера с отступом `8px` от краёв вьюпорта.

Адаптация мобильных нижних листов под экранную клавиатуру вынесена в `src/lib/visualViewport.ts`:

- `trackVisualViewport` — rAF-коалесированный `Attachment<HTMLElement>` над `window.visualViewport`
  (`resize` и `scroll` с `{ passive: true }`) и `focusin` контейнера, выставляющий на узле
  переменные `--vv-height`, `--vv-kb-inset` и `--vv-offset-top`, атрибут `data-keyboard-open` при
  перекрытии клавиатурой `> 80px` и удерживающий активное поле вместе с его `.form-field`/`.field-group`
  в видимой области (`scrollIntoView({ block: 'nearest', behavior: 'auto' })`).

## Компоненты

| Компонент                              | Когда                                                                                                      | Главные пропсы                                                                                                                                                                                                                                                                                                                                          |
| -------------------------------------- | ---------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Button`                               | любое действие                                                                                             | `variant`: primary · secondary · ghost · danger · danger-soft · warning · warning-soft; `size`: md · sm · xs; `iconOnly` (+`ariaLabel`); `loading`; `testid`                                                                                                                                                                                            |
| `Input`                                | текстовое или поисковое поле                                                                               | авто-`id`/`name` (`$props.id()`), `class?: ClassValue`, `wrapperClass?: ClassValue`, `label` или `ariaLabel`, `type`, `size`: md · sm, `error`, `warning`, `hint`, `mono`, `bare`, `frameless`, `invalid`, `warned`, `clearable` + `onclear` + `clearLabel` (`.input-clear-btn` `44×44px`), `testid`, `bind:value`                                      |
| `PasswordField`                        | ввод пароля с переключателем видимости                                                                     | авто-`id`/`name` (`$props.id()`), `autocomplete` (`'current-password'` · `'new-password'`), `bind:value`, `placeholder`, `disabled` (блокирует и `.password-toggle`), `inputClass`, `autofocus`, `onkeydown`, `'aria-describedby'` / `ariaDescribedby`, `invalid` / `ariaInvalid`, `warned`, `testid`; `.password-toggle` `44×44px` на touch            |
| `Select`                               | выбор из списка (сырой `<select>` запрещён)                                                                | авто-`id`/`name` (`$props.id()`), `options` или `children`, `bind:value`, `ariaLabel`, `'aria-describedby'` / `ariaDescribedby`, `invalid` / `ariaInvalid` (`--danger` + `--shadow-focus-danger`), `warned` (`--warning` + `--shadow-focus-warning`), `wrapperClass`, `testid`                                                                          |
| `Checkbox`                             | флажок в форме, применяется кнопкой «Сохранить»                                                            | авто-`id`/`name` (`$props.id()`), `bind:checked`, `bind:indeterminate`, `disabled`, `label` или `children` (без текста — `ariaLabel`), `'aria-describedby'` / `ariaDescribedby`, `hint`, `warning`, `error`, `invalid`, `warned` (`aria-describedby`/`aria-invalid`), `testid`; десктоп `--spacing-8` (`32px`), touch `>= 44×44px`                      |
| `Toggle`                               | мгновенное «вкл/выкл» настройки                                                                            | авто-`id`/`name` (`$props.id()`), `bind:checked`, `ariaLabel`, `disabled`, `loading` (`disabled={disabled \|\| loading}`), `testid`; `role="switch"`                                                                                                                                                                                                    |
| `FormField`                            | обёртка поля формы со связкой `id`/`name`/`for`                                                            | авто-`id`/`name` (`$props.id()`), `label`, `srOnlyLabel`, `required`, `labelExtra`, `hint`, `error`, `warning`, `testid`, `children({ id, name, describedBy, invalid, warned })`; единые `.error-text` / `.warning-text` / `.form-hint`                                                                                                                 |
| `FilterToolbar`                        | однострочная панель поиска и фильтрации                                                                    | `bind:searchValue`, `searchPlaceholder`, `searchAriaLabel`, `clearLabel`, `countText` (`aria-live="polite"`, `tabular-nums`), сниппеты `filters`, `actions`, `onsearchinput`, `onclear`, `testid`, `searchTestid`; мобильный стек строго на `<= 768px`                                                                                                  |
| `SegmentedControl`                     | 2–5 взаимоисключающих режимов                                                                              | `items`, `bind:value`, `ariaLabel`, `disabled`, `partial`, `bare` (без внешней рамки и подложки внутри `FilterToolbar`); `min-height: var(--btn-h)`                                                                                                                                                                                                     |
| `Disclosure`                           | прогрессивное раскрытие `<details>/<summary>`                                                              | `bind:open`, `label` или сниппет `summary`, `children`, `summaryClass`, `bodyClass`, `ontoggle`, `testid`; `.disclosure-summary` (`>= 44px` на touch) + `<Icon name="chevron-right" size={14} class="chevron-turn" />`                                                                                                                                  |
| `ActionMenu`                           | порталируемое меню строк и переполнения (`⋯`)                                                              | `bind:open`, `items` (`label`, `icon?: IconName`, `disabled`, `danger`, `divider`, `onclick`) или `children`, обязательный `ariaLabel`, `align`, `trigger`, `triggerClass`, `menuClass`, `itemClass`, `testid`, `menuTestid`; `portalFocus(() => triggerEl)`, `--z-popover`, пункты `>= 44px` на touch                                                  |
| `Tabs`                                 | разделы одной страницы                                                                                     | `items`, `value`, `variant`: line · pill; rAF `ResizeObserver`                                                                                                                                                                                                                                                                                          |
| `Badge`                                | метка, тип, состояние                                                                                      | `tone`: neutral · emphasis · info · success · warning · danger; `variant`: soft · tag · status; `dot`, `pulse`                                                                                                                                                                                                                                          |
| `StatusBadge`                          | состояние сервиса, ядра, файла                                                                             | `variant`: running · stopped · warning · idle · info; `label`, `pulse`, `testid`; отдаёт `data-status`                                                                                                                                                                                                                                                  |
| `Modal`                                | окно поверх страницы (`--z-modal`, `portalToBody`)                                                         | `open`, `title`, `onclose`, `maxWidth` (`--modal-max-w`), sticky сниппет `footer` (`--z-sticky`) + `footerClass`, `closeDisabled`, `closeTitle`, `testid`; `trackVisualViewport`, `swipeToDismiss` (шапка и верх контента, синхронный скрам и скрытие ручки при клавиатуре/`closeDisabled`), `topVisibleModal()`, `.modal-close-btn` `44×44px` на touch |
| `showConfirm()`                        | единое подтверждение действий (ESLint `no-alert`)                                                          | объектный `ConfirmRequest` (`title`, `objectName`, `message`, `consequence`, `confirmLabel`, `variant`: danger · warning · primary, `extra`), `prev.resolve(false)` при вытеснении, начальный фокус на «Отмена» для `danger`/`warning`                                                                                                                  |
| `showToast()`                          | итог действия (`--z-toast`, стек до `MAX_VISIBLE_TOASTS = 3`)                                              | `type`, `message`, `duration`, `action`; дедупликация активных тостов по `type + message` с перезапуском таймера, очистка таймеров при вытеснении/закрытии (закреплённые с `action` или `duration <= 0` не вытесняются); `.toast__action` (`<Button>`) и `.toast__close` `44×44px` на touch                                                             |
| `Card` · `Section`                     | группа содержимого (`Card` без `<style>`)                                                                  | `Card`: `variant`: default · flat · rows · flush (+ шорткаты `flat`/`rows`/`flush`), `as` (`'div' \| 'section' \| 'article'`), `title`, `actions`, `footer` (`.card-footer`), `class`, `testid`, `.card-row`/`.card-section` / `Section`: `title`, `description`, `meta`                                                                                |
| `PageHeader` (`src/PageHeader.svelte`) | заголовок экрана (`h1`) и главное действие                                                                 | `title`, `subtitle`, `testid`, `actions`, `children`                                                                                                                                                                                                                                                                                                    |
| `EmptyState`                           | пустой список и состояние сбоя чанка                                                                       | `title`, `description`, `ctaText`, `ctaHref` (белый список `#`, `/`, `https://`, `http://`), `oncta`, `data-testid` (`chunk-error-state`)                                                                                                                                                                                                               |
| `Skeleton` · `Spinner`                 | загрузка (GPU shimmer / единый спиннер)                                                                    | `Skeleton`: `type` / `Spinner`: `size`, `label` (тогда `role="status"`), `tone`                                                                                                                                                                                                                                                                         |
| `Icon` (`lib/components/Icon.svelte`)  | значок (строгий тип `IconName`, 57 имён вкл. `activity`, `maximize`, `menu`, `minimize`, `more`, `search`) | `name: IconName`, `size`, `color`, `class`; иконки в `lib/components/icons/*.svelte` имеют `aria-hidden="true"`                                                                                                                                                                                                                                         |

Имена пропсов едины: `open` (не `isOpen`, `show`), `onclose` (не `onClose`), `testid` (не
`testId`, `dataTestid`).

### Иерархия поверхностей, кнопок, полей и бейджей

- **Поверхности без «матрёшки» (`D-03`):** одна карточка — один внешний контур; внутреннее деление
  выполняется через `variant="rows"` (`.card.card-rows`) и системные блоки `.card-row` /
  `.card-section` / `.card-footer` с одиночными горизонтальными разделителями. Вложенные
  `.card .card` и `.modal-content .card` сбрасывают внешнюю тень (`box-shadow: none`) и верхний
  блик на плоский `var(--bg-elevated)` без обнуления `padding`.
- **Опасные и предупреждающие кнопки:** сплошная `.btn-danger` применяется **только** внутри
  диалогов подтверждения (`ConfirmDialog`/`Modal`). Все недиалоговые опасные кнопки используют
  `.btn-danger-soft`, недиалоговые кнопки риска — `.btn-warning-soft` (`variant="warning-soft"`).
- **Кнопки и поля:** `<Button>` и `<button class="btn …">` выглядят одинаково (стили живут в
  `primitives.css`). Новый код пишет `<Button>`. У `Input` моноширинный режим включается пропом
  `mono` (класс `.input-mono`; вешать утилиту `.mono` на поля ввода запрещено). Класс `.form-input`
  удалён. Многострочное поле — `textarea.input`.
- **Бейджи:** одна система `.badge` (`soft`, `.badge--tag`, `.badge--status` + `.badge-dot`).
  Внутри алертов бейдж получает сплошной `var(--badge-surface)`. Свои `*-badge`, `*-chip`,
  `*-pill` и удалённые `.chip*`, `.badge-error`, `.badge-primary`, `.badge-type`, `.badge-proxy`,
  `.badge-direct`, `.badge-tag`, `.badge-secondary`, `.status-badge`, `.status-pill` запрещены.

### Каркас оболочки, навигация и системные баннеры

- **Декомпозиция оболочки (`src/components/shell/`):**
  - `AppShell.svelte` — корневой каркас SPA (мобильная шапка с `<Icon name="menu" />`, выдвижное
    меню, роутер вкладок, `<main id="main-content">`, `.skip-link`, `BottomDock`, общие модальные
    окна); статически монтирует `src/DashboardPage.svelte` для `currentTab === 'dashboard'`, а все
    ленивые вкладки и подмодули (`ProxiesRuntime.svelte`) оборачивает в `loadChunk()` из
    `src/lib/lazyChunk.ts` с состоянием ошибки `data-testid="chunk-error-state"` и без
    `event.preventDefault()` в `vite:preloadError`.
  - `src/lib/shellTelemetry.svelte.ts` — реактивный контроллер фоновой телеметрии и действий каркаса
    (`/api/service/status`, `/api/kernels`, `/api/system/stats`, `/api/version`,
    `/api/config/preflight` для `AppShell`, `DashboardPage`, `SystemStatusCapsule` и
    `SystemAboutModal`, включая проброс `version`, `panelVersion`, `xkeenState` и
    `statsLastFetched` в `SystemAboutModal.svelte`).
  - `src/DashboardPage.svelte` и `src/components/dashboard/*` — спокойный Дашборд с общими
    сценариями обоих ядер и кнопочным режимом настройки раскладки: полосы управления
    `.dash-customize-bar` и `.dash-edit-strip` строятся без вложенных `.card`, кнопки перемещения
    карточек `.dash-move-btn` удерживают `--btn-h` (`44px`) и сенсорный пол `44×44px` во всех
    режимах плотности, выход из режима настройки поддерживает `Escape` с возвратом фокуса на триггер
    `dash-customize-btn`, в `SystemAboutModal.svelte` перенесена полная диагностика (включая
    локализованный `Go Runtime`, секции `.diag-section` разделены чистой линией без вложенной
    обводки) со sticky-футером `.modal-footer`, а `DashboardPage.svelte` и все файлы
    `components/dashboard/*` имеют `0` отступлений в `scripts/*-baseline.json`.
  - `SystemBannersSlot.svelte` — единый приоритетный слот глобальных баннеров (`<= 1` видимого
    баннера одновременно, шкала `1..6`):
    1. `panel-unreachable` (связь с панелью потеряна);
    2. `dns` (тикающее окно подтверждения перехвата DNS);
    3. `conflict` (`KernelConflictBanner`);
    4. `panel-new-version` (перезагрузка после обновления панели);
    5. `service-restarting` (перезапуск службы на Mihomo-зависимой вкладке);
    6. `api-offline` (`ApiOffline`, исключая `proxies` и `rules`).
       `DnsConfirmBanner` смонтирован в слоте постоянно с пропом `visible={activeBanner === 'dns'}`,
       сохраняя подписку `startDns()` и защиту отложенного `toast_pending` на скрытой вкладке.
- **Навигация (`Sidebar.svelte`, `BottomDock.svelte`, `SystemStatusCapsule.svelte`):**
  - `Sidebar.svelte` — гибридная структура: 3 плоских верхнеуровневых раздела (`#/dashboard`,
    `#/proxies`, `#/config`) над 2 группами `<details class="nav-group">` («Наблюдение» и
    «Система»); без однопунктовых групп. Пункт `#/rules` («Маршруты», заголовок экрана
    «Инспектор маршрутов») перенесён в «Наблюдение». Бейдж недоступности Mihomo API
    (`.nav-badge-warn`) отображается только у `#/connections`. Счётчик бейджа `#/config`
    (`badgeTotal` в `src/lib/configLayer.ts`) использует общую `mergeTwinNotices`, совпадая по
    числу с карточками `ConfigNotices.svelte`.
  - `BottomDock.svelte` — постоянные 5 слотов с первого кадра (`dashboard`, `proxies`, `config` с
    краткой подписью `nav.config_dock`, `logs`, «Ещё» с `aria-haspopup="dialog"`), без подмены
    слотов при смене ядра.
  - `SystemStatusCapsule.svelte` (мобильный вариант) — физическая сенсорная кнопка-обёртка
    `.capsule-mobile-btn` (`min-width: 44px; min-height: 44px`, `aria-haspopup="menu"`) вокруг
    визуальной пилюли `.capsule-mobile` (`height: 28px`, хром-токены `--bg-deep`, `--on-deep`,
    `--on-deep-dim`, `--on-deep-line`), без псевдоэлемента `.tap-zone-44`.
- **Стек уведомлений (`Toast.svelte`, `src/stores.ts`):** лимит `MAX_VISIBLE_TOASTS = 3`,
  дедупликация активных записей с одинаковыми `type + message` (обновление на месте и перезапуск
  таймера), вытеснение только старейших автозакрываемых тостов и очистка таймеров при закрытии или
  вытеснении.

### Раздел «Прокси» и проверка скорости (Фаза 163)

- **Декомпозиция карточек и контроллеры Svelte 5 runes (`src/components/proxies/`, `src/lib/`):**
  - Монолит `ProxyGroupCard.svelte` разделён на статический `PanelGroupCard.svelte` (карточка
    единого слоя панели), `PanelProxyTile.svelte` (плитка узла/подгруппы), общий
    `GroupNodeFilterChips.svelte` (фильтры и сортировка внутри раскрытой карточки) и лениво
    загружаемый через `loadChunk()` `ClashGroupCard.svelte` (карточка Clash API в `Proxies.svelte`).
  - Логика опросов и состояния вынесена в контроллеры `src/lib/runtimePingController.svelte.ts`
    (пакетный пинг единого слоя, SSE-обновления, подтверждение на слабом профиле и защита от
    гонок) и `src/lib/clashProxiesStore.svelte.ts` (данные и задержки Clash API).
- **Шапка, тулбар и свёрнутый обзор (`ProxiesToolbar.svelte`, `ObservatoryPanel.svelte`):**
  - `PageHeader` раздела «Прокси» разгружен до заголовка, `ClientExitIpBadge` и
    `MihomoModeSwitch`; поиск, переключение вида, пакетный пинг, раскрытие/сворачивание и
    обновление объединены в однострочный `ProxiesToolbar.svelte` поверх `FilterToolbar` (удалены
    `ProxyFilterBar.svelte` и `ProxyPingBar.svelte`).
  - `ObservatoryPanel.svelte` по умолчанию свёрнут в компактную статус-полосу
    (`aria-expanded="false"`) с интерактивными счётчиками фильтрации; раскрытая сетка корректно
    переносит подписи и отделяет 5-ю ячейку на мобильных экранах `375px`.
- **Сетка свёрнутых групп и Progressive Disclosure (`ProxiesRuntime.svelte`, `Proxies.svelte`,
  `GroupSchedule.svelte`, `GroupQuota.svelte`):**
  - На `@media (min-width: 1440px)` свёрнутые карточки выстраиваются в две колонки
    (`repeat(auto-fit, minmax(min(100%, 520px), 1fr))`), а раскрытая карточка (`.pc-card.expanded`
    / `.group-card.expanded`) занимает всю ширину (`grid-column: 1 / -1`).
  - Пустые `GroupSchedule` и `GroupQuota` скрыты за компактными триггерами `+ Расписание` /
    `+ Лимит` (`44×44px` на touch); при наличии правил они рендерятся плоскими секциями внутри
    карточки без вложенных боковых/верхних рамок.
- **Проверка скорости и мобильные всплывающие слои (`SpeedRanking.svelte`,
  `SpeedRankingRow.svelte`, `ClientExitIpBadge.svelte`, `QuickSelectPopover.svelte`):**
  - Повторяющаяся разметка строк `SpeedRanking.svelte` вынесена в единый `SpeedRankingRow.svelte`
    и чистую модель `src/lib/speedRankingModel.ts` (`import type` без runtime-сторов) с выводом
    расхода трафика узла (`data-testid="speed-node-traffic"`), 2-ярусной мобильной раскладкой на
    `<= 768px` (скрытие пустой полосы `.speed-bar`, кнопки `>= 44×44px`) и интеграцией с
    продуктовым active-core замером узлов для обоих ядер.
  - Поповер `ClientExitIpBadge.svelte` зажат по `clientWidth` с отступом `12px` и `ResizeObserver`
    (без обрезания на промежуточных ширинах `480px`/`768px`, закрытие по `Escape`), а
    `QuickSelectPopover.svelte` на `<= 768px` работает как модальный нижний лист со стековой
    блокировкой прокрутки (`acquireBodyScrollLock`/`releaseBodyScrollLock`), возвратом фокуса
    (`portalFocus`) и адаптацией под экранную клавиатуру (`trackVisualViewport`).
- **Снижение baseline-долга:** `badges-baseline.json` (`-21`) и `controls-baseline.json` (`-15`);
  все модули `components/proxies/*` (включая `PanelGroupCard`, `PanelProxyTile`,
  `GroupNodeFilterChips`, `ClashGroupCard`, `ProxiesToolbar`, `ObservatoryPanel`, `SpeedRanking`,
  `SpeedRankingRow` и `QuickSelectPopover`) имеют `0` отступлений в `scripts/*-baseline.json`.

### Раздел «Конфигурация» и «Редактор / Файлы» (Фаза 164)

- **Скрываемый glass-баннер без `.card` (`DraftBar.svelte`):**
  - В чистом состоянии (нет правок, активного применения, потери связи, занятого замка geodata и
    ошибки `applyFailed`) `DraftBar` не рендерится и занимает `0px` sticky-высоты; при этом
    `TakeRoutingModal` и `ApplyPreviewModal` остаются смонтированными вне условного блока.
  - В активном состоянии полоса рисуется поверх контента на ступени `--z-sticky-banner` с
    glass-поверхностью (`color-mix(in srgb, var(--bg-card) 88%, var(--bg-elevated))` +
    `backdrop-filter: blur(var(--blur-chrome)) saturate(1.2)`), непрозрачным fallback
    `var(--bg-card)` и симметричным сбросом размытия при `forced-colors: active`,
    `prefers-reduced-motion: reduce` и `:root[data-motion='reduced']` — без класса `.card`.
- **Компактные карточки и 2-колоночные сетки `>= 1440px` (`NodesTab.svelte`, `GroupsTab.svelte`):**
  - `AddSourceField.svelte` в покое свёрнут в однострочную полосу (`<= 68px`) с авто-раскрытием по
    фокусу, вводу, файлу или drag-and-drop по вкладке и явной подсказкой по форматам Amnezia
    Self-hosted / Amnezia Premium / Free.
  - Свёрнутая `SourceCard.svelte` сжата до одного ряда (`<= 72px`) с реактивным сводным
    `StatusBadge` и порталируемым `ActionMenu` (`nodes-source-menu-*`); подробные статусы ядер,
    маскированный URL и трафик перенесены в раскрытое тело.
  - На `@media (min-width: 1440px)` свёрнутые карточки источников и групп выстраиваются в две
    колонки (`repeat(auto-fit, minmax(min(100%, 520px), 1fr))`), а раскрытая карточка занимает всю
    ширину (`grid-column: 1 / -1`).
- **Ограничение ширины форм, Progressive Disclosure и отказ от 3-этажного стека модалок:**
  - `RulesTab.svelte`, `ListsTab.svelte` и `DnsTakeoverCard.svelte` ограничены по ширине
    `max-width: var(--form-max-w)` (`880px`), `SetupWizard.svelte` отцентрирован на `720px`.
  - В `UpdateCard.svelte` поля расписания (`geo-sched-day`/`hour`/`minute`) скрыты при выключенном
    тумблере расписания, сохраняя доступность кнопки сохранения.
  - В `ListPickerModal.svelte` включение набора geodata переведено на встроенный шаг
    (`'browse' | 'enable-set'`) через общий `EnableSetForm.svelte` вместо 3-й модалки поверх
    `RuleEditModal` + `ListPickerModal` (`role="dialog"` <= 2).
- **Компонентная карта Конфигурации и Редактора:**
  - _Конфигурация:_ `lists/EnableSetForm.svelte` (переиспользуется в `EnableSetModal` и
    `ListPickerModal`), `rules/RuleConditionRow.svelte` (выделена из `RuleEditModal`),
    `groups/GroupFilterFields.svelte` и `groups/GroupPreviewPane.svelte` (выделены из
    `GroupEditModal`), `dns/DnsStatusRows.svelte`, `dns/DnsParamsSection.svelte` и контроллер
    `src/lib/dnsTakeoverController.svelte.ts` (выделены из `DnsTakeoverCard`).
  - _Редактор / Файлы (`src/Editor.svelte`, `src/components/editor/*`, `src/components/config/DiffView.svelte`):_
    единая внешняя карточка `.editor-workspace.card.card-flush` без тройной рамки; на `<= 768px`
    фиксированный `100dvh`-каркас `.editor-workspace.has-tabs` с видимым `EditorStatusBar` без
    прокрутки страницы; три реализации diff сведены в единый `DiffView.svelte` (пропсы `groups`,
    `loading`, `hideCaption`, `horizontalMobileScroll`, `fill`, текстовые узлы без `{@html}`,
    `role="region"`, `tabindex="0"`); логика вынесена в контроллеры Svelte 5 runes
    `src/lib/editorTabsStore.svelte.ts`, `src/lib/editorBackupsController.svelte.ts` и
    `src/lib/editorSaveController.svelte.ts` с явным `dispose()` и защитой от гонок; в
    `FileTree.svelte` добавлена сенсорная кнопка меню `⋯` (`file-row-menu`, `>= 44×44px`), в
    полноэкранном `CodeMirrorEditor.svelte` (`100dvh`) — кнопка сохранения `cm-fullscreen-save`.
- **Снижение baseline-долга (фаза 164):** `badges-baseline.json` (`-12`, осталось `71`),
  `controls-baseline.json` (`-77`, осталось `176`), `scales-baseline.json` (`-1`, осталось `3`
  spacing при `0` radius/z-index/shadow); все затронутые файлы Конфигурации и Редактора (кроме
  DOM-подсказок схем в `CodeMirrorEditor`) сведены к `0` отступлений в `scripts/*-baseline.json`.

## 12 стражей (`frontend/scripts/check-*.cjs`)

| Скрипт                   | Что проверяет                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| ------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `check-contrast`         | 20 комбинаций (`5 тем × 4 акцента`, включая 15% self-tint и `--border-control >= 3.0`), инвариантный терминал, `AuthLayout`/`Toast`/`SystemStatusCapsule`, паритет 4 файлов тем                                                                                                                                                                                                                                                                             |
| `check-hardcoded-colors` | 0 цветовых литералов в `*.svelte`, `tokens.css`, `primitives.css` и `layout.css` (литералы разрешены только в `themes.css`, `WHITELIST = []`)                                                                                                                                                                                                                                                                                                               |
| `check-css-tokens`       | 4 плоских `@import` в `global.css`, необъявленные и устаревшие токены, запрет fallback у `:root`-токенов, запрет `color: var(--fg-faint)`, запрет containment на каркасе, `0 [data-theme/scheme/accent/density]` в `primitives.css` и `layout.css`, сверка `DESIGN_SYSTEM.md`                                                                                                                                                                               |
| `check-font-sizes`       | белый список `font-size` (`var(--font-size-*)`, `em`, `%`) и `font-family`                                                                                                                                                                                                                                                                                                                                                                                  |
| `check-breakpoints`      | белый список `@media`-ширин (480/768/769/1024/1440/2401) и высоты (`max-height: 480px`)                                                                                                                                                                                                                                                                                                                                                                     |
| `check-motion`           | GPU-композитные `@keyframes` (только `opacity`/`transform`), 0 сиротских `@keyframes`, запрет `transition: all`/`will-change`/`translate3d(0,0,0)`/сырых `cubic-bezier`/`matchMedia`/`svelte/transition`/`behavior: 'smooth'`, симметрия `data-motion='reduced'`, сверка `DURATION`                                                                                                                                                                         |
| `check-inline-styles`    | статичный `style="…"` в разметке (строгий храповик)                                                                                                                                                                                                                                                                                                                                                                                                         |
| `check-scales`           | zero-tolerance для `z-index`, `shadow`, `radius` и `styles/*.css`; позиционные отступы (строгий храповик)                                                                                                                                                                                                                                                                                                                                                   |
| `check-badges`           | удалённые классы бейджей; свои `*-badge/*-chip/*-pill` (строгий храповик)                                                                                                                                                                                                                                                                                                                                                                                   |
| `check-controls`         | запрет сырого `<select>`, голых `<summary>` без маркера раскрытия (zero-tolerance), `.form-input`, `.mono` на полях, переопределений `.btn*/.input*` в `layout.css`; храповик `field-id` (`id`/`name` на полях форм, zero-tolerance в `Settings` и `UpdatesPanel`); обязательные непустые `aria-label`/`ariaLabel` на `<Button iconOnly>` и `<ActionMenu>`, `type` в `<form>`, `rel="noopener"`, `aria-hidden="true"` в `icons/*.svelte` (строгий храповик) |
| `check-i18n`             | ключи локализации `.svelte`/`.ts`/`.svelte.ts`, плюрализация `$tp`, паритет `{param}` между `ru`/`en`, 0 дублей и пустых строк в JSON                                                                                                                                                                                                                                                                                                                       |
| `check-bundle-size`      | бюджеты JS/CSS (`<= 32 KB` gzip критического CSS), 0 `@import`, 0 внешних/data URL, `TwemojiMozilla`, порядок якорей каскада                                                                                                                                                                                                                                                                                                                                |

**Строгий храповик.** Оставшиеся отступы и легаси-контролы зафиксированы в
`scripts/*-baseline.json`. Число может только уменьшаться; устаревшая запись (`stale > 0`) или
отсутствующий файл валят проверку. После исправления снизьте базу:
`node scripts/check-<имя>.cjs --update`.

## Как добавить

- **Токен** — не-цветовой в `src/styles/tokens.css`, цветовой или теневой — в
  `src/styles/themes.css` (плюс переопределения в темах/акцентах и пары в `contrast-pairs.json`).
  Добавьте имя токена в соответствующую таблицу выше.
- **Вариант компонента** — модификатор в `src/styles/primitives.css` рядом с базовым классом и
  проп в компоненте; обновите таблицу компонентов.
- **Иконка** — `src/lib/components/icons/<Имя>.svelte` (`24×24`, `stroke="currentColor"`,
  `aria-hidden="true"`), импорт, ветка `{#if}` и значение в `export type IconName` в
  `src/lib/components/Icon.svelte`.
