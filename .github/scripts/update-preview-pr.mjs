#!/usr/bin/env node
/**
 * Оркестратор пересъёмки скриншотов/превью и открытия PR `docs(readme)` в main.
 *
 * По умолчанию работает в изолированном временном git worktree от origin/main,
 * не трогая текущую рабочую копию и не создавая локальных веток.
 *
 * Использование:
 *   node .github/scripts/update-preview-pr.mjs --check
 *   node .github/scripts/update-preview-pr.mjs [--release vX.Y.Z] [--target arm64]
 *   node .github/scripts/update-preview-pr.mjs --local [--target arm64]
 */
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { resolveMainRoot } from "./render-social-preview.mjs";

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const ROOT = path.resolve(__dirname, "../..");
const MAIN_ROOT = resolveMainRoot(ROOT);
const CAPTURE_SCRIPT = path.join(__dirname, "capture-preview.mjs");

const TAG_RE = /^v\d+\.\d+\.\d+(?:-[A-Za-z0-9.]+)?$/;
const STABLE_TAG_RE = /^v\d+\.\d+\.\d+$/;
const TARGET_RE = /^[a-z0-9]+$/;

const BOOL_FLAGS = {
  "--local": "local",
  "--dry-run": "dryRun",
  "--check": "check",
  "-h": "help",
  "--help": "help",
};

const VALUE_FLAGS = {
  "--release": "release",
  "--target": "target",
};

function parseArgs(argv) {
  const opts = {
    release: "",
    target: "",
    local: false,
    dryRun: false,
    check: false,
    help: false,
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (BOOL_FLAGS[arg]) {
      opts[BOOL_FLAGS[arg]] = true;
      continue;
    }
    if (VALUE_FLAGS[arg] && i + 1 < argv.length) {
      opts[VALUE_FLAGS[arg]] = argv[++i].trim();
      continue;
    }
    throw new Error(`Неизвестный аргумент: ${arg}`);
  }
  validateOpts(opts);
  return opts;
}

function validateOpts(opts) {
  if (opts.release && !TAG_RE.test(opts.release)) {
    throw new Error(`Некорректный тег релиза (--release): ${opts.release}`);
  }
  if (opts.target && !TARGET_RE.test(opts.target)) {
    throw new Error(
      "Идентификатор цели (--target) должен содержать только [a-z0-9]",
    );
  }
}

function hasBinary(cmd, args) {
  try {
    execFileSync(cmd, args, { stdio: "ignore" });
    return true;
  } catch {
    return false;
  }
}

function runCheck() {
  const gitOk = hasBinary("git", ["--version"]);
  const ghOk = hasBinary("gh", ["--version"]);
  console.log(`git: ${gitOk ? "ok" : "missing"}`);
  console.log(`gh: ${ghOk ? "ok" : "missing"}`);
  execFileSync("node", [CAPTURE_SCRIPT, "--check"], {
    cwd: ROOT,
    stdio: "inherit",
  });
  if (!gitOk || !ghOk) {
    throw new Error("Для создания PR требуются git и gh в PATH");
  }
  console.log("update-preview-pr: ready");
}

function buildCaptureArgs(assetsDir, target) {
  const args = [CAPTURE_SCRIPT, "--assets-dir", assetsDir];
  if (process.env.RT_LOCK_HELD === "1") args.push("--under-lock");
  if (target) args.push("--target", target);
  return args;
}

function writePreviewReleaseMarker(assetsDir, releaseTag) {
  if (!releaseTag || !STABLE_TAG_RE.test(releaseTag)) return;
  fs.mkdirSync(assetsDir, { recursive: true });
  fs.writeFileSync(
    path.join(assetsDir, ".preview-release"),
    `${releaseTag}\n`,
    "utf8",
  );
}

function runLocalMode(opts) {
  const assetsDir = path.join(ROOT, ".github/assets");
  execFileSync("node", buildCaptureArgs(assetsDir, opts.target), {
    cwd: ROOT,
    stdio: "inherit",
  });
  writePreviewReleaseMarker(assetsDir, opts.release);
  console.log("preview-pr: local");
}

function buildMetadata(releaseTag) {
  const branch = releaseTag
    ? `docs/preview-${releaseTag}`
    : "docs/update-preview";
  const title = releaseTag
    ? `docs(readme): обновить скриншоты и превью для ${releaseTag}`
    : "docs(readme): обновить скриншоты и превью панели";
  const commitBody = [
    "- переснять обезличенные @2x скриншоты разделов панели в темах Авто с активным ядром Mihomo",
    "- пересобрать студийные витрины, 60 FPS lossless preview.webp и обложку social-preview.png",
  ].join("\n");
  const prBody = [
    "## Что обновлено",
    releaseTag
      ? `- Обезличенные \`@2x\` скриншоты разделов панели со стенда для релиза \`${releaseTag}\` (темы режима «Авто» и активное ядро Mihomo).`
      : "- Обезличенные `@2x` скриншоты разделов панели со стенда (темы режима «Авто» и активное ядро Mihomo).",
    "- Студийные витрины (`.github/assets/screenshots/showcase-split.webp`, `showcase-bento.webp`), `60 FPS` lossless анимация `.github/assets/preview.webp` и обложка `.github/assets/social-preview.png`.",
    "",
    "## Примечания",
    "- Тип `docs(readme)` не запускает выпуск нового пре-релиза и не сбивает покрытие `main`.",
    "- Если на Дашборде заметно изменился интерфейс, обновлённый `.github/assets/social-preview.png` можно перезагрузить в `Settings → General → Social preview`.",
  ].join("\n");
  return { branch, title, commitBody, prBody };
}

