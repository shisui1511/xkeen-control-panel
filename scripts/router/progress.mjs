#!/usr/bin/env node
// scripts/router/progress.mjs — ход прогона на стенде: что идёт сейчас, сколько
// пройдено, что упало, сколько осталось. Только читает отчёт, стенд не трогает.
//
// Источник — журнал <отчёт>/progress.tsv (rt_progress в lib.sh и репортёр Playwright
// frontend/tests/router/lib/progress-reporter.ts), строки «секунды<TAB>вид<TAB>поля»:
//   run <набор> <pid>                     начало прогона (run.sh); pid — признак, что он ещё идёт
//   est <секунды>                         оценка длительности (полный прогон, сессия)
//   estt <ядро> <проверка> <секунды>      оценка одного теста (сессия): по ним ход пересчитывает прогноз
//   stage+ <цель> <ядро> <этап>           этап начался (rt_stage)
//   stage- <цель> <ядро> <этап> <код> <с> этап закончился
//   go <цель> <ядро> <запуск> <n> <поток> Go-запуск: n тестов верхнего уровня, сырой поток test2json
//   pw <цель> <ядро> <n>                  запуск Playwright на n тестов
//   pwt+ <цель> <ядро> <тест>             тест начался
//   pwt <цель> <ядро> <статус> <тест>     тест закончился (PASS, FAIL, KNOWN, SKIP)
//   pw- <цель> <ядро>                     запуск Playwright закончился (onEnd репортёра)
// Цели идут параллельно и пишут в один журнал: счётчики, «сейчас» и записанные итоги ведутся по
// цели, идущих запусков по одному на цель (blocks).
// Журналы вложенных отчётов (этапы сессии <NN>-<этап>/) читаются вместе с корневым. Записанные
// итоги — строки results.tsv всех целей отчёта и вложенных отчётов; идущие Go- и Playwright-
// запуски считаются отдельно («сейчас»), пока их строки не попали в results.tsv. Вердикт
// законченного прогона — строки «- Итог:» summary.md.
//
// Вне отчёта: очередь на стенд — файлы <git common dir>/router-test.queue.<pid> (rt_lock в lib.sh:
// набор и начало ожидания), живые по PID; ночной прогон, ждущий старта, — build/router/unattended/
// state (фаза «ожидание», время at), живой по PID и командной строке «unattended.sh run».
//
// Использование (из любого каталога рабочей копии; отчёт по умолчанию — build/router/last
// основной копии, то есть последний начатый прогон или сессия):
//   node scripts/router/progress.mjs [<отчёт>]            снимок хода
//   node scripts/router/progress.mjs --watch [<отчёт>]    обновление раз в 2 с до конца прогона
//   node scripts/router/progress.mjs --watch=<режим> [<отчёт>]  изменения хода без перерисовки
//   node scripts/router/progress.mjs --json [<отчёт>]     снимок JSON без изменения отчётов и очереди
//   node scripts/router/progress.mjs --line [<отчёт>]     одна строка (строка состояния)
// <отчёт> — путь или имя каталога под build/router основной копии.
// Код выхода: 0 — снимок напечатан (в том числе «прогонов нет»); 2 — неверные аргументы.

import { execFile } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { promisify } from 'node:util';

const WATCH_MS = 2000;
const FAILS_SHOWN = 12;
// без событий и роста сырого потока дольше — пометка «нет событий»
const IDLE_WARN_S = 300;

const runCommand = promisify(execFile);

async function standLocked(commonDir) {
  try {
    await runCommand('sh', [
      '-c',
      'flock -sn -E 75 9 9<"$1"',
      'router-watch',
      path.join(commonDir, 'router-test.lock')
    ]);
    return false;
  } catch (error) {
    return error.code === 75;
  }
}

/** Прогоны, ждущие блокировку стенда: [{ suite, sinceSec }]. */
function queueOf(dir, now, prune) {
  const out = [];
  let names;
  try {
    names = fs.readdirSync(dir);
  } catch {
    return out;
  }
  for (const n of names) {
    const m = /^router-test\.queue\.(\d+)$/.exec(n);
    if (!m) continue;
    if (!aliveRun(Number(m[1]))) {
      // файл очереди оборванного прогона (SIGKILL) — убрать, он копился бы в git common dir
      if (!prune) continue;
      try {
        fs.unlinkSync(path.join(dir, n));
      } catch {
        // не убрался — просто не в счёт
      }
      continue;
    }
    const [suite = 'full', t = '0'] = readText(path.join(dir, n)).trim().split('\t');
    out.push({ suite, sinceSec: now - Number(t) });
  }
  return out.sort((a, b) => b.sinceSec - a.sinceSec);
}

/** Ночной прогон, ждущий старта: { at } или null. */
function unattendedWaiting(root) {
  const st = readText(path.join(root, 'build', 'router', 'unattended', 'state'));
  const kv = Object.fromEntries(
    st
      .split('\n')
      .filter((l) => l.includes('='))
      .map((l) => [l.slice(0, l.indexOf('=')), l.slice(l.indexOf('=') + 1)])
  );
  const pid = Number(kv.pid);
  if (!pid || !alive(pid)) return null;
  if (!readText(`/proc/${pid}/cmdline`).split('\0').join(' ').includes('unattended.sh run')) return null;
  if (kv.phase !== 'ожидание' && kv.phase !== 'запуск') return null;
  return { at: kv.at && kv.at !== '-' ? kv.at : '' };
}

