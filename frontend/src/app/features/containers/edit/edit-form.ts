/**
 * Zustand des Bearbeiten-Formulars (Schritte 6a/6b): ein Entwurfsmodell aus
 * `toFormModel(inspection.spec)`, ein unveränderliches Original und die
 * Zuordnung von Client-Fehlern und Server-Verletzungen auf Felder bzw. Zeilen.
 *
 * Gesendet wird `JSON.stringify(spec())` = `toSpec(model, base)`. `base` ist
 * der Spec, aus dem das Modell zuletzt erzeugt wurde (Inspektion bzw. JSON);
 * er liefert die Felder, die das Formular nicht darstellt, unverändert.
 */
import { Signal, WritableSignal, computed, effect, signal, untracked } from '@angular/core';
import {
  FieldTree,
  SchemaPath,
  ValidationError,
  applyEach,
  disabled,
  form,
  readonly,
  validate,
} from '@angular/forms/signals';
import type { EditSpec, EditViolation } from '../../../core/api/edit-spec';
import { deepEqual } from '../../../shared/row-list/row-list';
import {
  type DeviceRow,
  type EditFormModel,
  type EnvRow,
  type LabelRow,
  type MountRow,
  type NetworkRow,
  type PortRow,
  applyReadOnlyDefaults,
  toFormModel,
  toSpec,
} from './edit-spec.mapper';
import {
  type EditIssue,
  type EditSection,
  type IssueTarget,
  issueTarget,
  validateEditModel,
  removedLabelMessage,
  violationMessage,
} from './edit-spec.validators';

/** Fehler bzw. Hinweis samt Ziel im Formular. */
export interface FormIssue {
  source: 'client' | 'server';
  severity: 'error' | 'hint';
  code: string;
  path: string;
  messageKey: string;
  params?: Record<string, string | number>;
  target: IssueTarget;
}

interface ServerEntry {
  issue: FormIssue;
  /** Wert des Ziels zum Zeitpunkt der Vorschau; ändert er sich, verschwindet der Fehler. */
  snapshot: unknown;
}

/** Fehlerobjekt für Signal Forms: `message` ist ein i18n-Schlüssel, `params` die Platzhalter. */
export type EditValidationError = ValidationError & { params?: Record<string, string | number> };

/** Abschnitte mit Fokuszielen im Formular. */
export const RENDERED_SECTIONS: ReadonlySet<EditSection> = new Set([
  'basics', 'network', 'mounts', 'ports', 'env', 'labels', 'devices', 'advanced',
]);

/** Spec-Felder des Abschnitts „Erweitert“ (Änderungszahl, Zurücksetzen). */
export const ADVANCED_SPEC_KEYS = [
  'command', 'entrypoint', 'workingDir', 'user', 'hostname', 'logging', 'healthcheck', 'stopSignal',
  'stopTimeoutSeconds', 'init', 'readOnlyRootfs', 'tty', 'openStdin', 'capAdd', 'capDrop', 'securityOpt',
  'extraHosts', 'dns', 'dnsSearch', 'dnsOptions', 'shmSizeBytes', 'ulimits', 'groupAdd',
] as const satisfies readonly (keyof EditSpec)[];

/** Modellfelder des Abschnitts „Erweitert“ (Zurücksetzen). */
const ADVANCED_MODEL_KEYS = [
  'command', 'entrypoint', 'workingDir', 'user', 'hostname', 'resources', 'logging', 'healthcheck', 'stopSignal',
  'stopTimeoutSeconds', 'init', 'readOnlyRootfs', 'tty', 'openStdin', 'capAdd', 'capDrop', 'noNewPrivileges',
  'extraHosts', 'dns', 'dnsSearch', 'dnsOptions', 'shmSize', 'ulimits', 'groupAdd',
] as const satisfies readonly (keyof EditFormModel)[];

const RESERVED_LABEL_PREFIXES = ['com.docker.', 'io.dockpit.'];

/** Reservierter Label-Präfix; ohne Groß-/Kleinschreibung wie der Server. */
export function isReservedLabelKey(key: string): boolean {
  const k = key.toLowerCase();
  return RESERVED_LABEL_PREFIXES.some((p) => k.startsWith(p));
}

