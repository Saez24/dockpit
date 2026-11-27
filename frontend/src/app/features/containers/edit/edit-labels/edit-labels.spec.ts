import { provideZonelessChangeDetection, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import de from '../../../../../i18n/de.json';
import type { EditSpec } from '../../../../core/api/edit-spec';
import { LOCALE_LOADER } from '../../../../core/i18n/locale-messages';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { EditFormContext } from '../edit-form';
import { fullSpec } from '../edit-spec.fixtures';
import { EditLabels } from './edit-labels';

type Dict = Record<string, string>;
const t = (key: string) => (de as Dict)[key];
const fmt = (key: string, params: Record<string, string>) =>
  Object.entries(params).reduce((s, [k, v]) => s.replaceAll(`{${k}}`, v), t(key));

/** Gültiger Spec mit einem privilegierten Bestandslabel (traefik.enable). */
function privilegedSpec(): EditSpec {
  const s = fullSpec();
  s.mounts = s.mounts!.filter((m) => m.type !== 'npipe');
  s.labels = { ...s.labels, 'traefik.enable': 'false' };
  return s;
}

function plainSpec(): EditSpec {
  const s = fullSpec();
  s.mounts = s.mounts!.filter((m) => m.type !== 'npipe');
  return s;
}

describe('EditLabels', () => {
  const pending = signal(false);
  let fixture: ComponentFixture<EditLabels>;
  let element: HTMLElement;
  let ctx: EditFormContext;

  async function mount(spec: EditSpec) {
    ctx = TestBed.runInInjectionContext(() => new EditFormContext(spec, { pending, readOnly: false }));
    fixture = TestBed.createComponent(EditLabels);
    element = fixture.nativeElement;
    fixture.componentRef.setInput('ctx', ctx);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
  }

  function hints(): string[] {
    return Array.from(element.querySelectorAll('section > p.hint')).map((p) => p.textContent!.trim());
  }

  function sectionError(): HTMLElement | null {
    return element.querySelector('#el-labels-err');
  }

  function rowOf(key: string): HTMLElement {
    return element.querySelector<HTMLInputElement>(`input[aria-label="${t('edit.form.label.key.label')} · Label ${key}"]`)!
      .closest('li')!;
  }

  beforeEach(async () => {
    pending.set(false);
    TestBed.configureTestingModule({
      providers: [provideZonelessChangeDetection(), { provide: LOCALE_LOADER, useValue: async () => de }],
    });
    await TestBed.inject(LocaleService).init();
  });

  afterEach(() => fixture?.destroy());

  describe('Hinweis auf privilegierte Präfixe', () => {
    it('erscheint, wenn das Original ein privilegiertes Label trägt', async () => {
      await mount(privilegedSpec());
      expect(ctx.hasPrivilegedLabels).toBe(true);
      expect(hints()).toContain(t('edit.help.label.privileged'));
      expect(hints()).toContain(t('edit.help.label.reserved'));
    });

    it('fehlt ohne privilegiertes Label im Original', async () => {
      await mount(plainSpec());
      expect(ctx.hasPrivilegedLabels).toBe(false);
      expect(hints()).not.toContain(t('edit.help.label.privileged'));
      expect(hints()).toContain(t('edit.help.label.reserved'));
    });

    it('folgt nur dem Original: neu hinzugefügtes privilegiertes Label blendet ihn nicht ein', async () => {
      await mount(plainSpec());
      ctx.model.update((m) => ({ ...m, labels: [...m.labels, { rowId: 'n1', key: 'traefik.enable', value: 'true' }] }));
      fixture.detectChanges();
      expect(hints()).not.toContain(t('edit.help.label.privileged'));
    });

    it('fehlt bei labels: null', async () => {
      const s = plainSpec();
      s.labels = null;
      await mount(s);
      expect(ctx.hasPrivilegedLabels).toBe(false);
      expect(hints()).not.toContain(t('edit.help.label.privileged'));
    });

    it('erkennt privilegierte Schlüssel im Original auch in Großschreibung', async () => {
      const s = plainSpec();
      s.labels = { ...s.labels, 'Caddy.reverse_proxy': 'x' };
      await mount(s);
      expect(ctx.hasPrivilegedLabels).toBe(true);
    });
  });

  describe('privilegierte Bestandslabels sind nicht gesperrt (Host-Freigabe unbekannt)', () => {
    it('Schlüssel bearbeitbar, Entfernen möglich', async () => {
      await mount(privilegedSpec());
      const row = rowOf('traefik.enable');
      expect(row.querySelector<HTMLInputElement>('input[id$="-key"]')!.readOnly).toBe(false);
      expect(row.querySelector('[data-action="remove"]')).not.toBeNull();
    });
  });

  describe('entferntes Bestandslabel + Server-Befund', () => {
    async function removeAndReport(code = 'label_privileged') {
      await mount(privilegedSpec());
      rowOf('traefik.enable').querySelector<HTMLButtonElement>('[data-action="remove"]')!.click();
      fixture.detectChanges();
      expect(ctx.model().labels.some((l) => l.key === 'traefik.enable')).toBe(false);
      ctx.submit();
      ctx.setServerViolations([{ code, path: 'labels.traefik.enable' }]);
      fixture.detectChanges();
    }

    it('Abschnittsfehler nennt den Schlüssel; Zurücksetzen lässt ihn verschwinden', async () => {
      await removeAndReport();
      expect(sectionError()!.textContent).toContain(fmt('edit.validation.label.privilegedRemoved', { key: 'traefik.enable' }));

      element.querySelector<HTMLButtonElement>('button.reset')!.click();
      fixture.detectChanges();
      expect(ctx.model().labels.some((l) => l.key === 'traefik.enable')).toBe(true);
      expect(sectionError()).toBeNull();
      expect(ctx.errors()).toEqual([]);
    });

    it('label_reserved nutzt den eigenen Removed-Text', async () => {
      await removeAndReport('label_reserved');
      expect(sectionError()!.textContent).toContain(fmt('edit.validation.label.reservedRemoved', { key: 'traefik.enable' }));
    });

    it('Wiederherstellen der Zeile lässt den Fehler verschwinden', async () => {
      await removeAndReport();
      rowOf('traefik.enable').querySelector<HTMLButtonElement>('[data-action="restore"]')!.click();
      fixture.detectChanges();
      expect(sectionError()).toBeNull();
    });

    it('jede andere Label-Änderung lässt den Fehler ebenfalls verschwinden', async () => {
      await removeAndReport();
      ctx.model.update((m) => ({ ...m, labels: m.labels.map((l) => (l.key === 'app.name' ? { ...l, value: 'other' } : l)) }));
      fixture.detectChanges();
      expect(sectionError()).toBeNull();
    });
  });
});
