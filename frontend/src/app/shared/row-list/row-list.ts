import { NgTemplateOutlet } from '@angular/common';
import {
  Component,
  Directive,
  ElementRef,
  InjectionToken,
  Injector,
  TemplateRef,
  afterNextRender,
  computed,
  contentChild,
  inject,
  input,
  linkedSignal,
  output,
  signal,
} from '@angular/core';
import { FieldTree, SchemaPath, form, readonly } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { LocaleService } from '../../core/i18n/locale.service';
import { showFieldErrors } from '../field-errors/field-errors';

/**
 * Zentrale Live-Region (z. B. eine je Dialog, Spec §9.4). Ist sie bereitgestellt,
 * rendert die Liste keine eigene Region und meldet Ansagen nur dorthin.
 */
export const ROW_LIST_ANNOUNCER = new InjectionToken<(text: string) => void>('ROW_LIST_ANNOUNCER');

/**
 * `compact`: Felder direkt in der Zeile. `expandable`: Zusammenfassung, Editor aufklappbar.
 * `block`: offener Block aus Feldzeilen je Eintrag (z. B. Netzwerk), ohne Fläche und Zusammenfassung;
 * Zustandsmarken („neu“, „entfernt“) zeigt das Editor-Template selbst (Kontext `state`), Spec §13.4.
 */
export type RowListMode = 'compact' | 'expandable' | 'block';

/** Zustand einer Zeile gegenüber `original` (Vergleich über `keyOf`). */
export type RowState = 'unchanged' | 'new' | 'changed' | 'removed';

/** Kontext der Templates `appRowEditor` und `appRowSummary`. */
export interface RowContext<T> {
  /** Feld der Zeile. Bei entfernten Originalzeilen ein abgekoppeltes, schreibgeschütztes Feld. */
  $implicit: FieldTree<T>;
  row: FieldTree<T>;
  value: T;
  /** Position im Modell; `-1` bei entfernten Zeilen (nicht im Modell). */
  index: number;
  /** Stabile Zeilen-Id (nie `$index`); taugt als Präfix für Feld-Ids. */
  rowId: string;
  state: RowState;
  locked: boolean;
  removed: boolean;
  /** Kontextlabel, z. B. „Variable TZ“. */
  label: string;
  /** Ids von Zeilenfehler und Sperrhinweis für `aria-describedby` am ersten Feld, sonst `null`. */
  describedBy: string | null;
}

/** Pflicht-Template: Felder der Zeile. `[appRowEditor]="f.env"` typisiert den Kontext. */
@Directive({ selector: 'ng-template[appRowEditor]' })
export class RowEditor<T> {
  readonly template = inject<TemplateRef<RowContext<T>>>(TemplateRef);
  readonly appRowEditor = input<FieldTree<T[]> | ''>('');
  static ngTemplateContextGuard<T>(_dir: RowEditor<T>, ctx: unknown): ctx is RowContext<T> {
    return true;
  }
}

/** Zusammenfassung (nur `expandable`), z. B. `bind /mnt/user/web → /usr/share/nginx/html`. */
@Directive({ selector: 'ng-template[appRowSummary]' })
export class RowSummary<T> {
  readonly template = inject<TemplateRef<RowContext<T>>>(TemplateRef);
  readonly appRowSummary = input<FieldTree<T[]> | ''>('');
  static ngTemplateContextGuard<T>(_dir: RowSummary<T>, ctx: unknown): ctx is RowContext<T> {
    return true;
  }
}

interface RemovedRow<T> {
  id: string;
  value: T;
  /** Position im Modell beim Entfernen; dort steht die Zeile weiter und wird wiederhergestellt. */
  anchor: number;
  field: FieldTree<T>;
}

interface DisplayRow<T> {
  id: string;
  ctx: RowContext<T>;
  first: boolean;
  last: boolean;
  expanded: boolean;
  error: string | null;
  hasError: boolean;
  hint: string;
  errorId: string;
  hintId: string;
  editorId: string;
  aria: { remove: string; restore: string; edit: string; up: string; down: string };
}

/** Fokussierbare Felder des Editors (mat-select ist ein `[tabindex="0"]`). */
const FIELD_SELECTOR = 'input:not([type="hidden"]), textarea, select, [tabindex="0"], button';

let nextUid = 0;

function defaultKey(row: unknown): string {
  return typeof row === 'string' ? row : JSON.stringify(row);
}

