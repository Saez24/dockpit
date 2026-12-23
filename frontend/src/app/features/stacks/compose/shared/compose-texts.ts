/**
 * Übersetzungen rund um Compose: Fehler mit `reason`, Befunde, Warnungen und deren Werte.
 * Alle Server-Zeichenketten sind nur Platzhalterwerte; angezeigt werden sie als Text.
 */
import { HttpErrorResponse } from '@angular/common/http';
import { Finding, Warning } from '../../../../core/api/compose';
import { LocaleService } from '../../../../core/i18n/locale.service';

const CODE = /^[a-z][a-z0-9_]{0,63}$/;

export interface ComposeErrorBody {
  error: string;
  reason: string;
  key: string;
  findings: unknown;
  composeOutput: string;
}

export function composeErrorBody(err: unknown): ComposeErrorBody {
  const raw: unknown = err instanceof HttpErrorResponse ? err.error : null;
  const body = (typeof raw === 'object' && raw !== null ? raw : {}) as Record<string, unknown>;
  const text = (v: unknown) => (typeof v === 'string' ? v : '');
  return {
    error: text(body['error']), reason: text(body['reason']), key: text(body['key']),
    findings: body['findings'] ?? [], composeOutput: text(body['composeOutput']),
  };
}

/** Wartezeit aus `Retry-After` (auch bei `409 busy`), sonst 0. */
export function retrySeconds(err: unknown): number {
  const raw = err instanceof HttpErrorResponse ? err.headers?.get('Retry-After')?.trim() : '';
  return raw && /^\d{1,4}$/.test(raw) ? Math.min(Number(raw), 3600) : 0;
}

const DIRECT: Readonly<Record<string, string>> = {
  busy: 'compose.action.busy',
  conflict: 'compose.deploy.conflict',
  no_changes: 'compose.error.noChanges',
  denied: 'compose.deploy.expired',
  stack_exists: 'compose.new.name.taken',
  compose_file_exists: 'compose.new.existing.exists',
  stack_revision_conflict: 'compose.editor.conflict',
  compose_previous_unavailable: 'compose.previous.unavailable',
};

export function composeErrorText(locale: LocaleService, err: unknown): string {
  const { error, reason, key } = composeErrorBody(err);
  const code = CODE.test(reason) ? reason : '';
  const pick = (name: string, params: Record<string, string> = {}): string | null =>
    locale.has(name) ? locale.format(name, params) : null;
  let text: string | null = null;
  if (error === 'compose_file_missing' && code) text = pick(`compose.error.file_missing.${code}`);
  else if (error === 'compose_unavailable') {
    text = pick(`compose.unavailable.reason.${code === 'compose_outdated' ? 'compose_outdatedUnknown' : code}`);
  } else if (error === 'compose_dir_invalid') text = pick(`compose.error.dir.${code}`);
  else if (error === 'compose_file_readonly') text = pick(`compose.error.readonly.${code}`);
  else if (error === 'compose_file_unreadable') text = pick(`compose.error.file_unreadable.${code}`);
  else if (error === 'compose_variable_invalid') {
    const message = pick(`compose.vars.error.${code}`);
    text = message && key ? `${key}: ${message}` : message;
  } else if (error === 'invalid_input' || (error === 'conflict' && code)) {
    text = pick(`compose.create.error.${code}`);
  }
  return text ?? (Object.hasOwn(DIRECT, error) ? locale.t(DIRECT[error]) : locale.errorText(err));
}

export const NO_SERVICE = 'no_service_selected';

/** `no_service_selected` kommt je verfügbarem Profil einmal: eine Meldung, die Namen getrennt. */
export function mergeNoService(findings: Finding[]): { findings: Finding[]; profiles: string[] } {
  const profiles = findings.flatMap((f) => (f.code === NO_SERVICE && f.name ? [f.name] : []));
  const first = findings.findIndex((f) => f.code === NO_SERVICE);
  return { findings: findings.filter((f, i) => f.code !== NO_SERVICE || i === first), profiles };
}

