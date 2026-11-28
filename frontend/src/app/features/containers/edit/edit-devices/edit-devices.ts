import { Component, computed, inject, input } from '@angular/core';
import { FormField } from '@angular/forms/signals';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MatSelectModule } from '@angular/material/select';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { RowEditor, RowList } from '../../../../shared/row-list/row-list';
import { EditFieldErrors, errorsVisible, rowLevelError } from '../edit-field-errors';
import { type EditFormContext, keyOf, sameRow } from '../edit-form';
import { type DeviceRow, newDeviceRow } from '../edit-spec.mapper';
import { EDIT_LIMITS } from '../edit-spec.validators';
import { EditSectionHead } from '../edit-section-head';

/**
 * Vorschläge im Rahmen von `deviceShape` (policy.go): `/dev/dri`, `/dev/dri/renderD<N>`,
 * `/dev/dri/card<N>`, `/dev/net/tun`. Freie Eingabe bleibt möglich; der Client-Validator
 * prüft die Form, der Server die Freigabe auf dem Host.
 */
export const DEVICE_SUGGESTIONS = ['/dev/dri', '/dev/dri/renderD128', '/dev/dri/card0', '/dev/net/tun'] as const;

const PERMISSIONS = [
  { value: 'rw', key: 'edit.form.device.perm.rw' },
  { value: 'r', key: 'edit.form.device.perm.r' },
  { value: 'w', key: 'edit.form.device.perm.w' },
] as const;

/** Geräte (Spec §4.7): Host-Pfad (= Pfad im Container) und Rechte. */
@Component({
  selector: 'app-edit-devices',
  imports: [FormField, MatFormFieldModule, MatInputModule, MatSelectModule, RowList, RowEditor, EditFieldErrors, EditSectionHead],
  template: `
    @let f = ctx().form;
    @let sub = ctx().submitted();
    @let ro = ctx().readOnly;
    <section aria-labelledby="es-devices">
      <app-edit-section-head [resetMode]="ctx().resetMode" headingId="es-devices" [title]="locale.t('edit.form.section.devices')"
        [changes]="ctx().changes().devices" [readOnly]="ro" (reset)="ctx().reset('devices')" />
      <datalist id="edit-device-options">
        @for (d of suggestions; track d) { <option [value]="d"></option> }
      </datalist>
      <span id="el-devices" tabindex="-1"></span>
      <app-row-list labelledBy="es-devices" columnTemplate="minmax(10rem, 2fr) minmax(9rem, 1fr)"
        [columns]="columns()" [items]="f.devices" [original]="ctx().marks ? ctx().initial.devices : null" [equals]="sameRow" [keyOf]="keyOfDevice"
        [newRow]="newDeviceRow" [itemLabel]="itemLabel" [removeLabel]="removeLabel" [max]="max" [readOnly]="ro"
        [rowError]="rowError()" [addLabel]="locale.t('edit.form.devices.add')" [emptyText]="locale.t('edit.form.devices.empty')">
        <ng-template [appRowEditor]="f.devices" let-row let-v="value" let-label="label" let-describedBy="describedBy">
          @let id = v.rowId;
          <div class="cell">
            <span class="cell-label card-only" aria-hidden="true">{{ locale.t('edit.form.device.path.label') }}</span>
            <mat-form-field appearance="outline" subscriptSizing="dynamic">
              <input matInput class="mono" [id]="id + '-path'" list="edit-device-options" [formField]="row.path" autocomplete="off" spellcheck="false"
                [attr.aria-label]="fieldLabel('edit.form.device.path.label', label)"
                [attr.aria-invalid]="errorsVisible(row.path, sub)" [attr.aria-describedby]="ids(id + '-path-err', describedBy, 'edit-devices-help')" />
            </mat-form-field>
            <app-edit-field-errors [field]="row.path" [errorId]="id + '-path-err'" [submitted]="sub" />
          </div>
          <div class="cell">
            <span class="cell-label card-only" aria-hidden="true">{{ locale.t('edit.form.device.permissions.label') }}</span>
            <mat-form-field appearance="outline" subscriptSizing="dynamic">
              <mat-select [id]="id + '-permissions'" [formField]="row.permissions"
                [attr.aria-label]="fieldLabel('edit.form.device.permissions.label', label)" [attr.aria-describedby]="id + '-permissions-err'">
                @for (p of permissions(v.permissions); track p.value) { <mat-option [value]="p.value">{{ p.label }}</mat-option> }
              </mat-select>
            </mat-form-field>
            <app-edit-field-errors [field]="row.permissions" [errorId]="id + '-permissions-err'" [submitted]="sub" />
          </div>
        </ng-template>
      </app-row-list>
      <p class="hint" id="edit-devices-help">{{ locale.t('edit.help.device.path') }} {{ suggestionText }}</p>
      <app-edit-field-errors [field]="f.devices" errorId="el-devices-err" [submitted]="sub" />
    </section>
  `,
})
export class EditDevices {
  protected readonly locale = inject(LocaleService);
  readonly ctx = input.required<EditFormContext>();
  protected readonly errorsVisible = errorsVisible;
  protected readonly sameRow = sameRow;
  protected readonly keyOfDevice = keyOf.devices;
  protected readonly newDeviceRow = newDeviceRow;
  protected readonly max = EDIT_LIMITS.devices;
  protected readonly suggestions = DEVICE_SUGGESTIONS;
  /** Formen als Literal (Pfade sind nicht übersetzbar). */
  protected readonly suggestionText = '/dev/dri, /dev/dri/renderD<N>, /dev/dri/card<N>, /dev/net/tun';

  protected readonly columns = computed(() => [
    this.locale.t('edit.form.device.path.label'), this.locale.t('edit.form.device.permissions.label'),
  ]);

  protected readonly rowError = computed(() => {
    const ctx = this.ctx();
    return (row: DeviceRow) => rowLevelError(ctx, this.locale, row.rowId);
  });

  protected readonly itemLabel = (row: DeviceRow, i: number) => this.locale.format('edit.form.item.device', { path: row.path || String(i + 1) });
  protected readonly removeLabel = (row: DeviceRow, i: number) => this.locale.format('edit.row.device.remove', { path: row.path || String(i + 1) });

  protected permissions(current: string): { value: string; label: string }[] {
    const known = PERMISSIONS.map((p) => ({ value: p.value as string, label: this.locale.t(p.key) }));
    return known.some((p) => p.value === current) ? known : [...known, { value: current, label: current }];
  }

  protected fieldLabel(key: string, row: string): string {
    return `${this.locale.t(key)} · ${row}`;
  }

  protected ids(...parts: (string | null)[]): string | null {
    return parts.filter(Boolean).join(' ') || null;
  }
}