/** Struktureller Vergleich für JSON-artige Werte (EditSpec). */
export function deepEqual(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (typeof a !== 'object' || typeof b !== 'object' || a === null || b === null) return false;
  if (Array.isArray(a) !== Array.isArray(b)) return false;
  const ra = a as Record<string, unknown>;
  const rb = b as Record<string, unknown>;
  const ka = Object.keys(ra);
  return ka.length === Object.keys(rb).length && ka.every((k) => Object.hasOwn(rb, k) && deepEqual(ra[k], rb[k]));
}

/**
 * Generische Zeilenliste für Listen im Bearbeiten-Formular (Spec §5, `docs/specs/container-edit-form.md`).
 * Die Liste schreibt in das Array-Feld `items`; entfernte Originalzeilen bleiben sichtbar und
 * wiederherstellbar, stehen aber nicht mehr im Modell (werden nicht gesendet).
 */
@Component({
  selector: 'app-row-list',
  imports: [NgTemplateOutlet, MatButton],
  host: { '[class.rl-compact]': "mode() === 'compact'", '[class.rl-block]': "mode() === 'block'" },
  templateUrl: './row-list.html',
  styleUrl: './row-list.scss',
})
export class RowList<T> {
  protected readonly locale = inject(LocaleService);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  private readonly injector = inject(Injector);
  private readonly announcer = inject(ROW_LIST_ANNOUNCER, { optional: true });
  /** Eigene Live-Region nur ohne zentrale Region. */
  protected readonly ownLiveRegion = !this.announcer;

  /** Array-Feld aus `form()`, z. B. `f.env`. */
  readonly items = input.required<FieldTree<T[]>>();
  /** Fabrik für eine leere Zeile. */
  readonly newRow = input.required<() => T>();
  /** Kontextlabel je Zeile, z. B. „Variable TZ“ bzw. „Variable 4“ bei leerem Namen. */
  readonly itemLabel = input.required<(row: T, index: number) => string>();
  /** Text des Hinzufügen-Buttons (übersetzt), z. B. „Variable hinzufügen“. */
  readonly addLabel = input.required<string>();
  /** Leerzustand (übersetzt), z. B. „Keine Variablen gesetzt.“ */
  readonly emptyText = input('');
  /** Identität für Vergleich mit `original` (env → Name, ports → `cp/proto` …). */
  readonly keyOf = input<(row: T) => string>(defaultKey);
  /** Zeilen aus der Inspektion; `null` = keine Änderungsmarken. */
  readonly original = input<readonly T[] | null>(null);
  /** Vergleich Original ↔ Zeile für die Änderungsmarke (Standard: strukturell). */
  readonly equals = input<(a: T, b: T) => boolean>(deepEqual);
  readonly max = input<number | null>(null);
  readonly mode = input<RowListMode>('compact');
  readonly orderable = input(false);
  /** Ganze Liste nur lesend (`editable: false`): keine Hinzufügen-/Entfernen-/Verschieben-Buttons. */
  readonly readOnly = input(false);
  readonly isLocked = input<(row: T) => boolean>(() => false);
  /** Begründung der Sperre (übersetzt). */
  readonly lockedHint = input<(row: T) => string>(() => '');
  /** Fehler der ganzen Zeile (übersetzt) oder `null`. Feldfehler zeigt der Editor selbst. */
  readonly rowError = input<(row: T, index: number) => string | null>(() => null);
  /** Eigenes Label für „Entfernen“, z. B. `edit.row.env.remove`; sonst `edit.row.listItem.remove`. */
  readonly removeLabel = input<((row: T, index: number) => string) | null>(null);
  /** Sichtbarer Text des Entfernen-Buttons (übersetzt), z. B. „Trennen“; sonst „Entfernen“. */
  readonly removeText = input('');
  /** Sichtbare Spaltenköpfe (nur `compact`, `aria-hidden`). */
  readonly columns = input<readonly string[]>([]);
  /** `grid-template-columns` für Spaltenkopf und Editor (als `--row-cols`). */
  readonly columnTemplate = input('');
  /** Id der Überschrift, die die Liste beschriftet. */
  readonly labelledBy = input<string | null>(null);

  /** Jede Ansage der Live-Region (z. B. für eine zentrale Region im Dialog). */
  readonly announced = output<string>();

  protected readonly editorTpl = contentChild.required<RowEditor<T>>(RowEditor);
  protected readonly summaryTpl = contentChild<RowSummary<T>>(RowSummary);

  protected readonly uid = `rl${nextUid++}`;
  protected readonly maxHintId = `${this.uid}-max`;
  protected readonly message = signal('');

  private readonly values = computed(() => this.items()().value() as readonly T[]);
  protected readonly liveCount = computed(() => this.values().length);
  protected readonly atMax = computed(() => {
    const max = this.max();
    return max !== null && this.liveCount() >= max;
  });

