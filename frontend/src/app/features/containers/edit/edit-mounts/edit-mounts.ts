import { Component, computed, inject, input } from '@angular/core';
import { FormField } from '@angular/forms/signals';
import { MatCheckboxModule } from '@angular/material/checkbox';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MatSelectModule } from '@angular/material/select';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { RowEditor, RowList, RowSummary } from '../../../../shared/row-list/row-list';
import { EditFieldErrors, errorsVisible, rowLevelError } from '../edit-field-errors';
import { type EditFormContext, keyOf, sameRow } from '../edit-form';
import { type ByteUnit, type MountRow, newMountRow } from '../edit-spec.mapper';
import { EDIT_LIMITS } from '../edit-spec.validators';
import { EditSectionHead } from '../edit-section-head';

const TYPES = ['bind', 'volume', 'tmpfs'] as const;

/** Mounts: aufklappbare Zeilen, Felder je nach Art (Spec §4.3). */
@Component({
  selector: 'app-edit-mounts',
  imports: [FormField, MatCheckboxModule, MatFormFieldModule, MatInputModule, MatSelectModule, RowList, RowEditor, RowSummary, EditFieldErrors, EditSectionHead],
  template: `
    @let f = ctx().form;
    @let sub = ctx().submitted();
    @let ro = ctx().readOnly;
    <section aria-labelledby="es-mounts">
      <app-edit-section-head [resetMode]="ctx().resetMode" headingId="es-mounts" [title]="locale.t('edit.form.section.mounts')"
        [changes]="ctx().changes().mounts" [readOnly]="ro" (reset)="ctx().reset('mounts')" />
      <span id="el-mounts" tabindex="-1"></span>
      <app-row-list mode="expandable" labelledBy="es-mounts"
        [items]="f.mounts" [original]="ctx().marks ? ctx().initial.mounts : null" [equals]="sameRow" [keyOf]="keyOfMount"
        [newRow]="newMountRow" [itemLabel]="itemLabel" [removeLabel]="removeLabel" [max]="max" [readOnly]="ro"
        [rowError]="rowError()" [addLabel]="locale.t('edit.form.mounts.add')" [emptyText]="locale.t('edit.form.mounts.empty')">
        <ng-template [appRowSummary]="f.mounts" let-v="value">{{ summary(v) }}</ng-template>
        <ng-template [appRowEditor]="f.mounts" let-row let-v="value" let-label="label" let-describedBy="describedBy">
          @let id = v.rowId;
          <!-- Feste Spalten (Art, Quelle, Ziel, Modus) für Volume/Bind; tmpfs bleibt im Auto-Raster. -->
          <div class="row-fields stack" [class.mount-cols]="v.type !== 'tmpfs'">
            <div class="cell">
              <label class="cell-label" [id]="id + '-type-label'">{{ locale.t('edit.form.mount.type.label') }}</label>
              <mat-form-field appearance="outline" subscriptSizing="dynamic" class="w-select">
                <mat-select [id]="id + '-type'" [formField]="row.type" [aria-labelledby]="id + '-type-label'"
                  [aria-describedby]="ids(id + '-type-err', describedBy) ?? ''">
                  @for (t of typeOptions(v); track t.value) { <mat-option [value]="t.value">{{ t.label }}</mat-option> }
                </mat-select>
              </mat-form-field>
              <app-edit-field-errors [field]="row.type" [errorId]="id + '-type-err'" [submitted]="sub" />
            </div>

            @switch (v.type) {
              @case ('volume') {
                <div class="cell">
                  <label class="cell-label" [for]="id + '-volumeName'">{{ locale.t('edit.form.mount.source.volume') }}</label>
                  <mat-form-field appearance="outline" subscriptSizing="dynamic">
                    <input matInput class="mono" [id]="id + '-volumeName'" [formField]="row.volumeName" autocomplete="off" spellcheck="false"
                      [attr.aria-invalid]="errorsVisible(row.volumeName, sub)" [attr.aria-describedby]="id + '-volumeName-help ' + id + '-volumeName-err'" />
                  </mat-form-field>
                  <p class="hint" [id]="id + '-volumeName-help'">{{ locale.t('edit.help.mount.source.volume') }}</p>
                  <app-edit-field-errors [field]="row.volumeName" [errorId]="id + '-volumeName-err'" [submitted]="sub" />
                </div>
              }
              @case ('tmpfs') {}
              @default {
                <div class="cell">
                  <label class="cell-label" [for]="id + '-bindSource'">{{ locale.t('edit.form.mount.source.bind') }}</label>
                  <mat-form-field appearance="outline" subscriptSizing="dynamic">
                    <input matInput class="mono" [id]="id + '-bindSource'" [formField]="row.bindSource" autocomplete="off" spellcheck="false"
                      [attr.aria-invalid]="errorsVisible(row.bindSource, sub)" [attr.aria-describedby]="id + '-bindSource-help ' + id + '-bindSource-err'" />
                  </mat-form-field>
                  <p class="hint" [id]="id + '-bindSource-help'">{{ locale.t('edit.help.mount.source.bind') }}</p>
                  <app-edit-field-errors [field]="row.bindSource" [errorId]="id + '-bindSource-err'" [submitted]="sub" />
                </div>
              }
            }

            <div class="cell">
              <label class="cell-label" [for]="id + '-target'">{{ locale.t('edit.form.mount.target.label') }}</label>
              <mat-form-field appearance="outline" subscriptSizing="dynamic">
                <input matInput class="mono" [id]="id + '-target'" [formField]="row.target" autocomplete="off" spellcheck="false"
                  [attr.aria-invalid]="errorsVisible(row.target, sub)" [attr.aria-describedby]="id + '-target-help ' + id + '-target-err'" />
              </mat-form-field>
              <p class="hint" [id]="id + '-target-help'">{{ locale.t('edit.help.mount.target') }}</p>
              <app-edit-field-errors [field]="row.target" [errorId]="id + '-target-err'" [submitted]="sub" />
            </div>

            @if (v.type === 'tmpfs') {
              <div class="cell">
                <label class="cell-label" [for]="id + '-tmpfsSize'">{{ locale.t('edit.form.mount.tmpfsSize.label') }}</label>
                <div class="inline">
                  <mat-form-field appearance="outline" subscriptSizing="dynamic" class="w-num">
                    <input matInput [id]="id + '-tmpfsSize'" type="number" step="any" [formField]="row.tmpfsSize.value"
                      [attr.aria-invalid]="errorsVisible(row.tmpfsSize.value, sub)" [attr.aria-describedby]="id + '-tmpfsSize-help ' + id + '-tmpfsSize-err'" />
                  </mat-form-field>
                  <mat-form-field appearance="outline" subscriptSizing="dynamic" class="unit">
                    <mat-select [formField]="row.tmpfsSize.unit" [aria-label]="locale.t('edit.form.mount.tmpfsSize.label')">
                      @for (u of units(v.tmpfsSize.unit); track u) { <mat-option [value]="u">{{ u }}</mat-option> }
                    </mat-select>
                  </mat-form-field>
                </div>
                <p class="hint" [id]="id + '-tmpfsSize-help'">{{ locale.t('edit.help.mount.tmpfsSize') }}</p>
                <app-edit-field-errors [field]="row.tmpfsSize.value" [errorId]="id + '-tmpfsSize-err'" [submitted]="sub" />
              </div>
              <div class="cell">
                <label class="cell-label" [for]="id + '-tmpfsMode'">{{ locale.t('edit.form.mount.tmpfsMode.label') }}</label>
                <mat-form-field appearance="outline" subscriptSizing="dynamic" class="w-num">
                  <input matInput class="mono" [id]="id + '-tmpfsMode'" inputmode="numeric" [formField]="row.tmpfsMode" autocomplete="off"
                    [attr.aria-invalid]="errorsVisible(row.tmpfsMode, sub)" [attr.aria-describedby]="id + '-tmpfsMode-help ' + id + '-tmpfsMode-err'" />
                </mat-form-field>
                <p class="hint" [id]="id + '-tmpfsMode-help'">{{ locale.t('edit.help.mount.tmpfsMode') }}</p>
                <app-edit-field-errors [field]="row.tmpfsMode" [errorId]="id + '-tmpfsMode-err'" [submitted]="sub" />
              </div>
            } @else {
              <div class="cell">
                <mat-checkbox [formField]="row.readOnly" [attr.aria-describedby]="id + '-readOnly-help'"
                  (change)="ctx().chooseReadOnly(id)">
                  {{ locale.t('edit.form.mount.readOnly.label') }}
                </mat-checkbox>
                <p class="hint" [id]="id + '-readOnly-help'">{{ locale.t('edit.help.mount.readOnly') }}</p>
              </div>
            }
          </div>
        </ng-template>
      </app-row-list>
      <app-edit-field-errors [field]="f.mounts" errorId="el-mounts-err" [submitted]="sub" />
    </section>
  `,
})
export class EditMounts {
  protected readonly locale = inject(LocaleService);
  readonly ctx = input.required<EditFormContext>();
  protected readonly errorsVisible = errorsVisible;
  protected readonly sameRow = sameRow;
  protected readonly keyOfMount = keyOf.mounts;
  protected readonly newMountRow = newMountRow;
  protected readonly max = EDIT_LIMITS.mounts;

