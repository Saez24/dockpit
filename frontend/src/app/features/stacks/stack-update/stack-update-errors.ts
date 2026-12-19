import { HttpErrorResponse } from '@angular/common/http';
import { MissingImage, parseFindings, parseMissingImages, StackFinding } from '../../../core/api/stack';
import { LocaleService } from '../../../core/i18n/locale.service';
import { violationMessage } from '../../containers/edit/edit-spec.validators';
import { UpdateErrorInfo } from '../../containers/update/update-errors';
import { stackErrorBody, stackErrorCode, stackRetrySeconds } from '../shared/stack-errors';

export interface StackUpdateErrorInfo extends Omit<UpdateErrorInfo, 'pullRef'> {
  /** Fehlende Images bei `image_missing` (Tag oder `name@sha256:…`). */
  missing: MissingImage[];
}

const RETRY = new Set([
  'busy', 'port_in_use', 'edit_in_progress', 'helper_unavailable', 'docker_error', 'docker_unavailable', 'stack_unavailable', 'denied',
]);

/** Fehler von Vorschau und `apply` des Stack-Updates; Aktionen wie beim Einzelcontainer. */
export function stackUpdateErrorInfo(error: unknown, op: 'preview' | 'apply', locale: LocaleService): StackUpdateErrorInfo {
  const info = (text: string, action: StackUpdateErrorInfo['action'] = 'none', extra: Partial<StackUpdateErrorInfo> = {}) =>
    ({ text, action, details: [], retryAfter: 0, missing: [], ...extra }) as StackUpdateErrorInfo;
  const response = error instanceof HttpErrorResponse ? error : null;
  // Nach dem Senden kann der Job laufen: ohne klare Ablehnung nie „nicht ausgeführt“.
  if (op === 'apply' && (!response || response.status < 400 || response.status >= 500)) {
    return info(locale.t('update.stack.error.uncertain'), 'uncertain');
  }
  if (!response) return info(locale.t('errors.unknown'), 'retry');
  if (response.status === 0) return info(locale.t('errors.network'), 'retry');
  const code = stackErrorCode(response);
  const body = stackErrorBody(response);
  const known = (key: string, fallback: string) => locale.t(locale.has(key) ? key : fallback);
  switch (code) {
    case 'no_update':
      return info(locale.t('update.stack.upToDate'), 'upToDate');
    case 'image_missing': {
      const missing = parseMissingImages(body['missingImages'] ?? []) ?? [];
      return info(locale.t('update.stack.error.image_missing'), missing.length ? 'pull' : 'retry', { missing });
    }
    case 'check_stale':
      return info(`${locale.t('errors.check_stale')} ${known(`updates.code.${String(body['code'])}`, 'updates.code.check_failed')}`, 'conflict');
    case 'update_unsupported': {
      const key = `updates.status.${String(body['status'])}`;
      const text = locale.t('update.stack.error.update_unsupported');
      return info(locale.has(key) ? `${text} ${locale.t(key)}.` : text);
    }
    case 'conflict':
    case 'stack_revision_conflict':
      return info(locale.t('update.stack.error.conflict'), 'conflict');
    case 'rate_limited':
    case 'too_many_confirmations':
      return info(known(`errors.${code}`, 'errors.unknown'), 'retry', { retryAfter: stackRetrySeconds(response) });
    case 'elevation_required':
      return info(locale.t('update.error.elevation'), 'retry');
    case 'stack_service_state': {
      const service = typeof body['service'] === 'string' && /^[a-z0-9][a-z0-9_-]{0,27}$/.test(body['service']) ? body['service'] : '';
      const state = known(`stacks.state.${String(body['state'])}`, 'stacks.job.lastState.unknown');
      return info(service ? locale.format('errors.stack_service_state', { service, state }) : locale.errorText(response));
    }
    case 'stack_budget_exceeded': {
      const minutes = (v: unknown) => Math.ceil((Number(v) || 0) / 60);
      return info(`${locale.t('update.stack.error.stack_budget_exceeded')} ${locale.format('stacks.budget.duration',
        { estimated: minutes(body['estimatedSeconds']), allowed: minutes(body['budgetSeconds']) })}`, 'retry');
    }
    case 'policy_violation':
    case 'stack_invalid':
    case 'yaml_invalid':
    case 'stack_unsupported':
      return info(known(`update.stack.error.${code}`, `errors.${code}`), 'none',
        { details: (parseFindings(body['findings'] ?? []) ?? []).slice(0, 20).map((f) => findingText(f, locale)) });
  }
  const own = `update.stack.error.${code}`;
  const text = locale.has(own) ? locale.t(own) : locale.errorText(response);
  return info(text, RETRY.has(code) ? 'retry' : 'none');
}

/** Label-Befunde kommen vom neuen Image (§7.4) und brauchen eigene Texte; nie der rohe Code. */
function findingText(f: StackFinding, locale: LocaleService): string {
  let text: string;
  if (f.code === 'label_reserved' || f.code === 'label_privileged') {
    text = locale.format(`update.stack.violation.${f.code}`, { label: f.path.replace(/^(services\.[^.]+\.)?labels\.?/, '') || '?' });
  } else if (locale.has(`stackFindings.${f.code}`)) {
    text = locale.t(`stackFindings.${f.code}`);
  } else {
    const message = violationMessage({ code: f.code, path: f.path });
    text = locale.has(message.key) ? locale.format(message.key, message.params) : locale.t('form.invalid');
  }
  return f.service ? `${locale.format('stacks.images.service', { service: f.service })}: ${text}` : text;
}
