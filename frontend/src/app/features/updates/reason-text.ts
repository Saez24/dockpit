/**
 * Text zu einem `reason` eines Laufs, einer Einheit oder eines übersprungenen Eintrags. Die Codes
 * stammen aus mehreren Vorgängen (backend/internal/updateall); Unbekannte bekommen einen Ersatztext.
 */
import { LocaleService } from '../../core/i18n/locale.service';

const CODE = /^[a-z_]{1,64}$/;

export function reasonText(locale: LocaleService, reason: string, at: { failed?: boolean; stack?: boolean } = {}): string {
  if (CODE.test(reason)) {
    const keys = [
      // Bei einer fehlgeschlagenen Einheit ist sie gestartet: andere Texte als beim Überspringen.
      ...(at.failed ? [`updateAll.failedReason.${reason}`] : []),
      ...(at.failed && at.stack ? [`compose.job.reason.${reason}`] : []),
      `updateAll.reason.${reason}`,
      `errors.${reason}`,
    ];
    const key = keys.find((k) => locale.has(k));
    if (key) return locale.t(key);
  }
  return `${locale.t('updateAll.reason.unknown')}${CODE.test(reason) ? ` (${reason})` : ''}`;
}