  /** Von den eigenen Operationen gesetzte Ids samt dem Array, für das sie gelten. */
  private readonly own = signal<{ for: readonly T[] | null; ids: string[] }>({ for: null, ids: [] });
  private seq = 0;
  private newId(): string {
    return `${this.uid}-r${this.seq++}`;
  }
  /**
   * Stabile Ids je Zeile: eigene Operationen setzen sie ausdrücklich; Bearbeitungen in der Zeile
   * (gleiche Länge) behalten sie; ein Austausch von außen mit anderer Länge erzeugt neue.
   */
  private readonly rowIds = linkedSignal<{ v: readonly T[]; own: { for: readonly T[] | null; ids: string[] } }, string[]>({
    source: () => ({ v: this.values(), own: this.own() }),
    computation: ({ v, own }, prev) => {
      if (own.for === v && own.ids.length === v.length) return own.ids;
      if (prev && prev.value.length === v.length) return prev.value;
      return v.map(() => this.newId());
    },
  });

  private readonly removed = signal<RemovedRow<T>[]>([]);
  private readonly expandedIds = signal<ReadonlySet<string>>(new Set());

  private readonly originalByKey = computed(() => {
    const orig = this.original();
    if (!orig) return null;
    const key = this.keyOf();
    return new Map(orig.map((o) => [key(o), o] as const));
  });

  protected readonly rows = computed<DisplayRow<T>[]>(() => {
    const values = this.values();
    const ids = this.rowIds();
    const tree = this.items() as unknown as Record<number, FieldTree<T>>;
    const key = this.keyOf();
    const liveKeys = new Set(values.map(key));
    const removed = this.removed().filter((r) => !liveKeys.has(key(r.value)));
    const out: DisplayRow<T>[] = [];
    const lastIndex = values.length - 1;
    for (let i = 0; i <= values.length; i++) {
      for (const r of removed) {
        if (Math.min(r.anchor, values.length) === i) out.push(this.display(r.id, r.field, r.value, -1, true, lastIndex));
      }
      if (i < values.length) out.push(this.display(ids[i], tree[i], values[i], i, false, lastIndex));
    }
    return out;
  });

  /** Anzahl neuer, geänderter und entfernter Zeilen (für „n Änderungen“ im Abschnittskopf). */
  readonly changeCount = computed(() => this.rows().filter((r) => r.ctx.state !== 'unchanged').length);

  private display(id: string, field: FieldTree<T>, value: T, index: number, removed: boolean, lastIndex: number): DisplayRow<T> {
    const label = this.itemLabel()(value, index);
    const locked = !removed && this.isLocked()(value);
    const error = removed ? null : this.rowError()(value, index);
    const hint = locked ? this.lockedHint()(value) : '';
    const errorId = `${id}-err`;
    const hintId = `${id}-hint`;
    const describedBy = [error ? errorId : '', hint ? hintId : ''].filter(Boolean).join(' ') || null;
    const hasError = !!error || (!removed && showFieldErrors(field as FieldTree<unknown>));
    const custom = this.removeLabel();
    return {
      id,
      ctx: { $implicit: field, row: field, value, index, rowId: id, state: removed ? 'removed' : this.stateOf(value), locked, removed, label, describedBy },
      first: index === 0,
      last: index === lastIndex,
      expanded: !removed && (this.expandedIds().has(id) || hasError),
      error,
      hasError,
      hint,
      errorId,
      hintId,
      editorId: `${id}-editor`,
      aria: {
        remove: custom ? custom(value, index) : this.locale.format('edit.row.listItem.remove', { value: label }),
        restore: this.locale.format('edit.row.restoreItem', { item: label }),
        edit: this.locale.format('edit.row.editItem', { item: label }),
        up: this.locale.format('edit.row.moveUpItem', { item: label }),
        down: this.locale.format('edit.row.moveDownItem', { item: label }),
      },
    };
  }

  private stateOf(value: T): RowState {
    const orig = this.originalByKey();
    if (!orig) return 'unchanged';
    const o = orig.get(this.keyOf()(value));
    if (o === undefined) return 'new';
    return this.equals()(o, value) ? 'unchanged' : 'changed';
  }

  private write(values: T[], ids: string[]): void {
    this.own.set({ for: values, ids });
    this.items()().value.set(values);
  }

