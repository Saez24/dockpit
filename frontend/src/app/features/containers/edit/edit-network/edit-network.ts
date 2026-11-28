import { DOCUMENT } from '@angular/common';
import { Component, Injector, afterNextRender, computed, inject, input } from '@angular/core';
import { FieldTree, FormField } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { MatButtonToggleModule } from '@angular/material/button-toggle';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MatSelectModule } from '@angular/material/select';
import type { DockerNetwork } from '../../../../core/api/types';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { ROW_LIST_ANNOUNCER, RowEditor, RowList } from '../../../../shared/row-list/row-list';
import { EditFieldErrors, errorsVisible, rowLevelError } from '../edit-field-errors';
import { type EditFormContext, keyOf, sameRow } from '../edit-form';
import { type NetworkRow, type ValueRow, newNetworkRow, newValueRow } from '../edit-spec.mapper';
import { EDIT_LIMITS } from '../edit-spec.validators';
import { EditSectionHead } from '../edit-section-head';

const MODES = ['bridge', 'none', 'custom', 'host'] as const;

/** Modi ohne eigene Netzwerke: Zeile „IP-Adresse“ mit Wert und Begründung (Spec §13.4). */
const FIXED_IP = {
  bridge: { value: 'edit.form.network.fixedIp.value.bridge', help: 'edit.help.network.fixedIp.bridge' },
  host: { value: 'edit.form.network.fixedIp.value.host', help: 'edit.help.network.fixedIp.host' },
  none: { value: 'edit.form.network.fixedIp.value.none', help: 'edit.help.network.fixedIp.none' },
} as const;

/** Wählbares Docker-Netzwerk mit Subnetz je Adressfamilie (aus `GET /api/docker/networks`, Spec §13.4). */
export interface NetworkChoice {
  name: string;
  ipv4Subnet?: string;
  ipv6Subnet?: string;
}

/** Nur bearbeitbare Netzwerke werden angeboten; Subnetz je Familie aus dem ersten passenden IPAM-Eintrag. */
export function networkChoices(list: readonly DockerNetwork[]): NetworkChoice[] {
  return list.filter((n) => n.editable).map((n) => ({
    name: n.name,
    ipv4Subnet: n.ipam.find((i) => !i.subnet.includes(':'))?.subnet,
    ipv6Subnet: n.ipam.find((i) => i.subnet.includes(':'))?.subnet,
  }));
}

/**
 * Netzwerk (Spec §4.2, §13.4): Modus; bei „Eigene Netzwerke“ je Netzwerk ein offener Block mit
 * Name, IPv4, IPv6, MAC und Aliasen. Bei Bridge/Host/Kein Netzwerk erklärt „IP-Adresse“, warum es
 * keine feste Adresse gibt.
 */