export function findingText(locale: LocaleService, f: Finding): string {
  // Ohne Profil (`name`) gibt es nichts auszuwählen.
  const key = `composeFindings.${f.code}${f.code === NO_SERVICE && !f.name ? '.none' : ''}`;
  if (!CODE.test(f.code) || !locale.has(key)) return locale.t('compose.finding.unknown');
  return locale.format(key, { name: f.name ?? '…', path: f.path ?? '…' });
}

/** JSON aus `value`; `undefined`, wenn es keines ist. */
function parseValue(value: string): unknown {
  try {
    return JSON.parse(value) as unknown;
  } catch {
    return undefined;
  }
}

/** Vom Server gekürzt (B2-5): endet auf `…` und ist kein gültiges JSON mehr. */
export const isTruncated = (value: string): boolean => value.endsWith('…') && parseValue(value) === undefined;

const field = (v: unknown, name: string): string => {
  const item = typeof v === 'object' && v !== null ? (v as Record<string, unknown>)[name] : undefined;
  return typeof item === 'string' || typeof item === 'number' ? String(item) : '…';
};

const texts = (v: unknown): v is string[] => Array.isArray(v) && v.every((s) => typeof s === 'string');

/** `container_reference_external`: `{containers, total, complete}` (backend/internal/compose/external.go). */
function references(value: string): { containers: string[]; total: number; complete: boolean } | null {
  const v = parseValue(value) as Record<string, unknown> | null | undefined;
  return v && texts(v['containers']) && typeof v['total'] === 'number' && typeof v['complete'] === 'boolean'
    ? { containers: v['containers'], total: v['total'], complete: v['complete'] } : null;
}

/** Werte, die als Namensliste statt als JSON gezeigt werden; `null`: wie alle anderen. */
export function warningList(locale: LocaleService, w: Warning): { items: string[]; notes: string[] } | null {
  if (w.code === 'inputs_changed') {
    const names = (parseValue(w.value) as { names?: unknown } | null | undefined)?.names;
    return texts(names) ? { items: names, notes: [] } : null;
  }
  const refs = w.code === 'container_reference_external' ? references(w.value) : null;
  if (!refs) return null;
  return {
    items: refs.containers,
    notes: [
      ...(refs.total > refs.containers.length
        ? [locale.format('compose.references.shown', { shown: refs.containers.length, total: refs.total })] : []),
      // Ohne Namen sagt das schon der Warntext.
      ...(!refs.complete && refs.total > 0 ? [locale.t('compose.references.incomplete')] : []),
    ],
  };
}

export function warningText(locale: LocaleService, w: Warning): string {
  const refs = w.code === 'container_reference_external' ? references(w.value) : null;
  // Ohne Treffer ist nichts belegt: nur „nicht vollständig prüfbar“ sagen.
  const key = refs && !refs.complete && refs.total === 0
    ? 'compose.references.unknown' : `composeWarnings.${w.code}`;
  if (!CODE.test(w.code) || !locale.has(key)) return locale.t('compose.warning.unknown');
  const v = parseValue(w.value);
  return locale.format(key, {
    path: field(v, 'source'), driver: field(v, 'driver'), port: field(v, 'port'),
    names: Array.isArray(v) ? v.join(', ') : '…',
  });
}

/** Lesbare Form des Werts: Binds als `Quelle → Ziel`, sonst eingerücktes JSON; gekürzt roh. */
export function warningValue(locale: LocaleService, w: Warning): string {
  const v = parseValue(w.value);
  if (v === undefined) return w.value;
  if (typeof v === 'string') return v;
  if (w.code === 'origin_unverified') return field(v, 'image');
  if (w.code.startsWith('bind') && typeof v === 'object' && v !== null && 'target' in v) {
    const mode = locale.t(field(v, 'mode') === 'ro' ? 'compose.bind.ro' : 'compose.bind.rw');
    return `${field(v, 'source')} → ${field(v, 'target')} (${mode})`;
  }
  return JSON.stringify(v, null, 2);
}

/** „hoch“ vor „normal“, neu vor alt. */
export function sortWarnings(warnings: readonly Warning[]): Warning[] {
  const rank = (w: Warning) => (w.level === 'high' ? 0 : 2) + (w.new ? 0 : 1);
  return [...warnings].sort((a, b) => rank(a) - rank(b));
}
