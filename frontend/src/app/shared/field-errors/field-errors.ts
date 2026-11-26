import { Component, computed, inject, input } from '@angular/core';
import { FieldTree } from '@angular/forms/signals';
import { LocaleService } from '../../core/i18n/locale.service';

/**
 * Ob die Fehler eines Felds angezeigt werden (erst nach Berührung bzw. Absenden).
 * Für `[attr.aria-invalid]` / `[attr.aria-describedby]` am Eingabefeld.
 */
export function showFieldErrors(field: FieldTree<unknown>): boolean {
  const state = field();
  return state.touched() && state.invalid();
}

/**
 * Validierungsfehler eines Signal-Forms-Felds als Text. `message` der Validatoren ist
 * immer ein i18n-Schlüssel (z. B. `required(p.x, { message: 'form.required' })`).
 * Das Eingabefeld verweist per `aria-describedby` auf {@link errorId}.
 */
@Component({
  selector: 'app-field-errors',
  template: `
    @if (visible()) {
      <p class="err" [id]="errorId()">
        @for (e of field()().errors(); track e.kind) {
          <span>{{ locale.t(e.message ?? 'form.invalid') }}</span>
        }
      </p>
    }`,
  styles: `p { margin: -.6rem 0 1rem; font-size: .9em; } span + span::before { content: ' '; }`,
})
export class FieldErrors {
  protected readonly locale = inject(LocaleService);
  readonly field = input.required<FieldTree<unknown>>();
  /** Id des Fehlertexts; das Eingabefeld verweist per `aria-describedby` darauf. */
  readonly errorId = input.required<string>();
  protected readonly visible = computed(() => showFieldErrors(this.field()));
}