function cleanupWorktree(wtPath, tmpBase) {
  try {
    execFileSync(
      "git",
      ["-C", MAIN_ROOT, "worktree", "remove", "--force", wtPath],
      { stdio: "ignore" },
    );
  } catch {
    // Worktree уже мог быть удалён или не создан.
  }
  fs.rmSync(tmpBase, { recursive: true, force: true });
}

function commitAssetsInWorktree(wtPath, meta) {
  const status = execFileSync(
    "git",
    ["-C", wtPath, "status", "--porcelain", "--", ".github/assets"],
    { encoding: "utf8" },
  ).trim();
  if (!status) return false;

  execFileSync("git", ["-C", wtPath, "add", ".github/assets"], {
    stdio: "inherit",
  });
  execFileSync("sh", [path.join(wtPath, "scripts/router/check-leaks.sh")], {
    cwd: wtPath,
    stdio: "inherit",
  });
  execFileSync(
    "node",
    [path.join(wtPath, "scripts/check-release-versions.js")],
    {
      cwd: wtPath,
      stdio: "inherit",
    },
  );
  execFileSync(
    "git",
    ["-C", wtPath, "commit", "-m", meta.title, "-m", meta.commitBody],
    { stdio: "inherit" },
  );
  execFileSync(
    "node",
    [path.join(wtPath, "scripts/check-commits.js"), "origin/main", "HEAD"],
    { cwd: wtPath, stdio: "inherit" },
  );
  return true;
}

function openOrUpdatePr(wtPath, meta) {
  execFileSync(
    "git",
    ["-C", wtPath, "push", "--force", "origin", `HEAD:refs/heads/${meta.branch}`],
    { stdio: "inherit" },
  );
  const rawList = execFileSync(
    "gh",
    [
      "pr",
      "list",
      "--head",
      meta.branch,
      "--base",
      "main",
      "--state",
      "open",
      "--json",
      "number,url",
    ],
    { cwd: wtPath, encoding: "utf8" },
  );
  const openPrs = JSON.parse(rawList);
  if (Array.isArray(openPrs) && openPrs.length > 0) {
    const existing = openPrs[0];
    execFileSync(
      "gh",
      [
        "pr",
        "edit",
        String(existing.number),
        "--title",
        meta.title,
        "--body",
        meta.prBody,
      ],
      { cwd: wtPath, stdio: "inherit" },
    );
    return existing.url;
  }
  return execFileSync(
    "gh",
    [
      "pr",
      "create",
      "--base",
      "main",
      "--head",
      meta.branch,
      "--title",
      meta.title,
      "--body",
      meta.prBody,
    ],
    { cwd: wtPath, encoding: "utf8" },
  ).trim();
}

function runPrMode(opts) {
  if (!hasBinary("gh", ["--version"])) {
    throw new Error("Не найден gh в PATH для создания PR");
  }
  execFileSync("git", ["-C", MAIN_ROOT, "fetch", "origin", "main", "--tags", "--quiet"], {
    stdio: "inherit",
  });
  const meta = buildMetadata(opts.release);
  const tmpBase = fs.mkdtempSync(path.join(os.tmpdir(), "xcp-preview-wt-"));
  const wtPath = path.join(tmpBase, "wt");

  try {
    execFileSync(
      "git",
      ["-C", MAIN_ROOT, "worktree", "add", "--detach", wtPath, "origin/main"],
      { stdio: "inherit" },
    );
    const wtAssetsDir = path.join(wtPath, ".github/assets");
    const captureArgs = buildCaptureArgs(wtAssetsDir, opts.target);
    execFileSync("node", captureArgs, { cwd: ROOT, stdio: "inherit" });
    writePreviewReleaseMarker(wtAssetsDir, opts.release);

    const committed = commitAssetsInWorktree(wtPath, meta);
    if (!committed) {
      console.log("preview-pr: unchanged");
      return;
    }
    if (opts.dryRun) {
      console.log("preview-pr: dry-run");
      return;
    }
    const url = openOrUpdatePr(wtPath, meta);
    console.log(`preview-pr: ${url}`);
  } finally {
    cleanupWorktree(wtPath, tmpBase);
  }
}

function main() {
  const opts = parseArgs(process.argv.slice(2));
  if (opts.help) {
    console.log(
      "Использование: node .github/scripts/update-preview-pr.mjs [--check] [--release <tag>] [--target <id>] [--local] [--dry-run]",
    );
    return;
  }
  if (opts.check) {
    runCheck();
    return;
  }
  if (opts.local) {
    runLocalMode(opts);
    return;
  }
  runPrMode(opts);
}

try {
  main();
} catch (err) {
  console.error(`update-preview-pr: ${err.message}`);
  process.exit(1);
}
