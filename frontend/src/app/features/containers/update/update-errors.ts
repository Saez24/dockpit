import { HttpErrorResponse } from '@angular/common/http';
import { isApiError } from '../../../core/api/api-error';
import { retryAfterSeconds } from '../../../core/api/retry-after';
import { LocaleService } from '../../../core/i18n/locale.service';
import { violationMessage } from '../edit/edit-spec.validators';

/**
 * - `retry`: neue Vorschau möglich (Knopf); `conflict`: davor den Ziel-Digest neu lesen
 * - `pull`: neues Image zuerst laden
 * - `upToDate`: nichts zu tun
 * - `ack`: `apply` kannte nicht jede Warnung; neue Vorschau, dann erneut bestätigen
 * - `uncertain`: Ausgang nach `apply` unklar (nie „nicht ausgeführt“)
 * - `none`: nur Meldung
 */
export type UpdateErrorAction = 'retry' | 'conflict' | 'pull' | 'upToDate' | 'ack' | 'uncertain' | 'none';

export interface UpdateErrorInfo {
  text: string;
  action: UpdateErrorAction;
  /** Befunde als Texte (`violations`). */
  details: string[];
  retryAfter: number;
  pullRef: string;
  /** Die Ursache ist eine fehlende bzw. abgelehnte Anmeldung: Link auf `/settings`. */
  settings?: boolean;
}

const VIOLATION_CODE = /^[a-z][a-z0-9_]{0,63}$/;
/** `name@sha256:…`; die genaue Prüfung macht die Pull-Komponente. */
const PULL_REF = /^[a-z0-9][a-z0-9._:/-]{0,254}@sha256:[a-f0-9]{64}$/;
const RETRY = new Set(['busy', 'port_in_use', 'helper_unavailable', 'docker_error', 'docker_unavailable', 'denied']);

export function updateErrorInfo(
  error: unknown, op: 'preview' | 'apply', locale: LocaleService, digest: string,
): UpdateErrorInfo {
  const info = (text: string, action: UpdateErrorAction = 'none', extra: Partial<UpdateErrorInfo> = {}): UpdateErrorInfo =>
    ({ text, action, details: [], retryAfter: 0, pullRef: '', ...extra });
  const response = error instanceof HttpErrorResponse ? error : null;
  // Nach dem Senden kann der Job laufen: ohne klare Ablehnung nie „nicht ausgeführt“.
  if (op === 'apply' && (!response || response.status < 400 || response.status >= 500)) {
    return info(locale.t('update.error.uncertain'), 'uncertain');
  }
  if (!response) return info(locale.t('errors.unknown'), 'retry');
  if (response.status === 0) return info(locale.t('errors.network'), 'retry');
  const body = (isApiError(response.error) ? response.error : {}) as Record<string, unknown>;
  const code = typeof body['error'] === 'string' ? body['error'] : '';
  const known = (key: string, fallback: string) => locale.t(locale.has(key) ? key : fallback);
  switch (code) {
    case 'no_update':
      return info(locale.t('update.upToDate'), 'upToDate');
    case 'image_missing': {
      const pullRef = body['pullRef'];
      if (typeof pullRef !== 'string') return info(locale.t('update.error.tag_missing'));
      // Nur das erwartete Image laden; alles andere heißt, der Stand hat sich geändert.
      return PULL_REF.test(pullRef) && pullRef.endsWith(`@${digest}`)
        ? info(locale.t('update.pull.intro'), 'pull', { pullRef })
        : info(locale.t('update.error.conflict'), 'conflict');
    }
    case 'check_stale':
      return info(`${locale.t('errors.check_stale')} ${known(`updates.code.${String(body['code'])}`, 'updates.code.check_failed')}`, 'retry',
        { settings: needsLogin(String(body['code'])) });
    case 'update_unsupported': {
      const key = `updates.status.${String(body['status'])}`;
      return info(locale.has(key) ? `${locale.t('errors.update_unsupported')} ${locale.t(key)}.` : locale.t('errors.update_unsupported'));
    }
    case 'conflict':
      return info(locale.t('update.error.conflict'), 'conflict');
    case 'ack_required':
      return info(locale.t('errors.ack_required'), 'ack');
    case 'rate_limited':
    case 'too_many_confirmations':
      return info(known(`errors.${code}`, 'errors.unknown'), 'retry', { retryAfter: retryAfterSeconds(response) ?? 2 });
    case 'elevation_required':
      return info(locale.t('update.error.elevation'), 'retry');
    case 'policy_violation':
    case 'compose_managed':
    case 'edit_unsupported':
    case 'invalid_input':
      return info(known(`update.error.${code}`, `errors.${code}`), 'none', { details: violationTexts(body['violations'], locale) });
  }
  return info(locale.errorText(response), RETRY.has(code) ? 'retry' : 'none');
}

/** Codes, bei denen eine Registry-Anmeldung in den Einstellungen hilft. */
const LOGIN_CODES: ReadonlySet<string> = new Set(['image_not_found', 'registry_auth_failed', 'credentials_unavailable']);
export const needsLogin = (code: string): boolean => LOGIN_CODES.has(code);

/** Label-Befunde kommen hier vom neuen Image (§7.4) und brauchen eigene Texte. */
function violationTexts(raw: unknown, locale: LocaleService): string[] {
  if (!Array.isArray(raw)) return [];
  const texts = raw.slice(0, 20).flatMap((v: unknown) => {
    const { code, path } = (typeof v === 'object' && v !== null ? v : {}) as Record<string, unknown>;
    if (typeof code !== 'string' || !VIOLATION_CODE.test(code)) return [];
    const where = typeof path === 'string' && path.length <= 512 ? path : '';
    if (code === 'label_reserved' || code === 'label_privileged') {
      return [locale.format(`update.violation.${code}`, { label: where.replace(/^labels\.?/, '') || '?' })];
    }
    const msg = violationMessage({ code, path: where });
    return [locale.has(msg.key) ? locale.format(msg.key, msg.params) : locale.t('form.invalid')];
  });
  return [...new Set(texts)];
}
