#!/usr/bin/env node
/*
 * scripts/router/coverage-map.mjs — разбор Go covdata и сверка с router-area (RTR-10, D-24..D-28).
 *
 * Использование:
 *   node scripts/router/coverage-map.mjs <отчёт> <цель> [--write]
 *
 * Читает <отчёт>/<цель>/coverage/{meta,units,stats.txt}, прогоняет `go tool covdata textfmt`,
 * срезает префикс модуля из go.mod до Go-файлов продукта (internal/**, cmd/**, embed.go),
 * вычитает контрольный замер baseline.<core> и shared-области из areas.json, отделяет
 * in-process Go-тесты без обращений к xcp и печатает секцию `## Карта покрытия`.
 */
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const require = createRequire(import.meta.url);
const coreMarks = require('./core-marks.cjs');

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const ROOT = path.resolve(__dirname, '..', '..');

const MEM_LIMIT_KB = 96 * 1024;
const TMP_MIN_AVAIL_KB = 2048;
const MAX_TABLE_FILES = 10;
const D25_EXHAUSTED_MSG =
  'сборка с -cover нарушила исходы или исчерпала память/место — зафиксировать замер и передать решение владельцу';

function usage() {
  console.error('Usage: node scripts/router/coverage-map.mjs <отчёт> <цель> [--write]');
  process.exit(2);
}

function parseArgs(argv) {
  let write = false;
  const pos = [];
  for (const arg of argv) {
    if (arg === '--write') {
      write = true;
    } else if (arg.startsWith('-')) {
      return null;
    } else {
      pos.push(arg);
    }
  }
  if (pos.length !== 2 || !pos[0] || !pos[1]) return null;
  return { report: pos[0], target: pos[1], write };
}

function readModulePrefix(root) {
  const text = fs.readFileSync(path.join(root, 'go.mod'), 'utf8');
  for (const line of text.split('\n')) {
    const m = /^module\s+(\S+)/.exec(line.trim());
    if (m) return `${m[1]}/`;
  }
  throw new Error('go.mod: директива module не найдена');
}

function isProductGoFile(relPath) {
  if (!relPath.endsWith('.go') || relPath.endsWith('_test.go')) return false;
  return relPath.startsWith('internal/') || relPath.startsWith('cmd/') || relPath === 'embed.go';
}

function isProductGoGlob(glob) {
  if (glob.includes('testdata')) return false;
  return glob === 'embed.go' || glob.endsWith('.go') || glob.startsWith('internal/') || glob.startsWith('cmd/');
}

function readStats(statsPath) {
  if (!fs.existsSync(statsPath)) return null;
  const text = fs.readFileSync(statsPath, 'utf8');
  const out = {};
  for (const line of text.split('\n')) {
    const m = /^(vmhwm_kb|covdir_kb|tmp_avail_kb)=(-?\d+)$/.exec(line.trim());
    if (m) out[m[1]] = Number(m[2]);
  }
  if (out.vmhwm_kb === undefined || out.covdir_kb === undefined || out.tmp_avail_kb === undefined) {
    return null;
  }
  return out;
}

function formatStatsLine(stats) {
  if (!stats) return '- Ресурсы -cover: не измерено';
  const vmMib = (stats.vmhwm_kb / 1024).toFixed(1);
  const availStr = stats.tmp_avail_kb < 0 ? 'н/д' : `${(stats.tmp_avail_kb / 1024).toFixed(1)} МиБ`;
  return (
    `- Ресурсы -cover: VmHWM ${vmMib} МиБ (лимит 96 МиБ), ` +
    `каталог /opt/tmp/xcp-cov ${stats.covdir_kb} КиБ, свободно в /opt/tmp ${availStr}`
  );
}

function isResourceExhausted(stats) {
  if (!stats) return false;
  return stats.vmhwm_kb > MEM_LIMIT_KB || (stats.tmp_avail_kb >= 0 && stats.tmp_avail_kb < TMP_MIN_AVAIL_KB);
}

function dirEntries(dir) {
  if (!fs.existsSync(dir)) return [];
  return fs.readdirSync(dir, { withFileTypes: true });
}

function hasFilePrefix(dir, prefix) {
  return dirEntries(dir).some((e) => e.isFile() && e.name.startsWith(prefix));
}

function parseTextfmtLine(line, modulePrefix) {
  if (!line || line.startsWith('mode:')) return null;
  const parts = line.trim().split(/\s+/);
  if (parts.length < 3 || Number(parts[2]) <= 0) return null;
  const colon = parts[0].lastIndexOf(':');
  if (colon <= 0) return null;
  const filePath = parts[0].slice(0, colon);
  if (!filePath.startsWith(modulePrefix)) return null;
  const relPath = filePath.slice(modulePrefix.length);
  if (!isProductGoFile(relPath)) return null;
  const range = parts[0].slice(colon + 1);
  return { blockKey: `${relPath}:${range}`, relPath };
}

