import { computed, signal } from '@angular/core';
import { CheckResult, VarNameIssue, VarsRequest, isVarValue, varNameIssue } from '../../../../core/api/compose';

export interface AddedVar {
  id: number;
  name: string;
  value: string;
}

export interface VarRow {
  name: string;
  stored: boolean;
  /** Neu getippter Wert, `''` = unverändert. */
  value: string;
  required: boolean;
  hasDefault: boolean;
  /** Von der Prüfung als fehlend gemeldet. */
  missing: boolean;
  deleted: boolean;
  invalid: boolean;
}

/**
 * Ungespeicherte Änderungen an den Variablen eines Stacks. Gehört der Seite, nicht einem Root-Service:
 * Werte leben nur, solange die Seite lebt.
 */
export class VarsDraft {
  readonly stored = signal<string[]>([]);
  readonly revision = signal('');
  private readonly known = signal<CheckResult['variables']>([]);
  private readonly missing = signal<ReadonlySet<string>>(new Set());
  private readonly values = signal<ReadonlyMap<string, string>>(new Map());
  private readonly marked = signal<ReadonlySet<string>>(new Set());
  readonly added = signal<AddedVar[]>([]);
  private nextId = 0;
  /** Zählt `load`: aufgedeckte Werte davor sind veraltet. */
  readonly generation = signal(0);

  readonly rows = computed<VarRow[]>(() => {
    const stored = new Set(this.stored());
    const known = new Map(this.known().map((v) => [v.name, v]));
    const names = new Set([...stored, ...known.keys(), ...this.missing()]);
    return [...names].sort().map((name) => {
      const value = this.values().get(name) ?? '';
      const info = known.get(name);
      return {
        name,
        stored: stored.has(name),
        value,
        required: info?.required ?? this.missing().has(name),
        hasDefault: info?.hasDefault ?? false,
        missing: !stored.has(name) && value === '' && (this.missing().has(name) || (!!info?.required && !info.set)),
        deleted: this.marked().has(name),
        invalid: !isVarValue(value),
      };
    });
  });

  readonly toDelete = computed(() => this.rows().filter((r) => r.deleted && r.stored).map((r) => r.name));
  readonly dirty = computed(() =>
    this.added().length > 0 || this.toDelete().length > 0 || this.rows().some((r) => !r.deleted && r.value !== ''));
  readonly valid = computed(() =>
    this.added().every((a) => !this.nameIssue(a) && isVarValue(a.value)) && this.rows().every((r) => !r.invalid));

  nameIssue(row: AddedVar): VarNameIssue | 'duplicate' {
    const issue = varNameIssue(row.name);
    if (issue) return issue;
    const taken = this.rows().some((r) => r.name === row.name)
      || this.added().some((a) => a.id !== row.id && a.name === row.name);
    return taken ? 'duplicate' : '';
  }

  add() {
    this.added.update((list) => [...list, { id: ++this.nextId, name: '', value: '' }]);
  }

  updateAdded(id: number, patch: Partial<AddedVar>) {
    this.added.update((list) => list.map((a) => (a.id === id ? { ...a, ...patch } : a)));
  }

  removeAdded(id: number) {
    this.added.update((list) => list.filter((a) => a.id !== id));
  }

  setValue(name: string, value: string) {
    this.values.update((map) => new Map(map).set(name, value));
  }

  toggleDelete(name: string) {
    this.marked.update((set) => {
      const next = new Set(set);
      if (!next.delete(name)) next.add(name);
      return next;
    });
  }

  fromCheck(variables: CheckResult['variables'], missing: string[]) {
    this.known.set(variables);
    this.missing.set(new Set(missing));
  }

  request(): VarsRequest {
    const set = [
      ...this.rows().filter((r) => !r.deleted && r.value !== '').map((r) => [r.name, r.value] as const),
      ...this.added().map((a) => [a.name, a.value] as const),
    ];
    return { set: Object.fromEntries(set), delete: this.toDelete(), baseVarsRevision: this.revision() };
  }

  /** Übernimmt den Stand des Servers und verwirft alle Eingaben. */
  load(variables: string[], revision: string) {
    this.generation.update((n) => n + 1);
    this.stored.set(variables);
    this.revision.set(revision);
    this.values.set(new Map());
    this.marked.set(new Set());
    this.added.set([]);
    this.missing.set(new Set());
  }

  clear() {
    this.load([], '');
    this.known.set([]);
  }
}
