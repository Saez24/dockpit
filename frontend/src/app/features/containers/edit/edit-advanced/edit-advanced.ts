import { DOCUMENT } from '@angular/common';
import { Component, Injector, afterNextRender, computed, inject, input, signal } from '@angular/core';
import { FormField } from '@angular/forms/signals';
import { MatCheckboxModule } from '@angular/material/checkbox';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MatSelectModule } from '@angular/material/select';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { RowEditor, RowList } from '../../../../shared/row-list/row-list';
import { EditFieldErrors, errorsVisible, rowLevelError } from '../edit-field-errors';
import { type EditFormContext, sameRow } from '../edit-form';
import {
  type ByteUnit,
  type ExtraHostRow,
  type UlimitRow,
  type ValueRow,
  newExtraHostRow,
  newUlimitRow,
  newValueRow,
} from '../edit-spec.mapper';
import { ALLOWABLE_CAPS, EDIT_LIMITS } from '../edit-spec.validators';

/** Docker-Standard-Capabilities (moby `oci/caps/defaults.go`): nur diese lassen sich sinnvoll entfernen. */
const DEFAULT_CAPS = [
  'ALL', 'AUDIT_WRITE', 'CHOWN', 'DAC_OVERRIDE', 'FOWNER', 'FSETID', 'KILL', 'MKNOD', 'NET_BIND_SERVICE',
  'NET_RAW', 'SETFCAP', 'SETGID', 'SETPCAP', 'SETUID', 'SYS_CHROOT',
] as const;

const LOG_DRIVERS = [
  { value: 'json-file', key: 'edit.form.logging.driver.jsonFile' },
  { value: 'local', key: 'edit.form.logging.driver.local' },
  { value: 'none', key: 'edit.form.logging.driver.none' },
] as const;

const ULIMIT_NAMES = ['nofile', 'nproc'] as const;

type ValueList = 'capAdd' | 'capDrop' | 'groupAdd' | 'dns' | 'dnsSearch' | 'dnsOptions';
type ArgList = 'command' | 'entrypoint';
type SwapMode = 'default' | 'unlimited' | 'custom';
type HealthMode = 'inherit' | 'none' | 'custom';

/**
 * „Erweitert“ (Spec §4.8, Copy „Erweitert“): alle übrigen EditSpec-Felder in Untergruppen.
 * Wird als eigener Chunk erst beim Aufklappen geladen (`@defer` in `container-edit.ts`).
 * Nullable Felder bieten „Wert aus dem Image“ (`fromImage` im Modell, Spec `null`).
 */
const NO_CHANGES: ReadonlySet<string> = new Set();

@Component({
  selector: 'app-edit-advanced',
  imports: [FormField, MatCheckboxModule, MatFormFieldModule, MatInputModule, MatSelectModule, RowList, RowEditor, EditFieldErrors],
  templateUrl: './edit-advanced.html',
  // Feldzeilen, Listen und Fehler gestaltet container-edit.scss (global unter .edit-body).
  styles: `.adv-group + .adv-group { margin-top: var(--space-5); } .flag mat-checkbox { display: block; }`,
})
export class EditAdvanced {
  protected readonly locale = inject(LocaleService);
  private readonly injector = inject(Injector);
  private readonly document = inject(DOCUMENT);
  readonly ctx = input.required<EditFormContext>();

  protected readonly errorsVisible = errorsVisible;
  protected readonly sameRow = sameRow;
  protected readonly limits = EDIT_LIMITS;
  protected readonly logDrivers = LOG_DRIVERS;
  protected readonly keyOfRow = (r: ValueRow) => r.rowId;
  protected readonly keyOfHost = (r: ExtraHostRow) => r.host;
  protected readonly keyOfUlimit = (r: UlimitRow) => r.name;
  protected readonly newValueRow = () => newValueRow();
  protected readonly newExtraHostRow = newExtraHostRow;
  protected readonly newUlimitRow = newUlimitRow;
  protected readonly ulimitValues = [
    { key: 'soft', label: 'edit.form.limits.ulimit.soft' },
    { key: 'hard', label: 'edit.form.limits.ulimit.hard' },
  ] as const;

  /** Startbefehl und Einstiegspunkt (sortierbar, nullable). */
  protected readonly argLists = [
    { key: 'command', label: 'edit.form.advanced.command.label', help: 'edit.help.command' },
    { key: 'entrypoint', label: 'edit.form.advanced.entrypoint.label', help: 'edit.help.entrypoint' },
  ] as const satisfies readonly { key: ArgList; label: string; help: string }[];