function readUnitBlocks(metaDir, unitDir, modulePrefix, seq) {
  if (!hasFilePrefix(unitDir, 'covcounters.')) return new Map();
  const tmpFile = path.join(os.tmpdir(), `xcp-cov-${process.pid}-${seq}.out`);
  try {
    execFileSync('go', ['tool', 'covdata', 'textfmt', `-i=${metaDir},${unitDir}`, `-o=${tmpFile}`], {
      cwd: ROOT,
      encoding: 'utf8',
      stdio: ['ignore', 'ignore', 'pipe']
    });
    const content = fs.readFileSync(tmpFile, 'utf8');
    const blocks = new Map();
    for (const line of content.split('\n')) {
      const parsed = parseTextfmtLine(line, modulePrefix);
      if (parsed) blocks.set(parsed.blockKey, parsed.relPath);
    }
    return blocks;
  } catch (err) {
    const msg = String(err.stderr || err.message || err).split('\n', 1)[0];
    throw new Error(`covdata textfmt: ${msg}`, { cause: err });
  } finally {
    fs.rmSync(tmpFile, { force: true });
  }
}

function classifyUnitName(name) {
  if (name.startsWith('baseline.')) {
    const core = name.slice('baseline.'.length);
    return core ? { kind: 'baseline', core } : null;
  }
  const first = name.indexOf('.');
  if (first <= 0) return null;
  const second = name.indexOf('.', first + 1);
  if (second <= first + 1 || second === name.length - 1) return null;
  const kind = name.slice(0, first);
  const core = name.slice(first + 1, second);
  const rest = name.slice(second + 1);
  if (kind === 'go') return { kind: 'go', core, checkKey: `go:${rest}` };
  if (kind === 'pw') return { kind: 'pw', core, checkKey: `tests/router/${rest}` };
  return null;
}

function readBaselines(metaDir, unitsDir, unitDirs, modulePrefix, state) {
  const byCore = new Map();
  const all = new Set();
  for (const u of unitDirs) {
    if (u.meta.kind !== 'baseline') continue;
    const blocks = readUnitBlocks(metaDir, path.join(unitsDir, u.name), modulePrefix, ++state.seq);
    const set = byCore.get(u.meta.core) || new Set();
    for (const key of blocks.keys()) {
      set.add(key);
      all.add(key);
    }
    byCore.set(u.meta.core, set);
  }
  return { byCore, all };
}

function mergeCheckUnit(checks, unitMeta, blocks, baselineSet) {
  const entry = checks.get(unitMeta.checkKey) || {
    kind: unitMeta.kind,
    cores: new Set(),
    blocks: new Set(),
    files: new Set()
  };
  entry.cores.add(unitMeta.core);
  for (const [blockKey, relPath] of blocks) {
    if (baselineSet.has(blockKey)) continue;
    entry.blocks.add(blockKey);
    entry.files.add(relPath);
  }
  checks.set(unitMeta.checkKey, entry);
}

function collectCoverageUnits(metaDir, unitsDir, modulePrefix) {
  const unitDirs = dirEntries(unitsDir)
    .filter((e) => e.isDirectory())
    .map((e) => ({ name: e.name, meta: classifyUnitName(e.name) }))
    .filter((u) => u.meta !== null)
    .sort((a, b) => a.name.localeCompare(b.name));
  const state = { seq: 0 };
  const baselines = readBaselines(metaDir, unitsDir, unitDirs, modulePrefix, state);
  const checks = new Map();
  for (const u of unitDirs) {
    if (u.meta.kind === 'baseline') continue;
    const blocks = readUnitBlocks(metaDir, path.join(unitsDir, u.name), modulePrefix, ++state.seq);
    const base = baselines.byCore.get(u.meta.core) || baselines.all;
    mergeCheckUnit(checks, u.meta, blocks, base);
  }
  return {
    baselineCores: [...baselines.byCore.keys()].sort(),
    checks,
    unitCount: unitDirs.length
  };
}

function buildAreaContext(root) {
  const { areas } = coreMarks.loadAreas(root);
  const facts = coreMarks.testFacts(root);
  const declaredAreas = new Map();
  for (const f of facts) {
    const key = f.kind === 'go' ? `go:${f.test}` : f.spec;
    if (key && !declaredAreas.has(key)) declaredAreas.set(key, f.area || null);
  }
  const sharedAreas = new Set();
  const goAreas = new Set();
  const nonSharedEntries = [];
  for (const [name, area] of Object.entries(areas)) {
    if (area.shared) {
      sharedAreas.add(name);
    } else {
      nonSharedEntries.push([name, area]);
      if (area.paths.some(isProductGoGlob)) goAreas.add(name);
    }
  }
  return { declaredAreas, sharedAreas, goAreas, nonSharedEntries };
}