function parseArgs(argv) {
  const out = { mode: 'text', report: '' };
  for (const a of argv) {
    if (a === '--watch' || a === '--watch=terminal') out.mode = 'watch';
    else if (['--watch=claude', '--watch=codex', '--watch=cursor'].includes(a)) out.mode = 'agent';
    else if (a === '--json') out.mode = 'json';
    else if (a === '--line') out.mode = 'line';
    else if (a.startsWith('-')) {
      process.stderr.write(`progress: неизвестный ключ ${a}\n`);
      process.exit(2);
    } else out.report = a;
  }
  return out;
}

function resolveReport(root, arg) {
  const base = path.join(root, 'build', 'router');
  if (!arg) {
    const last = path.join(base, 'last');
    try {
      return fs.realpathSync(last);
    } catch {
      return '';
    }
  }
  const cand = path.isAbsolute(arg) ? arg : fs.existsSync(arg) ? path.resolve(arg) : path.join(base, arg);
  try {
    return fs.realpathSync(cand);
  } catch {
    return '';
  }
}

function readText(file) {
  try {
    return fs.readFileSync(file, 'utf8');
  } catch {
    return '';
  }
}

function mtimeS(file) {
  try {
    return Math.floor(fs.statSync(file).mtimeMs / 1000);
  } catch {
    return 0;
  }
}

/** Файлы с именем name в отчёте и вложенных отчётах (до глубины 3). */
function findFiles(dir, name, depth = 3) {
  const out = [];
  let entries;
  try {
    entries = fs.readdirSync(dir, { withFileTypes: true });
  } catch {
    return out;
  }
  for (const e of entries) {
    const p = path.join(dir, e.name);
    if (e.isFile() && e.name === name) out.push(p);
    else if (e.isDirectory() && depth > 0 && !e.name.startsWith('.') && e.name !== 'artifacts') {
      out.push(...findFiles(p, name, depth - 1));
    }
  }
  return out;
}

/**
 * Файлы итогов прогона: results.tsv целей и вложенных отчётов; у перепрогона (rerun дописывает
 * отчёт FROM) — только rerun-<N>.tsv последнего перепрогона, итоги исходного прогона не в счёт.
 */
function resultFiles(report, suite) {
  if (suite !== 'rerun') return findFiles(report, 'results.tsv');
  let n = 0;
  for (const f of fs.readdirSync(report)) {
    const m = /^rerun-(\d+)\.meta$/.exec(f);
    if (m) n = Math.max(n, Number(m[1]));
  }
  if (!n) return [];
  const out = [];
  for (const e of fs.readdirSync(report, { withFileTypes: true })) {
    const f = path.join(report, e.name, `rerun-${n}.tsv`);
    if (e.isDirectory() && fs.existsSync(f)) out.push(f);
  }
  return out;
}

function alive(pid) {
  if (!pid) return false;
  try {
    process.kill(pid, 0);
    return true;
  } catch (e) {
    return e.code === 'EPERM';
  }
}

/**
 * Жив ли прогон: процесс есть и это run.sh. PID переиспользуется системой: чужой процесс с тем же
 * номером не должен держать старый отчёт «идущим». Нет /proc (или cmdline не читается) — по PID.
 */
function aliveRun(pid) {
  if (!alive(pid)) return false;
  const cmd = readText(`/proc/${pid}/cmdline`).split('\0').join(' ');
  return !cmd || /run\.sh|router-test/.test(cmd);
}

/** События журнала: { t, kind, f: [...], file }. */
function readEvents(file) {
  const ev = [];
  for (const line of readText(file).split('\n')) {
    if (!line) continue;
    const [t, kind, ...f] = line.split('\t');
    const n = Number(t);
    if (!Number.isFinite(n) || !kind) continue;
    ev.push({ t: n, kind, f, file });
  }
  return ev;
}

/** Разбор сырого потока test2json: тесты верхнего уровня — закончившиеся и идущий. */
function goRaw(file) {
  const txt = readText(file);
  const res = [];
  let current = '';
  for (const line of txt.split('\n')) {
    const l = line.startsWith('\x16') ? line.slice(1) : line;
    let m = /^=== RUN\s+(TestRouter[^\s/]+)\s*$/.exec(l);
    if (m) {
      current = m[1];
      continue;
    }
    m = /^--- (PASS|FAIL|SKIP): (TestRouter[^\s/]+) /.exec(l);
    if (m) {
      res.push({ status: m[1], name: m[2] });
      if (m[2] === current) current = '';
    }
  }
  return { res, current, mtime: mtimeS(file) };
}

/** Оставшееся время запуска по среднему темпу; меньше трёх законченных тестов — null. */
function blockEta(elapsed, done, total) {
  if (done < 3 || total <= done) return null;
  return Math.round((elapsed / done) * (total - done));
}

/**
 * Живой прогноз сессии по оценкам тестов. T — оценка всего (est), items — Map «ядро\tпроверка» →
 * оценка теста, finished — Set закончившихся, actual — Map ключ → фактические секунды, currents —
 * Map ключ → секунды идущего теста (null — неизвестно), elapsed — прошло. Остаток = оценки ещё
 * не закончившихся тестов (идущий — оценка минус прошедшее, но не меньше 15 % оценки и 10 с)
 * плюс остаток накладных расходов (T минус сумма оценок; потрачено — прошло минус время тестов).
 * Итог: { etaSec, forecastSec }.
 */
