import { Component, provideZonelessChangeDetection, signal, viewChild } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { FormField, form } from '@angular/forms/signals';
import de from '../../../i18n/de.json';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { RowEditor, RowList, RowListMode, RowSummary, deepEqual } from './row-list';

interface Env {
  name: string;
  value: string;
}

const ORIGINAL: Env[] = [
  { name: 'TZ', value: 'Europe/Berlin' },
  { name: 'PUID', value: '99' },
  { name: 'com.docker.x', value: 'locked' },
];

@Component({
  imports: [RowList, RowEditor, RowSummary, FormField],
  template: `
    <h3 id="env-h">Variablen</h3>
    <app-row-list
      [items]="f.env"
      [original]="original"
      [newRow]="newRow"
      [itemLabel]="itemLabel"
      [keyOf]="keyOf"
      [isLocked]="isLocked"
      [lockedHint]="lockedHint"
      [rowError]="rowError"
      [max]="max()"
      [mode]="mode()"
      [orderable]="orderable()"
      [readOnly]="readOnlyList()"
      [columns]="['Name', 'Wert']"
      addLabel="Variable hinzufügen"
      emptyText="Keine Variablen gesetzt."
      labelledBy="env-h"
    >
      <ng-template [appRowEditor]="f.env" let-row let-i="index" let-id="rowId" let-label="label" let-describedBy="describedBy">
        <input class="name" [id]="id + '-name'" [formField]="row.name" [attr.aria-label]="'Name von ' + label" [attr.aria-describedby]="describedBy" [attr.data-index]="i" />
        <input class="value" [id]="id + '-value'" [formField]="row.value" [attr.aria-label]="'Wert von ' + label" />
      </ng-template>
      <ng-template [appRowSummary]="f.env" let-value="value">
        <span class="sum">{{ value.name }}={{ value.value }}</span>
      </ng-template>
    </app-row-list>
  `,
})
class Host {
  readonly model = signal({ env: ORIGINAL.map((e) => ({ ...e })) });
  readonly f = form(this.model);
  readonly original = ORIGINAL;
  readonly max = signal<number | null>(256);
  readonly mode = signal<RowListMode>('compact');
  readonly orderable = signal(false);
  readonly readOnlyList = signal(false);
  readonly list = viewChild.required(RowList<Env>);
  readonly newRow = (): Env => ({ name: '', value: '' });
  readonly itemLabel = (row: Env, i: number) => `Variable ${row.name || i + 1}`;
  readonly keyOf = (row: Env) => row.name;
  readonly isLocked = (row: Env) => row.name.startsWith('com.docker.');
  readonly lockedHint = () => 'Von Docker gesetzt.';
  readonly rowError = (row: Env) => (row.name === 'BAD' ? 'Die Variable BAD gibt es schon.' : null);
}

describe('deepEqual', () => {
  it('vergleicht strukturell', () => {
    expect(deepEqual({ a: [1, { b: 2 }] }, { a: [1, { b: 2 }] })).toBe(true);
    expect(deepEqual({ a: 1 }, { a: 1, b: undefined })).toBe(false);
    expect(deepEqual([1], { 0: 1 })).toBe(false);
    expect(deepEqual(null, {})).toBe(false);
  });
});

