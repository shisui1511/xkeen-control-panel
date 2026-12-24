import { t } from '../../i18n';
import { get } from 'svelte/store';

export interface DiffChange {
  type: 'added' | 'removed' | 'unchanged';
  value: string;
}

export interface DiffGroup {
  type: 'added' | 'removed' | 'unchanged' | 'collapsed';
  lines: string[];
}

function backtrackLcs(dp: number[][], oldMid: string[], newMid: string[]): DiffChange[] {
  const rev: DiffChange[] = [];
  let i = oldMid.length;
  let j = newMid.length;
  while (i > 0 || j > 0) {
    if (i > 0 && j > 0 && oldMid[i - 1] === newMid[j - 1]) {
      rev.push({ type: 'unchanged', value: oldMid[i - 1] });
      i--;
      j--;
    } else if (j > 0 && (i === 0 || dp[i][j - 1] >= dp[i - 1][j])) {
      rev.push({ type: 'added', value: newMid[j - 1] });
      j--;
    } else {
      rev.push({ type: 'removed', value: oldMid[i - 1] });
      i--;
    }
  }
  rev.reverse();
  return rev;
}

function buildLcsDiff(oldMid: string[], newMid: string[]): DiffChange[] {
  const m = oldMid.length;
  const n = newMid.length;
  if (m === 0) return newMid.map((value) => ({ type: 'added', value }));
  if (n === 0) return oldMid.map((value) => ({ type: 'removed', value }));

  if (m + n > 2000 || m * n > 400_000) {
    const $t = get(t);
    return [
      { type: 'removed', value: $t('editor.diff_large_old') },
      { type: 'added', value: $t('editor.diff_large_new') }
    ];
  }

  const dp: number[][] = Array.from({ length: m + 1 }, () => new Array<number>(n + 1).fill(0));
  for (let i = 1; i <= m; i++) {
    for (let j = 1; j <= n; j++) {
      dp[i][j] =
        oldMid[i - 1] === newMid[j - 1]
          ? dp[i - 1][j - 1] + 1
          : Math.max(dp[i - 1][j], dp[i][j - 1]);
    }
  }

  return backtrackLcs(dp, oldMid, newMid);
}

export function getDiff(oldStr: string, newStr: string): DiffChange[] {
  if (oldStr === newStr) {
    return oldStr.split('\n').map((value) => ({ type: 'unchanged', value }));
  }
  const oldLines = oldStr.split('\n');
  const newLines = newStr.split('\n');

  let prefix = 0;
  const minLen = Math.min(oldLines.length, newLines.length);
  while (prefix < minLen && oldLines[prefix] === newLines[prefix]) {
    prefix++;
  }

  let oldEnd = oldLines.length;
  let newEnd = newLines.length;
  while (oldEnd > prefix && newEnd > prefix && oldLines[oldEnd - 1] === newLines[newEnd - 1]) {
    oldEnd--;
    newEnd--;
  }

  const head: DiffChange[] = oldLines
    .slice(0, prefix)
    .map((value) => ({ type: 'unchanged', value }));
  const mid = buildLcsDiff(oldLines.slice(prefix, oldEnd), newLines.slice(prefix, newEnd));
  const tail: DiffChange[] = oldLines.slice(oldEnd).map((value) => ({ type: 'unchanged', value }));
  return [...head, ...mid, ...tail];
}

function getHiddenLinesText(count: number): string {
  try {
    const $t = get(t);
    if (typeof $t === 'function') {
      const text = $t('editor.diff_lines_hidden', { count });
      if (text && text !== 'editor.diff_lines_hidden') {
        return text;
      }
    }
  } catch {
    // fallback if store is unavailable
  }
  return `... ${count} lines hidden ...`;
}

export function getDiffGroups(oldStr: string, newStr: string): DiffGroup[] {
  const changes = getDiff(oldStr, newStr);
  if (changes.length === 0) return [];
  const groups: DiffGroup[] = [];

  let currentType: DiffGroup['type'] = changes[0].type;
  let currentLines: string[] = [];

  for (const change of changes) {
    if (change.type === currentType) {
      currentLines.push(change.value);
    } else {
      if (currentType === 'unchanged' && currentLines.length > 6) {
        groups.push({
          type: 'unchanged',
          lines: currentLines.slice(0, 3)
        });
        groups.push({
          type: 'collapsed',
          lines: [getHiddenLinesText(currentLines.length - 6)]
        });
        groups.push({
          type: 'unchanged',
          lines: currentLines.slice(-3)
        });
      } else {
        groups.push({
          type: currentType,
          lines: currentLines
        });
      }
      currentType = change.type;
      currentLines = [change.value];
    }
  }

  if (currentLines.length > 0) {
    if (currentType === 'unchanged' && currentLines.length > 6) {
      groups.push({
        type: 'unchanged',
        lines: currentLines.slice(0, 3)
      });
      groups.push({
        type: 'collapsed',
        lines: [getHiddenLinesText(currentLines.length - 6)]
      });
      groups.push({
        type: 'unchanged',
        lines: currentLines.slice(-3)
      });
    } else {
      groups.push({
        type: currentType,
        lines: currentLines
      });
    }
  }

  return groups;
}