@Component({
  selector: 'app-edit-network',
  imports: [FormField, MatButton, MatButtonToggleModule, MatFormFieldModule, MatInputModule, MatSelectModule, RowList, RowEditor, EditFieldErrors, EditSectionHead],
  template: `
    @let f = ctx().form;
    @let m = ctx().model();
    @let sub = ctx().submitted();
    @let ro = ctx().readOnly;
    <section aria-labelledby="es-network">
      <app-edit-section-head [resetMode]="ctx().resetMode" headingId="es-network" [title]="locale.t('edit.form.section.network')"
        [changes]="ctx().changes().network" [readOnly]="ro" (reset)="ctx().reset('network')" />

      <div class="field-row" [class.is-changed]="ctx().marks && (m.network.mode !== ctx().initial.network.mode)">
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
        <!-- Fokusziel der Fehlerübersicht (Liste): erstes Feld bzw. „Netzwerk verbinden“. -->
        <div id="el-network-networks">
          <app-row-list mode="block" labelledBy="es-network"
            [items]="f.network.networks" [original]="ctx().marks ? ctx().initial.network.networks : null" [equals]="sameRow"
            [keyOf]="keyOfNetwork" [newRow]="newNetworkRow" [itemLabel]="itemLabel" [removeLabel]="removeLabel"
            [removeText]="locale.t('edit.form.network.detach')" [max]="max" [readOnly]="ro" [rowError]="rowError()"
            [addLabel]="locale.t(m.network.networks.length ? 'edit.form.network.addMore' : 'edit.form.network.add')"
            [emptyText]="locale.t('edit.form.network.empty')">
            <ng-template [appRowEditor]="f.network.networks" let-row let-v="value" let-state="state" let-describedBy="describedBy">
              @let id = v.rowId;
              @let nets = networks();
              @let nameHelp = nameHint(v.name);
              <div class="field-row">
                <span class="label">
                  <label [id]="id + '-name-label'" [attr.for]="nets?.length ? null : id + '-name'">{{ locale.t('edit.form.network.name.label') }}</label>
                  @if (state === 'new' || state === 'removed') { <span class="badge">{{ locale.t(state === 'new' ? 'edit.row.state.new' : 'edit.row.state.removed') }}</span> }
                </span>
                <div class="field">
                  @if (nets?.length) {
                    <!-- Auswahl aus GET /api/docker/networks; ein unbekannter Name bleibt als Option erhalten. -->
                    <mat-form-field appearance="outline" subscriptSizing="dynamic" class="w-select">
                      <mat-select class="mono" [id]="id + '-name'" [formField]="row.name" [aria-labelledby]="id + '-name-label'"
                        [aria-describedby]="ids(nameHelp ? id + '-name-help' : '', id + '-name-err', describedBy) ?? ''">
                        @for (n of nameOptions(v.name); track n) { <mat-option [value]="n">{{ n }}</mat-option> }
                      </mat-select>
                    </mat-form-field>
                  } @else {
                    <mat-form-field appearance="outline" subscriptSizing="dynamic" class="w-mid">
                      <input matInput class="mono" [id]="id + '-name'" [formField]="row.name" autocomplete="off" spellcheck="false"
                        [attr.aria-invalid]="errorsVisible(row.name, sub)"
                        [attr.aria-describedby]="ids(nameHelp ? id + '-name-help' : '', id + '-name-err', describedBy)" />
                    </mat-form-field>
                  }
                  @if (nameHelp) { <p class="hint" [id]="id + '-name-help'">{{ nameHelp }}</p> }
                  <app-edit-field-errors [field]="row.name" [errorId]="id + '-name-err'" [submitted]="sub" />
                </div>
              </div>
              @for (fld of addressFields; track fld.key) {
                <div class="field-row">
                  <label [for]="id + '-' + fld.key">{{ locale.t(fld.label) }}</label>
                  <div class="field">
                    <mat-form-field appearance="outline" subscriptSizing="dynamic" [class]="fld.width">
                      <input matInput class="mono" [id]="id + '-' + fld.key" [formField]="row[fld.key]" [placeholder]="fld.placeholder"
                        [attr.inputmode]="fld.inputmode" autocomplete="off" autocapitalize="off" spellcheck="false"
                        [attr.aria-invalid]="errorsVisible(row[fld.key], sub)"
                        [attr.aria-describedby]="id + '-' + fld.key + '-help ' + id + '-' + fld.key + '-err'" />
                    </mat-form-field>
                    <p class="hint" [id]="id + '-' + fld.key + '-help'">{{ addressHelp(fld.key, v.name) }}</p>
                    <app-edit-field-errors [field]="row[fld.key]" [errorId]="id + '-' + fld.key + '-err'" [submitted]="sub" />
                  </div>
                </div>
              }
              <div class="field-row">
                <span class="label" [id]="id + '-aliases'" tabindex="-1">{{ locale.t('edit.form.network.aliases.label') }}</span>
                <div class="field">
                  <app-row-list [items]="row.aliases" [newRow]="newAlias" [itemLabel]="aliasLabel" [removeLabel]="aliasRemove"
                    [max]="maxAliases" [readOnly]="ro" [labelledBy]="id + '-aliases'"
                    [addLabel]="locale.t('edit.form.network.alias.add')" [emptyText]="locale.t('edit.form.network.aliases.empty')">
                    <ng-template [appRowEditor]="row.aliases" let-alias let-av="value" let-alabel="label">
                      <mat-form-field appearance="outline" subscriptSizing="dynamic" class="w-mid">
                        <input matInput class="mono" [id]="av.rowId + '-value'" [formField]="alias.value" [attr.aria-label]="alabel"
                          autocomplete="off" spellcheck="false" />
                      </mat-form-field>
                    </ng-template>
                  </app-row-list>
                  <p class="hint">{{ locale.t('edit.help.network.aliases') }}</p>
                  <app-edit-field-errors [field]="row.aliases" [errorId]="id + '-aliases-err'" [submitted]="sub" />
                </div>
              </div>
            </ng-template>
          </app-row-list>
          <app-edit-field-errors [field]="f.network.networks" errorId="el-network-networks-err" [submitted]="sub" />
        </div>
      } @else if (fixedIp(); as fixed) {
        <div class="field-row">
          <span class="label" id="ef-network-ip-label">{{ locale.t('edit.form.network.fixedIp.label') }}</span>
          <div class="field" role="group" aria-labelledby="ef-network-ip-label" aria-describedby="ef-network-ip-help">
            <p class="value">{{ locale.t(fixed.value) }}</p>
            <p class="hint" id="ef-network-ip-help">{{ locale.t(fixed.help) }}</p>
            @if (m.network.mode === 'bridge' && !ro) {
              <button matButton type="button" class="use-custom" data-action="use-custom" (click)="useCustom()">
                {{ locale.t('edit.form.network.fixedIp.useCustom') }}
              </button>
            }
          </div>
        </div>
      }
    </section>
  `,
})
export class EditNetwork {
  protected readonly locale = inject(LocaleService);
  private readonly injector = inject(Injector);
  private readonly document = inject(DOCUMENT);
  private readonly announce = inject(ROW_LIST_ANNOUNCER, { optional: true });
  readonly ctx = input.required<EditFormContext>();
  protected readonly errorsVisible = errorsVisible;
  protected readonly sameRow = sameRow;
  protected readonly keyOfNetwork = keyOf.networks;
  protected readonly newNetworkRow = newNetworkRow;
  protected readonly newAlias = () => newValueRow();
  protected readonly max = EDIT_LIMITS.networks;
  protected readonly maxAliases = EDIT_LIMITS.aliases;
  protected readonly addressFields = [
    { key: 'ipv4Address', label: 'edit.form.network.ipv4.label', width: 'w-addr', placeholder: '172.20.0.10', inputmode: 'decimal' },
    { key: 'ipv6Address', label: 'edit.form.network.ipv6.label', width: 'w-addr6', placeholder: 'fd00::10', inputmode: null },
    { key: 'macAddress', label: 'edit.form.network.mac.label', width: 'w-addr', placeholder: '02:42:ac:14:00:0a', inputmode: null },
  ] as const;

