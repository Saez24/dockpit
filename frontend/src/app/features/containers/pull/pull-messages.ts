import { HttpErrorResponse } from '@angular/common/http';
import type { PullPhase, PullStatus } from '../../../core/api/image-pull';
import type { LocaleService } from '../../../core/i18n/locale.service';
import type { PullRefCode } from './pull-ref';

/** Befunde von `invalid_input` an Pfad `ref` (Spec §4.1) → Text; Codes nie roh. */
export const PULL_REF_KEYS: Readonly<Record<PullRefCode, string>> = {
  ref_invalid: 'pull.ref.ref_invalid',
  ref_tag_required: 'pull.ref.ref_tag_required',
  registry_not_allowed: 'pull.ref.registry_not_allowed',
};

export const PULL_PHASE_KEYS: Readonly<Record<PullPhase, string>> = {
  starting: 'pull.phase.starting',
  downloading: 'pull.phase.downloading',
  extracting: 'pull.phase.extracting',
  verifying: 'pull.phase.verifying',
  done: 'pull.phase.done',
};

/** Job-Codes aus Spec §6.4/§7; Unbekanntes fällt auf `pull_failed` zurück. */
const JOB_CODE_KEYS: Readonly<Record<string, string>> = {
  cancelled: 'pull.code.cancelled',
  shutdown: 'pull.code.shutdown',
  image_not_found: 'pull.code.image_not_found',
  registry_rate_limited: 'pull.code.registry_rate_limited',
  registry_unreachable: 'pull.code.registry_unreachable',
  registry_auth_failed: 'pull.code.registry_auth_failed',
  platform_unavailable: 'pull.code.platform_unavailable',
  size_limit_exceeded: 'pull.code.size_limit_exceeded',
  insufficient_space: 'pull.code.insufficient_space',
  timeout: 'pull.code.timeout',
  verify_failed: 'pull.code.pull_failed',
  pull_failed: 'pull.code.pull_failed',
};

/**
 * Text des Endstands (`outcome` gesetzt) aus eigenem Katalog statt `message`.
 * `platform_unavailable` mit `imageId`: Prüfung nach dem Laden (§6.5), das Image bleibt gespeichert.
 */
export function pullResultText(locale: LocaleService, status: PullStatus): string {
  if (status.outcome === 'pulled') return locale.t('pull.code.pulled');
  const fallback = status.outcome === 'cancelled' ? 'pull.code.cancelled' : 'pull.code.pull_failed';
  const key = Object.hasOwn(JOB_CODE_KEYS, status.code) ? JOB_CODE_KEYS[status.code] : fallback;
  const text = locale.t(key);
  return status.code === 'platform_unavailable' && status.imageId ? `${text} ${locale.t('pull.code.imageKept')}` : text;
}

/**
 * Fehler beim Starten (`POST …/pull`). `invalid_input` mit Befund an `ref` → eigener Text,
 * alles andere über `errors.<code>` (inkl. `Retry-After` bei `rate_limited`).
 */
export function pullStartErrorText(locale: LocaleService, error: unknown): string {
  if (error instanceof HttpErrorResponse) {
    const body: unknown = error.error;
    const violations = typeof body === 'object' && body !== null ? (body as Record<string, unknown>)['violations'] : undefined;
    if (Array.isArray(violations)) {
      const code = (violations[0] as Record<string, unknown> | undefined)?.['code'];
      if (typeof code === 'string' && Object.hasOwn(PULL_REF_KEYS, code)) return locale.t(PULL_REF_KEYS[code as PullRefCode]);
    }
  }
  return locale.errorText(error);
}

/** `409 image_present`: Image ist (inzwischen) da – wie ein erfolgreicher Pull behandeln. */
export function isImagePresent(error: unknown): boolean {
  return error instanceof HttpErrorResponse && error.status === 409
    && (error.error as Record<string, unknown> | null)?.['error'] === 'image_present';
}

/** Tag einer `name:tag@digest`-Referenz (für den Digest-Hinweis, F-3); sonst `''`. */
export function pinnedTag(ref: string): string {
  const at = ref.indexOf('@');
  if (at < 0) return '';
  const name = ref.slice(0, at);
  const colon = name.lastIndexOf(':');
  return colon > name.lastIndexOf('/') ? name.slice(colon + 1) : '';
}
