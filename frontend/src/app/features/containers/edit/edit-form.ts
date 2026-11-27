/**
 * Zustand des Bearbeiten-Formulars (Schritt 6a): ein Entwurfsmodell aus
 * `toFormModel(inspection.spec)`, ein unveränderliches Original und die
 * Zuordnung von Client-Fehlern und Server-Verletzungen auf Felder bzw. Zeilen.
 *
 * Gesendet wird `JSON.stringify(spec())` = `toSpec(model, base)`. `base` ist
 * der Spec, aus dem das Modell zuletzt erzeugt wurde (Inspektion bzw. JSON);
 * er liefert die Felder, die das Formular nicht darstellt, unverändert.
 */
import { Signal, WritableSignal, computed, signal, untracked } from '@angular/core';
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
  toFormModel,
  toSpec,
} from './edit-spec.mapper';
import {
  type EditIssue,
  type EditSection,
  type IssueTarget,
  issueTarget,
  validateEditModel,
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

/** Abschnitte, die Schritt 6a darstellt (`advanced` folgt in 6b). */
export const RENDERED_SECTIONS: ReadonlySet<EditSection> = new Set([
  'basics', 'network', 'mounts', 'ports', 'env', 'labels', 'devices',
]);

const RESERVED_LABEL_PREFIXES = ['com.docker.', 'io.dockpit.'];

/** Erstes Feld je Liste (Fokusziel für Zeilenfehler ohne Feld). */
const FIRST_FIELD: Readonly<Record<string, string>> = {
  env: 'name', labels: 'key', ports: 'containerPort', mounts: 'type', devices: 'path', 'network.networks': 'name',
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
  if (t.field === 'hostname') return 'ef-network-mode';
  if (!t.section || !RENDERED_SECTIONS.has(t.section)) return null;
  if (t.rowIds?.length && t.list) return `${t.rowIds[0]}-${t.field ?? FIRST_FIELD[t.list] ?? 'name'}`;
  if (t.field) return `ef-${t.field.replace(/\./g, '-')}`;
  if (t.list) return `el-${t.list.replace(/\./g, '-')}`;
  return null;
}

export interface EditFormOptions {
  pending: Signal<boolean>;
  readOnly: boolean;
}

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
  /** Ein Vorschau-Versuch fand statt: Fehler sichtbar, Übersicht aktiv. */
  readonly submitted = signal(false);
  /** Zeilen, deren Variablenwert gerade sichtbar ist (nur Anzeige, nie gespeichert). */
  readonly revealed = signal<ReadonlySet<string>>(new Set());
  /** Reservierte Labels des Originals: gesperrt, kein Entfernen. */
  readonly lockedLabels: ReadonlySet<string>;
  /** Variablen mit Zeilenumbruch: im Passwortfeld nicht darstellbar, nur über JSON. */
  readonly multilineEnv: ReadonlySet<string>;

  private readonly server = signal<ServerEntry[]>([]);

  readonly spec = computed(() => toSpec(this.model(), this.base()));

  readonly clientIssues = computed<FormIssue[]>(() => {
    const model = this.model();
    return validateEditModel(model, this.base(), { originalLabels: this.original.labels }).map((i) => this.fromClient(i, model));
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

  private readonly index = computed(() => {
    const map = new Map<string, EditValidationError[]>();
    const model = this.model();
    for (const i of this.errors()) {
      const keys = targetKeys(i.target);
      // Hostname liegt in „Erweitert“ (6b); im Host-Netzwerk gehört der Fehler zum Modus.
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
      advanced: 0,
    };
  });

  constructor(spec: EditSpec, options: EditFormOptions) {
    this.original = deepFreeze(structuredClone(spec));
    this.initial = toFormModel(this.original);
    this.base = signal(this.original);
    this.model = signal(structuredClone(this.initial));
    this.readOnly = options.readOnly;
    this.lockedLabels = new Set(this.initial.labels
      .filter((l) => RESERVED_LABEL_PREFIXES.some((p) => l.key.toLowerCase().startsWith(p)))
      .map((l) => l.rowId));
    this.multilineEnv = new Set(this.initial.env.filter((e) => /[\r\n]/.test(e.value)).map((e) => e.rowId));

    const at = (key: string) => () => this.index().get(key) ?? [];
    const rowAt = (field: string) =>
      ({ valueOf }: { valueOf: (p: SchemaPath<string>) => string }, rowId: SchemaPath<string>) =>
        this.index().get(`row:${valueOf(rowId)}:${field}`) ?? [];
    const locked = this.lockedLabels;
    const multiline = this.multilineEnv;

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
        readonly(row.value, ({ valueOf }) => multiline.has(valueOf(row.rowId)));
      });

      validate(p.labels, at('list:labels'));
      applyEach(p.labels, (row) => {
        readonly(row, ({ valueOf }) => locked.has(valueOf(row.rowId)));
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
      const msg = violationMessage(v);
      const target = issueTarget(v, model);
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
        default:
          return m;
      }
    });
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