/**
 * Privilegierte Label-Präfixe; Spiegel von `PrivilegedLabelPrefixes` in
 * `backend/internal/dockeredit/spec.go` (Policy-Prüfung in `policy.go`, `allowLabelPrefixes`).
 * Die Host-Freigabe kennt der Client nicht: daher nur Hinweis, keine Sperre.
 */
const PRIVILEGED_LABEL_PREFIXES = [
  'traefik.', 'caddy', 'ofelia.', 'com.centurylinklabs.watchtower.', 'diun.', 'docker-volume-backup.',
];

/** Privilegierter Label-Präfix; ohne Groß-/Kleinschreibung wie der Server. */
export function isPrivilegedLabelKey(key: string): boolean {
  const k = key.toLowerCase();
  return PRIVILEGED_LABEL_PREFIXES.some((p) => k.startsWith(p));
}

/** Variablenwert mit Zeilenumbruch: im Passwortfeld nicht darstellbar, nur über JSON. */
export function hasLineBreak(value: string): boolean {
  return /[\r\n]/.test(value);
}

/**
 * Gesperrtes Label (aus dem Inhalt, nicht aus Zeilen-Ids, damit es JSON → Formular übersteht):
 * reservierter Präfix, Schlüssel und Wert entsprechen dem Original, und es ist die erste Zeile
 * mit diesem Schlüssel (ein später eingetipptes Duplikat oder eine im JSON geänderte Zeile
 * bleibt bearbeit- und entfernbar; Validator und Server blockieren die Änderung weiterhin).
 */
export function isLabelLocked(
  row: Pick<LabelRow, 'rowId' | 'key' | 'value'>,
  rows: readonly Pick<LabelRow, 'rowId' | 'key'>[],
  originalLabels: Readonly<Record<string, string>> | null,
): boolean {
  if (originalLabels === null || !isReservedLabelKey(row.key) || !Object.hasOwn(originalLabels, row.key)) return false;
  if (originalLabels[row.key] !== row.value) return false;
  return rows.find((r) => r.key === row.key)?.rowId === row.rowId;
}

/** Erstes Feld je Liste (Fokusziel für Zeilenfehler ohne Feld). */
const FIRST_FIELD: Readonly<Record<string, string>> = {
  env: 'name', labels: 'key', ports: 'containerPort', mounts: 'type', devices: 'path', 'network.networks': 'name',
  'command.rows': 'value', 'entrypoint.rows': 'value', 'healthcheck.args': 'value', capAdd: 'value', capDrop: 'value', groupAdd: 'value',
  dns: 'value', dnsSearch: 'value', dnsOptions: 'value', extraHosts: 'host', ulimits: 'name',
};

export const keyOf = {
  env: (r: EnvRow) => r.name,
  labels: (r: LabelRow) => r.key,
  ports: (r: PortRow) => `${r.containerPort}/${r.protocol}`,
  mounts: (r: MountRow) => r.target,
  devices: (r: DeviceRow) => r.path,
  networks: (r: NetworkRow) => r.name,
};

/** Kopie ohne die GUI-Hilfen `rowId`/`orig` (Vergleich von Zeilen über Modellwechsel hinweg). */
export function stripRowIds(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(stripRowIds);
  if (value === null || typeof value !== 'object') return value;
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(value)) if (k !== 'rowId' && k !== 'orig') out[k] = stripRowIds(v);
  return out;
}

export const sameRow = (a: unknown, b: unknown) => deepEqual(stripRowIds(a), stripRowIds(b));

function deepFreeze<T>(value: T): T {
  if (value !== null && typeof value === 'object') {
    for (const v of Object.values(value)) deepFreeze(v);
    Object.freeze(value);
  }
  return value;
}

