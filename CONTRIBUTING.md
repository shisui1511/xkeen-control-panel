# Участие в разработке XKeen Control Panel

Спасибо за интерес к проекту! Ниже собраны основные правила настройки окружения, сборки, стиля кода и оформления Pull Request.

## Требования к окружению

- **Go** `>= 1.27`
- **Node.js** `>= 22` и `npm`
- **golangci-lint** `v2.14.0` (конфигурация формата v2 в `.golangci.yml`)
- **Git**, **GNU Make**, POSIX-оболочка `sh`

## Быстрая подготовка

Клонируйте репозиторий с полной историей тегов (без `--depth=1` — версия сборки вычисляется скриптом `scripts/version.sh` по git-тегам):

```bash
git clone https://github.com/shisui1511/xkeen-control-panel.git
cd xkeen-control-panel

# 1. Зависимости Go
make deps

# 2. Зависимости фронтенда (строго по package-lock.json)
cd frontend && npm ci && cd ..

# 3. Подключение проектных git-хуков (prettier, gofmt, проверки перед коммитом)
make hooks
```

## Порядок сборки

Файл `embed.go` встраивает собранный фронтенд из `frontend/dist` внутрь Go-бинарника, поэтому фронтенд всегда собирается **до** Go:

```bash
# Сборка фронтенда
cd frontend && npm run build && cd ..

# Статическая кросс-компиляция под целевые архитектуры роутеров
make router-arm64
make router-mipsle
make router-mips
```

Если менялся только Go-код и нужно запустить статическую проверку (`go vet ./...`, `make lint`) без сборки фронтенда, достаточно заглушки:

```bash
mkdir -p frontend/dist && echo '<!doctype html>' > frontend/dist/index.html
```

## Принцип проверки на роутере

- Собранный бинарник `xcp` и службы панели **не запускаются на ПК разработчика** — поведение бэкенда и вёрстка интерфейса проверяются на реальном роутере Keenetic / Netcraze с Entware.
- Юнит-тесты вне роутера, моки, симуляции и подмена сетевых ответов в Playwright запрещены (проверяется в CI и pre-commit скриптом `scripts/check-no-simulations.js`).
- Роутерные Go-тесты размечаются директивой `//go:build router` и областью `// router-area: <область>`.

## Правила фронтенда

- **Только Svelte 5 Runes** (`$state`, `$derived`, `$effect`, `$props`, `onclick`). Синтаксис Svelte 4 (`export let`, `$:`, `on:click`, `<slot>`) запрещён.
- **Локализация:** все пользовательские строки добавляются сразу в оба словаря (`ru` и `en`) без хардкода в `.svelte`.
- **Дизайн-система:** используйте только CSS-токены и базовые компоненты, описанные в [frontend/DESIGN_SYSTEM.md](frontend/DESIGN_SYSTEM.md) — без хардкодных цветов и нестилизованных `<select>`.
- **Обязательные проверки перед коммитом:**

```bash
cd frontend
npm run format:check
npm run lint
npm run check:contrast
npm run check:i18n
npm run check:bundle-size
```

## Правила бэкенда и безопасности

- Фоновые сервисы создаются только в `cmd/xcp/main.go` и останавливаются через `Stop()` в `defer`; ленивая инициализация в обработчиках не используется.
- Формирование JSON в HTTP-ответах — через `json.Marshal()`, не через `fmt.Sprintf()`.
- Проверка файловых путей — через `utils.PathValidator`.
- Изменяющие HTTP-запросы требуют заголовок `X-CSRF-Token`.
- О проблемах безопасности сообщайте приватно по правилам [SECURITY.md](SECURITY.md).

## Коммиты и Pull Request

- Используется формат **Conventional Commits**: `<type>(<scope>): <описание>`, где `type` — `feat`, `fix`, `docs`, `refactor`, `perf`, `test`, `chore`, `ci`; скоуп — на английском, описание и обязательное тело коммита с перечислением изменений — **на русском языке**.
- Один коммит — одна логическая единица изменений.
- **Конфиденциальность и чистота репозитория:** не добавляйте в код, коммиты, скриншоты и PR личные IP-адреса, SSH-алиасы, пароли, URL подписок, домены или названия провайдеров, а также упоминания сторонних проектов.
- Перед открытием PR убедитесь, что локально проходят проверки:

```bash
make lint
go vet ./...
node scripts/check-no-simulations.js
node scripts/check-commits.js origin/main HEAD
```
