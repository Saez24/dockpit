import { Component, computed, inject, input } from '@angular/core';
import { FormField } from '@angular/forms/signals';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MatSelectModule } from '@angular/material/select';
import { MatSlideToggleModule } from '@angular/material/slide-toggle';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { RowEditor, RowList } from '../../../../shared/row-list/row-list';
import { EditFieldErrors, errorsVisible, messageText, rowLevelError } from '../edit-field-errors';
import { type EditFormContext, keyOf, sameRow } from '../edit-form';
import { type PortRow, newPortRow } from '../edit-spec.mapper';
import { EDIT_LIMITS } from '../edit-spec.validators';
import { EditSectionHead } from '../edit-section-head';

/** Ports: kompakte Zeilen und `publishAllPorts` (Spec §4.4). */
@Component({
  selector: 'app-edit-ports',
  imports: [FormField, MatFormFieldModule, MatInputModule, MatSelectModule, MatSlideToggleModule, RowList, RowEditor, EditFieldErrors, EditSectionHead],
  template: `
    @let f = ctx().form;
    @let sub = ctx().submitted();
    @let ro = ctx().readOnly;
    <section aria-labelledby="es-ports">
      <app-edit-section-head [resetMode]="ctx().resetMode" headingId="es-ports" [title]="locale.t('edit.form.section.ports')"
        [changes]="ctx().changes().ports" [readOnly]="ro" (reset)="ctx().reset('ports')" />
      @for (hint of hints(); track $index) { <p class="hint notice" role="note">{{ hint }}</p> }

      <!-- Einstellung für den ganzen Abschnitt vorn, Einzelheiten danach (Spec §13.5). -->
      @let publishChanged = ctx().model().publishAllPorts !== ctx().initial.publishAllPorts;
      <div class="field-row" [class.is-changed]="ctx().marks && (publishChanged)">
        <span class="label" id="ef-publishAllPorts-label">{{ locale.t('edit.form.port.publishAll.group') }}</span>
        <div class="field">
          <mat-slide-toggle id="ef-publishAllPorts" [formField]="f.publishAllPorts"
            aria-labelledby="ef-publishAllPorts-label ef-publishAllPorts-text" aria-describedby="ef-publishAllPorts-help">
            <span id="ef-publishAllPorts-text">{{ locale.t('edit.form.port.publishAll.label') }}</span>
          </mat-slide-toggle>
          <p class="hint" id="ef-publishAllPorts-help">{{ locale.t('edit.help.port.publishAll') }}</p>
        </div>
        @if (ctx().marks && (publishChanged)) { <span class="visually-hidden">{{ changedText('edit.form.port.publishAll.group') }}</span> }
      </div>

      <div class="field-row">
        <span class="label" id="el-ports-label">{{ locale.t('edit.form.ports.list.label') }}</span>
        <!-- Fokusziel der Fehlerübersicht (Liste): erstes Feld bzw. „Port hinzufügen“. -->
        <div class="field" id="el-ports">
          <app-row-list labelledBy="el-ports-label" columnTemplate="6rem 7rem minmax(8rem, 1fr) 6rem"
            [columns]="columns()" [items]="f.ports" [original]="ctx().marks ? ctx().initial.ports : null" [equals]="sameRow" [keyOf]="keyOfPort"
            [newRow]="newPortRow" [itemLabel]="itemLabel" [removeLabel]="removeLabel" [max]="max" [readOnly]="ro"
            [rowError]="rowError()" [addLabel]="locale.t('edit.form.ports.add')" [emptyText]="locale.t('edit.form.ports.empty')">
            <ng-template [appRowEditor]="f.ports" let-row let-v="value" let-label="label" let-describedBy="describedBy">
              @let id = v.rowId;
              <div class="cell">
                <span class="cell-label card-only" aria-hidden="true">{{ locale.t('edit.form.port.container.label') }}</span>
                <mat-form-field appearance="outline" subscriptSizing="dynamic">
                  <input matInput [id]="id + '-containerPort'" type="number" step="1" inputmode="numeric"
                    [formField]="row.containerPort" [attr.aria-label]="fieldLabel('edit.form.port.container.label', label)"
                    [attr.aria-invalid]="errorsVisible(row.containerPort, sub)" [attr.aria-describedby]="ids(id + '-containerPort-err', describedBy)" />
                </mat-form-field>
                <app-edit-field-errors [field]="row.containerPort" [errorId]="id + '-containerPort-err'" [submitted]="sub" />
              </div>
              <div class="cell">
                <span class="cell-label card-only" aria-hidden="true">{{ locale.t('edit.form.port.protocol.label') }}</span>
                <mat-form-field appearance="outline" subscriptSizing="dynamic">
                  <!-- Inputs statt attr.: das Host-Binding von mat-select überschreibt aria-label/-describedby (4.1.2). -->
                  <mat-select [id]="id + '-protocol'" [formField]="row.protocol" [aria-label]="fieldLabel('edit.form.port.protocol.label', label)"
                    [aria-describedby]="id + '-protocol-err'">
                    @for (p of protocols(v.protocol); track p) { <mat-option [value]="p">{{ p.toUpperCase() }}</mat-option> }
                  </mat-select>
                </mat-form-field>
                <app-edit-field-errors [field]="row.protocol" [errorId]="id + '-protocol-err'" [submitted]="sub" />
              </div>
              <div class="cell">
                <span class="cell-label card-only" aria-hidden="true">{{ locale.t('edit.form.port.hostIp.label') }}</span>
                <mat-form-field appearance="outline" subscriptSizing="dynamic">
                  <input matInput class="mono" [id]="id + '-hostIp'" [formField]="row.hostIp" autocomplete="off" spellcheck="false"
                    [attr.aria-label]="fieldLabel('edit.form.port.hostIp.label', label)"
                    [attr.aria-invalid]="errorsVisible(row.hostIp, sub)" [attr.aria-describedby]="ids(id + '-hostIp-err', listHelp())" />
                </mat-form-field>
                <app-edit-field-errors [field]="row.hostIp" [errorId]="id + '-hostIp-err'" [submitted]="sub" />
              </div>
              <div class="cell">
                <span class="cell-label card-only" aria-hidden="true">{{ locale.t('edit.form.port.hostPort.label') }}</span>
                <mat-form-field appearance="outline" subscriptSizing="dynamic">
                  <input matInput [id]="id + '-hostPort'" type="number" step="1" inputmode="numeric"
                    [formField]="row.hostPort" [attr.aria-label]="fieldLabel('edit.form.port.hostPort.label', label)"
                    [attr.aria-invalid]="errorsVisible(row.hostPort, sub)" [attr.aria-describedby]="ids(id + '-hostPort-err', listHelp())" />
                </mat-form-field>
                <app-edit-field-errors [field]="row.hostPort" [errorId]="id + '-hostPort-err'" [submitted]="sub" />
              </div>
            </ng-template>
          </app-row-list>
          <!-- Nur bei mindestens einer Zeile, verknüpft über aria-describedby von Host-IP und Host-Port. -->
          @if (listHelp(); as helpId) { <p class="hint" [id]="helpId">{{ locale.t('edit.help.ports.list') }}</p> }
          <app-edit-field-errors [field]="f.ports" errorId="el-ports-err" [submitted]="sub" />
        </div>
      </div>
    </section>
  `,
})
export class EditPorts {
  protected readonly locale = inject(LocaleService);
  readonly ctx = input.required<EditFormContext>();
  protected readonly errorsVisible = errorsVisible;
  protected readonly sameRow = sameRow;
  protected readonly keyOfPort = keyOf.ports;
  protected readonly newPortRow = newPortRow;
  protected readonly max = EDIT_LIMITS.ports;