/** Anzahl neuer, geänderter und entfernter Zeilen gegenüber dem Original. */
export function countRowChanges<T>(initial: readonly T[], current: readonly T[], key: (r: T) => string): number {
  const before = new Map(initial.map((r) => [key(r), r] as const));
  const now = new Set<string>();
  let n = 0;
  for (const r of current) {
    const k = key(r);
    now.add(k);
    const o = before.get(k);
    if (o === undefined || !sameRow(o, r)) n++;
  }
  for (const k of before.keys()) if (!now.has(k)) n++;
  return n;
}

function getPath(root: unknown, path: string): unknown {
  let v = root;
  for (const part of path.split('.')) {
    if (v === null || typeof v !== 'object') return undefined;
    v = (v as Record<string, unknown>)[part];
  }
  return v;
}

/** Aktueller Wert des Fehlerziels (für den Vergleich mit dem Stand der Vorschau). */
function targetValue(model: EditFormModel, t: IssueTarget): unknown {
  if (t.section === null) return null;
  if (t.list && t.rowIds?.length) {
    const rows = (getPath(model, t.list) ?? []) as { rowId: string }[];
    return stripRowIds(rows.filter((r) => t.rowIds!.includes(r.rowId)));
  }
  if (t.field) return stripRowIds(getPath(model, t.field));
  if (t.list) return stripRowIds(getPath(model, t.list));
  return null;
}

/** Schlüssel für die Fehlerzuordnung im Schema. */
function targetKeys(t: IssueTarget): string[] {
  if (t.rowIds?.length) return t.rowIds.map((id) => `row:${id}:${t.field ?? ''}`);
  if (t.field) return [`field:${t.field}`];
  if (t.list) return [`list:${t.list}`];
  return [];
}

/** DOM-Id des Fokusziels in der Fehlerübersicht; `null` = nicht im Formular dargestellt. */
export function focusId(t: IssueTarget): string | null {
  if (!t.section || !RENDERED_SECTIONS.has(t.section)) return null;
  if (t.rowIds?.length && t.list) return `${t.rowIds[0]}-${t.field ?? FIRST_FIELD[t.list] ?? 'name'}`;
  if (t.field) return `ef-${t.field.replace(/\./g, '-')}`;
  if (t.list) return `el-${t.list.replace(/\./g, '-')}`;
  return null;
}

export interface EditFormOptions {
  pending: Signal<boolean>;
  readOnly: boolean;
  /**
   * Modus „Anlegen“ (container-create.md): es gibt keinen Bestand. Reservierte Labels sind nie
   * gesperrt oder ausgenommen; der Helper prüft gegen die leere Baseline.
   */
  create?: boolean;
  /** Anlegen aus einer Vorlage (Duplizieren): „Auf Vorlage zurücksetzen“ statt Ausblenden. */
  template?: boolean;
}

/**
 * Abschnittskopf: `marks` = „n Änderungen“ + „Zurücksetzen“ (Bearbeiten), `template` = nur
 * „Auf Vorlage zurücksetzen“ (Duplizieren), `none` = nichts (leerer Entwurf).
 */
export type ResetMode = 'marks' | 'template' | 'none';

/**
 * Muss im Injection-Kontext erzeugt werden (`form()`).
 */
export class EditFormContext {
  /** Spec der Inspektion, tief eingefroren. */
  readonly original: EditSpec;
  /** Modell des Originals: Vergleich für Änderungsmarken und „Zurücksetzen“. */
  readonly initial: EditFormModel;
  readonly base: WritableSignal<EditSpec>;
  readonly model: WritableSignal<EditFormModel>;
  readonly form: FieldTree<EditFormModel>;
  readonly readOnly: boolean;
  /** Modus „Anlegen“: Original ist der Entwurf, nicht ein bestehender Container. */
  readonly create: boolean;
  /**
   * Bestandslabels für Sperre und Ausnahme reservierter Labels; beim Anlegen `null`
   * (jedes reservierte Label ist ein Fehler, keines gesperrt).
   */
  readonly labelBaseline: Record<string, string> | null;
  /**
   * Änderungsmarken (Rand, „… geändert“, Zeilenzustände) nur beim Bearbeiten; beim Anlegen gibt
   * es keinen Bestand. `changes()` und damit die Verlassen-Rückfrage gelten weiter.
   */
  readonly marks: boolean;
  readonly resetMode: ResetMode;
  /** Ein Vorschau-Versuch fand statt: Fehler sichtbar, Übersicht aktiv. */
  readonly submitted = signal(false);
  /** „Erweitert“ aufgeklappt (Inhalt wird erst dann geladen und gerendert). */
  readonly advancedOpen = signal(false);
  /** Zeilen, deren Variablenwert gerade sichtbar ist (nur Anzeige, nie gespeichert). */
  readonly revealed = signal<ReadonlySet<string>>(new Set());