function liveForecast(T, items, finished, actual, currents, elapsed) {
  let P = 0;
  let R = 0;
  let spent = 0;
  for (const [key, sec] of items) {
    P += sec;
    if (finished.has(key)) {
      spent += actual.get(key) ?? sec;
    } else if (currents.has(key)) {
      const cur = currents.get(key);
      spent += cur ?? 0;
      R += cur == null ? sec : Math.max(sec - cur, Math.max(sec * 0.15, 10));
    } else {
      R += sec;
    }
  }
  const overhead = Math.max(0, T - P);
  const overheadLeft = Math.max(0, overhead - Math.max(0, elapsed - spent));
  const etaSec = Math.round(R + overheadLeft);
  return { etaSec, forecastSec: elapsed + etaSec };
}

function fmtDur(sec) {
  if (sec == null || !Number.isFinite(sec)) return '—';
  sec = Math.max(0, Math.round(sec));
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  if (h) return `${h} ч ${String(m).padStart(2, '0')} мин`;
  if (m) return `${m} мин ${String(s).padStart(2, '0')} с`;
  return `${s} с`;
}

function initCollectState(report, commonDir, now, pruneQueue) {
  const root = path.dirname(commonDir);
  return {
    report,
    name: path.basename(report),
    suite: '',
    state: 'none',
    verdict: '',
    started: 0,
    elapsedSec: 0,
    estSec: null,
    etaSec: null,
    percent: null,
    forecastSec: null,
    stages: [],
    blocks: [],
    counts: { PASS: 0, FAIL: 0, KNOWN: 0, SKIP: 0 },
    fails: [],
    session: '',
    idleSec: 0,
    holdUntil: 0,
    holdLeftSec: 0,
    overSec: 0,
    queue: queueOf(commonDir, now, pruneQueue),
    unattended: unattendedWaiting(root),
    line: ''
  };
}

function loadRunEvents(report) {
  const rootLog = path.join(report, 'progress.tsv');
  let events = findFiles(report, 'progress.tsv').flatMap(readEvents);
  // старт прогона — последнее событие run корневого журнала (rerun дописывает тот же отчёт)
  const runs = events.filter((e) => e.kind === 'run' && e.file === rootLog);
  const run = runs[runs.length - 1];
  if (run) events = events.filter((e) => e.t >= run.t);
  events.sort((a, b) => a.t - b.t);
  return { rootLog, events, run };
}

function resolveRunSuite(report, run) {
  if (run && run.f[0]) return run.f[0];
  const fromReport = /^- Набор: (\S+)/m.exec(readText(path.join(report, 'report.md')))?.[1];
  if (fromReport) return fromReport;
  return fs.existsSync(path.join(report, 'session.log')) ? 'session' : '';
}

async function resolveRunTimingAndVerdict(state, report, commonDir, rootLog, events, run, now, agent) {
  const root = path.dirname(commonDir);
  const metaStart = /started=(\S+)/.exec(readText(path.join(report, 'meta')));
  state.started = run ? run.t : metaStart ? Math.floor(Date.parse(metaStart[1]) / 1000) : 0;
  state.suite = resolveRunSuite(report, run);

  const pid = run ? Number(run.f[1]) : 0;
  const summaryFile = path.join(report, 'summary.md');
  const verdicts = [...readText(summaryFile).matchAll(/^- Итог: (.+)$/gm)].map((m) => m[1].trim());
  const hold = events.filter((e) => e.kind === 'hold' && e.file === rootLog).pop();
  // В песочнице PID запущенного снаружи прогона может быть невидим. Блокировка
  // подтверждает только последний отчёт и только пока нет свежего итога.
  const canProbeLock =
    agent &&
    run &&
    report === resolveReport(root, '') &&
    (!verdicts.length || mtimeS(summaryFile) < run.t || Number(hold?.f[0]) > now);
  const running = aliveRun(pid) || (Boolean(canProbeLock) && (await standLocked(commonDir)));

  state.state = running ? 'running' : verdicts.length ? 'done' : run ? 'stopped' : 'done';
  state.verdict = verdicts.join('; ');

  // удержание (RT_HOLD_MINUTES): прогон закончен, стенд держится для ручной сессии; этапы
  // go-suite.sh и pw-suite.sh, запущенные вручную, идут в тот же отчёт
  const holding = running && hold !== undefined;
  if (holding) {
    state.state = 'hold';
    state.holdUntil = Number(hold.f[0]) || 0;
    state.holdLeftSec = Math.max(0, state.holdUntil - now);
  }
  const lastT = events.length ? events[events.length - 1].t : state.started;
  const endT = holding ? hold.t : running ? now : Math.max(lastT, mtimeS(summaryFile));
  state.elapsedSec = state.started ? endT - state.started : 0;

  return { running, holding, hold, lastT };
}

