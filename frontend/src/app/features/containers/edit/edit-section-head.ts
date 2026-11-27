import { Component, inject, input, output } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { LocaleService } from '../../../core/i18n/locale.service';

/** Abschnittskopf: Überschrift, „n Änderungen“ und „Zurücksetzen“ (Spec §3, §7). */
@Component({
  selector: 'app-edit-section-head',
  imports: [MatButton],
  host: { class: 'section-head' },
  template: `
    <h3 [id]="headingId()">{{ title() }}</h3>
    @if (changes() > 0) {
      <span class="muted changes">{{ locale.format(changes() === 1 ? 'edit.form.changes.one' : 'edit.form.changes.other', { n: changes() }) }}</span>
      @if (!readOnly()) {
        <button matButton type="button" class="reset" [attr.aria-label]="locale.format('edit.form.section.resetAria', { section: title() })"
          (click)="reset.emit()">{{ locale.t('edit.form.section.reset') }}</button>
      }
    }
  `,
})
export class EditSectionHead {
  protected readonly locale = inject(LocaleService);
  readonly title = input.required<string>();
  readonly headingId = input.required<string>();
  readonly changes = input(0);
  readonly readOnly = input(false);
  readonly reset = output<void>();
}