  private readonly server = signal<ServerEntry[]>([]);

  readonly spec = computed(() => toSpec(this.model(), this.base()));

  readonly clientIssues = computed<FormIssue[]>(() => {
    const model = this.model();
    return validateEditModel(model, this.base(), { originalLabels: this.labelBaseline }).map((i) => this.fromClient(i, model));
  });

  readonly issues = computed<FormIssue[]>(() => {
    const model = this.model();
    const active = this.server()
      .filter((e) => e.issue.target.section === null || deepEqual(targetValue(model, e.issue.target), e.snapshot))
      .map((e) => e.issue);
    return [...this.clientIssues(), ...active];
  });

  readonly errors = computed(() => this.issues().filter((i) => i.severity === 'error'));
  readonly hints = computed(() => this.issues().filter((i) => i.severity === 'hint'));
  readonly hasClientErrors = computed(() => this.clientIssues().some((i) => i.severity === 'error'));
  /** Fehler in „Erweitert“ (Anzahl im Panelkopf, Aufklappen nach dem Vorschau-Versuch). */
  readonly advancedErrors = computed(() => this.errors().filter((i) => i.target.section === 'advanced').length);

  /** Ursprungs-Spec in der Projektion des Formulars (`toSpec(initial, original)` = `original`). */
  private readonly originalSpec: EditSpec;

  /** Neue Mount-Zeilen, deren „Nur lesen“ der Nutzer selbst bedient hat: kein Standard mehr. */
  private readonly readOnlyChosen = signal<ReadonlySet<string>>(new Set());

  /** Nutzer hat „Nur lesen“ der Zeile umgeschaltet (Checkbox `change`). */
  chooseReadOnly(rowId: string): void {
    this.readOnlyChosen.update((ids) => new Set([...ids, rowId]));
  }

  /** Geänderte Spec-Pfade in „Erweitert“ (`resources.*` je Feld, sonst Wurzelschlüssel). */
  readonly advancedChanged = computed<ReadonlySet<string>>(() => {
    const now = this.spec();
    const o = this.originalSpec;
    const out = new Set<string>();
    for (const k of ADVANCED_SPEC_KEYS) if (!deepEqual(now[k], o[k])) out.add(k);
    for (const k of Object.keys(o.resources) as (keyof EditSpec['resources'])[]) {
      if (!deepEqual(now.resources[k], o.resources[k])) out.add(`resources.${k}`);
    }
    return out;
  });

  private readonly index = computed(() => {
    const map = new Map<string, EditValidationError[]>();
    const model = this.model();
    for (const i of this.errors()) {
      const keys = targetKeys(i.target);
      // Im Host-Netzwerk ist der Hostname gesperrt: der Fehler steht zusätzlich am Modus.
      if (i.target.field === 'hostname' && model.network.mode === 'host') keys.push('field:network.mode');
      for (const k of keys) {
        const list = map.get(k) ?? [];
        list.push({ kind: i.code, message: i.messageKey, ...(i.params ? { params: i.params } : {}) } as EditValidationError);
        map.set(k, list);
      }
    }
    return map;
  });

