import { Component, inject, input, output } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { LocaleService } from '../../../core/i18n/locale.service';
import type { ResetMode } from './edit-form';

/**
 * Abschnittskopf: Überschrift, „n Änderungen“ und „Zurücksetzen“ (Spec §3, §7); beim Anlegen
 * je nach `resetMode` ohne Zähler bzw. ganz ohne.
 * Mit `expanded` wird die Überschrift zum Auf-/Zuklapp-Button (`aria-expanded`,
 * `aria-controls`), z. B. für „Erweitert“; `errors` zeigt dann die Fehleranzahl (§6).
 */
@Component({
  selector: 'app-edit-section-head',
  imports: [MatButton],
  host: { class: 'section-head' },
  styles: `
    .disclosure {
      display: inline-flex; align-items: center; gap: var(--space-2); min-height: var(--ed-ctl, 44px);
      padding: 0 var(--space-2); margin-inline-start: calc(-1 * var(--space-2));
      border: 0; border-radius: var(--r-sm); background: none; color: inherit; font: inherit; cursor: pointer;
    }
    .disclosure:focus-visible { outline: 3px solid var(--accent); outline-offset: 2px; }
    .err.changes { color: var(--bad); }
  `,
  template: `
    @if (expanded() === null) {
      <h3 [id]="headingId()">{{ title() }}</h3>
    } @else {
      <h3 [id]="headingId()">
        <button type="button" class="disclosure" data-action="disclosure" [attr.aria-expanded]="expanded()"
          [attr.aria-controls]="controls()" (click)="toggled.emit()">
          <span class="chevron" aria-hidden="true">{{ expanded() ? '▾' : '▸' }}</span>{{ title() }}
        </button>
      </h3>
      @if (errors() > 0) {
        <span class="err changes">{{ locale.format(errors() === 1 ? 'edit.form.advanced.errors.one' : 'edit.form.advanced.errors.other', { n: errors() }) }}</span>
      }
    }
    @if (changes() > 0) {
      @if (resetMode() === 'marks') {
        <span class="muted changes">{{ locale.format(changes() === 1 ? 'edit.form.changes.one' : 'edit.form.changes.other', { n: changes() }) }}</span>
      }
      @if (!readOnly() && resetMode() !== 'none') {
        @let tpl = resetMode() === 'template';
        <button matButton type="button" class="reset"
          [attr.aria-label]="locale.format(tpl ? 'create.form.section.resetAria' : 'edit.form.section.resetAria', { section: title() })"
          (click)="reset.emit()">{{ locale.t(tpl ? 'create.form.section.reset' : 'edit.form.section.reset') }}</button>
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
  /** Siehe `ResetMode` (edit-form.ts). */
  readonly resetMode = input<ResetMode>('marks');
  /** `null` = feste Überschrift; sonst Auf-/Zuklapp-Zustand. */
  readonly expanded = input<boolean | null>(null);
  /** Id des aufklappbaren Inhalts. */
  readonly controls = input<string | null>(null);
  readonly errors = input(0);
  readonly reset = output<void>();
  readonly toggled = output<void>();
}