  /** Id des Listenhinweises, solange Zeilen da sind; sonst `null` (kein verwaister Hinweis). */
  protected readonly listHelp = computed(() => (this.ctx().model().ports.length ? 'el-ports-help' : null));

  protected readonly columns = computed(() => [
    this.locale.t('edit.form.port.container.label'), this.locale.t('edit.form.port.protocol.label'),
    this.locale.t('edit.form.port.hostIp.label'), this.locale.t('edit.form.port.hostPort.label'),
  ]);

  /** Hinweise ohne Blocker, z. B. Ports im Host-Netzwerk (Entscheidung 1 der Copy-Spec). */
  protected readonly hints = computed(() => this.ctx().hints()
    .filter((h) => h.target.section === 'ports')
    .map((h) => messageText(this.locale, h.messageKey, h.params)));

  protected readonly rowError = computed(() => {
    const ctx = this.ctx();
    return (row: PortRow) => rowLevelError(ctx, this.locale, row.rowId);
  });

  private portName(row: PortRow, i: number): string {
    return row.containerPort === null ? String(i + 1) : `${row.containerPort}/${row.protocol}`;
  }

  protected readonly itemLabel = (row: PortRow, i: number) => this.locale.format('edit.form.item.port', { port: this.portName(row, i) });
  protected readonly removeLabel = (row: PortRow, i: number) => this.locale.format('edit.row.port.remove', { port: this.portName(row, i) });

  protected protocols(current: string): string[] {
    const known = ['tcp', 'udp', 'sctp'];
    return known.includes(current) ? known : [...known, current];
  }

  protected changedText(labelKey: string): string {
    return this.locale.format('edit.form.changed.aria', { field: this.locale.t(labelKey) });
  }

  protected fieldLabel(key: string, row: string): string {
    return `${this.locale.t(key)} · ${row}`;
  }

  protected ids(...parts: (string | null)[]): string | null {
    return parts.filter(Boolean).join(' ') || null;
  }
}