  /** Änderungen je Abschnitt (Kopfzeile „n Änderungen“). */
  readonly changes = computed<Readonly<Record<EditSection, number>>>(() => {
    const m = this.model();
    const o = this.initial;
    const differs = (a: unknown, b: unknown) => (sameRow(a, b) ? 0 : 1);
    return {
      basics: differs(m.name, o.name) + differs(m.image, o.image) +
        differs(m.restartPolicy.name, o.restartPolicy.name) +
        differs(m.restartPolicy.maximumRetryCount ?? 0, o.restartPolicy.maximumRetryCount ?? 0),
      network: differs(m.network.mode, o.network.mode) + countRowChanges(o.network.networks, m.network.networks, keyOf.networks),
      mounts: countRowChanges(o.mounts, m.mounts, keyOf.mounts),
      ports: countRowChanges(o.ports, m.ports, keyOf.ports) + differs(m.publishAllPorts, o.publishAllPorts),
      env: countRowChanges(o.env, m.env, keyOf.env),
      labels: countRowChanges(o.labels, m.labels, keyOf.labels),
      devices: countRowChanges(o.devices, m.devices, keyOf.devices),
      advanced: this.advancedChanged().size,
    };
  });

  constructor(spec: EditSpec, options: EditFormOptions) {
    this.original = deepFreeze(structuredClone(spec));
    this.hasPrivilegedLabels = Object.keys(this.original.labels ?? {}).some(isPrivilegedLabelKey);
    this.initial = toFormModel(this.original);
    this.base = signal(this.original);
    this.model = signal(structuredClone(this.initial));
    this.originalSpec = toSpec(this.initial, this.original);
    this.readOnly = options.readOnly;
    this.create = options.create ?? false;
    this.labelBaseline = this.create ? null : this.original.labels;
    this.marks = !this.create;
    this.resetMode = !this.create ? 'marks' : options.template ? 'template' : 'none';

    // Neue Bind-Mounts unter /home/: standardmäßig nur lesend (Spec container-edit.md §5.2 Regel 9).
    if (!options.readOnly) {
      effect(() => {
        const mounts = applyReadOnlyDefaults(this.model().mounts, this.readOnlyChosen());
        if (mounts) untracked(() => this.model.update((m) => ({ ...m, mounts })));
      });
    }

    const at = (key: string) => () => this.index().get(key) ?? [];
    const rowAt = (field: string) =>
      ({ valueOf }: { valueOf: (p: SchemaPath<string>) => string }, rowId: SchemaPath<string>) =>
        this.index().get(`row:${valueOf(rowId)}:${field}`) ?? [];
    const originalLabels = this.labelBaseline;

    this.form = form(this.model, (p) => {
      disabled(p, () => options.pending());
      if (options.readOnly) readonly(p);

      validate(p.name, at('field:name'));
      validate(p.image, at('field:image'));
      validate(p.restartPolicy.name, at('field:restartPolicy.name'));
      validate(p.restartPolicy.maximumRetryCount, at('field:restartPolicy.maximumRetryCount'));
      validate(p.network.mode, at('field:network.mode'));
      validate(p.publishAllPorts, at('field:publishAllPorts'));

      validate(p.network.networks, at('list:network.networks'));
      applyEach(p.network.networks, (row) => {
        validate(row, (ctx) => rowAt('')(ctx, row.rowId));
        for (const f of ['name', 'ipv4Address', 'ipv6Address', 'macAddress'] as const) {
          validate(row[f], (ctx) => rowAt(f)(ctx, row.rowId));
        }
        validate(row.aliases, (ctx) => rowAt('aliases')(ctx, row.rowId));
      });

      validate(p.env, at('list:env'));
      applyEach(p.env, (row) => {
        validate(row, (ctx) => rowAt('')(ctx, row.rowId));
        validate(row.name, (ctx) => rowAt('name')(ctx, row.rowId));
        validate(row.value, (ctx) => rowAt('value')(ctx, row.rowId));
        readonly(row.value, ({ valueOf }) => hasLineBreak(valueOf(row.value)));
      });

      validate(p.labels, at('list:labels'));
      applyEach(p.labels, (row) => {
        readonly(row, ({ valueOf }) =>
          isLabelLocked({ rowId: valueOf(row.rowId), key: valueOf(row.key), value: valueOf(row.value) }, valueOf(p.labels), originalLabels));
        validate(row, (ctx) => rowAt('')(ctx, row.rowId));
        validate(row.key, (ctx) => rowAt('key')(ctx, row.rowId));
        validate(row.value, (ctx) => rowAt('value')(ctx, row.rowId));
      });

      validate(p.ports, at('list:ports'));
      applyEach(p.ports, (row) => {
        validate(row, (ctx) => rowAt('')(ctx, row.rowId));
        validate(row.containerPort, (ctx) => rowAt('containerPort')(ctx, row.rowId));
        validate(row.protocol, (ctx) => rowAt('protocol')(ctx, row.rowId));
        validate(row.hostIp, (ctx) => rowAt('hostIp')(ctx, row.rowId));
        validate(row.hostPort, (ctx) => rowAt('hostPort')(ctx, row.rowId));
      });

      validate(p.mounts, at('list:mounts'));
      applyEach(p.mounts, (row) => {
        validate(row, (ctx) => rowAt('')(ctx, row.rowId));
        for (const f of ['type', 'bindSource', 'volumeName', 'target', 'tmpfsMode'] as const) {
          validate(row[f], (ctx) => rowAt(f)(ctx, row.rowId));
        }
        validate(row.tmpfsSize.value, (ctx) => rowAt('tmpfsSize')(ctx, row.rowId));
      });

      validate(p.devices, at('list:devices'));
      applyEach(p.devices, (row) => {
        validate(row, (ctx) => rowAt('')(ctx, row.rowId));
        validate(row.path, (ctx) => rowAt('path')(ctx, row.rowId));
        validate(row.permissions, (ctx) => rowAt('permissions')(ctx, row.rowId));
      });

      // ---- Erweitert (6b)
      for (const list of ['command', 'entrypoint'] as const) {
        validate(p[list].rows, at(`list:${list}.rows`));
        applyEach(p[list].rows, (row) => validate(row.value, (ctx) => rowAt('value')(ctx, row.rowId)));
      }
      validate(p.workingDir.value, at('field:workingDir'));
      validate(p.user.value, at('field:user'));
      validate(p.hostname.value, at('field:hostname'));
      // Host-Netzwerk: Hostname gesperrt (Spec §7); „Wert aus dem Image“ bleibt wählbar.
      readonly(p.hostname.value, ({ valueOf }) => valueOf(p.network.mode) === 'host');
      validate(p.stopSignal.value, at('field:stopSignal'));
      validate(p.stopTimeoutSeconds.value, at('field:stopTimeoutSeconds'));
      for (const f of ['init', 'tty', 'openStdin', 'readOnlyRootfs', 'noNewPrivileges'] as const) {
        validate(p[f], at(`field:${f}`));
      }
      validate(p.resources.memory.value, at('field:resources.memory'));
      validate(p.resources.memoryReservation.value, at('field:resources.memoryReservation'));
      validate(p.resources.memorySwap.value, at('field:resources.memorySwap'));
      validate(p.resources.cpus, at('field:resources.cpus'));
      validate(p.resources.cpuShares, at('field:resources.cpuShares'));
      validate(p.resources.cpusetCpus, at('field:resources.cpusetCpus'));
      validate(p.resources.pidsLimit, at('field:resources.pidsLimit'));
      validate(p.shmSize.value, at('field:shmSize'));
      validate(p.logging.driver, at('field:logging.driver'));
      validate(p.logging.maxSize, at('field:logging.maxSize'));
      validate(p.logging.maxFile, at('field:logging.maxFile'));
      validate(p.healthcheck, at('field:healthcheck'));
      validate(p.healthcheck.kind, at('field:healthcheck.kind'));
      validate(p.healthcheck.shell, at('field:healthcheck.shell'));
      validate(p.healthcheck.args, at('field:healthcheck.args'));
      applyEach(p.healthcheck.args, (row) => validate(row.value, (ctx) => rowAt('value')(ctx, row.rowId)));
      for (const f of ['interval', 'timeout', 'startPeriod', 'startInterval', 'retries'] as const) {
        validate(p.healthcheck[f], at(`field:healthcheck.${f}`));
      }
      for (const list of ['capAdd', 'capDrop', 'groupAdd', 'dns', 'dnsSearch', 'dnsOptions'] as const) {
        validate(p[list], at(`list:${list}`));
        applyEach(p[list], (row) => validate(row.value, (ctx) => rowAt('value')(ctx, row.rowId)));
      }
      validate(p.extraHosts, at('list:extraHosts'));
      applyEach(p.extraHosts, (row) => {
        validate(row, (ctx) => rowAt('')(ctx, row.rowId));
        validate(row.host, (ctx) => rowAt('host')(ctx, row.rowId));
        validate(row.ip, (ctx) => rowAt('ip')(ctx, row.rowId));
      });
      validate(p.ulimits, at('list:ulimits'));
      applyEach(p.ulimits, (row) => {
        validate(row, (ctx) => rowAt('')(ctx, row.rowId));
        validate(row.name, (ctx) => rowAt('name')(ctx, row.rowId));
        validate(row.soft, (ctx) => rowAt('soft')(ctx, row.rowId));
        validate(row.hard, (ctx) => rowAt('hard')(ctx, row.rowId));
      });
    });
  }