function fileAreas(relPath, nonSharedEntries, cache) {
  if (cache.has(relPath)) return cache.get(relPath);
  const matched = [];
  for (const [name, area] of nonSharedEntries) {
    if (area.paths.some((g) => coreMarks.matchGlob(g, relPath))) matched.push(name);
  }
  cache.set(relPath, matched);
  return matched;
}

function collectExecutedAreas(files, nonSharedEntries, cache) {
  const byArea = new Map();
  for (const relPath of files) {
    for (const area of fileAreas(relPath, nonSharedEntries, cache)) {
      const list = byArea.get(area) || [];
      list.push(relPath);
      byArea.set(area, list);
    }
  }
  return { executedAreas: [...byArea.keys()].sort(), byArea };
}

function classifySingleCheck(checkKey, entry, ctx, cache, acc) {
  const declared = ctx.declaredAreas.get(checkKey) || null;
  const files = [...entry.files].sort();
  const { executedAreas, byArea } = collectExecutedAreas(files, ctx.nonSharedEntries, cache);
  acc.checkMap[checkKey] = {
    kind: entry.kind,
    declaredArea: declared,
    cores: [...entry.cores].sort(),
    blocks: entry.blocks.size,
    files,
    executedAreas
  };
  if (entry.kind === 'go' && entry.blocks.size === 0) {
    acc.inProcessGo.push(checkKey);
    return;
  }
  const missingAreas = executedAreas.filter((a) => a !== declared);
  if (missingAreas.length > 0) {
    const missedFiles = [...new Set(missingAreas.flatMap((a) => byArea.get(a) || []))].sort();
    acc.misses.push({ check: checkKey, kind: entry.kind, declared, missingAreas, executedAreas, files: missedFiles });
  }
  if (declared && !ctx.sharedAreas.has(declared) && ctx.goAreas.has(declared) && !executedAreas.includes(declared)) {
    acc.extraMarks.push({ check: checkKey, kind: entry.kind, declared, executedAreas });
  }
}

function evaluateChecks(checks, ctx) {
  const cache = new Map();
  const acc = { inProcessGo: [], misses: [], extraMarks: [], checkMap: {} };
  const keys = [...checks.keys()].sort();
  let goTotal = 0;
  let pwTotal = 0;
  for (const key of keys) {
    const entry = checks.get(key);
    if (entry.kind === 'go') goTotal++;
    else pwTotal++;
    classifySingleCheck(key, entry, ctx, cache, acc);
  }
  return {
    summary: {
      goTotal,
      goActive: goTotal - acc.inProcessGo.length,
      goInProcess: acc.inProcessGo.length,
      pwTotal,
      misses: acc.misses.length,
      extraMarks: acc.extraMarks.length
    },
    ...acc
  };
}

function escapeCell(text) {
  return String(text).replace(/\\/g, '\\\\').replace(/\|/g, '\\|').replace(/\r?\n/g, ' ');
}

function renderErrorMarkdown(reason, stats) {
  const exhausted = isResourceExhausted(stats);
  const errorLine = exhausted
    ? D25_EXHAUSTED_MSG
    : `данные покрытия не собраны: ${reason} — проверить cov-pull и повторить`;
  return ['## Карта покрытия', '', formatStatsLine(stats), `- Ошибка: ${errorLine}`, ''].join('\n');
}

function formatTableFiles(files) {
  const shown = files
    .slice(0, MAX_TABLE_FILES)
    .map((f) => `\`${escapeCell(f)}\``)
    .join(', ');
  const rest = files.length - MAX_TABLE_FILES;
  return rest > 0 ? `${shown} и ещё ${rest} (полный список в coverage-map.json)` : shown;
}

function renderMissesTable(misses) {
  const lines = [
    '### Пропуски router-area',
    '',
    '| Тест / спек | Разметка | Исполненные области | Файлы |',
    '|---|---|---|---|'
  ];
  for (const m of misses) {
    const decl = m.declared ? `\`${escapeCell(m.declared)}\`` : '—';
    const areas = m.missingAreas.map((a) => `\`${escapeCell(a)}\``).join(', ');
    const files = formatTableFiles(m.files);
    lines.push(`| \`${escapeCell(m.check)}\` | ${decl} | ${areas} | ${files} |`);
  }
  lines.push('');
  return lines;
}