  protected readonly rowError = computed(() => {
    const ctx = this.ctx();
    return (row: MountRow) => rowLevelError(ctx, this.locale, row.rowId);
  });

  protected readonly itemLabel = (row: MountRow, i: number) =>
    this.locale.format('edit.form.item.mount', { target: row.target || String(i + 1) });
  protected readonly removeLabel = (row: MountRow, i: number) =>
    this.locale.format('edit.row.mount.remove', { target: row.target || String(i + 1) });

  /** Bekannte Arten plus eine nicht darstellbare Art des Originals (z. B. npipe), damit sie sichtbar bleibt. */
  protected typeOptions(row: MountRow): { value: string; label: string }[] {
    const known = TYPES.map((t) => ({ value: t as string, label: this.locale.t(`edit.form.mount.type.${t}`) }));
    return known.some((t) => t.value === row.type) ? known : [...known, { value: row.type, label: row.type }];
  }

  /** MiB/GiB; krumme Werte behalten ihre Einheit (B/KiB) als zusätzliche Option. */
  protected units(current: ByteUnit): ByteUnit[] {
    return current === 'MiB' || current === 'GiB' ? ['MiB', 'GiB'] : [current, 'MiB', 'GiB'];
  }

  protected summary(row: MountRow): string {
    const source = row.type === 'volume' ? row.volumeName : row.type === 'tmpfs' ? '' : row.bindSource;
    const parts = [`${row.type} ${source ? source + ' → ' : ''}${row.target || '—'}`];
    if (row.type !== 'tmpfs' && row.readOnly) parts.push(this.locale.t('edit.form.mount.readOnly.label'));
    if (row.type === 'tmpfs' && row.tmpfsSize.value !== null) parts.push(`${row.tmpfsSize.value} ${row.tmpfsSize.unit}`);
    return parts.join(' · ');
  }

  protected ids(...parts: (string | null)[]): string | null {
    return parts.filter(Boolean).join(' ') || null;
  }
}