  /** Vorschau-Versuch: Fehler sichtbar machen. `true` = Client-Fehler blockieren. */
  submit(): boolean {
    this.submitted.set(true);
    this.form().markAsTouched();
    this.revealed.set(new Set());
    return untracked(() => this.hasClientErrors());
  }

  /** Server-Verletzungen der Vorschau bzw. Inspektion, zugeordnet über `issueTarget`. */
  setServerViolations(violations: readonly EditViolation[]): void {
    const model = untracked(() => this.model());
    this.server.set(violations.map((v) => {
      const target = issueTarget(v, model);
      const msg = removedLabelMessage(v, target) ?? violationMessage(v);
      const issue: FormIssue = {
        source: 'server', severity: 'error', code: v.code, path: v.path ?? '',
        messageKey: msg.key, ...(msg.params ? { params: msg.params } : {}), target,
      };
      return { issue, snapshot: targetValue(model, target) };
    }));
  }

  clearServerViolations(): void {
    this.server.set([]);
  }

  /** JSON → Formular: neues Modell aus dem geparsten Spec (Original bleibt). */
  replaceSpec(spec: EditSpec): void {
    const model = toFormModel(spec);
    this.base.set(deepFreeze(structuredClone(spec)));
    this.model.set(model);
    this.server.set([]);
  }

