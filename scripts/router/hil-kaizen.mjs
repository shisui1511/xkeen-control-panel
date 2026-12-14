#!/usr/bin/env node
// scripts/router/hil-kaizen.mjs — Piggyback HIL Test Health & Telemetry контур.
//
// Пассивно собирает телеметрию из каждого штатного прогона (run.sh, session.mjs)
// без дополнительных обращений к роутеру, ведёт append-only журнал
// build/router/hil-kaizen.tsv (вне git и вне ротации make tidy) и выделяет 5 классов
// сигналов ускорения:
//   1. Time-to-Feedback & RT_FAIL_FAST (оценка экономии времени, факт confirm)
//   2. TargetPreparer Overhead & Fast-Restore Ratio (shell_s/total_s, fast vs full-restart)
//   3. Selection Blast-Radius Attribution (base-failed, diff-go/diff-specs, виновники select.txt)
//   4. Duration Regression vs p50 & Kernel-Churn Detector (>= 10 перезапусков ядра)
//   5. Quarantine Pareto & Anchor-Test Alert (failFreq за 30 дней + защита OneCore-якорей)
//
// CLI:
//   node scripts/router/hil-kaizen.mjs report <отчёт> [--write]
//   node scripts/router/hil-kaizen.mjs backfill
//   node scripts/router/hil-kaizen.mjs status [--brief]
//
// Только встроенные модули Node + локальные history.mjs и core-marks.cjs.

import {
  appendFileSync,
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  statSync,
  writeFileSync
} from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { durations, failFreq, historyPaths, listReports, median, readHistory } from './history.mjs';

const require = createRequire(import.meta.url);
const SCRIPT_DIR = path.dirname(fileURLToPath(import.meta.url));
const ROOT = path.resolve(SCRIPT_DIR, '..', '..');
const SECTION_TITLE = '## HIL-телеметрия и точки ускорения';
const TARGET_SKIP = new Set(['bin', 'release', 'last', 'session-last', 'unattended']);

function kaizenFile() {
  const hp = historyPaths();
  return path.join(hp.dir, 'hil-kaizen.tsv');
}

function readText(file) {
  try {
    return readFileSync(file, 'utf8');
  } catch {
    return null;
  }
}

function sanitizeCell(val) {
  return String(val ?? '-')
    .replace(/[\t\r\n]+/g, ' ')
    .trim() || '-';
}

function fmtDur(sec) {
  const s = Math.max(0, Math.round(Number(sec) || 0));
  if (s < 60) return `${s} с`;
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const rem = s % 60;
  if (h > 0) return `${h} ч ${String(m).padStart(2, '0')} мин`;
  return `${m} мин ${String(rem).padStart(2, '0')} с`;
}

function resolveReportDir(arg) {
  const hp = historyPaths();
  const cands = [path.isAbsolute(arg) ? arg : path.resolve(ROOT, arg), path.join(hp.dir, arg)];
  for (const c of cands) {
    if (existsSync(c) && statSync(c).isDirectory()) return c;
  }
  return null;
}

function findTargets(reportDir) {
  const out = [];
  for (const ent of readdirSync(reportDir, { withFileTypes: true })) {
    if (!ent.isDirectory() || TARGET_SKIP.has(ent.name)) continue;
    const sub = path.join(reportDir, ent.name);
    if (
      existsSync(path.join(sub, 'results.tsv')) ||
      existsSync(path.join(sub, 'branch.md')) ||
      existsSync(path.join(sub, 'restore.log'))
    ) {
      out.push(ent.name);
    }
  }
  return out.sort();
}

