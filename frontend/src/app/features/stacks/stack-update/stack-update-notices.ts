import { Component, computed, inject, input } from '@angular/core';
import { LocaleService } from '../../../core/i18n/locale.service';
import { stackNoticeId, UpdateNotice } from '../../containers/update/update-notice';

/** Bleibende Hinweise zu Stack-Updates: alle (Liste) oder nur die eines Stacks (Editor). */
@Component({
  selector: 'app-stack-update-notices',
  styles: `:host { display: block; } p { display: flex; flex-wrap: wrap; align-items: center; gap: .5rem; }
    button { min-block-size: 44px; border-radius: 12px; }
    @media (pointer: fine) and (not (any-pointer: coarse)) { button { min-block-size: 32px; } }`,
  template: `
    <div role="status">
      @for (entry of entries(); track entry.id) {
        <p data-update-notice><span class="warn">{{ entry.text }}</span>
          <button type="button" (click)="notice.clear(entry.id)">{{ locale.t('containers.dismissError') }}</button></p>
      }
    </div>
  `,
})
export class StackUpdateNotices {
  protected readonly locale = inject(LocaleService);
  protected readonly notice = inject(UpdateNotice);
  readonly name = input('');
  protected readonly entries = computed(() => this.notice.entries()
    .filter((e) => (this.name() ? e.id === stackNoticeId(this.name()) : e.id.startsWith('stack:'))));
}