function applyEstimateToState(state, events, rootLog, running, holding) {
  // оценка — только корневого журнала: вложенный прогон сессии пишет свою в свой журнал
  const est = events.filter((e) => e.kind === 'est' && e.file === rootLog).pop();
  if (!est) return;
  state.estSec = Number(est.f[0]) || null;
  if (!state.estSec) return;
  const going = running && !holding;
  state.percent = Math.min(going ? 99 : 100, Math.floor((state.elapsedSec / state.estSec) * 100));
  state.etaSec = going ? Math.max(0, state.estSec - state.elapsedSec) : 0;
  state.overSec = going ? Math.max(0, state.elapsedSec - state.estSec) : 0;
}

function collectOpenStages(events) {
  const open = new Map();
  for (const e of events) {
    const key = `${e.file}\t${e.f[0]}\t${e.f[1]}\t${e.f[2]}`;
    if (e.kind === 'stage+') open.set(key, e);
    else if (e.kind === 'stage-') open.delete(key);
  }
  return open;
}

function collectRecordedOutcomes(state, report, events, holding, hold) {
  // записанные итоги: события res журнала (последний исход каждой проверки; при удержании —
  // только ручной сессии); отчёты без них — по файлам результатов
  const recorded = new Set();
  const addRecorded = (st, target, core, check, detail) => {
    if (st in state.counts) state.counts[st]++;
    else if (st === 'XPASS') state.counts.FAIL++;
    else if (st === 'QPASS') state.counts.PASS++;
    recorded.add(`${target}\t${core}\t${check}`);
    if (st === 'FAIL' || st === 'XPASS') {
      state.fails.push({ target, core, name: check, detail, live: false });
    }
  };
  if (events.some((e) => e.kind === 'res')) {
    const latest = new Map();
    for (const e of events) {
      if (e.kind === 'res' && (!holding || e.t >= hold.t)) {
        latest.set(`${e.f[0]}\t${e.f[1]}\t${e.f[3]}`, e);
      }
    }
    for (const e of latest.values()) addRecorded(e.f[2], e.f[0], e.f[1], e.f[3], '');
    return recorded;
  }
  for (const file of resultFiles(report, state.suite)) {
    for (const line of readText(file).split('\n')) {
      if (!line) continue;
      const [st, core, check, detail = ''] = line.split('\t');
      // results.tsv лежит в каталоге цели: <отчёт>/<цель>/results.tsv
      addRecorded(st, path.basename(path.dirname(file)), core, check, detail.slice(0, 200));
    }
  }
  return recorded;
}

function samePwRun(e, pw) {
  return e.file === pw.file && e.f[0] === pw.f[0] && e.f[1] === pw.f[1];
}

// Запуск Playwright закончился: репортёр записал pw-, либо закрылся этап цели,
// открытый к началу запуска, либо закончились все его тесты.
function isPwRunOpen(events, pw) {
  const ends = events.filter((e) => samePwRun(e, pw) && e.t >= pw.t && e.kind === 'pwt').length;
  if (ends >= (Number(pw.f[2]) || 0)) return false;
  if (events.some((e) => samePwRun(e, pw) && e.t >= pw.t && e.kind === 'pw-')) return false;
  const wrap = new Map();
  for (const e of events) {
    if (e.t > pw.t || e.file !== pw.file || e.f[0] !== pw.f[0]) continue;
    if (e.kind === 'stage+') wrap.set(e.f[2], e);
    else if (e.kind === 'stage-') wrap.delete(e.f[2]);
  }
  return ![...wrap.keys()].some((name) =>
    events.some(
      (e) =>
        e.kind === 'stage-' &&
        e.file === pw.file &&
        e.f[0] === pw.f[0] &&
        e.f[2] === name &&
        e.t >= pw.t
    )
  );
}

function buildGoLiveBlock(state, target, lastGo, recorded, now, lastT) {
  const raw = goRaw(lastGo.f[4]);
  const counts = { PASS: 0, FAIL: 0, SKIP: 0 };
  const total = Math.max(Number(lastGo.f[3]) || 0, raw.res.length);
  for (const r of raw.res) {
    counts[r.status]++;
    if (r.status === 'FAIL' && !recorded.has(`${target}\t${lastGo.f[1]}\tgo:${r.name}`)) {
      state.fails.push({
        target,
        core: lastGo.f[1],
        name: `go:${r.name}`,
        detail: '',
        live: true
      });
    }
  }
  return {
    block: {
      kind: 'go',
      target,
      core: lastGo.f[1],
      name: `go ${lastGo.f[2]}`,
      done: raw.res.length,
      total,
      counts,
      current: raw.current,
      etaSec: blockEta(now - lastGo.t, raw.res.length, total)
    },
    idle: now - Math.max(raw.mtime, lastT)
  };
}