  protected add(): void {
    if (this.readOnly() || this.atMax()) return;
    const id = this.newId();
    const row = this.newRow()();
    const values = [...this.values(), row];
    this.write(values, [...this.rowIds(), id]);
    if (this.mode() === 'expandable') this.expandedIds.update((s) => new Set(s).add(id));
    this.announce(this.locale.format('edit.form.status.added', { item: this.itemLabel()(row, values.length - 1) }));
    this.focusAfterRender(() => this.firstField(id));
  }

  protected remove(id: string): void {
    const index = this.rowIds().indexOf(id);
    if (index < 0 || this.readOnly()) return;
    const value = this.values()[index];
    if (this.isLocked()(value)) return;
    const label = this.itemLabel()(value, index);
    const display = this.rows();
    const pos = display.findIndex((r) => r.id === id);
    const restorable = this.originalByKey()?.has(this.keyOf()(value)) ?? false;

    const values = this.values().filter((_, i) => i !== index);
    const ids = this.rowIds().filter((_, i) => i !== index);
    this.removed.update((list) => {
      const shifted = list.map((r) => (r.anchor > index ? { ...r, anchor: r.anchor - 1 } : r));
      return restorable ? [...shifted, { id, value, anchor: index, field: this.detached(value) }] : shifted;
    });
    this.expandedIds.update((s) => {
      const next = new Set(s);
      next.delete(id);
      return next;
    });
    this.write(values, ids);
    this.announce(this.locale.format('edit.form.status.removed', { item: label }));

    if (restorable) {
      this.focusAfterRender(() => this.action(id, 'restore'));
    } else {
      const neighbour = display[pos + 1] ?? display[pos - 1];
      this.focusAfterRender(() => (neighbour ? this.firstField(neighbour.id) : this.addButton()));
    }
  }

  protected restore(id: string): void {
    const entry = this.removed().find((r) => r.id === id);
    if (!entry || this.readOnly()) return;
    const values = [...this.values()];
    const ids = [...this.rowIds()];
    const at = Math.min(entry.anchor, values.length);
    values.splice(at, 0, entry.value);
    ids.splice(at, 0, id);
    this.removed.update((list) => list.filter((r) => r.id !== id).map((r) => (r.anchor >= at ? { ...r, anchor: r.anchor + 1 } : r)));
    this.write(values, ids);
    this.announce(this.locale.format('edit.form.status.restored', { item: this.itemLabel()(entry.value, at) }));
    this.focusAfterRender(() => this.action(id, 'remove'));
  }

  protected move(id: string, delta: -1 | 1): void {
    const index = this.rowIds().indexOf(id);
    const target = index + delta;
    if (index < 0 || this.readOnly() || target < 0 || target >= this.values().length) return;
    const values = [...this.values()];
    const ids = [...this.rowIds()];
    [values[index], values[target]] = [values[target], values[index]];
    [ids[index], ids[target]] = [ids[target], ids[index]];
    this.write(values, ids);
    this.announce(this.locale.format('edit.form.status.moved', { item: this.itemLabel()(values[target], target), n: target + 1 }));
    // Das Verschieben hängt den DOM-Knoten um, dabei geht der Fokus verloren.
    this.focusAfterRender(() => this.action(id, delta < 0 ? 'up' : 'down'));
  }

  protected toggle(id: string): void {
    this.expandedIds.update((s) => {
      const next = new Set(s);
      if (!next.delete(id)) next.add(id);
      return next;
    });
  }

  /** Abgekoppeltes, schreibgeschütztes Feld für eine entfernte Originalzeile. */
  private detached(value: T): FieldTree<T> {
    return form(signal(value), (p) => readonly(p as SchemaPath<T>), { injector: this.injector }) as FieldTree<T>;
  }

  private announce(text: string): void {
    if (this.announcer) this.announcer(text);
    else this.message.set(text);
    this.announced.emit(text);
  }

  private focusAfterRender(target: () => HTMLElement | null): void {
    afterNextRender(() => target()?.focus(), { injector: this.injector });
  }

  private rowEl(id: string): HTMLElement | null {
    return this.host.nativeElement.querySelector<HTMLElement>(`li[data-row-id="${id}"]`);
  }

  private firstField(id: string): HTMLElement | null {
    const row = this.rowEl(id);
    return row?.querySelector<HTMLElement>(`.editor :is(${FIELD_SELECTOR})`) ?? row?.querySelector<HTMLElement>('button') ?? null;
  }

  private action(id: string, name: 'remove' | 'restore' | 'up' | 'down'): HTMLElement | null {
    return this.rowEl(id)?.querySelector<HTMLElement>(`[data-action="${name}"]`) ?? null;
  }

  private addButton(): HTMLElement | null {
    return this.host.nativeElement.querySelector<HTMLElement>('[data-action="add"]');
  }
}
