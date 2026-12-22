import { Injector } from '@angular/core';
import { LocaleService } from '../../../../core/i18n/locale.service';

/** Rückfrage bei ungespeicherten Änderungen (lazy Dialog). */
export async function confirmDiscard(injector: Injector, locale: LocaleService): Promise<boolean> {
  const { openLeaveDialog } = await import('../../../../shared/leave-dialog/leave-dialog');
  return openLeaveDialog(injector, {
    title: locale.t('compose.leave.title'),
    body: locale.t('compose.leave.body'),
    stayLabel: locale.t('compose.leave.stay'),
    leaveLabel: locale.t('compose.leave.leave'),
  });
}