function buildPwLiveBlock(state, target, lastPw, events, recorded, now, lastT) {
  const after = events.filter(
    (e) => samePwRun(e, lastPw) && e.t >= lastPw.t && (e.kind === 'pwt' || e.kind === 'pwt+')
  );
  const ended = new Set();
  const counts = { PASS: 0, FAIL: 0, KNOWN: 0, SKIP: 0 };
  const total = Number(lastPw.f[2]) || 0;
  for (const e of after) {
    if (e.kind !== 'pwt') continue;
    ended.add(e.f[3]);
    if (e.f[2] in counts) counts[e.f[2]]++;
    if (e.f[2] === 'FAIL' && !recorded.has(`${target}\t${e.f[1]}\tpw:${e.f[3]}`)) {
      state.fails.push({ target, core: e.f[1], name: `pw:${e.f[3]}`, detail: '', live: true });
    }
  }
  const started = after.filter((e) => e.kind === 'pwt+' && !ended.has(e.f[2]));
  const lastStarted = started[started.length - 1];
  return {
    block: {
      kind: 'pw',
      target,
      core: lastPw.f[1],
      name: 'Playwright',
      done: ended.size,
      total,
      counts,
      current: lastStarted ? lastStarted.f[2] : '',
      currentSec: lastStarted ? now - lastStarted.t : null,
      etaSec: blockEta(now - lastPw.t, ended.size, total)
    },
    idle: now - lastT
  };
}

function collectLiveBlocks(state, events, open, recorded, now, lastT) {
  const targets = [
    ...new Set(events.filter((e) => e.kind === 'go' || e.kind === 'pw').map((e) => e.f[0]))
  ];
  const idles = [];
  for (const target of targets) {
    const lastGo = events.filter((e) => e.kind === 'go' && e.f[0] === target).pop();
    const lastPw = events.filter((e) => e.kind === 'pw' && e.f[0] === target).pop();
    const goOpen = Boolean(lastGo && isOpenGoStage(open, lastGo));
    if (goOpen && (!lastPw || lastGo.t >= lastPw.t || !isPwRunOpen(events, lastPw))) {
      const live = buildGoLiveBlock(state, target, lastGo, recorded, now, lastT);
      state.blocks.push(live.block);
      idles.push(live.idle);
    } else if (lastPw && isPwRunOpen(events, lastPw)) {
      const live = buildPwLiveBlock(state, target, lastPw, events, recorded, now, lastT);
      state.blocks.push(live.block);
      idles.push(live.idle);
    }
  }
  // без идущих запусков и пока хоть один идёт — давность последнего события
  state.idleSec = idles.length ? Math.min(...idles) : now - lastT;
}

function applyLiveSessionForecast(state, events, rootLog) {
  const items = new Map();
  for (const e of events) {
    if (e.kind === 'estt' && e.file === rootLog && Number(e.f[2]) >= 0) {
      items.set(`${e.f[0]}\t${e.f[1]}`, Number(e.f[2]));
    }
  }
  if (!items.size) return;
  const finished = new Set();
  const actual = new Map();
  const startedAt = new Map();
  for (const e of events) {
    if (e.kind === 'res') finished.add(`${e.f[1]}\t${e.f[3]}`);
    else if (e.kind === 'pwt+') startedAt.set(`${e.f[1]}\tpw:${e.f[2]}`, e.t);
    else if (e.kind === 'pwt') {
      const key = `${e.f[1]}\tpw:${e.f[3]}`;
      finished.add(key);
      if (startedAt.has(key)) actual.set(key, e.t - startedAt.get(key));
    }
  }
  const currents = new Map();
  for (const b of state.blocks) {
    if (!b.current) continue;
    const key = `${b.core}\t${b.kind === 'go' ? 'go:' : 'pw:'}${b.current}`;
    if (!finished.has(key)) currents.set(key, b.currentSec ?? null);
  }
  const f = liveForecast(state.estSec, items, finished, actual, currents, state.elapsedSec);
  state.etaSec = f.etaSec;
  state.forecastSec = f.forecastSec;
  state.overSec = 0;
  state.percent = Math.min(99, Math.floor((state.elapsedSec / f.forecastSec) * 100));
}

async function collect(report, commonDir, { agent = false, pruneQueue = !agent } = {}) {
  const now = Math.floor(Date.now() / 1000);
  const state = initCollectState(report, commonDir, now, pruneQueue);
  if (!report || !fs.existsSync(report)) {
    state.line = oneLine(state);
    return state;
  }

  const { rootLog, events, run } = loadRunEvents(report);
  const { running, holding, hold, lastT } = await resolveRunTimingAndVerdict(
    state,
    report,
    commonDir,
    rootLog,
    events,
    run,
    now,
    agent
  );
  applyEstimateToState(state, events, rootLog, running, holding);

  const open = collectOpenStages(events);
  if (running) {
    state.stages = [...open.values()]
      .sort((a, b) => a.t - b.t)
      .map((e) => ({ target: e.f[0], core: e.f[1], name: e.f[2], sinceSec: now - e.t }));
  }

  const recorded = collectRecordedOutcomes(state, report, events, holding, hold);
  if (running) collectLiveBlocks(state, events, open, recorded, now, lastT);
  if (state.estSec && running && !holding) applyLiveSessionForecast(state, events, rootLog);

  // сессия: последняя строка журнала сессии
  const slog = readText(path.join(report, 'session.log')).split('\n');
  const sline = slog.filter((l) => l.startsWith('session: ')).pop() || '';
  const fullSession = sline.slice('session: '.length);
  state.session = fullSession.slice(0, 200);
  if (running) applyNestedSessionProgress(state, report, fullSession, now);

  state.line = oneLine(state);
  return state;
}

function childSessionDirs(baseDir, subName) {
  try {
    return fs
      .readdirSync(baseDir, { withFileTypes: true })
      .filter((e) => e.isDirectory() && e.name.startsWith(`${subName}-`))
      .map((e) => path.join(baseDir, e.name));
  } catch {
    return [];
  }
}

