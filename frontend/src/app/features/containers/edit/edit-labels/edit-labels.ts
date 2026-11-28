import { Component, computed, inject, input } from '@angular/core';
import { FormField } from '@angular/forms/signals';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { RowEditor, RowList } from '../../../../shared/row-list/row-list';
import { EditFieldErrors, errorsVisible, rowLevelError } from '../edit-field-errors';
import { type EditFormContext, keyOf, sameRow } from '../edit-form';
import { type LabelRow, newLabelRow } from '../edit-spec.mapper';
import { EDIT_LIMITS } from '../edit-spec.validators';
import { EditSectionHead } from '../edit-section-head';

/**
 * Labels (Spec §4.6). Reservierte Labels des Originals (`com.docker.`/`io.dockpit.`)
 * sind gesperrt: nur lesend, ohne Entfernen. Die Sperre folgt dem Inhalt (Schlüssel),
 * nicht der Zeilen-Id, und bleibt deshalb auch nach JSON → Formular bestehen.
 * Privilegierte Präfixe (`traefik.` …) sind nicht gesperrt, weil die Host-Freigabe
 * (`allowLabelPrefixes`) dem Client unbekannt ist; trägt das Original solche Labels,
 * erscheint ein Hinweis. Entfernt der Nutzer eines, meldet der Server den Befund an der Liste.
 */
@Component({
  selector: 'app-edit-labels',
  imports: [FormField, MatFormFieldModule, MatInputModule, RowList, RowEditor, EditFieldErrors, EditSectionHead],
  template: `
    @let f = ctx().form;
    @let sub = ctx().submitted();
    @let ro = ctx().readOnly;
    <section aria-labelledby="es-labels">
      <app-edit-section-head [resetMode]="ctx().resetMode" headingId="es-labels" [title]="locale.t('edit.form.section.labels')"
        [changes]="ctx().changes().labels" [readOnly]="ro" (reset)="ctx().reset('labels')" />
      <span id="el-labels" tabindex="-1"></span>
      <app-row-list labelledBy="es-labels" columnTemplate="minmax(8rem, 2fr) minmax(10rem, 3fr)"
        [columns]="columns()" [items]="f.labels" [original]="ctx().marks ? ctx().initial.labels : null" [equals]="sameRow" [keyOf]="keyOfLabel"
        [newRow]="newLabelRow" [itemLabel]="itemLabel" [removeLabel]="removeLabel" [max]="max" [readOnly]="ro"
        [isLocked]="isLocked()" [lockedHint]="lockedHint" [rowError]="rowError()"
        [addLabel]="locale.t('edit.form.labels.add')" [emptyText]="locale.t('edit.form.labels.empty')">
        <ng-template [appRowEditor]="f.labels" let-row let-v="value" let-label="label" let-describedBy="describedBy">
          @let id = v.rowId;
          <div class="cell">
            <span class="cell-label card-only" aria-hidden="true">{{ locale.t('edit.form.label.key.label') }}</span>
            <mat-form-field appearance="outline" subscriptSizing="dynamic">
              <input matInput class="mono" [id]="id + '-key'" [formField]="row.key" autocomplete="off" spellcheck="false"
                [attr.aria-label]="fieldLabel('edit.form.label.key.label', label)"
                [attr.aria-invalid]="errorsVisible(row.key, sub)" [attr.aria-describedby]="ids(id + '-key-err', describedBy)" />
            </mat-form-field>
            <app-edit-field-errors [field]="row.key" [errorId]="id + '-key-err'" [submitted]="sub" />
          </div>
          <div class="cell">
            <span class="cell-label card-only" aria-hidden="true">{{ locale.t('edit.form.label.value.label') }}</span>
            <mat-form-field appearance="outline" subscriptSizing="dynamic">
              <input matInput class="mono" [id]="id + '-value'" [formField]="row.value" autocomplete="off" spellcheck="false"
                [attr.aria-label]="fieldLabel('edit.form.label.value.label', label)"
                [attr.aria-invalid]="errorsVisible(row.value, sub)" [attr.aria-describedby]="id + '-value-err'" />
            </mat-form-field>
            <app-edit-field-errors [field]="row.value" [errorId]="id + '-value-err'" [submitted]="sub" />
          </div>
        </ng-template>
      </app-row-list>
      <p class="hint">{{ locale.t('edit.help.label.reserved') }}</p>
      @if (ctx().hasPrivilegedLabels) {
        <p class="hint">{{ locale.t('edit.help.label.privileged') }}</p>
      }
      <app-edit-field-errors [field]="f.labels" errorId="el-labels-err" [submitted]="sub" />
    </section>
  `,
})
export class EditLabels {
  protected readonly locale = inject(LocaleService);
  readonly ctx = input.required<EditFormContext>();
  protected readonly errorsVisible = errorsVisible;
  protected readonly sameRow = sameRow;
  protected readonly keyOfLabel = keyOf.labels;
  protected readonly newLabelRow = newLabelRow;
  protected readonly max = EDIT_LIMITS.labels;

  protected readonly columns = computed(() => [this.locale.t('edit.form.label.key.label'), this.locale.t('edit.form.label.value.label')]);

  protected readonly isLocked = computed(() => {
    const ctx = this.ctx();
    return (row: LabelRow) => ctx.labelLocked(row);
  });
  protected readonly lockedHint = () => this.locale.t('edit.help.label.reserved');

  protected readonly rowError = computed(() => {
    const ctx = this.ctx();
    return (row: LabelRow) => rowLevelError(ctx, this.locale, row.rowId);
  });

  protected readonly itemLabel = (row: LabelRow, i: number) => this.locale.format('edit.form.item.label', { key: row.key || String(i + 1) });
  protected readonly removeLabel = (row: LabelRow, i: number) => this.locale.format('edit.row.label.remove', { key: row.key || String(i + 1) });

  protected fieldLabel(key: string, row: string): string {
    return `${this.locale.t(key)} · ${row}`;
  }

  protected ids(...parts: (string | null)[]): string | null {
    return parts.filter(Boolean).join(' ') || null;
  }
}
