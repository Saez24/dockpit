import { Component, computed, inject, input } from '@angular/core';
import { FieldTree } from '@angular/forms/signals';
import { LocaleService } from '../../../core/i18n/locale.service';
import type { EditFormContext, EditValidationError } from './edit-form';

/** Ob Fehler sichtbar sind: nach Berührung oder nach einem Vorschau-Versuch. */
export function errorsVisible(field: FieldTree<unknown>, submitted: boolean): boolean {
  const state = field();
  return (submitted || state.touched()) && state.errors().length > 0;
}

/**
 * Fehlertexte eines Felds im Bearbeiten-Formular. `message` ist ein i18n-Schlüssel
 * mit optionalen `params`; fehlt der Schlüssel, greift `form.invalid`.
 * Das Eingabefeld verweist per `aria-describedby` auf {@link errorId}.
 */
@Component({
  selector: 'app-edit-field-errors',
  template: `
    @if (visible()) {
      <p class="err field-err" [id]="errorId()">
        @for (text of texts(); track $index) { <span>{{ text }}</span> }
      </p>
    }`,
  styles: `p { margin: 4px 0 0; } span + span::before { content: ' '; }`,
})
export class EditFieldErrors {
  private readonly locale = inject(LocaleService);
  readonly field = input.required<FieldTree<unknown>>();
  readonly errorId = input.required<string>();
  readonly submitted = input(false);

  protected readonly visible = computed(() => errorsVisible(this.field(), this.submitted()));
  protected readonly texts = computed(() => {
    const seen = new Set<string>();
    for (const e of this.field()().errors() as readonly EditValidationError[]) {
      seen.add(messageText(this.locale, e.message, e.params));
    }
    return [...seen];
  });
}

/** i18n-Text mit Fallback auf `form.invalid` für (noch) fehlende Schlüssel. */
export function messageText(
  locale: LocaleService,
  key: string | undefined,
  params?: Record<string, string | number>,
): string {
  return key && locale.has(key) ? locale.format(key, params) : locale.t('form.invalid');
}

/** Fehlertext einer ganzen Zeile (ohne Feldbezug), sichtbar nach dem Vorschau-Versuch. */
export function rowLevelError(ctx: EditFormContext, locale: LocaleService, rowId: string): string | null {
  if (!ctx.submitted()) return null;
  const texts = ctx.errors()
    .filter((i) => i.target.rowIds?.includes(rowId) && !i.target.field)
    .map((i) => messageText(locale, i.messageKey, i.params));
  return texts.length ? [...new Set(texts)].join(' ') : null;
}
