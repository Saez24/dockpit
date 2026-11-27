import { Component, computed, inject, input } from '@angular/core';
import { FieldTree, FormField } from '@angular/forms/signals';
import { MatButtonToggleModule } from '@angular/material/button-toggle';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { RowEditor, RowList, RowSummary } from '../../../../shared/row-list/row-list';
import { EditFieldErrors, errorsVisible, rowLevelError } from '../edit-field-errors';
import { type EditFormContext, keyOf, sameRow } from '../edit-form';
import { type NetworkRow, type ValueRow, newNetworkRow, newValueRow } from '../edit-spec.mapper';
import { EDIT_LIMITS } from '../edit-spec.validators';
import { EditSectionHead } from '../edit-section-head';

const MODES = ['bridge', 'none', 'custom', 'host'] as const;

/** Netzwerk: Modus und (bei „Eigene Netzwerke“) Anhänge mit Adressen und Aliasen (Spec §4.2). */
@Component({
  selector: 'app-edit-network',
  imports: [FormField, MatButtonToggleModule, MatFormFieldModule, MatInputModule, RowList, RowEditor, RowSummary, EditFieldErrors, EditSectionHead],
  template: `
    @let f = ctx().form;
    @let m = ctx().model();
    @let sub = ctx().submitted();
    @let ro = ctx().readOnly;
    <section aria-labelledby="es-network">
      <app-edit-section-head headingId="es-network" [title]="locale.t('edit.form.section.network')"
        [changes]="ctx().changes().network" [readOnly]="ro" (reset)="ctx().reset('network')" />

      <div class="field-row" [class.is-changed]="m.network.mode !== ctx().initial.network.mode">
        <span class="label" id="ef-network-mode-label">{{ locale.t('edit.form.network.mode.label') }}</span>
        <div class="field">
          <mat-button-toggle-group id="ef-network-mode" [formField]="f.network.mode" aria-labelledby="ef-network-mode-label"
            aria-describedby="ef-network-mode-help ef-network-mode-err" (change)="modeChanged($event.value)">
            @for (mode of modes(); track mode.value) {
              <mat-button-toggle [value]="mode.value">{{ mode.label }}</mat-button-toggle>
            }
          </mat-button-toggle-group>
          <p class="hint" id="ef-network-mode-help">{{ modeHelp() }}</p>
          <app-edit-field-errors [field]="f.network.mode" errorId="ef-network-mode-err" [submitted]="sub" />
        </div>
      </div>

      @if (m.network.mode === 'custom' || m.network.networks.length) {
        <h4 id="el-network-networks" tabindex="-1">{{ locale.t('edit.form.network.list.label') }}</h4>
        <app-row-list mode="expandable" labelledBy="el-network-networks"
          [items]="f.network.networks" [original]="ctx().initial.network.networks" [equals]="sameRow"
          [keyOf]="keyOfNetwork" [newRow]="newNetworkRow" [itemLabel]="itemLabel" [removeLabel]="removeLabel"
          [max]="max" [readOnly]="ro" [rowError]="rowError()"
          [addLabel]="locale.t('edit.form.network.add')" [emptyText]="locale.t('edit.form.network.empty')">
          <ng-template [appRowSummary]="f.network.networks" let-v="value">
            {{ v.name || '—' }}@if (v.ipv4Address) { · {{ v.ipv4Address }} }@if (v.ipv6Address) { · {{ v.ipv6Address }} }
          </ng-template>
          <ng-template [appRowEditor]="f.network.networks" let-row let-v="value" let-label="label" let-describedBy="describedBy">
            <div class="row-fields stack">
              @for (fld of textFields; track fld.key) {
                <div class="cell">
                  <label class="cell-label" [for]="v.rowId + '-' + fld.key">{{ locale.t(fld.label) }}</label>
                  <mat-form-field appearance="outline" subscriptSizing="dynamic">
                    <input matInput class="mono" [id]="v.rowId + '-' + fld.key" [formField]="row[fld.key]" autocomplete="off" spellcheck="false"
                      [attr.aria-invalid]="errorsVisible(row[fld.key], sub)"
                      [attr.aria-describedby]="ids(fld.help ? v.rowId + '-' + fld.key + '-help' : '', v.rowId + '-' + fld.key + '-err', fld.key === 'name' ? describedBy : '')" />
                  </mat-form-field>
                  @if (fld.help) { <p class="hint" [id]="v.rowId + '-' + fld.key + '-help'">{{ locale.t(fld.help) }}</p> }
                  <app-edit-field-errors [field]="row[fld.key]" [errorId]="v.rowId + '-' + fld.key + '-err'" [submitted]="sub" />
                </div>
              }
              <div class="cell">
                <h5 class="cell-label" [id]="v.rowId + '-aliases'" tabindex="-1">{{ locale.t('edit.form.network.aliases.label') }}</h5>
                <app-row-list [items]="row.aliases" [newRow]="newAlias" [itemLabel]="aliasLabel" [removeLabel]="aliasRemove"
                  [max]="maxAliases" [readOnly]="ro" [labelledBy]="v.rowId + '-aliases'"
                  [addLabel]="locale.t('edit.form.network.alias.add')" [emptyText]="locale.t('edit.form.network.aliases.empty')">
                  <ng-template [appRowEditor]="row.aliases" let-alias let-av="value" let-alabel="label">
                    <mat-form-field appearance="outline" subscriptSizing="dynamic">
                      <input matInput class="mono" [id]="av.rowId + '-value'" [formField]="alias.value" [attr.aria-label]="alabel"
                        autocomplete="off" spellcheck="false" />
                    </mat-form-field>
                  </ng-template>
                </app-row-list>
                <p class="hint">{{ locale.t('edit.help.network.aliases') }}</p>
                <app-edit-field-errors [field]="row.aliases" [errorId]="v.rowId + '-aliases-err'" [submitted]="sub" />
              </div>
            </div>
          </ng-template>
        </app-row-list>
        <app-edit-field-errors [field]="f.network.networks" errorId="el-network-networks-err" [submitted]="sub" />
      }
    </section>
  `,
})
export class EditNetwork {
  protected readonly locale = inject(LocaleService);
  readonly ctx = input.required<EditFormContext>();
  protected readonly errorsVisible = errorsVisible;
  protected readonly sameRow = sameRow;
  protected readonly keyOfNetwork = keyOf.networks;
  protected readonly newNetworkRow = newNetworkRow;
  protected readonly newAlias = () => newValueRow();
  protected readonly max = EDIT_LIMITS.networks;
  protected readonly maxAliases = EDIT_LIMITS.aliases;
  protected readonly textFields = [
    { key: 'name', label: 'edit.form.network.name.label', help: '' },
    { key: 'ipv4Address', label: 'edit.form.network.ipv4.label', help: 'edit.help.network.ipv4' },
    { key: 'ipv6Address', label: 'edit.form.network.ipv6.label', help: 'edit.help.network.ipv6' },
    { key: 'macAddress', label: 'edit.form.network.mac.label', help: 'edit.help.network.mac' },
  ] as const;