function nestedSessionDirs(report, reportName, fullSession) {
  const arrow = fullSession.lastIndexOf(' → ');
  if (arrow === -1) return [];
  const subRel = fullSession.slice(arrow + ' → '.length).trim();
  if (!subRel || subRel.split(/[\\/]/).includes('..')) return [];
  const subName = path.basename(subRel);
  if (!subName.startsWith(`${reportName}-`)) return [];
  const baseDir = path.dirname(report);
  const subDir = path.join(baseDir, subName);
  if (path.dirname(subDir) !== baseDir || !fs.existsSync(subDir)) return [];
  return [subDir, ...childSessionDirs(baseDir, subName)];
}

function collectNestedOpenStages(subEvents) {
  const open = new Map();
  for (const e of subEvents) {
    const key = `${e.file}\t${e.f[0]}\t${e.f[1]}\t${e.f[2]}`;
    if (e.kind === 'stage+') open.set(key, e);
    else if (e.kind === 'stage-') open.delete(key);
  }
  return open;
}

function isOpenGoStage(subOpen, e) {
  const want = `go-run-${e.f[2]}`;
  for (const s of subOpen.values()) {
    if (s.file === e.file && s.f[0] === e.f[0] && s.f[1] === e.f[1] && s.f[2] === want) {
      return true;
    }
  }
  return false;
}

function nestedLastEventTime(subEvents, subOpen) {
  let lastT = subEvents[subEvents.length - 1].t;
  for (const e of subEvents) {
    if (e.kind === 'go' && e.f[4] && isOpenGoStage(subOpen, e)) {
      lastT = Math.max(lastT, mtimeS(e.f[4]));
    }
  }
  return lastT;
}

/**
 * Проходы-наборы сессии (`suite: harness|session|...`) пишут события в сиблинговый каталог
 * `<отчёт>-NN-<проход>` рядом с корневым отчётом. Подтягиваем свежесть последнего события и
 * открытые этапы активного вложенного прогона (не смешивая его `res`/`fails` с внешней сессией,
 * чтобы намеренные FAIL самопроверок не краснили сводку внешней сессии).
 */
function applyNestedSessionProgress(state, report, fullSession, now) {
  const subDirs = nestedSessionDirs(report, state.name, fullSession);
  if (!subDirs.length) return;
  const subEvents = subDirs
    .flatMap((d) => findFiles(d, 'progress.tsv'))
    .flatMap(readEvents)
    .filter((e) => !state.started || e.t >= state.started)
    .sort((a, b) => a.t - b.t);
  if (!subEvents.length) return;

  const subOpen = collectNestedOpenStages(subEvents);
  const subLastT = nestedLastEventTime(subEvents, subOpen);
  state.idleSec = Math.min(state.idleSec, Math.max(0, now - subLastT));
  if (state.stages.length === 0 && subOpen.size > 0) {
    state.stages = [...subOpen.values()]
      .sort((a, b) => a.t - b.t)
      .map((e) => ({ target: e.f[0], core: e.f[1], name: e.f[2], sinceSec: now - e.t }));
  }
}

function oneLine(s) {
  const base = oneLineRun(s);
  const extra = [];
  if (s.queue.length && s.state !== 'running') {
    extra.push(`в очереди: ${s.queue.map((q) => q.suite).join(', ')}`);
  }
  if (s.unattended) extra.push(`ночной прогон ждёт${s.unattended.at ? ` ${s.unattended.at}` : ''}`);
  return extra.length ? `${base} · ${extra.join(' · ')}` : base;
}

/** Идущие запуски одной строкой; при нескольких целях — с именем цели. */
function blocksLine(s) {
  const several = s.blocks.length > 1;
  return s.blocks
    .map((b) => `${several ? `${b.target} ` : ''}${b.core} ${b.kind} ${b.done}/${b.total}`)
    .join(' · ');
}

function oneLineTiming(s) {
  if (s.overSec > 0) return `дольше оценки на ${fmtDur(s.overSec)}`;
  if (s.etaSec != null) return `осталось ~${fmtDur(s.etaSec)}`;
  return fmtDur(s.elapsedSec);
}

function oneLineRun(s) {
  if (s.state === 'none') return 'стенд: прогонов нет';
  const suite = s.suite || 'прогон';
  if (s.state === 'hold') {
    const parts = [`стенд удержан до ${clock(s.holdUntil)}`, `${suite}: ${s.verdict || 'закончен'}`];
    if (s.blocks.length) parts.push(blocksLine(s));
    if (s.fails.length) parts.push(`✗${s.fails.length}`);
    return parts.join(' · ');
  }
  if (s.state !== 'running') {
    const v = s.state === 'stopped' ? 'оборван' : s.verdict || 'закончен';
    return `стенд: ${suite} — ${v}`;
  }
  const parts = [`стенд: ${suite}`];
  const st = s.stages[s.stages.length - 1];
  if (s.blocks.length) parts.push(blocksLine(s));
  else if (st) parts.push(`${st.core !== '-' ? `${st.core} ` : ''}${st.name}`);
  if (s.counts.FAIL || s.fails.some((f) => f.live)) parts.push(`✗${s.fails.length}`);
  parts.push(oneLineTiming(s));
  return parts.join(' · ');
}