function parseMetaAndHeader(reportDir) {
  const summary = readText(path.join(reportDir, 'summary.md')) || '';
  const report = readText(path.join(reportDir, 'report.md')) || '';
  const text = summary || report;
  const pick = (re) => (text.match(re) || [])[1] || '';
  const isSession = /^# Сессия на стенде/m.test(summary) || existsSync(path.join(reportDir, 'session.json'));
  const suite = isSession ? 'session' : pick(/^- Набор: (\S+)/m) || '-';
  const release = pick(/^- Релиз: (\S+)/m) || '-';
  const ffStopped = /^- Остановлен рано \(RT_FAIL_FAST=1\): да/m.test(summary);
  const interrupted = /^- Прерван: да/m.test(text);
  const verdict = parseVerdict(summary, ffStopped, interrupted);
  const finishedUtc = resolveFinishedUtc(reportDir);
  return { summary, suite, release, ffStopped, interrupted, verdict, finishedUtc, isSession };
}

function parseVerdict(summary, ffStopped, interrupted) {
  if (interrupted) return 'interrupted';
  if (ffStopped) return 'fail-fast';
  const m = summary.match(/^- Итог: (.+)$/m);
  if (!m) return 'unknown';
  const v = m[1];
  if (v.startsWith('зелёный')) return 'green';
  if (/сбой связи|смена версии стенда/.test(v)) return 'stand';
  if (v.startsWith('красный')) return 'red';
  return 'unknown';
}

function resolveFinishedUtc(reportDir) {
  for (const name of ['summary.md', 'report.md', 'timings.tsv', 'meta']) {
    const p = path.join(reportDir, name);
    if (existsSync(p)) {
      return statSync(p).mtime.toISOString().replace(/\.\d{3}Z$/, 'Z');
    }
  }
  return new Date().toISOString().replace(/\.\d{3}Z$/, 'Z');
}

function parseRestoreMode(rlog, fallback) {
  if (rlog === null || !rlog.trim()) return fallback;
  return rlog.includes('ядро не перезапускаю') ? 'fast' : 'full-restart';
}

function parseBranchNumbers(bm) {
  const tm = bm.match(/^- Итого: (\d+) с;/m);
  const sm = bm.match(/^- Оболочка: (\d+) с/m);
  return {
    totalS: tm ? Number(tm[1]) : 0,
    shellS: sm ? Number(sm[1]) : 0
  };
}

function parseTimingsAndOverhead(reportDir, targets) {
  let totalS = 0;
  let shellS = 0;
  let restoreS = 0;
  let restoreMode = 'none';
  for (const t of targets) {
    const bn = parseBranchNumbers(readText(path.join(reportDir, t, 'branch.md')) || '');
    totalS = Math.max(totalS, bn.totalS);
    shellS = Math.max(shellS, bn.shellS);
    restoreMode = parseRestoreMode(readText(path.join(reportDir, t, 'restore.log')), restoreMode);
  }
  const timings = readText(path.join(reportDir, 'timings.tsv'));
  if (timings) {
    const tStats = sumTimings(timings);
    totalS = totalS || tStats.totalS;
    shellS = shellS || tStats.shellS;
    restoreS = tStats.restoreS;
  }
  const overheadPct = totalS > 0 ? Math.round((shellS * 100) / totalS) : 0;
  return { totalS, shellS, overheadPct, restoreS, restoreMode };
}

function sumTimings(text) {
  let totalS = 0;
  let shellS = 0;
  let restoreS = 0;
  const testRe = /^(go|pw|pw-read|catchup-|confirm-go|confirm-pw)/;
  for (const line of text.split('\n')) {
    const col = line.split('\t');
    if (col.length < 4) continue;
    const stage = col[1];
    if (/^(go-build-|go-run-|pw-spec-)/.test(stage)) continue;
    const sec = Number(col[2]) || 0;
    totalS += sec;
    if (stage === 'restore') restoreS += sec;
    if (!testRe.test(stage)) shellS += sec;
  }
  return { totalS, shellS, restoreS };
}

