#!/usr/bin/env node
"use strict";

/**
 * check-local.js — единый локальный гейт верификации для разработки без стенда.
 *
 * Запускает параллельно все статические контракты scripts/check-*.js, проверки утечек
 * и известных падений, форматирование/линтинг фронтенда и проверки Go (vet, -tags router,
 * golangci-lint). Сохраняет доказательство успешного прогона в build/.last-check-local.json
 * по отпечатку рабочего дерева (HEAD + изменённые/неотслеживаемые файлы), чтобы повторный
 * вызов без правок завершался мгновенно (cache hit).
 *
 * Флаги:
 *   --contracts-only  только быстрые статические контракты и стражи
 *   --build           дополнительно собрать frontend/dist, проверить бюджет бандла и ARM64-сборку Go
 *   --force           игнорировать кэш build/.last-check-local.json
 *   --strict          считать отсутствие golangci-lint ошибкой
 *   --json            вывести итоговый отчёт в JSON
 */

const fs = require("node:fs");
const path = require("node:path");
const os = require("node:os");
const crypto = require("node:crypto");
const { execFile, execFileSync } = require("node:child_process");

const repoRoot = path.resolve(__dirname, "..");
const cachePath = path.join(repoRoot, "build", ".last-check-local.json");

const STATIC_CHECKERS = [
  "check-api-routes.js",
  "check-no-simulations.js",
  "check-kernel-routes.js",
  "check-source-error-codes.js",
  "check-sources-api.js",
  "check-routing-api.js",
  "check-cores-api.js",
  "check-geodata-api.js",
  "check-config-ui.js",
  "check-fixtures-anonymized.js",
  "check-password-blacklist.js",
  "check-kernel-guard.js",
  "check-core-marks.js",
  "check-router-kinds.js",
  "check-router-areas.js",
  "check-router-tiers.js",
  "check-report-paths.js",
  "check-release-versions.js",
  "check-legacy-removed.js",
];

function parseArgs(argv) {
  const flags = {
    contractsOnly: false,
    build: false,
    force: false,
    strict: false,
    json: false,
  };
  for (const arg of argv) {
    if (arg === "--contracts-only") flags.contractsOnly = true;
    else if (arg === "--build") flags.build = true;
    else if (arg === "--force") flags.force = true;
    else if (arg === "--strict") flags.strict = true;
    else if (arg === "--json") flags.json = true;
    else if (arg === "-h" || arg === "--help") {
      process.stdout.write(
        "Usage: node scripts/check-local.js [--contracts-only] [--build] [--force] [--strict] [--json]\n",
      );
      process.exit(0);
    } else {
      process.stderr.write(`check-local: неизвестный флаг: ${arg}\n`);
      process.exit(2);
    }
  }
  return flags;
}

function modeName(flags) {
  const parts = [
    flags.contractsOnly ? "contracts-only" : flags.build ? "build" : "default",
  ];
  if (flags.strict) parts.push("strict");
  return parts.join("+");
}

function gitText(args) {
  return execFileSync("git", args, {
    cwd: repoRoot,
    encoding: "utf8",
    maxBuffer: 16 * 1024 * 1024,
  }).trim();
}

function hashPathInto(hash, abs) {
  try {
    hash.update(`link:${fs.readlinkSync(abs)}\n`);
    return;
  } catch (err) {
    if (err && err.code === "ENOENT") {
      hash.update("missing\n");
      return;
    }
  }
  let fd;
  try {
    fd = fs.openSync(abs, "r");
    const st = fs.fstatSync(fd);
    if (st.isFile()) {
      hash.update(`size:${st.size}:`);
      hash.update(fs.readFileSync(fd));
      hash.update("\n");
    }
  } catch {
    hash.update("missing\n");
  } finally {
    if (fd !== undefined) fs.closeSync(fd);
  }
}

function computeWorkspaceFingerprint(mode) {
  const hash = crypto.createHash("sha256");
  hash.update(`mode:${mode}\n`);
  try {
    hash.update(`head:${gitText(["rev-parse", "HEAD"])}\n`);
  } catch {
    hash.update("head:none\n");
  }
  let statusBuf;
  try {
    statusBuf = execFileSync("git", ["status", "--porcelain=v1", "-z", "-uall"], {
      cwd: repoRoot,
      maxBuffer: 16 * 1024 * 1024,
    });
  } catch {
    return null;
  }
  const entries = statusBuf.toString("utf8").split("\0").filter(Boolean);
  for (let i = 0; i < entries.length; i++) {
    const entry = entries[i];
    const xy = entry.slice(0, 2);
    const relPath = entry.slice(3);
    hash.update(`entry:${xy}:${relPath}\n`);
    if (xy[0] === "R" || xy[0] === "C") {
      // Второй путь при переименовании/копировании в -z формате
      i++;
      if (entries[i]) hash.update(`from:${entries[i]}\n`);
    }
    hashPathInto(hash, path.join(repoRoot, relPath));
  }
  return hash.digest("hex");
}