  /** Abschnitt auf das Original zurücksetzen. */
  reset(section: EditSection): void {
    const o = structuredClone(this.initial);
    this.model.update((m) => {
      switch (section) {
        case 'basics':
          return { ...m, name: o.name, image: o.image, restartPolicy: o.restartPolicy };
        case 'network':
          return { ...m, network: o.network };
        case 'ports':
          return { ...m, ports: o.ports, publishAllPorts: o.publishAllPorts };
        case 'mounts':
        case 'env':
        case 'labels':
        case 'devices':
          return { ...m, [section]: o[section] };
        case 'advanced': {
          const next: EditFormModel = { ...m };
          for (const k of ADVANCED_MODEL_KEYS) (next as unknown as Record<string, unknown>)[k] = o[k];
          return next;
        }
        default:
          return m;
      }
    });
  }

  /** Das Original trägt mindestens ein Label mit privilegiertem Präfix (Hinweis in „Labels“). */
  readonly hasPrivilegedLabels: boolean;

  /** Reserviertes Label des Originals: nur lesend, kein Entfernen (liest das aktuelle Modell). */
  labelLocked(row: LabelRow): boolean {
    return isLabelLocked(row, this.model().labels, this.labelBaseline);
  }

  toggleReveal(rowId: string): void {
    this.revealed.update((s) => {
      const next = new Set(s);
      if (!next.delete(rowId)) next.add(rowId);
      return next;
    });
  }

  private fromClient(i: EditIssue, model: EditFormModel): FormIssue {
    return {
      source: 'client', severity: i.severity, code: i.code, path: i.path, messageKey: i.messageKey,
      ...(i.params ? { params: i.params } : {}), target: issueTarget(i, model),
    };
  }
}

