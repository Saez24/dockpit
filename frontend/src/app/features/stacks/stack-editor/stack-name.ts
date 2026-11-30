import { STACK_NAME } from '../../../core/api/stack';

/** Name, den die Route `/stacks/new` belegt (stack-ui.md D-10, offener Punkt F-1). */
export const RESERVED_STACK_NAME = 'new';

/** Fehler eines Namens als i18n-Schlüssel (Signal-Forms-`message`). */
export interface NameIssue {
  kind: string;
  message: string;
}

/** Bekannte Namen aus `GET /api/docker/stacks` (Vorprüfung; der Server entscheidet ohnehin). */
export interface KnownNames {
  stacks: ReadonlySet<string>;
  foreign: ReadonlySet<string>;
}

/**
 * Client-Regel für neue Stack-Namen (stack-ui.md §4, ST-12): wie das Backend
 * `^[a-z0-9][a-z0-9_-]{0,31}$` ohne `-dockpit-bak-`, zusätzlich „new“ gesperrt. Eingaben werden
 * nicht umgeschrieben (keine automatische Kleinschreibung).
 */
export function stackNameIssue(name: string, known: KnownNames | null): NameIssue | null {
  if (!name) return { kind: 'required', message: 'form.required' };
  if (!STACK_NAME.test(name)) return { kind: 'format', message: 'stacks.validation.name.format' };
  if (name.includes('-dockpit-bak-')) return { kind: 'backup', message: 'stacks.validation.name.backup' };
  if (name === RESERVED_STACK_NAME) return { kind: 'reserved', message: 'stacks.validation.name.reserved' };
  if (known?.stacks.has(name)) return { kind: 'exists', message: 'errors.stack_exists' };
  if (known?.foreign.has(name)) return { kind: 'foreign', message: 'errors.stack_name_foreign' };
  return null;
}