/** Изменение хода без счётчика времени, чтобы одинаковые снимки не повторялись. */
function agentLine(s) {
  if (s.state === 'none') return s.line;
  const phase = {
    running: 'идёт',
    hold: 'ручная сессия',
    done: s.verdict || 'закончен',
    stopped: 'оборван'
  }[s.state];
  const stages = s.stages.map(({ target, core, name }) =>
    [target, core, name].filter((part) => part !== '-').join(' ')
  );
  const blocks = s.blocks.map(
    ({ target, core, name, current, done, total }) =>
      `${target}/${core} ${name} ${done}/${total}${current ? `, сейчас ${current}` : ''}`
  );
  const counts = Object.entries(s.counts)
    .map(([status, count]) => `${status} ${count}`)
    .join(', ');
  const failures = s.fails.slice(-FAILS_SHOWN).map(
    ({ target, core, name }) => `${target}/${core} ${name}`
  );
  return [
    `${s.name} ${s.suite || 'прогон'} — ${phase}`,
    ...stages,
    ...blocks,
    s.session,
    counts,
    failures.length ? `падения (${s.fails.length}) ${failures.join(', ')}` : '',
    s.state === 'running' && s.idleSec > IDLE_WARN_S ? 'нет новых событий более 5 мин' : ''
  ]
    .filter(Boolean)
    .join(' · ');
}