function readCache() {
  try {
    return JSON.parse(fs.readFileSync(cachePath, "utf8"));
  } catch {
    return null;
  }
}

function writeCache(record) {
  try {
    fs.mkdirSync(path.dirname(cachePath), { recursive: true });
    fs.writeFileSync(cachePath, JSON.stringify(record, null, 2) + "\n", "utf8");
  } catch {
    // не мешаем успешному прогону
  }
}

function runTask(task) {
  return new Promise((resolve) => {
    const started = Date.now();
    execFile(
      task.cmd,
      task.args,
      {
        cwd: task.cwd || repoRoot,
        env: task.env ? { ...process.env, ...task.env } : process.env,
        timeout: task.timeoutMs || 300000,
        maxBuffer: 16 * 1024 * 1024,
      },
      (error, stdout, stderr) => {
        const durationMs = Date.now() - started;
        if (error) {
          resolve({
            name: task.name,
            ok: false,
            advisoryFailed: Boolean(task.advisory),
            durationMs,
            code: typeof error.code === "number" ? error.code : 1,
            stdout: stdout || "",
            stderr: stderr || error.message || "",
          });
        } else {
          resolve({
            name: task.name,
            ok: true,
            advisoryFailed: false,
            durationMs,
            code: 0,
            stdout: stdout || "",
            stderr: stderr || "",
          });
        }
      },
    );
  });
}

async function runPool(tasks, concurrency) {
  const results = new Array(tasks.length);
  let cursor = 0;
  async function worker() {
    while (cursor < tasks.length) {
      const idx = cursor++;
      results[idx] = await runTask(tasks[idx]);
    }
  }
  const count = Math.min(concurrency, tasks.length);
  await Promise.all(Array.from({ length: count }, () => worker()));
  return results;
}

function findExecutable(candidates) {
  for (const cand of candidates) {
    if (!cand) continue;
    if (cand.includes(path.sep)) {
      try {
        fs.accessSync(cand, fs.constants.X_OK);
        return cand;
      } catch {
        continue;
      }
    }
    const dirs = (process.env.PATH || "").split(path.delimiter);
    for (const dir of dirs) {
      if (!dir) continue;
      const full = path.join(dir, cand);
      try {
        fs.accessSync(full, fs.constants.X_OK);
        return full;
      } catch {
        // continue
      }
    }
  }
  return null;
}

function detectCommitRange() {
  try {
    const head = gitText(["rev-parse", "HEAD"]);
    const base = gitText(["merge-base", "origin/main", "HEAD"]);
    if (base && head && base !== head) return { base, head };
  } catch {
    // origin/main может отсутствовать в локальном клоне
  }
  return null;
}

function ensureEmbedStub() {
  const indexHtml = path.join(repoRoot, "frontend", "dist", "index.html");
  fs.mkdirSync(path.dirname(indexHtml), { recursive: true });
  try {
    fs.writeFileSync(indexHtml, "<!doctype html>\n", {
      encoding: "utf8",
      flag: "wx",
    });
  } catch (err) {
    if (!err || err.code !== "EEXIST") throw err;
  }
}

function copyIfRegularFile(src, dst) {
  let fd;
  try {
    fd = fs.openSync(src, "r");
    if (!fs.fstatSync(fd).isFile()) return;
    fs.mkdirSync(path.dirname(dst), { recursive: true });
    fs.writeFileSync(dst, fs.readFileSync(fd));
  } catch {
    // удалённый или недоступный файл пропускается
  } finally {
    if (fd !== undefined) fs.closeSync(fd);
  }
}