  /** Netzwerke, die beim Wechsel weg von „custom“ ausgeblendet wurden (bis zum Schließen gemerkt). */
  private stash: NetworkRow[] = [];

  protected readonly modes = computed(() => {
    const known: { value: string; label: string }[] = MODES.map((m) => ({ value: m, label: this.locale.t(`edit.form.network.mode.${m}`) }));
    const current = this.ctx().initial.network.mode;
    return known.some((m) => m.value === current) ? known : [...known, { value: current, label: current }];
  });

  protected readonly modeHelp = computed(() => {
    const key = `edit.help.network.mode.${this.ctx().model().network.mode}`;
    return this.locale.has(key) ? this.locale.t(key) : '';
  });

  protected readonly rowError = computed(() => {
    const ctx = this.ctx();
    return (row: NetworkRow) => rowLevelError(ctx, this.locale, row.rowId);
  });

  protected readonly itemLabel = (row: NetworkRow, i: number) =>
    this.locale.format('edit.form.item.network', { name: row.name || String(i + 1) });
  protected readonly removeLabel = (row: NetworkRow, i: number) =>
    this.locale.format('edit.row.network.remove', { name: row.name || String(i + 1) });
  protected readonly aliasLabel = (row: ValueRow, i: number) =>
    this.locale.format('edit.form.item.alias', { alias: row.value || String(i + 1) });
  protected readonly aliasRemove = (row: ValueRow, i: number) =>
    this.locale.format('edit.row.alias.remove', { alias: row.value || String(i + 1) });

  protected ids(...parts: (string | null)[]): string | null {
    return parts.filter(Boolean).join(' ') || null;
  }

  protected modeChanged(mode: string): void {
    const field: FieldTree<NetworkRow[]> = this.ctx().form.network.networks;
    const rows = field().value();
    if (mode !== 'custom' && rows.length) {
      this.stash = rows;
      field().value.set([]);
    } else if (mode === 'custom' && !rows.length && this.stash.length) {
      field().value.set(this.stash);
      this.stash = [];
    }
  }
}

