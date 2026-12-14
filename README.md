<div align="center">

<img src=".github/assets/logo.svg" alt="XKeen Control Panel" width="72" height="72" />

# XKeen Control Panel

**Единая веб-панель управления XKeen, Xray и Mihomo для роутеров Keenetic и Netcraze — один статический бинарник без внешних зависимостей.**

[![GitHub release (latest by date)](https://img.shields.io/github/v/release/shisui1511/xkeen-control-panel)](https://github.com/shisui1511/xkeen-control-panel/releases)
[![Pre-release](https://img.shields.io/github/v/release/shisui1511/xkeen-control-panel?include_prereleases&label=pre-release)](https://github.com/shisui1511/xkeen-control-panel/releases)
[![CI](https://github.com/shisui1511/xkeen-control-panel/actions/workflows/ci.yml/badge.svg)](https://github.com/shisui1511/xkeen-control-panel/actions/workflows/ci.yml)
[![CodeQL](https://github.com/shisui1511/xkeen-control-panel/actions/workflows/codeql.yml/badge.svg)](https://github.com/shisui1511/xkeen-control-panel/actions/workflows/codeql.yml)
[![CodeFactor](https://www.codefactor.io/repository/github/shisui1511/xkeen-control-panel/badge)](https://www.codefactor.io/repository/github/shisui1511/xkeen-control-panel)
[![GitHub license](https://img.shields.io/github/license/shisui1511/xkeen-control-panel)](LICENSE)
![Platforms](https://img.shields.io/badge/arch-ARM64%20%7C%20MIPSLE%20%7C%20MIPS-blue)

[Возможности](#возможности) · [Быстрый старт](#быстрый-старт) · [Обновление](#обновление-и-управление-службой) · [Совместимость](#совместимость) · [Документация (Wiki)](https://github.com/shisui1511/xkeen-control-panel/wiki) · [Обсуждения](https://github.com/shisui1511/xkeen-control-panel/discussions)

</div>

<p align="center">
  <img src=".github/assets/preview.webp" alt="Демонстрация интерфейса XKeen Control Panel" width="100%" />
</p>

<details>
<summary>Скриншоты интерфейса (адаптивно под тёмную и светлую тему GitHub)</summary>

<p align="center">
  <img src=".github/assets/screenshots/showcase-split.webp" alt="Сравнение тёмной и светлой тем панели" width="100%" />
</p>

#### Дашборд — состояние системы и ресурсы роутера

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/screenshots/dashboard-dark.webp" />
  <img src=".github/assets/screenshots/dashboard-light.webp" alt="Дашборд — состояние системы, статус служб и ресурсы роутера" width="100%" />
</picture>

#### Конфигурация — единый мастер и управление секциями ядер

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/screenshots/config-dark.webp" />
  <img src=".github/assets/screenshots/config-light.webp" alt="Раздел Конфигурация" width="100%" />
</picture>

#### Прокси и группы

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/screenshots/proxies-dark.webp" />
  <img src=".github/assets/screenshots/proxies-light.webp" alt="Прокси и группы" width="100%" />
</picture>

#### Сервисы и ядра

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/screenshots/services-dark.webp" />
  <img src=".github/assets/screenshots/services-light.webp" alt="Сервисы и ядра — управление Xray, Mihomo и XKeen" width="100%" />
</picture>

</details>

---

## Возможности

| Направление                      | Что умеет панель                                                                                                                                                                                                                                        |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Единый раздел «Конфигурация»** | Источники узлов, группы, правила маршрутизации и пресеты, секции ядер, перехват DNS с окном подтверждения и базы GeoIP/GeoSite в одном месте. Изменения собираются в черновик с предпросмотром и применяются к ядру одной кнопкой.                      |
| **Прокси, Smart Proxy и квоты**  | Замеры задержек и тест скорости, переключение прокси в группах Mihomo по расписанию (сетка дни × часы), учёт трафика по прокси и лимиты на день/неделю/месяц с уведомлением, блокировкой или переводом в `DIRECT`.                                      |
| **Мониторинг и диагностика**     | Главный экран со статусом служб, телеметрией и ресурсами роутера, живые подключения через WebSocket с фильтрацией и закрытием, трассировка правил, потоковый просмотр журналов и управление access-логом.                                               |
| **Ядра, редактор и консоль**     | Установка, обновление и откат Xray и Mihomo из интерфейса, профили Mihomo, защита от конфликта двух запущенных ядер, редактор CodeMirror 6 с деревом файлов, бэкапами, diff и предстартовой валидацией, быстрые команды XKeen и интерактивный терминал. |

### Спроектирована под ресурсы роутера

- **Go-бэкенд в одном бинарнике** — без внешних рантаймов и зависимостей, потребление `~30–50 МБ` RAM (лимит задаётся через `GOMEMLIMIT`)
- **Встроенный Svelte 5 фронтенд** — первый экран `~63 КБ` gzip JS, остальные вкладки загружаются лениво
- **Строгий HTTPS из коробки** — автогенерация самоподписанного сертификата с SAN и `308`-редирект с HTTP; при установке доверенного сертификата поддерживается установка как **PWA**
- **Светлая и тёмная темы** — фирменная дизайн-система с акцентными палитрами и адаптивной вёрсткой под телефон и ПК
- **ARM64, MIPSLE и MIPS** — готовые статические сборки для роутеров Keenetic и Netcraze с Entware

---

## Быстрый старт

### Требования

- Роутер **Keenetic** или **Netcraze** с установленным **Entware** (`/opt` доступен для записи от `root`)
- Не менее **15 МБ** свободного места в `/opt`
- Установленный **XKeen** с ядром **Xray** и/или **Mihomo**

### Установка одной командой

Подключитесь к роутеру по SSH и выполните:

```bash
curl -Ls https://raw.githubusercontent.com/shisui1511/xkeen-control-panel/main/scripts/setup.sh | sh
```

Интерактивный мастер на русском языке поддерживает выбор канала (**Основной** или **Предварительный**), установку, обновление, удаление, проверку контрольной суммы `sha256` и автоматический резервный маршрут загрузки при недоступности GitHub.

Неинтерактивный запуск без меню:

```bash
# Канал стабильных релизов («Основной»)
curl -Ls https://raw.githubusercontent.com/shisui1511/xkeen-control-panel/main/scripts/setup.sh | sh -s -- --install

# Канал предварительных версий («Предварительный») с указанием порта
curl -Ls https://raw.githubusercontent.com/shisui1511/xkeen-control-panel/main/scripts/setup.sh | sh -s -- --install --channel beta --port 8090
```

### Первый вход и первичная настройка

1. Откройте в браузере **`https://<IP-роутера>:8090`**.
   Панель работает **только по HTTPS**: обычный `http://` на этом порту получает `308`-редирект на `https://`. Самоподписанный сертификат создаётся автоматически — предупреждение браузера в локальной сети нормально (нажмите _«Дополнительно» → «Перейти на сайт»_).
2. Задайте пароль администратора:
   - при установке в терминале `scripts/setup.sh` сразу предложит ввести пароль интерактивно (`xcp --reset-password`, ввод без эха);
   - без терминала или при отказе скрипт напечатает одноразовый код настройки — введите его на экране первичной настройки в браузере (показать код повторно можно командой `xcp --setup-code`).

<details>
<summary>Ручная установка бинарника (без скрипта)</summary>

```bash
# 1. Скачать бинарник (замените {VERSION} на тег релиза)

# ARM64 (KN-2710, KN-1811, KN-1012 и др.)
curl -fL -o /opt/sbin/xcp \
  "https://github.com/shisui1511/xkeen-control-panel/releases/latest/download/xcp_{VERSION}_arm64"

# MIPSLE (KN-1010, KN-1810, KN-1910 и др.)
curl -fL -o /opt/sbin/xcp \
  "https://github.com/shisui1511/xkeen-control-panel/releases/latest/download/xcp_{VERSION}_mipsle"

# MIPS (KN-2510, KN-2410, KN-2010 — экспериментально)
curl -fL -o /opt/sbin/xcp \
  "https://github.com/shisui1511/xkeen-control-panel/releases/latest/download/xcp_{VERSION}_mips"

chmod +x /opt/sbin/xcp

# 2. Создать минимальный конфиг
mkdir -p /opt/etc/xcp
cat > /opt/etc/xcp/config.json <<'EOF'
{
  "port": 8090,
  "xray_config_dir": "/opt/etc/xray/configs",
  "mihomo_config_dir": "/opt/etc/mihomo",
  "data_dir": "/opt/etc/xcp"
}
EOF

# 3. Создать штатный init-скрипт (опционально) или запустить напрямую
curl -Ls https://raw.githubusercontent.com/shisui1511/xkeen-control-panel/main/scripts/setup.sh | sh -s -- --init-script
/opt/etc/init.d/S99xcp start
```

</details>

<details>
<summary>Забыли пароль? Сброс через SSH</summary>

Подключитесь к роутеру по SSH и выполните:

```bash
xcp --reset-password
```

Команда дважды запросит новый пароль (без эха) и применит его к уже запущенной панели без перезапуска — все активные сессии будут завершены. Неинтерактивный вариант для скриптов:

```bash
echo 'новый-пароль' | xcp --reset-password --password-stdin
```

</details>

---

## Обновление и управление службой

### Обновление

- **Из веб-интерфейса:** _Настройки → Обновление → «Проверить обновления» → «Установить»_. Панель сама скачает бинарник с проверкой `sha256`, создаст резервную копию, перезапустится и выполнит автоматический откат при сбое.
- **Через SSH (включая обновление init-скрипта `/opt/etc/init.d/S99xcp`):**

```bash
# Обновление бинарника и init-скрипта
curl -Ls https://raw.githubusercontent.com/shisui1511/xkeen-control-panel/main/scripts/setup.sh | sh -s -- --install

# Только обновить init-скрипт без загрузки бинарника и перезапуска
curl -Ls https://raw.githubusercontent.com/shisui1511/xkeen-control-panel/main/scripts/setup.sh | sh -s -- --init-script
```

### Управление службой

```bash
/opt/etc/init.d/S99xcp start    # Запуск
/opt/etc/init.d/S99xcp stop     # Остановка
/opt/etc/init.d/S99xcp restart  # Перезапуск
/opt/etc/init.d/S99xcp status   # Статус
```

`stop` и `restart` дожидаются фактического выхода процесса (через 20 с отправляется `SIGKILL`, через 60 с фиксируется таймаут). Пороги настраиваются переменными `XCP_STOP_KILL_AFTER` и `XCP_STOP_TIMEOUT` в `/opt/etc/xcp/xcp.env`.

<details>
<summary>Обновление со старой версии панели (архив миграции)</summary>

Обновление с версии до единого раздела «Конфигурация» идёт штатно — из веб-интерфейса, автоустановкой или скриптом `scripts/setup.sh`. При первом запуске новая версия один раз перенесёт данные старой панели в архив `/opt/etc/xcp/legacy/` и покажет окно со списком прежних URL подписок. Источники из них панель сама не создаёт — добавьте подписки в разделе _«Конфигурация → Узлы»_. Настройки раздела «Конфигурация», если они уже были, сохраняются.

</details>

<details>
<summary>Собственный TLS-сертификат и условия установки PWA</summary>

Для подключения собственного сертификата укажите пути в `/opt/etc/xcp/config.json`:

```json
{
  "https": {
    "cert_path": "/opt/etc/xcp/ssl/cert.pem",
    "key_path": "/opt/etc/xcp/ssl/key.pem"
  }
}
```

Пример ручной генерации сертификата на роутере:

```bash
openssl req -x509 -nodes -days 365 -newkey rsa:2048 \
  -keyout /opt/etc/xcp/ssl/key.pem \
  -out /opt/etc/xcp/ssl/cert.pem \
  -subj "/CN=xcp" \
  -addext "subjectAltName=IP:192.168.1.1"
```

> Установка панели как **PWA** на телефон или компьютер предлагается браузером только при HTTPS с доверенным сертификатом (по HTTP и с самоподписанным сертификатом браузер установку не показывает). Подробнее — в [Wiki: HTTPS-сертификаты и PWA](https://github.com/shisui1511/xkeen-control-panel/wiki/HTTPS-сертификаты-и-PWA).

</details>

<details>
<summary>Тонкая настройка памяти рантайма Go (/opt/etc/xcp/xcp.env)</summary>

Параметры памяти и сборщика мусора (Green Tea GC в Go 1.26+) переопределяются в `/opt/etc/xcp/xcp.env`:

```bash
# Мягкий лимит памяти рантайма (по умолчанию 96MiB):
# GOMEMLIMIT=96MiB

# Агрессивность сборщика мусора (по умолчанию 50):
# GOGC=50

# Возврат к классическому сборщику мусора при необходимости:
# export GOEXPERIMENT=nogreenteagc
```

</details>

<details>
<summary>Удаление панели</summary>

Через скрипт установки (без терминала `--uninstall` удаляет бинарник и init-скрипт, сохраняя данные и сертификат в `/opt/etc/xcp`; добавьте `--purge` для необратимого удаления данных):

```bash
# Удалить панель, сохранить конфиг и сертификат
curl -Ls https://raw.githubusercontent.com/shisui1511/xkeen-control-panel/main/scripts/setup.sh | sh -s -- --uninstall

# Полное удаление вместе с /opt/etc/xcp (необратимо)
curl -Ls https://raw.githubusercontent.com/shisui1511/xkeen-control-panel/main/scripts/setup.sh | sh -s -- --uninstall --purge
```

Вручную:

```bash
/opt/etc/init.d/S99xcp stop
rm -f /opt/sbin/xcp /opt/etc/init.d/S99xcp
rm -rf /opt/etc/xcp   # опционально: удалить настройки и данные
```

</details>

---

## Совместимость

| Архитектура         | Требования к RAM | Имя бинарника          | Статус поддержки     |
| ------------------- | ---------------- | ---------------------- | -------------------- |
| **ARM64 (aarch64)** | `>= 128 МБ`      | `xcp_{VERSION}_arm64`  | ✅ Полная            |
| **MIPSLE (mipsel)** | `>= 128 МБ`      | `xcp_{VERSION}_mipsle` | ✅ Полная            |
| **MIPS (mips)**     | `>= 64 МБ`*      | `xcp_{VERSION}_mips`   | ⚠️ Экспериментальная |

> \*На моделях с 64 МБ ОЗУ при одновременной работе Entware, XKeen/Mihomo и панели возможна нехватка памяти — рекомендуется роутер с `>= 128 МБ` RAM.

**Keenetic и Netcraze** используют общую прошивку, поэтому панель одинаково работает на обоих брендах; архитектуру `scripts/setup.sh` определяет автоматически. Панель работает совместно с другими веб-интерфейсами на соседних портах без конфликтов.

<details>
<summary>Полный список совместимых моделей Keenetic и Netcraze</summary>

| Архитектура         | Keenetic                                                                                                                                                                                                                                                                 | Netcraze                                                                                                                              |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------- |
| **ARM64 (aarch64)** | Peak (KN-2710), Ultra/Titan (KN-1811/KN-1812), Giga (KN-1012), Hopper (KN-3811), Hopper SE (KN-3812), Hopper 4G+ (KN-2312), Hopper DSL (KN-3611), Hero 5G (KN-4110)                                                                                                      | Ultra (NC-1812), Giga (NC-1012), Hopper (NC-3811), Hopper SE (NC-3812), Hopper 4G+ (NC-2312), Hopper DSL (NC-3611), Hero 5G (NC-4110) |
| **MIPSLE (mipsel)** | Giga/Hero (KN-1010/KN-1011), Ultra (KN-1810), Viva/Skipper (KN-1910/KN-1912/KN-1913), Giant (KN-2610), Hero 4G (KN-2310/KN-2311), Hopper (KN-3810), Skipper 4G (KN-2910), Launcher DSL (KN-2012), Speedster DSL (KN-2113), 4G (KN-1212), Extra/Carrier (KN-1711/KN-1713) | Viva (NC-1913)                                                                                                                        |
| **MIPS (mips)**     | Ultra SE/Peak DSL (KN-2510), Giga SE/Hero DSL (KN-2410), DSL/Omni DSL (KN-2010), Skipper DSL (KN-2112), Duo/Extra DSL (KN-2110), Hopper DSL (KN-3610)                                                                                                                    | —                                                                                                                                     |

Модели Netcraze указаны по справке производителя с официальной инструкцией по установке Entware. Для Titan SE (NC-4210) Entware поддерживается, но архитектура в справке не указана. Без Entware XKeen и панель не устанавливаются.

</details>

---

## Документация и участие в разработке

| Ресурс                                                                              | Назначение                                                                                   |
| ----------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------- |
| [GitHub Wiki](https://github.com/shisui1511/xkeen-control-panel/wiki)               | Пошаговые руководства пользователя, настройка раздела «Конфигурация», Smart Proxy, PWA и FAQ |
| [GitHub Discussions](https://github.com/shisui1511/xkeen-control-panel/discussions) | Вопросы по установке и настройке, обмен опытом и обсуждение идей                             |
| [GitHub Issues](https://github.com/shisui1511/xkeen-control-panel/issues)           | Сообщения об ошибках и предложения по улучшению                                              |
| [CONTRIBUTING.md](CONTRIBUTING.md)                                                  | Требования к окружению, кросс-сборка под роутеры, правила кода и коммитов                    |
| [frontend/DESIGN_SYSTEM.md](frontend/DESIGN_SYSTEM.md)                              | Дизайн-система интерфейса, цветовые токены и проверки контраста                              |
| [SECURITY.md](SECURITY.md)                                                          | Модель безопасности и ответственное сообщение об уязвимостях                                 |

Сборка из исходников требует сначала собрать встроенный фронтенд, затем Go-бинарник под целевую архитектуру (подробности — в [CONTRIBUTING.md](CONTRIBUTING.md)):

```bash
make deps && (cd frontend && npm ci) && make hooks
(cd frontend && npm run build) && make router-arm64
```

Распространяется по лицензии [BSD 3-Clause](LICENSE). Уведомления и лицензии сторонних компонентов — в [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