function prepareTrackedFixturesDir() {
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "xcp-fixtures-"));
  for (const relDir of [
    "internal/nodes/testdata/inputs",
    "internal/nodes/testdata/links",
  ]) {
    fs.mkdirSync(path.join(tmpDir, relDir), { recursive: true });
  }
  const raw = execFileSync(
    "git",
    [
      "ls-files",
      "-z",
      "--cached",
      "--others",
      "--exclude-standard",
      "--",
      "internal/nodes/testdata/inputs",
      "internal/nodes/testdata/links",
    ],
    { cwd: repoRoot, maxBuffer: 16 * 1024 * 1024 },
  );
  for (const rel of raw.toString("utf8").split("\0").filter(Boolean)) {
    copyIfRegularFile(path.join(repoRoot, rel), path.join(tmpDir, rel));
  }
  return tmpDir;
}

function emitReport(flags, summary) {
  if (flags.json) {
    process.stdout.write(JSON.stringify(summary, null, 2) + "\n");
    return;
  }
  if (summary.cacheHit) {
    process.stdout.write(
      `check-local: cache hit (${summary.fingerprint.slice(0, 12)}, ${summary.checksCount} проверок, ${summary.timestamp})\n`,
    );
    return;
  }
  for (const r of summary.results) {
    const sec = (r.durationMs / 1000).toFixed(2);
    if (r.skipped) {
      process.stdout.write(`[SKIP] ${r.name}: ${r.reason}\n`);
    } else if (r.advisoryFailed) {
      const lines = `${r.stdout}\n${r.stderr}`
        .split(/\r?\n/)
        .map((s) => s.trim())
        .filter(Boolean);
      process.stdout.write(
        `[WARN] ${r.name} (${sec}s, строк: ${lines.length}; --strict сделает ошибкой)\n`,
      );
    } else if (!r.ok) {
      process.stderr.write(`[FAIL] ${r.name} (${sec}s, exit ${r.code})\n`);
      if (r.stdout.trim()) process.stderr.write(r.stdout.trim() + "\n");
      if (r.stderr.trim()) process.stderr.write(r.stderr.trim() + "\n");
    }
  }
  const totalSec = (summary.durationMs / 1000).toFixed(2);
  if (summary.status === "pass") {
    process.stdout.write(
      `check-local: OK (${summary.checksCount} проверок, ${totalSec}s, mode=${summary.mode})\n`,
    );
  } else {
    const failed = summary.results
      .filter((r) => !r.ok && !r.skipped && !r.advisoryFailed)
      .map((r) => r.name);
    process.stderr.write(
      `check-local: FAIL (${failed.length} из ${summary.checksCount}: ${failed.join(", ")}; ${totalSec}s)\n`,
    );
  }
}

async function runContractsPool(flags, concurrency) {
  const fixturesTmp = prepareTrackedFixturesDir();
  try {
    const tasks = [];
    for (const file of STATIC_CHECKERS) {
      const full = path.join(repoRoot, "scripts", file);
      if (!fs.existsSync(full)) continue;
      const args =
        file === "check-fixtures-anonymized.js"
          ? [full, "--root", fixturesTmp]
          : [full];
      tasks.push({ name: `scripts/${file}`, cmd: process.execPath, args });
    }

    const checkKnown = path.join(
      repoRoot,
      "scripts",
      "router",
      "check-known.sh",
    );
    if (fs.existsSync(checkKnown)) {
      tasks.push({
        name: "scripts/router/check-known.sh",
        cmd: "sh",
        args: [checkKnown],
        advisory: !flags.strict,
      });
    }

    const checkLeaks = path.join(
      repoRoot,
      "scripts",
      "router",
      "check-leaks.sh",
    );
    if (fs.existsSync(checkLeaks)) {
      tasks.push({
        name: "scripts/router/check-leaks.sh",
        cmd: "sh",
        args: [checkLeaks],
      });
    }

    const commitRange = detectCommitRange();
    if (commitRange) {
      tasks.push({
        name: "scripts/check-commits.js",
        cmd: process.execPath,
        args: [
          path.join(repoRoot, "scripts", "check-commits.js"),
          commitRange.base,
          commitRange.head,
        ],
      });
    }

    return await runPool(tasks, concurrency);
  } finally {
    fs.rmSync(fixturesTmp, { recursive: true, force: true });
  }
}