describe('RowList', () => {
  let fixture: ComponentFixture<Host>;
  let host: Host;

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [provideZonelessChangeDetection(), { provide: LOCALE_LOADER, useValue: async () => de }],
    });
    await TestBed.inject(LocaleService).init();
    fixture = TestBed.createComponent(Host);
    host = fixture.componentInstance;
    await render();
  });

  const el = () => fixture.nativeElement as HTMLElement;
  const rows = () => [...el().querySelectorAll<HTMLLIElement>('li.row')];
  const btn = (row: Element, action: string) => row.querySelector<HTMLButtonElement>(`[data-action="${action}"]`);
  const addBtn = () => el().querySelector<HTMLButtonElement>('[data-action="add"]')!;
  const status = () => el().querySelector('[role="status"]')!.textContent!.trim();
  const envNames = () => host.model().env.map((e) => e.name);
  async function render() {
    fixture.detectChanges();
    await fixture.whenStable();
  }
  async function click(b: HTMLElement | null) {
    expect(b).toBeTruthy();
    b!.click();
    await render();
  }

  it('rendert eine Zeile je Eintrag, Template-Kontext mit row, index und stabiler rowId', () => {
    expect(rows().length).toBe(3);
    const names = rows().map((r) => r.querySelector<HTMLInputElement>('input.name')!);
    expect(names.map((i) => i.value)).toEqual(['TZ', 'PUID', 'com.docker.x']);
    expect(names.map((i) => i.dataset['index'])).toEqual(['0', '1', '2']);
    const ids = rows().map((r) => r.dataset['rowId']);
    expect(new Set(ids).size).toBe(3);
    expect(names[0].id).toBe(`${ids[0]}-name`);
    expect(el().querySelector('ul')!.getAttribute('aria-labelledby')).toBe('env-h');
    expect(el().querySelector('.head')!.getAttribute('aria-hidden')).toBe('true');
  });

  it('Apple-Stil: Hinzufügen als Tonal-Pille, Zeilenaktionen als Text-Buttons', () => {
    expect(addBtn().classList).toContain('mat-tonal-button');
    expect(btn(rows()[0], 'remove')!.classList).toContain('mat-mdc-button');
    expect(btn(rows()[0], 'remove')!.classList).not.toContain('mat-mdc-outlined-button');
  });

  it('Zähler sichtbar und für Screenreader', () => {
    expect(el().querySelector('.count [aria-hidden="true"]')!.textContent!.trim()).toBe('3 / 256');
    expect(el().querySelector('.count .visually-hidden')!.textContent!.trim()).toBe('3 von 256 Einträgen');
  });

  it('Buttons tragen kontextbezogene zugängliche Namen', () => {
    expect(btn(rows()[0], 'remove')!.getAttribute('aria-label')).toBe('Variable TZ entfernen');
    expect(btn(rows()[0], 'remove')!.textContent!.trim()).toBe('Entfernen');
  });

  it('gesperrte Zeile hat keinen Entfernen-Button, aber Hinweis und describedBy', () => {
    const locked = rows()[2];
    expect(locked.classList).toContain('is-locked');
    expect(btn(locked, 'remove')).toBeNull();
    const hint = locked.querySelector('.hint')!;
    expect(hint.textContent!.trim()).toBe('Von Docker gesetzt.');
    expect(locked.querySelector('input.name')!.getAttribute('aria-describedby')).toBe(hint.id);
    expect(locked.textContent).toContain(de['edit.row.state.locked']);
  });

  it('Hinzufügen: neue Zeile im Modell, Fokus auf erstem Feld, Live-Ansage, Marke „neu“', async () => {
    await click(addBtn());
    expect(host.model().env.length).toBe(4);
    const added = rows()[3];
    expect(document.activeElement).toBe(added.querySelector('input.name'));
    expect(status()).toBe('Variable 4 hinzugefügt.');
    expect(added.classList).toContain('is-new');
    expect(added.querySelector('.badge')!.textContent!.trim()).toBe(de['edit.row.state.new']);
  });

  it('Bearbeiten in der Zeile behält die rowId und markiert „geändert“', async () => {
    const id = rows()[0].dataset['rowId'];
    const input = rows()[0].querySelector<HTMLInputElement>('input.value')!;
    input.value = 'UTC';
    input.dispatchEvent(new Event('input'));
    await render();
    expect(host.model().env[0].value).toBe('UTC');
    expect(rows()[0].dataset['rowId']).toBe(id);
    expect(rows()[0].classList).toContain('is-changed');
    expect(rows()[0].querySelector('.visually-hidden')!.textContent).toBe(de['edit.row.state.changed']);
    expect(host.list().changeCount()).toBe(1);
  });

  it('Neue Zeile entfernen: verschwindet, Fokus auf Nachbarzeile bzw. Hinzufügen-Button', async () => {
    await click(addBtn());
    await click(addBtn());
    const [, , , a, b] = rows();
    await click(btn(a, 'remove'));
    expect(rows().length).toBe(4);
    expect(document.activeElement).toBe(b.querySelector('input.name'));
    expect(status()).toBe('Variable 4 entfernt.');
    // letzte Zeile entfernen → vorherige Zeile
    await click(btn(b, 'remove'));
    expect(document.activeElement).toBe(rows()[2].querySelector('input.name'));
  });

  it('Letzte Zeile entfernen → Fokus auf Hinzufügen-Button', async () => {
    host.model.set({ env: [] });
    await render();
    await click(addBtn());
    await click(btn(rows()[0], 'remove'));
    expect(rows().length).toBe(0);
    expect(document.activeElement).toBe(addBtn());
    expect(el().querySelector('.empty')!.textContent!.trim()).toBe('Keine Variablen gesetzt.');
  });

  it('Originalzeile entfernen: bleibt durchgestrichen stehen, nicht im Modell, wiederherstellbar', async () => {
    const id = rows()[0].dataset['rowId'];
    await click(btn(rows()[0], 'remove'));
    expect(envNames()).toEqual(['PUID', 'com.docker.x']);
    const removed = rows()[0];
    expect(removed.dataset['rowId']).toBe(id);
    expect(removed.classList).toContain('is-removed');
    expect(removed.querySelector<HTMLInputElement>('input.name')!.readOnly).toBe(true);
    // Zustand sichtbar (nicht nur für Screenreader), wie „neu“.
    const badge = removed.querySelector('.badge')!;
    expect(badge.textContent!.trim()).toBe(de['edit.row.state.removed']);
    expect(badge.classList).not.toContain('visually-hidden');
    const restore = btn(removed, 'restore')!;
    expect(restore.getAttribute('aria-label')).toBe('Variable TZ wiederherstellen');
    expect(document.activeElement).toBe(restore);
    expect(status()).toBe('Variable TZ entfernt.');
    expect(host.list().changeCount()).toBe(1);

    await click(restore);
    expect(envNames()).toEqual(['TZ', 'PUID', 'com.docker.x']);
    expect(rows()[0].classList).not.toContain('is-removed');
    expect(document.activeElement).toBe(btn(rows()[0], 'remove'));
    expect(status()).toBe('Variable TZ wiederhergestellt.');
    expect(host.list().changeCount()).toBe(0);
  });

  it('max erreicht: Hinzufügen aria-disabled, fokussierbar, Hinweis, kein Effekt', async () => {
    host.max.set(3);
    await render();
    const add = addBtn();
    expect(add.getAttribute('aria-disabled')).toBe('true');
    expect(add.disabled).toBe(false);
    const hint = el().querySelector(`#${add.getAttribute('aria-describedby')}`)!;
    expect(hint.textContent!.trim()).toBe('Höchstens 3 Einträge erlaubt.');
    await click(add);
    expect(host.model().env.length).toBe(3);
  });

  it('Zeilenfehler: Rahmen, Text unter der Zeile, describedBy am ersten Feld', async () => {
    host.model.update((m) => ({ env: [...m.env, { name: 'BAD', value: '' }] }));
    await render();
    const row = rows()[3];
    expect(row.classList).toContain('is-error');
    const err = row.querySelector('.err')!;
    expect(err.textContent!.trim()).toBe('Die Variable BAD gibt es schon.');
    expect(row.querySelector('input.name')!.getAttribute('aria-describedby')).toBe(err.id);
  });

  it('Verschieben: Modell und Reihenfolge, Fokus bleibt am Button, Rand aria-disabled', async () => {
    host.orderable.set(true);
    await render();
    const first = rows()[0];
    const up = btn(first, 'up')!;
    expect(up.getAttribute('aria-disabled')).toBe('true');
    expect(up.getAttribute('aria-label')).toBe('Variable TZ nach oben verschieben');
    await click(btn(first, 'down'));
    expect(envNames()).toEqual(['PUID', 'TZ', 'com.docker.x']);
    expect(rows()[1]).toBe(first);
    expect(document.activeElement).toBe(btn(first, 'down'));
    expect(status()).toBe('Variable TZ steht jetzt an Position 2.');
    expect(btn(rows()[2], 'down')!.getAttribute('aria-disabled')).toBe('true');
  });

  it('expandable: Zusammenfassung, Bearbeiten klappt auf (aria-expanded/controls), neue Zeile offen', async () => {
    host.mode.set('expandable');
    await render();
    const row = rows()[0];
    expect(row.querySelector('.sum')!.textContent).toBe('TZ=Europe/Berlin');
    expect(row.querySelector('.editor')).toBeNull();
    const edit = btn(row, 'edit')!;
    expect(edit.getAttribute('aria-expanded')).toBe('false');
    expect(edit.getAttribute('aria-label')).toBe('Variable TZ bearbeiten');
    await click(edit);
    expect(edit.getAttribute('aria-expanded')).toBe('true');
    expect(row.querySelector('.editor')!.id).toBe(edit.getAttribute('aria-controls'));
    expect(btn(rows()[2], 'edit')).toBeNull(); // gesperrt

    await click(addBtn());
    const added = rows()[3];
    expect(btn(added, 'edit')!.getAttribute('aria-expanded')).toBe('true');
    expect(document.activeElement).toBe(added.querySelector('input.name'));
  });

  it('Host-Klasse rl-compact nur im Modus compact (Ausrichtung der Aktionen)', async () => {
    const list = el().querySelector('app-row-list')!;
    expect(list.classList).toContain('rl-compact');
    host.mode.set('expandable');
    await render();
    expect(list.classList).not.toContain('rl-compact');
  });

  it('Leerzustand kompakt: kein Zähler, Leertext und Hinzufügen in einer Zeile', async () => {
    host.model.set({ env: [] });
    await render();
    expect(el().querySelector('.count')).toBeNull();
    expect(el().querySelector('.head')).toBeNull();
    const foot = el().querySelector('.foot.is-empty')!;
    expect(foot.querySelector('.empty')!.textContent!.trim()).toBe('Keine Variablen gesetzt.');
    expect(foot.contains(addBtn())).toBe(true);
    await click(addBtn());
    // Ab einer Zeile steht der Zähler im Kopf neben den Spalten.
    const top = el().querySelector('.top')!;
    expect(top.querySelector('.head')).not.toBeNull();
    expect(top.querySelector('.count [aria-hidden="true"]')!.textContent!.trim()).toBe('1 / 256');
    expect(el().querySelector('.foot')!.classList).not.toContain('is-empty');
  });

  it('block: offene Gruppe je Eintrag mit Kontextlabel, ohne Kopf und Zusammenfassung', async () => {
    host.mode.set('block');
    await render();
    const list = el().querySelector('app-row-list')!;
    expect(list.classList).toContain('rl-block');
    expect(list.classList).not.toContain('rl-compact');
    expect(el().querySelector('.top')).toBeNull();
    expect(el().querySelector('.summary')).toBeNull();
    expect(el().querySelector('[data-action="edit"]')).toBeNull();
    const group = rows()[0].querySelector('.body')!;
    expect(group.getAttribute('role')).toBe('group');
    expect(group.getAttribute('aria-label')).toBe('Variable TZ');
    // Felder ohne Klick sichtbar; Hinzufügen fokussiert das erste Feld des neuen Blocks.
    expect(rows()[0].querySelector<HTMLInputElement>('input.name')!.value).toBe('TZ');
    await click(addBtn());
    expect(document.activeElement).toBe(rows()[3].querySelector('input.name'));
    // Marken „neu“ rendert im Block das Editor-Template (Label-Spalte), nicht die Liste.
    expect(rows()[3].querySelector('.badge')).toBeNull();
  });

  it('readOnly: keine Hinzufügen-/Entfernen-Buttons', async () => {
    host.readOnlyList.set(true);
    await render();
    expect(el().querySelector('[data-action="add"]')).toBeNull();
    expect(el().querySelector('[data-action="remove"]')).toBeNull();
  });

  it('Austausch von außen mit anderer Länge erzeugt neue Zeilen', async () => {
    host.model.set({ env: [{ name: 'A', value: '1' }] });
    await render();
    expect(rows().length).toBe(1);
    expect(rows()[0].querySelector<HTMLInputElement>('input.name')!.value).toBe('A');
  });
});
