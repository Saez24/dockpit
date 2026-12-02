import { HttpErrorResponse } from '@angular/common/http';

/** Fehlercode einer API-Antwort (nur Muster `[a-z_]`), sonst `''`. */
export function stackErrorCode(e: unknown): string {
  if (!(e instanceof HttpErrorResponse)) return '';
  const body: unknown = e.error;
  const code = typeof body === 'object' && body !== null ? (body as { error?: unknown }).error : undefined;
  return typeof code === 'string' && /^[a-z][a-z_]{0,63}$/.test(code) ? code : '';
}

/** Fehlerkörper als Objekt (für Zusatzfelder wie `findings`, `missingImages`, `estimatedSeconds`). */
export function stackErrorBody(e: unknown): Record<string, unknown> {
  return e instanceof HttpErrorResponse && typeof e.error === 'object' && e.error !== null ? e.error as Record<string, unknown> : {};
}

/** `Retry-After` (Ganzzahl-Sekunden, höchstens 30, sonst 2) für `busy`, `rate_limited`, `too_many_confirmations`. */
export function stackRetrySeconds(e: unknown): number {
  const raw = e instanceof HttpErrorResponse ? e.headers?.get('Retry-After')?.trim() : undefined;
  const n = raw && /^\d{1,3}$/.test(raw) ? Number(raw) : 0;
  return n > 0 ? Math.min(n, 30) : 2;
}

/** Keine bzw. unklare Antwort auf `apply` (Netz, `502`, `504`): Ausgang unbekannt (§7.7). */
export function isUncertain(e: unknown): boolean {
  return e instanceof HttpErrorResponse && (e.status === 0 || e.status === 502 || e.status === 504);
}

/** Gültigkeit einer Nonce (2 min) und Reserve bei abweichender Uhr (Muster Remove-Dialog). */
export const STACK_NONCE_TTL_SECONDS = 120;
export const STACK_EXPIRES_SOON_SECONDS = 20;

/** Restzeit aus `expiresAt`; außerhalb von (0, 120 s] zählt der Dialog 115 s (stack-ui.md §7.6). */
export function stackNonceSeconds(expiresAt: string, now = Date.now()): number {
  const left = Math.floor((Date.parse(expiresAt) - now) / 1000);
  return !Number.isFinite(left) || left <= 0 || left > STACK_NONCE_TTL_SECONDS ? 115 : left;
}

/** Restzeit als m:ss. */
export function minutesSeconds(s: number): string {
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
}