function parseSessionDuration(reportDir) {
  let totalS = 0;
  let shellS = 0;
  let restoreS = 0;
  for (const ent of readdirSync(reportDir, { withFileTypes: true })) {
    if (!ent.isDirectory() || !/^\d+-/.test(ent.name)) continue;
    const raw = readText(path.join(reportDir, ent.name, 'timings.tsv'));
    if (!raw) continue;
    const st = sumTimings(raw);
    totalS += st.totalS;
    shellS += st.shellS;
    restoreS += st.restoreS;
  }
  const overheadPct = totalS > 0 ? Math.round((shellS * 100) / totalS) : 0;
  return { totalS, shellS, overheadPct, restoreS, restoreMode: 'none' };
}

function parseClassesAndFailFast(reportDir, targets) {
  let newCnt = 0;
  let flakyCnt = 0;
  let standCnt = 0;
  let confirmDone = false;
  let ffFile = false;
  for (const t of targets) {
    if (existsSync(path.join(reportDir, t, 'fail-fast-stop'))) ffFile = true;
    if (existsSync(path.join(reportDir, t, 'confirm.tsv'))) confirmDone = true;
    const cls = readText(path.join(reportDir, t, 'classes.tsv')) || '';
    for (const line of cls.split('\n')) {
      const c = line.split('\t')[0];
      if (c === 'new') newCnt++;
      else if (c === 'flaky') flakyCnt++;
      else if (c === 'stand') standCnt++;
    }
  }
  return { newCnt, flakyCnt, standCnt, confirmDone, ffFile };
}

function parseSelectionAndBlast(reportDir, targets) {
  let baseFailed = 0;
  let diffGo = 0;
  let diffSpecs = 0;
  for (const t of targets) {
    const dc = readText(path.join(reportDir, t, 'delta.counts'));
    if (dc) {
      const [f, g, s] = dc.trim().split('\t').map((x) => Number(x) || 0);
      baseFailed += f;
      diffGo += g;
      diffSpecs += s;
    }
  }
  const selTxt = readText(path.join(reportDir, 'select.txt')) || '';
  const culprits = extractSelectCulprits(selTxt, diffGo, diffSpecs);
  return { baseFailed, diffGo, diffSpecs, diffTests: diffGo + diffSpecs, culprits };
}

function extractSelectCulprits(selTxt, diffGo, diffSpecs) {
  if (!selTxt) return [];
  const out = [];
  if (/internal\/routertest\/[^\n]+обвязка/.test(selTxt)) {
    out.push('helper:internal/routertest');
  }
  const areas = new Set();
  for (const m of selTxt.matchAll(/:\s+область\s+([a-z0-9_-]+)/g)) {
    areas.add(m[1]);
  }
  if (diffGo >= 40) {
    for (const a of areas) out.push(`area:${a}(go=${diffGo})`);
  }
  if (/вид выбора:\s+зависимости/.test(selTxt) || (diffSpecs >= 30 && /package(?:-lock)?\.json/.test(selTxt))) {
    out.push(`deps:npm(specs=${diffSpecs})`);
  }
  return out.slice(0, 4);
}

