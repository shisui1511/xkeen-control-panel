import { execFileSync } from 'node:child_process';
import { appendFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import type { FullConfig, Reporter, Suite, TestCase } from '@playwright/test/reporter';

// Сверка версии стенда на границе спека (D-13, RTR-15). Подключается конфигом
// playwright.router.config.ts только при XCP_PW_VERSION_GUARD: без переменной (ручной запуск,
// `playwright test --list` вне обвязки) репортёра нет.
//
// Когда закончились все тесты спека (в том числе пропущенные), репортёр синхронно вызывает
// `sh <XCP_PW_GUARD_SCRIPT> <цель> pw:<имя файла спека>` — CLI scripts/router/version-guard.sh.
// Сверка идёт в процессе Playwright: часть read остаётся параллельной, отчёты не дробятся.
//
// Переменные (задаёт scripts/router/pw-suite.sh):
//   XCP_PW_VERSION_GUARD  id цели; включает репортёр
//   XCP_PW_GUARD_SCRIPT   абсолютный путь version-guard.sh
//   XCP_PW_OK_SPECS       файл спеков, прошедших границу (`tests/router/<спек>` по строке)
//   XCP_PW_STOPPED        признак остановки: одна строка — граница, на которой сменилась версия
//   XCP_PW_GUARD_ERRORS   файл границ, где сверка не выполнилась (`<граница><TAB><код>`)
//   XCP_PW_COVER_SCRIPT   абсолютный путь stand-cover.sh (только при SUITE=coverage)
//   XCP_PW_COVER_PREFIX   префикс единицы покрытия `pw.<ядро>` (только при SUITE=coverage)
//
// Коды version-guard.sh:
//   0  версия совпала (или переход принят, или сверка выключена) — спек дописывается в
//      XCP_PW_OK_SPECS, прогон идёт дальше;
//   3  нет связи (version-guard.sh уже повторил обращение) — строка в stderr и строка
//      `<граница><TAB>3` в XCP_PW_GUARD_ERRORS, прогон идёт; pw-suite.sh повторит сверку границы
//      в finish_run;
//   4  версия сменилась (строки stop и FAIL version-guard уже записаны) — сначала пишется
//      XCP_PW_STOPPED, затем процессу Playwright один раз уходит SIGINT: штатная мягкая
//      остановка, идущие тесты прерываются, новые не стартуют, JSON-отчёт пишется;
//   иное  строка в stderr и строка `<граница><TAB><код>` в XCP_PW_GUARD_ERRORS (pw-suite.sh
//         превращает её в FAIL version-guard-error), прогон идёт: сбой сверки не отключает её молча.
// После остановки сверка больше не вызывается.
//
// Потребитель файлов — pw-suite.sh: по XCP_PW_STOPPED он не начинает следующие запуски и
// выходит с кодом 4, по XCP_PW_OK_SPECS отличает падения проверенных спеков от подозрительных.
// Модуль не импортирует помощники lib/ и не читает ядро цели.

const GUARD_TIMEOUT_MS = 60_000;
const COVER_SKIP_SPECS = new Set(['zz-family-cleanup.spec.ts', 'core-switch.spec.ts']);

/** Путь спека от каталога frontend и имя для границы: `tests/router/x.spec.ts`, `x.spec.ts`. */
function specOf(rootDir: string, file: string): { key: string; name: string } {
  const name = path.relative(rootDir, file).split(path.sep).join('/');
  return { key: `tests/router/${name}`, name };
}

/** Код выхода дочернего процесса из исключения execFileSync; null — процесс не завершился сам. */
function exitCode(err: unknown): number | null {
  if (err && typeof err === 'object' && 'status' in err) {
    const status = (err as { status: unknown }).status;
    return typeof status === 'number' ? status : null;
  }
  return null;
}

export default class VersionReporter implements Reporter {
  private readonly target = process.env.XCP_PW_VERSION_GUARD ?? '';
  private readonly script = process.env.XCP_PW_GUARD_SCRIPT ?? '';
  private readonly okFile = process.env.XCP_PW_OK_SPECS ?? '';
  private readonly stopFile = process.env.XCP_PW_STOPPED ?? '';
  private readonly errorsFile = process.env.XCP_PW_GUARD_ERRORS ?? '';
  private readonly coverScript = process.env.XCP_PW_COVER_SCRIPT ?? '';
  private readonly coverPrefix = process.env.XCP_PW_COVER_PREFIX ?? '';

  private rootDir = '';
  /** спек → id тестов, ещё не закончившихся */
  private readonly pending = new Map<string, Set<string>>();
  /** упорядоченный список спеков для синхронного сброса/выгрузки покрытия */
  private specOrder: string[] = [];
  /** спеки, в которых был неожиданный исход */
  private readonly failed = new Set<string>();
  private stopped = false;

  printsToStdio(): boolean {
    return false;
  }

  onBegin(config: FullConfig, suite: Suite): void {
    this.rootDir = config.rootDir;
    const seen = new Set<string>();
    this.specOrder = [];
    for (const test of suite.allTests()) {
      const { key, name } = specOf(this.rootDir, test.location.file);
      let ids = this.pending.get(key);
      if (!ids) {
        ids = new Set();
        this.pending.set(key, ids);
      }
      ids.add(test.id);
      if (!COVER_SKIP_SPECS.has(name) && !seen.has(name)) {
        seen.add(name);
        this.specOrder.push(name);
      }
    }
    if (this.coverScript && this.coverPrefix && this.specOrder.length > 0) {
      const first = this.specOrder[0];
      this.cover(['reset', `${this.coverPrefix}.${first}`], first);
    }
  }

  onTestEnd(test: TestCase): void {
    if (this.stopped) return;
    const { key, name } = specOf(this.rootDir, test.location.file);
    const ids = this.pending.get(key);
    if (!ids || !ids.has(test.id)) return;
    if (test.outcome() === 'unexpected') this.failed.add(key);
    ids.delete(test.id);
    if (ids.size > 0) return;
    this.pending.delete(key);
    if (this.coverScript && this.coverPrefix && !COVER_SKIP_SPECS.has(name)) {
      const nextName = this.specOrder.find((n) => this.pending.has(`tests/router/${n}`));
      if (nextName) {
        this.cover(
          ['dump-reset', `${this.coverPrefix}.${name}`, `${this.coverPrefix}.${nextName}`],
          name
        );
      } else {
        this.cover(['dump', `${this.coverPrefix}.${name}`], name);
      }
    }
    this.guard(key, name);
  }

  /** Синхронный сброс/выгрузка счётчиков покрытия через stand-cover.sh без срыва прогона. */
  private cover(args: string[], label: string): void {
    if (!this.coverScript || !this.coverPrefix || !this.target) return;
    try {
      execFileSync('sh', [this.coverScript, this.target, ...args], {
        env: process.env,
        stdio: ['ignore', 'pipe', 'pipe'],
        timeout: GUARD_TIMEOUT_MS
      });
    } catch (err) {
      const code = exitCode(err);
      process.stderr.write(
        `покрытие: stand-cover.sh (${args[0] ?? '-'}) завершился ${code === null ? 'без кода (тайм-аут или сигнал)' : `с кодом ${code}`} (${label}) — проверить stand-cover.sh и каталог покрытия\n`
      );
    }
  }

  /** Сверка версии на границе спека и реакция на код version-guard.sh. */
  private guard(key: string, name: string): void {
    const boundary = `pw:${name}`;
    const where = this.failed.has(key) ? ' (в спеке были падения)' : '';
    let code: number | null = 0;
    try {
      execFileSync('sh', [this.script, this.target, boundary], {
        env: process.env,
        stdio: ['ignore', 'pipe', 'pipe'],
        timeout: GUARD_TIMEOUT_MS
      });
    } catch (err) {
      code = exitCode(err);
    }
    switch (code) {
      case 0:
        if (this.okFile) appendFileSync(this.okFile, `${key}\n`);
        return;
      case 3:
        if (this.errorsFile) appendFileSync(this.errorsFile, `${boundary}\t3\n`);
        process.stderr.write(`сверка версии: нет связи (граница ${boundary})${where}\n`);
        return;
      case 4:
        this.stopped = true;
        // признак остановки — до сигнала: прерывание во время сверки не даёт зелёного итога
        if (this.stopFile) writeFileSync(this.stopFile, `${boundary}\n`);
        process.stderr.write(
          `сверка версии: версия стенда сменилась (граница ${boundary})${where}, остановка Playwright\n`
        );
        process.kill(process.pid, 'SIGINT');
        return;
      default:
        if (this.errorsFile) appendFileSync(this.errorsFile, `${boundary}\t${code ?? '-'}\n`);
        process.stderr.write(
          `сверка версии: version-guard.sh завершился ${code === null ? 'без кода (тайм-аут или сигнал)' : `с кодом ${code}`} (граница ${boundary})${where}\n`
        );
    }
  }
}