/** Местное время ЧЧ:ММ по секундам эпохи. */
function clock(sec) {
  const d = new Date(sec * 1000);
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function bar(frac, width) {
  const n = Math.max(0, Math.min(width, Math.round(frac * width)));
  return `[${'█'.repeat(n)}${'░'.repeat(width - n)}]`;
}

function renderPreLines(s, c) {
  const pre = [];
  for (const q of s.queue) {
    pre.push(c('33', `В очереди на стенд: ${q.suite} — ждёт ${fmtDur(q.sinceSec)}`));
  }
  if (s.unattended) {
    pre.push(c('36', `Ночной прогон ждёт старта${s.unattended.at ? ` в ${s.unattended.at}` : ''}`));
  }
  return pre;
}

function renderRunHeaderAndTimes(s, c, width) {
  const out = [];
  const stateRu = {
    running: c('36', 'идёт'),
    hold: 'закончен',
    done: 'закончен',
    stopped: c('33', 'оборван (процесс прогона не найден)')
  }[s.state];
  out.push(`${c('1', `Прогон ${s.suite || ''}`)} — ${stateRu}   ${c('2', s.name)}`);
  if (s.state !== 'running' && s.verdict) {
    const red = /красный|отказ/.test(s.verdict);
    out.push(`Итог: ${c(red ? '31' : '32', s.verdict)}`);
  }
  const times = [`прошло ${fmtDur(s.elapsedSec)}`];
  if (s.estSec) times.push(`оценка ${fmtDur(s.estSec)}`);
  if (s.state === 'running' && s.forecastSec && Math.abs(s.forecastSec - s.estSec) >= 30) {
    times.push(`прогноз ${fmtDur(s.forecastSec)}`);
  }
  if (s.state === 'running' && s.overSec > 0) times.push(c('33', `дольше оценки на ${fmtDur(s.overSec)}`));
  else if (s.state === 'running' && s.etaSec != null) times.push(`осталось ~${fmtDur(s.etaSec)}`);
  out.push(times.join(' · '));
  if (s.percent != null) {
    out.push(`${bar(s.percent / 100, width)} ${s.percent}%  ${c('2', s.forecastSec ? '(по прогнозу)' : '(по оценке времени)')}`);
  }
  if (s.session) out.push(`Сессия: ${s.session}`);
  if (s.state === 'hold') {
    out.push(
      c('36', `Стенд удержан для ручной сессии до ${clock(s.holdUntil)} (ещё ${fmtDur(s.holdLeftSec)})`)
    );
  }
  return out;
}

function renderActiveStagesAndBlocks(s, c, width) {
  const out = [];
  for (const st of s.stages) {
    out.push(`Этап: ${st.target}${st.core !== '-' ? ` · ${st.core}` : ''} · ${st.name} ${c('2', `(${fmtDur(st.sinceSec)})`)}`);
  }
  for (const b of s.blocks) {
    const frac = b.total ? b.done / b.total : 0;
    const cnt = Object.entries(b.counts)
      .filter(([, v]) => v)
      .map(([k, v]) => (k === 'FAIL' ? c('31', `${k} ${v}`) : `${k} ${v}`))
      .join(', ');
    const beta = b.etaSec != null ? c('2', `  ~${fmtDur(b.etaSec)}`) : '';
    const who = s.blocks.length > 1 ? `${b.target} · ${b.core}` : b.core;
    out.push(`${who} ${b.name}: ${bar(frac, width)} ${b.done}/${b.total}${beta}${cnt ? `  ${cnt}` : ''}`);
    if (b.current) {
      out.push(`  сейчас: ${b.current}${b.currentSec != null ? c('2', ` (${fmtDur(b.currentSec)})`) : ''}`);
    }
  }
  if (s.state === 'running' && s.idleSec > IDLE_WARN_S) {
    out.push(c('33', `Нет новых событий ${fmtDur(s.idleSec)} — тест долгий или прогон завис`));
  }
  return out;
}

function renderCountsAndFails(s, c) {
  const k = s.counts;
  const out = [
    `${s.state === 'hold' ? 'Ручная сессия' : 'Записано'}: PASS ${k.PASS} · ${k.FAIL ? c('31', `FAIL ${k.FAIL}`) : 'FAIL 0'} · KNOWN ${k.KNOWN} · SKIP ${k.SKIP}`
  ];
  if (s.fails.length) {
    out.push(c('31', `Упало (${s.fails.length}):`));
    for (const f of s.fails.slice(-FAILS_SHOWN)) {
      const who = f.target ? `${f.target}/${f.core}` : f.core;
      out.push(`  ✗ ${f.core !== '-' ? `[${who}] ` : ''}${f.name}${f.live ? c('2', ' (сейчас)') : ''}`);
    }
    if (s.fails.length > FAILS_SHOWN) {
      out.push(c('2', `  … и ещё ${s.fails.length - FAILS_SHOWN} — ${s.name}/*/results.tsv`));
    }
  }
  return out;
}

function render(s, color) {
  const c = (code, t) => (color ? `\x1b[${code}m${t}\x1b[0m` : t);
  const width = Math.max(20, Math.min(50, (process.stdout.columns || 80) - 30));
  const pre = renderPreLines(s, c);
  if (s.state === 'none') {
    return [...pre, 'Прогонов на стенде нет (build/router/last не найден).'].join('\n') + '\n';
  }
  const out = [...pre, ...renderRunHeaderAndTimes(s, c, width)];
  if (s.state === 'running' || s.state === 'hold') {
    out.push(...renderActiveStagesAndBlocks(s, c, width));
  }
  out.push(...renderCountsAndFails(s, c));
  // в терминале строка не длиннее его ширины: перенос сбивал бы перерисовку --watch
  const cols = process.stdout.isTTY ? process.stdout.columns || 0 : 0;
  return out.map((l) => (cols ? fit(l, cols) : l)).join('\n') + '\n';
}

/** Длина ANSI SGR-последовательности (ESC '[' [0-9;]* 'm') начиная с индекса start, иначе 0. */
function ansiSgrLen(line, start) {
  if (line.charCodeAt(start) !== 0x1b || line[start + 1] !== '[') return 0;
  let j = start + 2;
  while (j < line.length) {
    const ch = line.charCodeAt(j);
    if ((ch >= 0x30 && ch <= 0x39) || ch === 0x3b) {
      j++;
      continue;
    }
    return ch === 0x6d ? j - start + 1 : 0;
  }
  return 0;
}

function stripAnsiSgr(line) {
  let out = '';
  for (let i = 0; i < line.length; ) {
    const len = ansiSgrLen(line, i);
    if (len > 0) {
      i += len;
      continue;
    }
    out += line[i++];
  }
  return out;
}

/** Обрезает строку до cols видимых символов, не разрывая escape-последовательности цвета. */
function fit(line, cols) {
  if (stripAnsiSgr(line).length <= cols) return line;
  let shown = 0;
  let res = '';
  for (let i = 0; i < line.length && shown < cols - 1; i++) {
    const len = ansiSgrLen(line, i);
    if (len > 0) {
      res += line.slice(i, i + len);
      i += len - 1;
      continue;
    }
    res += line[i];
    shown++;
  }
  return `${res}…\x1b[0m`;
}

async function watchLoop(args, root, report, commonDir, color) {
  // Терминал без явного отчёта подхватывает новые прогоны, агент следит за
  // выбранным при старте отчётом до итога.
  const agent = args.mode === 'agent';
  let previous = '';
  for (;;) {
    const rep = args.report || agent ? report : resolveReport(root, '');
    const s = await collect(rep, commonDir, { agent });
    if (agent) {
      const line = agentLine(s);
      if (line !== previous) {
        const eta =
          s.state === 'running' && s.etaSec != null ? ` · осталось ~${fmtDur(s.etaSec)}` : '';
        process.stdout.write(`${line}${eta}\n`);
        previous = line;
      }
      if (s.state !== 'running' && s.state !== 'hold') return;
    } else {
      process.stdout.write(`${color ? '\x1b[H\x1b[2J' : ''}${render(s, color)}${color ? '\x1b[2m(Ctrl+C — выход)\x1b[0m\n' : ''}`);
      if (args.report && s.state !== 'running') return;
    }
    await delay(WATCH_MS);
  }
}

async function main() {
  const args = parseArgs(process.argv.slice(2));
  const { stdout } = await runCommand('git', [
    'rev-parse',
    '--path-format=absolute',
    '--git-common-dir'
  ]);
  const commonDir = stdout.trim();
  const root = path.dirname(commonDir);
  const report = resolveReport(root, args.report);
  if (args.mode === 'json') {
    process.stdout.write(JSON.stringify(await collect(report, commonDir, { pruneQueue: false })) + '\n');
    return;
  }
  if (args.mode === 'line') {
    process.stdout.write((await collect(report, commonDir)).line + '\n');
    return;
  }
  const color = process.stdout.isTTY && !process.env.NO_COLOR;
  if (args.mode === 'text') {
    process.stdout.write(render(await collect(report, commonDir), color));
    return;
  }
  await watchLoop(args, root, report, commonDir, color);
}

await main();