function parseSlowAndChurn(reportDir, targets) {
  const slow = [];
  for (const t of targets) {
    const bm = readText(path.join(reportDir, t, 'branch.md')) || '';
    const idx = bm.indexOf('## 10 самых долгих тестов');
    if (idx < 0) continue;
    const block = bm.slice(idx).split(/\n## /)[0];
    for (const line of block.split('\n')) {
      const m = line.match(/^\|\s*([^|]+?)\s*\|\s*(xray|mihomo|-)\s*\|\s*(\d+)\s*\|\s*(\d+|-)\s*\|$/);
      if (!m) continue;
      slow.push({
        test: m[1].trim(),
        core: m[2].trim(),
        sec: Number(m[3]),
        restarts: m[4] === '-' ? 0 : Number(m[4])
      });
    }
  }
  const churn = slow.filter((x) => x.restarts >= 10).sort((a, b) => b.restarts - a.restarts);
  return { slow, churn };
}

function detectDurationRegressions(slow, historyRows) {
  if (!slow.length || !historyRows.length) return [];
  const medMap = durations(historyRows, { days: 30, noSkip: true });
  const regs = [];
  for (const s of slow) {
    const key = s.test.startsWith('go:') || s.test.startsWith('pw:') ? s.test : `go:${s.test}`;
    const ref = medMap.get(`${key}\t${s.core}`);
    if (!ref || ref.runs < 3 || ref.median <= 0) continue;
    const ratio = s.sec / ref.median;
    if (ratio >= 1.5 && s.sec - ref.median >= 25) {
      regs.push({
        test: s.test,
        core: s.core,
        sec: s.sec,
        p50: Math.round(ref.median),
        ratio: Number(ratio.toFixed(2))
      });
    }
  }
  return regs.sort((a, b) => b.sec - b.p50 - (a.sec - a.p50)).slice(0, 3);
}

function loadCoreAnchors() {
  const anchors = new Set();
  const quarantined = new Set();
  try {
    const cm = require('./core-marks.cjs');
    const facts = cm.testFacts(ROOT);
    for (const f of facts) {
      const prefix = f.kind === 'go' ? 'go:' : 'pw:';
      if (f.quarantine !== null && f.quarantine !== undefined && f.test) {
        quarantined.add(prefix + f.test);
      }
      if (f.oneCore && f.oneCore.covers) {
        anchors.add(prefix + f.oneCore.covers);
      }
    }
  } catch {
    // core-marks.cjs недоступен — возвращаем пустые множества
  }
  return { anchors, quarantined };
}

function lastNonSkipStatus(historyRows) {
  const map = new Map();
  for (const r of historyRows) {
    if (!/^(go|pw):/.test(r.check) || r.status === 'SKIP') continue;
    map.set(r.check, r.status);
  }
  return map;
}

function computePareto(historyRows, withAnchors, limit = 3) {
  if (!historyRows.length) return [];
  const freq = failFreq(historyRows, { days: 14 });
  const latest = lastNonSkipStatus(historyRows);
  const { anchors, quarantined } = withAnchors
    ? loadCoreAnchors()
    : { anchors: new Set(), quarantined: new Set() };
  const items = [];
  for (const [check, st] of freq) {
    if (!/^(go|pw):/.test(check) || /^go:.*\//.test(check)) continue;
    if (st.fails < 2 || st.runs < 2) continue;
    if (latest.get(check) === 'PASS') continue;
    if (quarantined.has(check)) continue;
    items.push({
      check,
      fails: st.fails,
      runs: st.runs,
      rate: Math.round((st.fails * 100) / st.runs),
      isAnchor: anchors.has(check)
    });
  }
  return items
    .sort((a, b) => b.fails - a.fails || b.rate - a.rate)
    .slice(0, limit);
}

const numAt = (c, i) => Number(c[i]) || 0;

function readKaizenRows() {
  const raw = readText(kaizenFile());
  if (!raw) return [];
  const rows = [];
  for (const line of raw.split('\n')) {
    if (!line.trim()) continue;
    const c = line.split('\t');
    if (c.length < 17) continue;
    rows.push({
      finished_utc: c[0],
      report: c[1],
      suite: c[2],
      release: c[3],
      verdict: c[4],
      total_s: numAt(c, 5),
      shell_s: numAt(c, 6),
      overhead_pct: numAt(c, 7),
      restore_s: numAt(c, 8),
      restore_mode: c[9],
      ff_stopped: c[10] === '1',
      base_failed: numAt(c, 11),
      diff_tests: numAt(c, 12),
      new_cnt: numAt(c, 13),
      flaky_cnt: numAt(c, 14),
      stand_cnt: numAt(c, 15),
      top_bottleneck: c[16]
    });
  }
  return rows;
}

function pickTopBottleneck(metrics) {
  if (metrics.blast.culprits.length > 0) return metrics.blast.culprits[0];
  if (metrics.regs.length > 0) return `regress:${metrics.regs[0].test}(+${metrics.regs[0].sec - metrics.regs[0].p50}s)`;
  if (metrics.churn.length > 0) return `churn:${metrics.churn[0].test}(${metrics.churn[0].restarts})`;
  if (metrics.timing.restoreMode === 'full-restart') return `restore:full-restart(${metrics.timing.restoreS}s)`;
  if (metrics.timing.overheadPct >= 25) return `overhead:${metrics.timing.overheadPct}%`;
  return 'none';
}

function estimateSavedSec(suite, totalS, kaizenRows) {
  const refSuites = suite === 'delta' ? ['delta', 'full'] : [suite, 'full'];
  const samples = kaizenRows
    .filter((r) => refSuites.includes(r.suite) && !r.ff_stopped && r.total_s > totalS && r.verdict !== 'interrupted')
    .map((r) => r.total_s);
  if (!samples.length) return 0;
  const med = median(samples);
  return Math.max(0, Math.round(med - totalS));
}

function analyzeReport(reportDir, opts = {}) {
  const reportName = path.basename(reportDir);
  const targets = findTargets(reportDir);
  const head = parseMetaAndHeader(reportDir);
  const timing = head.isSession
    ? parseSessionDuration(reportDir)
    : parseTimingsAndOverhead(reportDir, targets);
  const cls = parseClassesAndFailFast(reportDir, targets);
  const ffStopped = head.ffStopped || cls.ffFile;
  const verdict = ffStopped && head.verdict === 'red' ? 'fail-fast' : head.verdict;
  const blast = parseSelectionAndBlast(reportDir, targets);
  const { slow, churn } = parseSlowAndChurn(reportDir, targets);
  const historyRows = opts.historyRows || safeReadHistory();
  const regs = opts.fast ? [] : detectDurationRegressions(slow, historyRows);
  const pareto = opts.fast ? [] : computePareto(historyRows, !opts.fast);
  const kaizenRows = opts.kaizenRows || readKaizenRows();
  const savedS = ffStopped ? estimateSavedSec(head.suite, timing.totalS, kaizenRows) : 0;
  const metrics = {
    reportName,
    head: { ...head, ffStopped, verdict },
    timing,
    cls,
    blast,
    churn,
    regs,
    pareto,
    savedS
  };
  metrics.topBottleneck = pickTopBottleneck(metrics);
  return metrics;
}

function safeReadHistory() {
  try {
    return readHistory();
  } catch {
    return [];
  }
}

function formatTsvRow(m) {
  return [
    sanitizeCell(m.head.finishedUtc),
    sanitizeCell(m.reportName),
    sanitizeCell(m.head.suite),
    sanitizeCell(m.head.release),
    sanitizeCell(m.head.verdict),
    m.timing.totalS,
    m.timing.shellS,
    m.timing.overheadPct,
    m.timing.restoreS,
    sanitizeCell(m.timing.restoreMode),
    m.head.ffStopped ? 1 : 0,
    m.blast.baseFailed,
    m.blast.diffTests,
    m.cls.newCnt,
    m.cls.flakyCnt,
    m.cls.standCnt,
    sanitizeCell(m.topBottleneck)
  ].join('\t');
}

function formatReportBlock(m) {
  const lines = [SECTION_TITLE, ''];
  const ffPart = m.head.ffStopped
    ? `RT_FAIL_FAST=1 сработал (confirm: ${m.cls.confirmDone ? 'да' : 'нет'}${m.savedS > 0 ? `, сэкономлено ~${fmtDur(m.savedS)}` : ''})`
    : 'полный ход прогона';
  lines.push(`- Время и обратная связь: ${fmtDur(m.timing.totalS)} (${ffPart})`);
  lines.push(
    `- Обвязка и восстановление: оболочка ${fmtDur(m.timing.shellS)} (${m.timing.overheadPct}%), restore ${fmtDur(m.timing.restoreS)} (${m.timing.restoreMode})`
  );
  if (m.head.suite === 'delta' || m.head.suite === 'changed') {
    const cul = m.blast.culprits.length ? `; виновники: ${m.blast.culprits.join(', ')}` : '';
    lines.push(
      `- Радиус выбора: base-failed ${m.blast.baseFailed}, diff-go ${m.blast.diffGo}, diff-specs ${m.blast.diffSpecs}${cul}`
    );
  }
  if (m.churn.length > 0) {
    const topC = m.churn.slice(0, 3).map((x) => `${x.test} (${x.restarts}x, ${x.sec} с)`).join(', ');
    lines.push(`- Перезапуски ядра (кандидаты Family): ${topC}`);
  }
  if (m.regs.length > 0) {
    const topR = m.regs.map((x) => `${x.test}/${x.core}: ${x.sec} с против p50 ${x.p50} с (${x.ratio}x)`).join(', ');
    lines.push(`- Регрессии длительности vs p50: ${topR}`);
  }
  if (m.pareto.length > 0) {
    const topP = m.pareto
      .map((p) => `${p.check} (${p.fails}/${p.runs}, ${p.isAnchor ? 'ANCHOR: карантин запрещён — нужен фикс' : 'кандидат в карантин'})`)
      .join('; ');
    lines.push(`- Нестабильность за 14 дн (Pareto): ${topP}`);
  }
  lines.push(`- Главный сигнал: ${m.topBottleneck}`);
  lines.push('');
  return lines.join('\n');
}

function appendKaizenRow(m) {
  const file = kaizenFile();
  mkdirSync(path.dirname(file), { recursive: true });
  const existing = readKaizenRows();
  if (existing.some((r) => r.report === m.reportName)) return false;
  appendFileSync(file, formatTsvRow(m) + '\n');
  return true;
}

function upsertSummaryBlock(reportDir, block) {
  const sumFile = path.join(reportDir, 'summary.md');
  const prev = readText(sumFile);
  if (prev === null) return;
  const idx = prev.indexOf(SECTION_TITLE);
  let next;
  if (idx >= 0) {
    const rest = prev.slice(idx + SECTION_TITLE.length);
    const nextSec = rest.search(/\n## /);
    const tail = nextSec >= 0 ? rest.slice(nextSec + 1) : '';
    next = prev.slice(0, idx).trimEnd() + '\n\n' + block.trimEnd() + (tail ? '\n\n' + tail.trimStart() : '\n');
  } else {
    next = prev.trimEnd() + '\n\n' + block.trimEnd() + '\n';
  }
  writeFileSync(sumFile, next);
}

function cmdReport(args) {
  const write = args.includes('--write');
  const targetArg = args.find((a) => !a.startsWith('--'));
  if (!targetArg) {
    console.error('usage: hil-kaizen.mjs report <отчёт> [--write]');
    process.exit(2);
  }
  const dir = resolveReportDir(targetArg);
  if (!dir) {
    console.error(`hil-kaizen: отчёт не найден: ${targetArg}`);
    process.exit(1);
  }
  const m = analyzeReport(dir);
  const block = formatReportBlock(m);
  if (write) {
    appendKaizenRow(m);
    upsertSummaryBlock(dir, block);
  }
  process.stdout.write(block);
}

function cmdBackfill() {
  const hp = historyPaths();
  const names = listReports(hp.dir);
  const existing = new Set(readKaizenRows().map((r) => r.report));
  const historyRows = safeReadHistory();
  const kaizenRows = readKaizenRows();
  let added = 0;
  for (const name of names) {
    if (existing.has(name)) continue;
    const dir = path.join(hp.dir, name);
    if (!existsSync(path.join(dir, 'summary.md')) && !existsSync(path.join(dir, 'report.md'))) continue;
    const m = analyzeReport(dir, { fast: true, historyRows, kaizenRows });
    if (appendKaizenRow(m)) {
      added++;
      existing.add(name);
    }
  }
  console.log(`hil-kaizen backfill: добавлено отчётов ${added}, всего в журнале ${existing.size}`);
}

function formatStatusBrief(rows, historyRows) {
  if (!rows.length) {
    return 'HIL-Kaizen: журнал пуст (запустите `node scripts/router/hil-kaizen.mjs backfill`).\n';
  }
  const heavy = rows.filter((r) => r.suite === 'delta' || r.suite === 'full');
  const last = heavy[heavy.length - 1] || rows[rows.length - 1];
  const fastRestores = rows.filter((r) => r.restore_mode === 'fast').length;
  const allRestores = rows.filter((r) => r.restore_mode !== 'none').length;
  const fastPct = allRestores > 0 ? Math.round((fastRestores * 100) / allRestores) : 0;
  const pareto = computePareto(historyRows, false).slice(0, 2);
  const lines = [
    `HIL-Kaizen: прогонов ${rows.length} (delta/full: ${heavy.length}), fast-restore ${fastRestores}/${allRestores} (${fastPct}%)`,
    `Последний (${last.suite} ${last.release}): ${fmtDur(last.total_s)}, итог ${last.verdict}, оболочка ${last.overhead_pct}%, сигнал: ${last.top_bottleneck}`
  ];
  if (pareto.length > 0) {
    lines.push(`Топ нестабильных (14 дн): ${pareto.map((p) => `${p.check} (${p.fails}/${p.runs})`).join(', ')}`);
  }
  return lines.join('\n') + '\n';
}

function formatStatusFull(rows, historyRows) {
  if (!rows.length) return formatStatusBrief(rows, historyRows);
  const lines = ['# HIL-Kaizen: сводка Piggyback-телеметрии', ''];
  const recent = rows.slice(-10);
  lines.push(`- Всего записей в журнале: ${rows.length}`);
  const restores = rows.filter((r) => r.restore_mode !== 'none');
  const fastCnt = restores.filter((r) => r.restore_mode === 'fast').length;
  lines.push(
    `- Fast-restore: ${fastCnt}/${restores.length} (${restores.length ? Math.round((fastCnt * 100) / restores.length) : 0}%)`
  );
  const ffCnt = rows.filter((r) => r.ff_stopped).length;
  lines.push(`- Ранних остановок RT_FAIL_FAST=1: ${ffCnt}`);
  lines.push('', '## Последние 10 прогонов', '');
  lines.push('| Отчёт | Набор | Релиз | Итог | Время | Оболочка | Restore | Base/Diff | Сигнал |');
  lines.push('|---|---|---|---|---:|---:|---|---|---|');
  for (const r of recent) {
    lines.push(
      `| ${r.report} | ${r.suite} | ${r.release} | ${r.verdict} | ${fmtDur(r.total_s)} | ${r.overhead_pct}% | ${r.restore_s} с (${r.restore_mode}) | ${r.base_failed}/${r.diff_tests} | ${r.top_bottleneck} |`
    );
  }
  const pareto = computePareto(historyRows, true, 5);
  if (pareto.length > 0) {
    lines.push('', '## Нестабильность за 14 дней (Quarantine Pareto & Anchor Alert)', '');
    for (const p of pareto) {
      const tag = p.isAnchor ? 'ANCHOR (карантин запрещён — нужен корневой фикс)' : 'кандидат в карантин';
      lines.push(`- ${p.check}: ${p.fails}/${p.runs} (${p.rate}%) — ${tag}`);
    }
  }
  lines.push('');
  return lines.join('\n');
}

function cmdStatus(args) {
  const brief = args.includes('--brief');
  const rows = readKaizenRows();
  const historyRows = safeReadHistory();
  const out = brief ? formatStatusBrief(rows, historyRows) : formatStatusFull(rows, historyRows);
  process.stdout.write(out);
}

function main() {
  const [cmd, ...rest] = process.argv.slice(2);
  if (cmd === 'report') return cmdReport(rest);
  if (cmd === 'backfill') return cmdBackfill();
  if (cmd === 'status') return cmdStatus(rest);
  console.error('usage: hil-kaizen.mjs <report <отчёт> [--write] | backfill | status [--brief]>');
  process.exit(2);
}

main();
