import { HttpErrorResponse } from '@angular/common/http';
import { DestroyRef, Signal, inject, signal } from '@angular/core';

/** Obergrenze für angezeigte Wartezeiten (Login-Sperre laut API.md: 15 min). */
export const RETRY_AFTER_MAX_SECONDS = 3600;
/** Nur Ganzzahl-Sekunden (das sendet dockpitd); HTTP-Datumsformat wird bewusst ignoriert. */
const SECONDS = /^\d{1,6}$/;

/**
 * Wartezeit in Sekunden aus einer `429`-Antwort mit `Retry-After`-Header.
 * `null`, wenn es kein 429 ist oder der Header fehlt bzw. keine positive Ganzzahl ist.
 * Werte über {@link RETRY_AFTER_MAX_SECONDS} werden darauf begrenzt.
 */
export function retryAfterSeconds(err: unknown, max = RETRY_AFTER_MAX_SECONDS): number | null {
  if (!(err instanceof HttpErrorResponse) || err.status !== 429) return null;
  const raw = err.headers?.get('Retry-After')?.trim();
  if (!raw || !SECONDS.test(raw)) return null;
  const seconds = Number(raw);
  return seconds > 0 ? Math.min(seconds, max) : null;
}

export interface Countdown {
  /** Verbleibende ganze Sekunden, 0 = abgelaufen. */
  readonly seconds: Signal<number>;
  /** Startet (oder ersetzt) den Countdown. Werte ≤ 0 stoppen ihn. */
  start(seconds: number): void;
  /** Bricht ab und setzt auf 0. */
  stop(): void;
}

/**
 * Sekunden-Countdown als Signal. Rechnet gegen eine feste Endzeit, damit gedrosselte
 * Timer (Hintergrund-Tab) nicht nachgehen. Muss im Injection-Kontext erzeugt werden;
 * der Timer wird beim Zerstören des Besitzers (DestroyRef) aufgeräumt.
 */
export function createCountdown(): Countdown {
  const seconds = signal(0);
  let timer: ReturnType<typeof setInterval> | undefined;
  let deadline = 0;

  const clear = () => {
    if (timer !== undefined) clearInterval(timer);
    timer = undefined;
  };
  const tick = () => {
    const left = Math.max(0, Math.ceil((deadline - Date.now()) / 1000));
    seconds.set(left);
    if (left === 0) clear();
  };
  const stop = () => {
    clear();
    seconds.set(0);
  };

  inject(DestroyRef).onDestroy(clear);

  return {
    seconds: seconds.asReadonly(),
    start(value: number) {
      clear();
      if (!Number.isFinite(value) || value <= 0) {
        seconds.set(0);
        return;
      }
      deadline = Date.now() + Math.ceil(value) * 1000;
      seconds.set(Math.ceil(value));
      timer = setInterval(tick, 250);
    },
    stop,
  };
}
