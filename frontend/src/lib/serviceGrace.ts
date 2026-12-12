import { writable } from 'svelte/store';

export const isServiceRestarting = writable<boolean>(false);

let restartTimer: ReturnType<typeof setTimeout> | null = null;
/** Момент окончания идущего окна (мс, Date.now()); 0 — окна нет. */
let graceUntil = 0;

/**
 * Счётчик активных переключений ядра с уходом с Mihomo. Пока он > 0,
 * фоновый `fetchCapabilities()` не снимает окно перезапуска и не поднимает
 * `mihomoApiState` в `'up'`, чтобы `/api/traffic/ws` не открывался до остановки Mihomo.
 */
let switchingAwayFromMihomoCount = 0;

export function beginSwitchAwayFromMihomo(): void {
  switchingAwayFromMihomoCount++;
}

export function endSwitchAwayFromMihomo(): void {
  switchingAwayFromMihomoCount = Math.max(0, switchingAwayFromMihomoCount - 1);
}

export function isSwitchingAwayFromMihomo(): boolean {
  return switchingAwayFromMihomoCount > 0;
}

export interface RestartGraceSnapshot {
  graceUntil: number;
}

/**
 * Сохраняет снимок текущего окна перезапуска для последующего точного отката
 * (например, если операция отклонена сервером с `409 kernel_op_in_progress`).
 */
export function snapshotRestartGrace(): RestartGraceSnapshot {
  return { graceUntil: restartTimer ? graceUntil : 0 };
}

/**
 * Восстанавливает ранее сохранённое окно перезапуска по оставшемуся времени.
 * Если сохранённого окна не было или его срок уже истёк — очищает окно.
 */
export function restoreRestartGrace(snap: RestartGraceSnapshot): void {
  const remaining = snap.graceUntil > 0 ? snap.graceUntil - Date.now() : 0;
  if (remaining <= 0) {
    clearRestartGrace();
    return;
  }
  if (restartTimer) {
    clearTimeout(restartTimer);
    restartTimer = null;
  }
  graceUntil = snap.graceUntil;
  isServiceRestarting.set(true);
  restartTimer = setTimeout(() => {
    isServiceRestarting.set(false);
    restartTimer = null;
    graceUntil = 0;
  }, remaining);
}

/**
 * Activates the service restart grace period.
 * While active, temporary polling failures and unreachable Mihomo API states
 * do not trigger ApiOffline banners or badge blinks.
 *
 * A new activation extends a running window but never shortens it: an apply
 * started during a kernel switch (45 s) must not cut the switch window down
 * to its own 6 s. Use clearRestartGrace() to end a window early.
 *
 * @param durationMs Duration in ms (default: 6000)
 */
export function activateRestartGrace(durationMs: number = 6000): void {
  const until = Date.now() + durationMs;
  if (restartTimer && until <= graceUntil) {
    isServiceRestarting.set(true);
    return;
  }
  isServiceRestarting.set(true);

  if (restartTimer) {
    clearTimeout(restartTimer);
    restartTimer = null;
  }

  graceUntil = until;
  restartTimer = setTimeout(() => {
    isServiceRestarting.set(false);
    restartTimer = null;
    graceUntil = 0;
  }, durationMs);
}

/**
 * Manually clears the service restart grace period.
 * Called when a successful health check confirms the service is up, and when
 * an operation ends without a restart (refusal, error, outcome without restart)
 * so the conflict banner is not hidden behind a stale window.
 */
export function clearRestartGrace(): void {
  if (restartTimer) {
    clearTimeout(restartTimer);
    restartTimer = null;
  }
  graceUntil = 0;
  isServiceRestarting.set(false);
}
