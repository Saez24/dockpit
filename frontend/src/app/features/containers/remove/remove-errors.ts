import { HttpErrorResponse } from '@angular/common/http';
import { isApiError } from '../../../core/api/api-error';
import { LocaleService } from '../../../core/i18n/locale.service';

/**
 * Was die Oberfläche nach einem Fehler tut (container-remove.md §12):
 * - `reload`: Nonce ungültig bzw. Container verändert → Vorschau automatisch neu laden;
 * - `retry`: später erneut (Vorschau neu laden nach `Retry-After`);
 * - `stop`: Container läuft noch → Aktion „Stoppen“ anbieten (eigener Klick);
 * - `uncertain`: Ausgang unklar → Dialog schließen, Liste neu laden;
 * - `gone`: Container existiert nicht mehr → Dialog schließen, Liste neu laden;
 * - `none`: nur Meldung.
 */
export type RemoveErrorAction = 'reload' | 'retry' | 'stop' | 'uncertain' | 'gone' | 'none';

export interface RemoveErrorInfo {
  text: string;
  action: RemoveErrorAction;
  /** Sekunden bis zum erneuten Versuch (`busy`, `rate_limited`), sonst `null`. */
  retryAfter: number | null;
  project?: string;
}

/** Compose-Projektnamensregel (RM-4); nur dann wird der Name als Text gezeigt. */
const COMPOSE_PROJECT = /^[a-z0-9][a-z0-9_-]{0,62}$/;
/** Werte, die dockpitd bei `container_not_stopped` durchlässt (§9). */
const NOT_STOPPED_STATES = ['running', 'paused', 'restarting', 'removing'];
/** Maximal so lange auf `Retry-After` warten (dockpitd sendet 2 s). */
const RETRY_MAX_SECONDS = 30;
const RETRY_DEFAULT_SECONDS = 2;
/** Nur Ganzzahl-Sekunden (das sendet dockpitd); HTTP-Datumsformat wird ignoriert. */
const SECONDS = /^\d{1,6}$/;

/**
 * `Retry-After` unabhängig vom Status (`409 busy` sendet ihn ebenfalls, §9), auf
 * {@link RETRY_MAX_SECONDS} begrenzt. Bewusst hier statt in `core/api/retry-after.ts`: das liegt im
 * Main-Chunk, dieser Code nur im Dialog-Chunk.
 */
export function retryAfter(err: HttpErrorResponse): number | null {
  const raw = err.headers?.get('Retry-After')?.trim();
  if (!raw || !SECONDS.test(raw)) return null;
  const seconds = Number(raw);
  return seconds > 0 ? Math.min(seconds, RETRY_MAX_SECONDS) : null;
}

/** Codes mit eigenem Text im Katalog (`remove.error.<code>`); andere über `errors.<code>`. */
const OWN_TEXT = new Set([
  'denied', 'not_found', 'edit_in_progress', 'busy', 'conflict', 'remove_unsupported', 'remove_unavailable',
  'remove_timeout', 'docker_error', 'rate_limited', 'too_many_confirmations', 'invalid_input', 'bad_request',
]);

/**
 * Fehler einer Vorschau bzw. Entfernung → Text und Folgeaktion. Verzweigt nur über Status und
 * `error`-Code; Server-Texte (`message`) werden nie angezeigt. Der Projektname aus
 * `violations` wird geprüft und nur als Text interpoliert.
 */
export function removeErrorInfo(err: unknown, op: 'preview' | 'remove', locale: LocaleService): RemoveErrorInfo {
  const info = (text: string, action: RemoveErrorAction = 'none', wait: number | null = null): RemoveErrorInfo =>
    ({ text, action, retryAfter: wait });
  if (!(err instanceof HttpErrorResponse)) return info(locale.t('errors.unknown'));
  const body: unknown = err.error;
  const code = isApiError(body) ? body.error : '';
  // Keine Antwort bzw. Frist abgelaufen: ob Docker entfernt hat, zeigt erst die Liste.
  if (op === 'remove' && (err.status === 0 || err.status === 504 || code === 'remove_timeout')) {
    return info(locale.t(err.status === 0 ? 'remove.error.uncertain' : 'remove.error.remove_timeout'), 'uncertain');
  }
  if (err.status === 0) return info(locale.t('errors.network'));
  switch (code) {
    case 'not_found':
      return info(locale.t('remove.error.not_found'), 'gone');
    case 'denied':
    case 'conflict':
      return info(locale.t(`remove.error.${code}`), 'reload');
    case 'busy':
    case 'rate_limited':
    case 'too_many_confirmations':
      return info(locale.t(`remove.error.${code}`), 'retry', retryAfter(err) ?? RETRY_DEFAULT_SECONDS);
    case 'container_not_stopped':
      return notStopped(body as Record<string, unknown>, locale);
    case 'remove_refused':
      return { ...info(''), ...refusedInfo((body as Record<string, unknown>)['violations'], locale) };
  }
  if (OWN_TEXT.has(code)) return info(locale.t(`remove.error.${code}`));
  return info(locale.errorText(err));
}

function notStopped(body: Record<string, unknown>, locale: LocaleService): RemoveErrorInfo {
  const raw = body['state'];
  const state = typeof raw === 'string' && NOT_STOPPED_STATES.includes(raw) ? raw : '';
  if (state === 'removing') return { text: locale.t('remove.error.not_stopped_removing'), action: 'none', retryAfter: null };
  const key = state === 'paused' ? 'remove.error.not_stopped_paused' : 'remove.error.container_not_stopped';
  return { text: locale.t(key), action: 'stop', retryAfter: null };
}

/** Text zu `422 remove_refused`: Compose mit/ohne gültigen Projektnamen, sonst Swarm. */
function refusedInfo(raw: unknown, locale: LocaleService): Pick<RemoveErrorInfo, 'text' | 'project'> {
  const list = Array.isArray(raw) ? raw.slice(0, 8) : [];
  const codeOf = (v: unknown) => (typeof v === 'object' && v !== null ? (v as Record<string, unknown>) : {});
  const compose = list.map(codeOf).find((v) => v['code'] === 'compose_managed');
  if (compose) {
    const project = compose['project'];
    return typeof project === 'string' && COMPOSE_PROJECT.test(project)
      ? { text: locale.format('remove.error.refused_project', { project }), project }
      : { text: locale.t('remove.error.refused_compose') };
  }
  if (list.map(codeOf).some((v) => v['code'] === 'swarm_managed')) return { text: locale.t('remove.error.refused_swarm') };
  return { text: locale.t('remove.error.remove_refused') };
}