  /** Wählbare Netzwerke samt Subnetz; `null` = (noch) unbekannt → Freitext wie bisher. */
  readonly networks = input<readonly NetworkChoice[] | null>(null);
  /** Netzwerkliste konnte nicht geladen werden: Freitext mit dezentem Hinweis. */
  readonly networksFailed = input(false);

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

  /** Wert und Begründung der Zeile „IP-Adresse“ für Bridge, Host und Kein Netzwerk; sonst `null`. */
  protected readonly fixedIp = computed(() => {
    const mode = this.ctx().model().network.mode;
    return Object.hasOwn(FIXED_IP, mode) ? FIXED_IP[mode as keyof typeof FIXED_IP] : null;
  });

  /** Optionen der Auswahl: wählbare Netzwerke plus ein unbekannter aktueller Name. */
  protected nameOptions(current: string): string[] {
    const names = (this.networks() ?? []).map((n) => n.name);
    return current && !names.includes(current) ? [current, ...names] : names;
  }

  /** Hinweis unter „Netzwerk“: Liste fehlt, ist leer oder kennt den Namen nicht; sonst `''`. */
  protected nameHint(name: string): string {
    if (this.networksFailed()) return this.locale.t('edit.help.network.listUnavailable');
    const nets = this.networks();
    if (!nets) return '';
    if (!nets.length) return this.locale.t('edit.form.network.noneAvailable');
    return name && !nets.some((n) => n.name === name) ? this.locale.t('edit.help.network.unknown') : '';
  }

  /**
   * Hinweis unter IPv4/IPv6/MAC. Mit bekanntem Netzwerk nennt er das Subnetz der Familie bzw. warnt,
   * dass ohne Subnetz keine feste Adresse möglich ist (Vorprüfung; der Server entscheidet).
   */
  protected addressHelp(key: 'ipv4Address' | 'ipv6Address' | 'macAddress', name: string): string {
    if (key === 'macAddress') return this.locale.t('edit.help.network.mac');
    const v4 = key === 'ipv4Address';
    const net = this.networks()?.find((n) => n.name === name);
    if (!net) return this.locale.t(v4 ? 'edit.help.network.ipv4' : 'edit.help.network.ipv6');
    const subnet = v4 ? net.ipv4Subnet : net.ipv6Subnet;
    if (!subnet) return this.locale.t('edit.validation.network.noSubnet');
    return this.locale.format(v4 ? 'edit.help.network.ipv4.subnet' : 'edit.help.network.ipv6.subnet', { subnet });
  }

  /** „Eigenes Netzwerk verwenden“ (nur bei Bridge): Modus auf „Eigene Netzwerke“, Fokus in den Block. */
  protected useCustom(): void {
    if (this.ctx().readOnly) return;
    this.ctx().form.network.mode().value.set('custom');
    this.modeChanged('custom', true);
  }

  /** Merkt bzw. stellt Netzwerke beim Moduswechsel wieder her; `focus` = Fokus in den ersten Block. */
  protected modeChanged(mode: string, focus = false): void {
    const field: FieldTree<NetworkRow[]> = this.ctx().form.network.networks;
    const rows = field().value();
    if (mode !== 'custom' && rows.length) {
      this.stash = rows;
      field().value.set([]);
    } else if (mode === 'custom' && !rows.length) {
      // Gemerkte Netzwerke zurück; sonst ein leerer Block, damit Name und Adressen sofort sichtbar sind.
      const next = this.stash.length ? this.stash : [newNetworkRow()];
      const created = !this.stash.length;
      this.stash = [];
      field().value.set(next);
      if (created) this.announce?.(this.locale.format('edit.form.status.added', { item: this.itemLabel(next[0], 0) }));
      if (created || focus) this.focusAfterRender(`${next[0].rowId}-name`);
    }
  }

  private focusAfterRender(id: string): void {
    afterNextRender(() => this.document.getElementById(id)?.focus(), { injector: this.injector });
  }
}