function renderExtraMarksTable(extraMarks) {
  const lines = [
    '### Лишние метки router-area (список, по одному прогону не снимаются)',
    '',
    '| Тест / спек | Разметка | Исполненные не-shared области |',
    '|---|---|---|'
  ];
  for (const e of extraMarks) {
    const exec = e.executedAreas.length ? e.executedAreas.map((a) => `\`${escapeCell(a)}\``).join(', ') : '—';
    lines.push(`| \`${escapeCell(e.check)}\` | \`${escapeCell(e.declared)}\` | ${exec} |`);
  }
  lines.push('');
  return lines;
}

function renderMarkdown(payload) {
  if (payload.error) return renderErrorMarkdown(payload.error, payload.stats);
  const s = payload.summary;
  const sharedList = payload.sharedAreas.join(', ');
  const lines = [
    '## Карта покрытия',
    '',
    `- Проверено: Go-тестов — ${s.goTotal} (обращались к xcp: ${s.goActive}, in-process без xcp: ${s.goInProcess}), ` +
      `Playwright-спеков — ${s.pwTotal}; базовый шум вычтен (baseline + shared-области: ${sharedList}).`,
    formatStatsLine(payload.stats)
  ];
  if (payload.resourceExhausted) {
    lines.push(`- Ошибка: ${D25_EXHAUSTED_MSG}`);
  }
  lines.push('');
  if (payload.misses.length === 0 && payload.extraMarks.length === 0) {
    lines.push(
      '### Расхождений router-area не найдено',
      '',
      `Проверено Go-тестов: ${s.goActive} (ещё ${s.goInProcess} in-process без обращений к xcp) и ` +
        `Playwright-спеков: ${s.pwTotal}; базовый шум вычтен (контрольный замер простоя baseline и shared-области: ${sharedList}).`,
      ''
    );
    return lines.join('\n');
  }
  if (payload.misses.length > 0) lines.push(...renderMissesTable(payload.misses));
  if (payload.extraMarks.length > 0) lines.push(...renderExtraMarksTable(payload.extraMarks));
  return lines.join('\n');
}

function makeErrorResult(target, stats, ctx, reason) {
  const payload = {
    version: 1,
    target,
    error: reason,
    resourceExhausted: isResourceExhausted(stats),
    stats,
    sharedAreas: [...ctx.sharedAreas].sort(),
    goAreas: [...ctx.goAreas].sort(),
    baselineCores: [],
    summary: { goTotal: 0, goActive: 0, goInProcess: 0, pwTotal: 0, misses: 0, extraMarks: 0 },
    inProcessGo: [],
    misses: [],
    extraMarks: [],
    checks: {}
  };
  return { payload, markdown: renderMarkdown(payload) };
}

function buildCoverageReport(reportDir, target, root) {
  const targetDir = path.join(reportDir, target);
  const covDir = path.join(targetDir, 'coverage');
  const metaDir = path.join(covDir, 'meta');
  const unitsDir = path.join(covDir, 'units');
  const stats = readStats(path.join(covDir, 'stats.txt'));
  const ctx = buildAreaContext(root);

  if (!hasFilePrefix(metaDir, 'covmeta.')) {
    return makeErrorResult(target, stats, ctx, 'каталог coverage/meta отсутствует или не содержит covmeta');
  }
  const hasUnits = dirEntries(unitsDir).some((e) => e.isDirectory() && classifyUnitName(e.name) !== null);
  if (!hasUnits) {
    return makeErrorResult(target, stats, ctx, 'каталог coverage/units пуст');
  }

  const modulePrefix = readModulePrefix(root);
  let collected;
  try {
    collected = collectCoverageUnits(metaDir, unitsDir, modulePrefix);
  } catch (err) {
    return makeErrorResult(target, stats, ctx, String(err.message || err));
  }
  const evaluated = evaluateChecks(collected.checks, ctx);
  const payload = {
    version: 1,
    target,
    error: null,
    resourceExhausted: isResourceExhausted(stats),
    stats,
    sharedAreas: [...ctx.sharedAreas].sort(),
    goAreas: [...ctx.goAreas].sort(),
    baselineCores: collected.baselineCores,
    summary: evaluated.summary,
    inProcessGo: evaluated.inProcessGo,
    misses: evaluated.misses,
    extraMarks: evaluated.extraMarks,
    checks: evaluated.checkMap
  };
  return { payload, markdown: renderMarkdown(payload) };
}

function main() {
  const args = parseArgs(process.argv.slice(2));
  if (!args) usage();
  const { payload, markdown } = buildCoverageReport(args.report, args.target, ROOT);
  if (args.write) {
    const outPath = path.join(args.report, args.target, 'coverage-map.json');
    fs.mkdirSync(path.dirname(outPath), { recursive: true });
    fs.writeFileSync(outPath, `${JSON.stringify(payload, null, 2)}\n`, 'utf8');
  }
  process.stdout.write(markdown);
}

main();