async function runQualityPool(flags, concurrency) {
  ensureEmbedStub();
  const extraResults = [];
  const tasks = [
    {
      name: "frontend:format:check",
      cmd: "npm",
      args: ["--prefix", "frontend", "run", "format:check"],
    },
    {
      name: "frontend:lint",
      cmd: "npm",
      args: ["--prefix", "frontend", "run", "lint"],
    },
    { name: "go:vet", cmd: "go", args: ["vet", "./..."] },
    {
      name: "go:vet:router",
      cmd: "go",
      args: ["vet", "-tags", "router", "./..."],
    },
  ];

  const golangciBin = findExecutable([
    "golangci-lint",
    path.join(repoRoot, "bin", "golangci-lint"),
    path.join(os.homedir(), "go", "bin", "golangci-lint"),
  ]);
  if (golangciBin) {
    tasks.push({
      name: "go:golangci-lint",
      cmd: golangciBin,
      args: ["run", "--timeout=5m", "./..."],
    });
  } else {
    extraResults.push(
      flags.strict
        ? {
            name: "go:golangci-lint",
            ok: false,
            durationMs: 0,
            code: 1,
            stdout: "",
            stderr: "golangci-lint не найден (--strict)",
          }
        : {
            name: "go:golangci-lint",
            ok: true,
            skipped: true,
            reason: "golangci-lint не установлен",
            durationMs: 0,
            code: 0,
            stdout: "",
            stderr: "",
          },
    );
  }

  const executed = await runPool(tasks, Math.min(4, concurrency));
  return [...extraResults, ...executed];
}

async function runBuildPool() {
  const results = [];
  const feBuild = await runTask({
    name: "frontend:build",
    cmd: "npm",
    args: ["--prefix", "frontend", "run", "build"],
  });
  results.push(feBuild);
  if (!feBuild.ok) return results;

  results.push(
    await runTask({
      name: "frontend:check:bundle-size",
      cmd: "npm",
      args: ["--prefix", "frontend", "run", "check:bundle-size"],
    }),
  );

  const tmpBin = path.join(repoRoot, "build", "xcp_check_arm64");
  fs.mkdirSync(path.dirname(tmpBin), { recursive: true });
  try {
    results.push(
      await runTask({
        name: "go:build:arm64",
        cmd: "go",
        args: [
          "build",
          "-buildvcs=false",
          "-ldflags",
          "-s -w -X main.Version=local-check",
          "-o",
          tmpBin,
          "./cmd/xcp",
        ],
        env: { CGO_ENABLED: "0", GOOS: "linux", GOARCH: "arm64" },
      }),
    );
  } finally {
    fs.rmSync(tmpBin, { force: true });
  }
  return results;
}

function tryCacheHit(flags, fingerprint, mode, started) {
  if (flags.force || !fingerprint) return false;
  const cached = readCache();
  if (
    !cached ||
    cached.status !== "pass" ||
    cached.fingerprint !== fingerprint ||
    cached.mode !== mode
  ) {
    return false;
  }
  emitReport(flags, {
    status: "pass",
    cacheHit: true,
    fingerprint,
    mode,
    timestamp: cached.timestamp,
    checksCount: cached.checksCount,
    durationMs: Date.now() - started,
    results: [],
  });
  return true;
}

async function main() {
  const flags = parseArgs(process.argv.slice(2));
  const mode = modeName(flags);
  const started = Date.now();
  const fingerprint = computeWorkspaceFingerprint(mode);

  if (tryCacheHit(flags, fingerprint, mode, started)) return;

  const poolConcurrency = Math.min(8, Math.max(2, os.cpus().length));
  const allResults = await runContractsPool(flags, poolConcurrency);
  if (!flags.contractsOnly) {
    allResults.push(...(await runQualityPool(flags, poolConcurrency)));
  }
  if (flags.build) {
    allResults.push(...(await runBuildPool()));
  }

  const failed = allResults.some(
    (r) => !r.ok && !r.skipped && !r.advisoryFailed,
  );
  const executedCount = allResults.filter((r) => !r.skipped).length;
  const durationMs = Date.now() - started;
  const timestamp = new Date().toISOString();
  const status = failed ? "fail" : "pass";

  if (!failed && fingerprint) {
    writeCache({
      status: "pass",
      fingerprint,
      mode,
      timestamp,
      durationMs,
      checksCount: executedCount,
    });
  }

  emitReport(flags, {
    status,
    cacheHit: false,
    fingerprint: fingerprint || "",
    mode,
    timestamp,
    durationMs,
    checksCount: executedCount,
    results: allResults,
  });

  if (failed) process.exit(1);
}

main().catch((err) => {
  process.stderr.write(
    `check-local: внутренняя ошибка: ${err && err.stack ? err.stack : err}\n`,
  );
  process.exit(1);
});