  protected readonly startFields = [
    { key: 'workingDir', label: 'edit.form.advanced.workingDir.label', help: 'edit.help.workingDir' },
    { key: 'user', label: 'edit.form.advanced.user.label', help: 'edit.help.user' },
  ] as const;

  protected readonly runtimeFlags = [
    { key: 'init', label: 'edit.form.runtime.init.label', help: 'edit.help.runtime.init' },
    { key: 'readOnlyRootfs', label: 'edit.form.runtime.readOnlyRootfs.label', help: 'edit.help.runtime.readOnlyRootfs' },
    { key: 'tty', label: 'edit.form.runtime.tty.label', help: 'edit.help.runtime.tty' },
    { key: 'openStdin', label: 'edit.form.runtime.openStdin.label', help: 'edit.help.runtime.openStdin' },
  ] as const;

  protected readonly healthDurations = [
    { key: 'interval', label: 'edit.form.healthcheck.interval.label', help: 'edit.help.healthcheck.duration' },
    { key: 'timeout', label: 'edit.form.healthcheck.timeout.label', help: 'edit.help.healthcheck.duration' },
    { key: 'startPeriod', label: 'edit.form.healthcheck.startPeriod.label', help: 'edit.help.healthcheck.duration' },
    { key: 'startInterval', label: 'edit.form.healthcheck.startInterval.label', help: 'edit.help.healthcheck.startInterval' },
  ] as const;

  protected readonly resourceSizes = [
    { key: 'memory', label: 'edit.form.resources.memory.label', help: 'edit.help.resources.memory' },
    { key: 'memoryReservation', label: 'edit.form.resources.reservation.label', help: 'edit.help.resources.reservation' },
  ] as const;

  protected readonly dnsLists = [
    { key: 'dns', label: 'edit.form.dns.servers.label', help: 'edit.help.dns.servers', max: EDIT_LIMITS.dns },
    { key: 'dnsSearch', label: 'edit.form.dns.search.label', help: 'edit.help.dns.search', max: EDIT_LIMITS.dns },
    { key: 'dnsOptions', label: 'edit.form.dns.options.label', help: 'edit.help.dns.options', max: EDIT_LIMITS.dns },
  ] as const satisfies readonly { key: ValueList; label: string; help: string; max: number }[];

  protected readonly capLists = [
    { key: 'capAdd', label: 'edit.form.security.capAdd.label', help: 'edit.help.security.capAdd', max: EDIT_LIMITS.capAdd, options: [...ALLOWABLE_CAPS] },
    { key: 'capDrop', label: 'edit.form.security.capDrop.label', help: 'edit.help.security.capDrop', max: EDIT_LIMITS.capDrop, options: [...DEFAULT_CAPS] },
  ] as const satisfies readonly { key: ValueList; label: string; help: string; max: number; options: string[] }[];

  /** Geänderte Spec-Pfade (Änderungsmarke je Feldzeile). */
  /** Geänderte Felder; beim Anlegen leer (keine Änderungsmarken, `ctx.marks`). */
  protected readonly changed = computed<ReadonlySet<string>>(() => (this.ctx().marks ? this.ctx().advancedChanged() : NO_CHANGES));

  /** „Eigener Wert“ beim Swap gewählt, obwohl noch keine Größe eingetragen ist. */
  private readonly swapCustom = signal(false);

  protected readonly swapMode = computed<SwapMode>(() => {
    const r = this.ctx().model().resources;
    if (r.swapUnlimited) return 'unlimited';
    return r.memorySwap.value !== null || this.swapCustom() ? 'custom' : 'default';
  });

  protected readonly healthMode = computed<HealthMode>(() => {
    const h = this.ctx().model().healthcheck;
    if (h.fromImage) return 'inherit';
    return h.kind === 'NONE' ? 'none' : 'custom';
  });

  /** Gesperrt für Selects ohne `[formField]` (Laden bzw. `editable: false`). */
  protected readonly locked = computed(() => {
    const state = this.ctx().form();
    return state.disabled() || state.readonly();
  });

  protected readonly rowError = computed(() => {
    const ctx = this.ctx();
    return (row: { rowId: string }) => rowLevelError(ctx, this.locale, row.rowId);
  });

  protected fieldLabel(key: string, row: string): string {
    return `${this.locale.t(key)} · ${row}`;
  }

  protected inheritLabel(key: string): string {
    return `${this.locale.t(key)}: ${this.locale.t('edit.form.inherit')}`;
  }

