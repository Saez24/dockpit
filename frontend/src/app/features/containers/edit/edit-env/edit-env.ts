import { Component, computed, inject, input } from '@angular/core';
import { FormField } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { RowEditor, RowList } from '../../../../shared/row-list/row-list';
import { EditFieldErrors, errorsVisible, rowLevelError } from '../edit-field-errors';
import { type EditFormContext, hasLineBreak, keyOf, sameRow } from '../edit-form';
import { type EnvRow, newEnvRow } from '../edit-spec.mapper';
import { EDIT_LIMITS } from '../edit-spec.validators';
import { EditSectionHead } from '../edit-section-head';

/**
 * Variablen (Spec §4.5, §5.4). Der Wert ist ein Passwortfeld; „Anzeigen“ ändert nur
 * die Darstellung, nie das Modell. Der Zustand liegt in `ctx.revealed` und wird bei
 * Vorschau, JSON-Modus und Schließen zurückgesetzt. `autocomplete="new-password"` und die
 * Ignore-Attribute halten Browser und Passwortmanager davon ab, Werte zu speichern oder einzusetzen.
 */
@Component({
  selector: 'app-edit-env',
  imports: [FormField, MatButton, MatFormFieldModule, MatInputModule, RowList, RowEditor, EditFieldErrors, EditSectionHead],
  template: `
    @let f = ctx().form;
    @let sub = ctx().submitted();
    @let ro = ctx().readOnly;
    @let shown = ctx().revealed();
    <section aria-labelledby="es-env">
      <app-edit-section-head [resetMode]="ctx().resetMode" headingId="es-env" [title]="locale.t('edit.form.section.env')"
        [changes]="ctx().changes().env" [readOnly]="ro" (reset)="ctx().reset('env')" />
      <span id="el-env" tabindex="-1"></span>
      <app-row-list labelledBy="es-env" columnTemplate="minmax(8rem, 2fr) minmax(10rem, 3fr)"
        [columns]="columns()" [items]="f.env" [original]="ctx().marks ? ctx().initial.env : null" [equals]="sameRow" [keyOf]="keyOfEnv"
        [newRow]="newEnvRow" [itemLabel]="itemLabel" [removeLabel]="removeLabel" [max]="max" [readOnly]="ro"
        [rowError]="rowError()" [addLabel]="locale.t('edit.form.env.add')" [emptyText]="locale.t('edit.form.env.empty')">
        <ng-template [appRowEditor]="f.env" let-row let-v="value" let-label="label" let-describedBy="describedBy">
          @let id = v.rowId;
          @let visible = shown.has(id);
          @let multiline = hasLineBreak(v.value);
          <div class="cell">
            <span class="cell-label card-only" aria-hidden="true">{{ locale.t('edit.form.env.name.label') }}</span>
            <mat-form-field appearance="outline" subscriptSizing="dynamic">
              <input matInput class="mono" [id]="id + '-name'" [formField]="row.name" autocomplete="off" autocapitalize="off" spellcheck="false"
                [attr.aria-label]="fieldLabel('edit.form.env.name.label', label)"
                [attr.aria-invalid]="errorsVisible(row.name, sub)" [attr.aria-describedby]="ids(id + '-name-err', describedBy)" />
            </mat-form-field>
            <app-edit-field-errors [field]="row.name" [errorId]="id + '-name-err'" [submitted]="sub" />
          </div>
          <div class="cell">
            <span class="cell-label card-only" aria-hidden="true">{{ locale.t('edit.form.env.value.label') }}</span>
            <div class="inline">
              <mat-form-field appearance="outline" subscriptSizing="dynamic" class="grow">
                <input matInput class="mono env-value" [id]="id + '-value'" [type]="visible ? 'text' : 'password'" [formField]="row.value"
                  autocomplete="new-password" autocapitalize="off" spellcheck="false"
                  data-lpignore="true" data-1p-ignore data-bwignore="true" data-form-type="other"
                  [attr.aria-label]="fieldLabel('edit.form.env.value.label', label)"
                  [attr.aria-invalid]="errorsVisible(row.value, sub)"
                  [attr.aria-describedby]="ids(id + '-value-err', multiline ? id + '-value-multi' : '')" />
              </mat-form-field>
              @if (!multiline) {
                <button matButton type="button" class="reveal" data-action="reveal" [attr.aria-pressed]="visible"
                  [attr.aria-label]="locale.format(visible ? 'edit.row.env.hide' : 'edit.row.env.show', { name: v.name || label })"
                  (click)="ctx().toggleReveal(id)">
                  {{ visible ? locale.t('edit.form.env.hide') : locale.t('edit.form.env.show') }}
                </button>
              }
            </div>
            @if (multiline) { <p class="hint" [id]="id + '-value-multi'">{{ locale.t('edit.form.env.multiline') }}</p> }
            <app-edit-field-errors [field]="row.value" [errorId]="id + '-value-err'" [submitted]="sub" />
          </div>
        </ng-template>
      </app-row-list>
      <p class="hint">{{ locale.t('edit.help.env.name') }} {{ locale.t('edit.help.env.value') }}</p>
      <app-edit-field-errors [field]="f.env" errorId="el-env-err" [submitted]="sub" />
    </section>
  `,
})
export class EditEnv {
  protected readonly locale = inject(LocaleService);
  readonly ctx = input.required<EditFormContext>();
  protected readonly errorsVisible = errorsVisible;
  protected readonly sameRow = sameRow;
  protected readonly keyOfEnv = keyOf.env;
  protected readonly newEnvRow = newEnvRow;
  protected readonly hasLineBreak = hasLineBreak;
  protected readonly max = EDIT_LIMITS.env;

  protected readonly columns = computed(() => [this.locale.t('edit.form.env.name.label'), this.locale.t('edit.form.env.value.label')]);

  protected readonly rowError = computed(() => {
    const ctx = this.ctx();
    return (row: EnvRow) => rowLevelError(ctx, this.locale, row.rowId);
  });

  protected readonly itemLabel = (row: EnvRow, i: number) => this.locale.format('edit.form.item.env', { name: row.name || String(i + 1) });
  protected readonly removeLabel = (row: EnvRow, i: number) => this.locale.format('edit.row.env.remove', { name: row.name || String(i + 1) });

  protected fieldLabel(key: string, row: string): string {
    return `${this.locale.t(key)} · ${row}`;
  }

  protected ids(...parts: (string | null)[]): string | null {
    return parts.filter(Boolean).join(' ') || null;
  }
}
