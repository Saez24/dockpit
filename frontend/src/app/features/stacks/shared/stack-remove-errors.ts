import type { LocaleService } from '../../../core/i18n/locale.service';
import { stackErrorCode } from './stack-errors';

/**
 * Fehlertext beim Entfernen: Codes, deren allgemeiner Text von Bearbeiten oder Bereitstellen spricht,
 * haben unter `stacks.remove.error.<code>` einen eigenen.
 */
export function stackRemoveErrorText(locale: LocaleService, error: unknown): string {
  const own = `stacks.remove.error.${stackErrorCode(error)}`;
  return locale.has(own) ? locale.t(own) : locale.errorText(error);
}