  protected changedText(labelKey: string): string {
    return this.locale.format('edit.form.changed.aria', { field: this.locale.t(labelKey) });
  }

  protected ids(...parts: (string | null | undefined)[]): string | null {
    return parts.filter(Boolean).join(' ') || null;
  }

  /** Kontextlabel einfacher Listen, z. B. „Befehl 2“. */
  protected listItemLabel(labelKey: string): (row: ValueRow, index: number) => string {
    return (_row, i) => `${this.locale.t(labelKey)} ${i < 0 ? '' : i + 1}`.trim();
  }

  protected readonly hostLabel = (row: ExtraHostRow, i: number) =>
    this.locale.format('edit.form.item.host', { host: row.host || String(i + 1) });
  protected readonly hostRemove = (row: ExtraHostRow, i: number) =>
    this.locale.format('edit.row.host.remove', { host: row.host || String(i + 1) });
  protected readonly ulimitLabel = (row: UlimitRow, i: number) =>
    `${this.locale.t('edit.form.limits.ulimit.name.label')} ${row.name || String(i + 1)}`;
  protected readonly ulimitRemove = (row: UlimitRow, i: number) =>
    this.locale.format('edit.row.ulimit.remove', { name: row.name || String(i + 1) });

  /** MiB/GiB; krumme Werte behalten ihre Einheit (B/KiB) als zusätzliche Option. */
  protected units(current: ByteUnit): ByteUnit[] {
    return current === 'MiB' || current === 'GiB' ? ['MiB', 'GiB'] : [current, 'MiB', 'GiB'];
  }

  /** Bekannte Optionen plus der aktuelle Wert, falls er nicht darunter ist (bleibt sichtbar). */
  protected withCurrent(options: readonly string[], current: string): string[] {
    return current === '' || options.includes(current) ? [...options] : [...options, current];
  }

  protected logDriverOptions(current: string): { value: string; label: string }[] {
    const known = LOG_DRIVERS.map((d) => ({ value: d.value as string, label: this.locale.t(d.key) }));
    return known.some((d) => d.value === current) ? known : [...known, { value: current, label: current }];
  }

  protected healthKindOptions(current: string): { value: string; label: string }[] {
    const known = [
      { value: 'CMD', label: this.locale.t('edit.form.healthcheck.type.cmd') },
      { value: 'CMD-SHELL', label: this.locale.t('edit.form.healthcheck.type.shell') },
    ];
    if (known.some((k) => k.value === current)) return known;
    // '' = Test des Images mit überschriebenen Zeiten (nur aus der Inspektion bzw. JSON).
    return [...known, { value: current, label: current === '' ? this.locale.t('edit.form.inherit') : current }];
  }

  protected ulimitName(name: string): string {
    if (name === 'nofile') return this.locale.t('edit.form.limits.ulimit.nofile');
    if (name === 'nproc') return this.locale.t('edit.form.limits.ulimit.nproc');
    return name;
  }

  protected ulimitOptions(current: string): string[] {
    return this.withCurrent(ULIMIT_NAMES, current);
  }

  /** „Wert aus dem Image“ abgehakt → das freigegebene Feld bekommt den Fokus (Spec §10). */
  protected inheritChanged(checked: boolean, focusTarget: string): void {
    if (checked) return;
    afterNextRender(() => {
      const el = this.document.getElementById(focusTarget);
      const target = el?.matches('input, textarea, [tabindex="0"]')
        ? el
        : el?.querySelector<HTMLElement>('input, textarea, [tabindex="0"], button');
      target?.focus();
    }, { injector: this.injector });
  }

  protected setSwapMode(mode: SwapMode): void {
    const r = this.ctx().form.resources;
    this.swapCustom.set(mode === 'custom');
    r.swapUnlimited().value.set(mode === 'unlimited');
    if (mode !== 'custom') r.memorySwap.value().value.set(null);
  }

  protected setHealthMode(mode: HealthMode): void {
    const h = this.ctx().form.healthcheck;
    h.fromImage().value.set(mode === 'inherit');
    if (mode === 'none') h.kind().value.set('NONE');
    else if (mode === 'custom' && h.kind().value() === 'NONE') h.kind().value.set('CMD');
  }

  /** Ohne Protokolle entfallen Größe und Anzahl (sonst lehnt der Server ab). */
  protected logDriverChanged(driver: string): void {
    if (driver !== 'none') return;
    const l = this.ctx().form.logging;
    l.maxSize().value.set('');
    l.maxFile().value.set(null);
  }
}
