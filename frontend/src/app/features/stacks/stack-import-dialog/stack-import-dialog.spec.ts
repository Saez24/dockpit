import { HttpErrorResponse } from '@angular/common/http';
import { createEnvironmentInjector, EnvironmentInjector, Injector, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { MAT_DIALOG_DATA, MatDialog, MatDialogRef } from '@angular/material/dialog';
import de from '../../../../i18n/de.json';
import { parseImportResult, StackEnvFile } from '../../../core/api/stack';
import { StackService } from '../../../core/api/stack.service';
import { AuthService } from '../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { openStackImport, StackImportDialog } from './stack-import-dialog';

describe('StackImportDialog', () => {
  it('verweist bei env_file_outside_project auf die Secrets-Ordner samt Grenze', async () => {
    const close = vi.fn();
    const importCompose = vi.fn().mockRejectedValue(new HttpErrorResponse({
      status: 422,
      error: { error: 'stack_invalid', findings: [{ code: 'env_file_outside_project', path: 'services.app.env_file', line: 3, column: 1 }] },
    }));
    TestBed.configureTestingModule({
      providers: [
        { provide: MAT_DIALOG_DATA, useValue: { project: 'media' } },
        { provide: MatDialogRef, useValue: { close } },
        { provide: StackService, useValue: { importCompose } },
        { provide: AuthService, useValue: { requestElevation: async () => true, elevated: signal(true), user: signal('anna') } },
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
    const fixture = TestBed.createComponent(StackImportDialog);
    const element = fixture.nativeElement as HTMLElement;
    fixture.detectChanges();
    expect(element.querySelector('app-env-file-hint')).toBeNull();

    const input = element.querySelector<HTMLInputElement>('#stack-import-file')!;
    Object.defineProperty(input, 'files', { value: { item: () => new File(['services: {}'], 'compose.yaml') } });
    input.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    element.querySelector<HTMLButtonElement>('[type="submit"]')!.click();
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(element.querySelector('app-env-file-hint')).not.toBeNull();
    });
    expect(element.querySelector('app-env-file-hint')!.textContent).toContain('format: raw');

    element.querySelector<HTMLButtonElement>('[data-action="secret-folders"]')!.click();
    expect(close).toHaveBeenCalledWith('folders');
  });

  it('zeigt für Codes ohne stackFindings-Text den Katalogtext', async () => {
    const importCompose = vi.fn().mockRejectedValue(new HttpErrorResponse({
      status: 422,
      error: { error: 'policy_violation', findings: [
        { code: 'bind_source_missing', path: 'services.app.mounts[/app/media]', line: 0, column: 0 },
        { code: 'bind_untrusted_path', path: 'services.app.mounts[/app/data]', line: 0, column: 0 },
      ] },
    }));
    await configure(importCompose, [
      { provide: MAT_DIALOG_DATA, useValue: { project: 'media' } },
      { provide: MatDialogRef, useValue: { close: vi.fn() } },
    ]);
    const fixture = TestBed.createComponent(StackImportDialog);
    const element = fixture.nativeElement as HTMLElement;
    fixture.detectChanges();
    submitFile(element);
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(element.textContent).toContain(de['edit.validation.mount.bind.missing']);
      expect(element.textContent).toContain(de['edit.validation.mount.bind.untrustedPath']);
    });
    expect(element.textContent).not.toContain(de['form.invalid']);
  });
});

const REVISION = 'a'.repeat(43);
const FILES: StackEnvFile[] = [
  { service: 'app', name: 'app.env', source: 'project' },
  { service: 'app', name: '<img src=x onerror=alert(1)>.env', source: 'ui' },
  { service: 'db', name: 'db.env', source: 'policy' },
];

function response(extra: object) {
  return parseImportResult({ revision: REVISION, findings: [], ...extra });
}

const elevated = signal(true);
const user = signal<string | null>('anna');

async function configure(importCompose: unknown, providers: unknown[] = []) {
  elevated.set(true);
  user.set('anna');
  TestBed.configureTestingModule({
    providers: [
      { provide: StackService, useValue: { importCompose } },
      { provide: AuthService, useValue: { requestElevation: async () => true, elevated, user } },
      { provide: LOCALE_LOADER, useValue: async () => de },
      ...(providers as []),
    ],
  });
  await TestBed.inject(LocaleService).init();
}

function submitFile(element: ParentNode) {
  const input = element.querySelector<HTMLInputElement>('#stack-import-file')!;
  Object.defineProperty(input, 'files', { value: { item: () => new File(['services: {}'], 'compose.yaml') } });
  input.dispatchEvent(new Event('change'));
  TestBed.tick();
  element.querySelector<HTMLButtonElement>('[type="submit"]')!.click();
}

describe('StackImportDialog: gelesene Env-Dateien', () => {
  async function run(extra: object, during: () => void = () => undefined) {
    const close = vi.fn();
    const importCompose = vi.fn(async () => {
      during();
      return response(extra);
    });
    await configure(importCompose, [
      { provide: MAT_DIALOG_DATA, useValue: { project: 'media' } },
      { provide: MatDialogRef, useValue: { close } },
    ]);
    const fixture = TestBed.createComponent(StackImportDialog);
    const element = fixture.nativeElement as HTMLElement;
    document.body.appendChild(element);
    fixture.detectChanges();
    submitFile(element);
    await vi.waitFor(() => expect(importCompose).toHaveBeenCalled());
    await fixture.whenStable();
    return { close, importCompose, element };
  }

  it('zeigt Liste und Quellen, Namen nur als Text, und erlaubt kein zweites Absenden', async () => {
    const { close, element } = await run({ envFiles: FILES, envFilesTruncated: false });
    await vi.waitFor(() => expect(element.querySelector('table')).not.toBeNull());

    expect(close).not.toHaveBeenCalled();
    const rows = [...element.querySelectorAll('tbody tr')].map(tr => [...tr.children].map(td => td.textContent!.trim()));
    expect(rows).toEqual([
      ['app', 'app.env', 'Projektordner'],
      ['app', '<img src=x onerror=alert(1)>.env', 'Secrets-Ordner'],
      ['db', 'db.env', 'Policy'],
    ]);
    expect(element.querySelector('img')).toBeNull();
    expect(element.querySelector('form')).toBeNull();
    expect(element.querySelector('[type="submit"]')).toBeNull();
    expect(element.querySelector('[data-truncated]')).toBeNull();
    await vi.waitFor(() => expect(document.activeElement?.id).toBe('stack-import-title'));
    expect(document.activeElement!.textContent).toContain('Gelesene Env-Dateien');

    element.querySelector<HTMLButtonElement>('[data-action="done"]')!.click();
    expect(close).toHaveBeenCalledWith(true);
    element.remove();
  });

  it('zeigt den Kürzungshinweis auch ohne Einträge', async () => {
    const { close, element } = await run({ envFiles: [], envFilesTruncated: true });
    await vi.waitFor(() => expect(element.querySelector('[data-truncated]')).not.toBeNull());
    expect(element.querySelector('table')).toBeNull();
    expect(close).not.toHaveBeenCalled();
    element.remove();
  });

  it('schließt bei leerer, vollständiger Liste wie bisher sofort', async () => {
    const { close, element } = await run({ envFiles: [], envFilesTruncated: false });
    await vi.waitFor(() => expect(close).toHaveBeenCalledWith(true));
    element.remove();
  });

  it.each([
    ['fehlende Felder', {}],
    ['unerwarteter Typ', { envFiles: 'x', envFilesTruncated: false }],
  ])('meldet die Liste als unvollständig statt als leer: %s', async (_label, extra) => {
    const { close, element } = await run(extra);
    await vi.waitFor(() => expect(element.querySelector('[data-truncated]')).not.toBeNull());
    expect(element.querySelector('table')).toBeNull();
    expect(close).not.toHaveBeenCalled();
    element.remove();
  });

  const listed = { envFiles: FILES, envFilesTruncated: false };

  it.each([
    ['der Verwaltungszugriff endet', () => elevated.set(false)],
    ['der Benutzer wechselt', () => user.set('bernd')],
    ['die Sitzung endet', () => user.set(null)],
  ])('verwirft die Namen und schließt mit Erfolg, wenn %s', async (_label, change) => {
    const { close, element } = await run(listed);
    await vi.waitFor(() => expect(element.querySelector('table')).not.toBeNull());
    expect(close).not.toHaveBeenCalled();

    change();
    TestBed.tick();
    expect(close).toHaveBeenCalledWith(true);
    expect(element.querySelector('table')).toBeNull();
    expect(element.querySelector('form')).toBeNull();
    element.remove();
  });

  it('verwirft die Namen sofort, wenn der Benutzer während des Imports wechselt', async () => {
    const { close, element } = await run(listed, () => user.set('bernd'));
    await vi.waitFor(() => expect(close).toHaveBeenCalledWith(true));
    expect(element.querySelector('table')).toBeNull();
    element.remove();
  });

  it('bleibt bei veraltetem Verwaltungszugriff offen und reagiert erst auf das spätere Ende', async () => {
    const { close, element } = await run(listed, () => elevated.set(false));
    await vi.waitFor(() => expect(element.querySelector('table')).not.toBeNull());
    TestBed.tick();
    expect(close).not.toHaveBeenCalled();

    elevated.set(true); // refresh()
    TestBed.tick();
    expect(close).not.toHaveBeenCalled();

    elevated.set(false);
    TestBed.tick();
    expect(close).toHaveBeenCalledWith(true);
    element.remove();
  });

  it.each(['Escape', 'Backdrop'])('meldet nach %s im Ergebnisschritt den Erfolg', async (way) => {
    await configure(vi.fn().mockResolvedValue(response({ envFiles: FILES, envFilesTruncated: false })));
    const result = openStackImport(TestBed.inject(Injector), 'media');
    TestBed.tick();
    submitFile(document);
    await vi.waitFor(() => {
      TestBed.tick();
      expect(document.querySelector('table')).not.toBeNull();
    });
    if (way === 'Escape') {
      document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', keyCode: 27, bubbles: true }));
    } else {
      document.querySelector<HTMLElement>('.cdk-overlay-backdrop')!.click();
    }
    await expect(result).resolves.toBe(true);
    TestBed.inject(MatDialog).closeAll();
  });

  function openOwned() {
    const owner = createEnvironmentInjector([], TestBed.inject(EnvironmentInjector));
    const result = openStackImport(owner, 'media');
    TestBed.tick();
    submitFile(document);
    return { owner, result };
  }

  it('schließt im Ergebnisschritt mit dem Aufrufer und meldet den Erfolg', async () => {
    await configure(vi.fn().mockResolvedValue(response({ envFiles: FILES, envFilesTruncated: false })));
    const { owner, result } = openOwned();
    await vi.waitFor(() => {
      TestBed.tick();
      expect(document.querySelector('table')).not.toBeNull();
    });

    owner.destroy();
    await expect(result).resolves.toBe(true);
    await vi.waitFor(() => expect(TestBed.inject(MatDialog).openDialogs).toHaveLength(0));
  });

  it('schließt während des Imports mit dem Aufrufer ohne Erfolgsmeldung', async () => {
    let finish!: (value: unknown) => void;
    const importCompose = vi.fn(() => new Promise(resolve => (finish = resolve)));
    await configure(importCompose);
    const { owner, result } = openOwned();
    await vi.waitFor(() => expect(importCompose).toHaveBeenCalled());

    owner.destroy();
    await expect(result).resolves.toBe(false);
    await vi.waitFor(() => expect(TestBed.inject(MatDialog).openDialogs).toHaveLength(0));
    finish(response({ envFiles: FILES, envFilesTruncated: false }));
    await Promise.resolve();
    expect(document.querySelector('table')).toBeNull();
  });

  it('meldet Escape vor dem Import weiterhin als Abbruch', async () => {
    await configure(vi.fn());
    const result = openStackImport(TestBed.inject(Injector), 'media');
    TestBed.tick();
    document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', keyCode: 27, bubbles: true }));
    await expect(result).resolves.toBe(false);
  });
});

describe('StackImportDialog: Fokus, Ansagen und Feldfehler', () => {
  async function setup(importCompose: unknown = vi.fn()) {
    await configure(importCompose, [
      { provide: MAT_DIALOG_DATA, useValue: { project: 'media' } },
      { provide: MatDialogRef, useValue: { close: vi.fn() } },
    ]);
    const fixture = TestBed.createComponent(StackImportDialog);
    const element = fixture.nativeElement as HTMLElement;
    document.body.appendChild(element);
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        TestBed.tick();
        await new Promise(r => setTimeout(r, 0));
      }
    };
    await settle();
    const get = <T extends HTMLElement = HTMLButtonElement>(selector: string) => element.querySelector<T>(selector)!;
    const click = async (selector: string) => {
      get(selector).click();
      await settle();
    };
    const choose = async (selector: string, content: string) => {
      const input = get<HTMLInputElement>(selector);
      Object.defineProperty(input, 'files', { configurable: true, value: { item: () => new File([content], 'f') } });
      input.dispatchEvent(new Event('change'));
      await settle();
    };
    const type = async (selector: string, value: string) => {
      const input = get<HTMLInputElement>(selector);
      input.value = value;
      input.dispatchEvent(new Event('input'));
      await settle();
    };
    return { element, settle, get, click, choose, type };
  }

  const paths = (element: HTMLElement) => [...element.querySelectorAll<HTMLInputElement>('.env-row input[type="text"]')];

  it('fokussiert neue Env-Zeilen, nach dem Entfernen die Nachbarzeile bzw. „hinzufügen“', async () => {
    const { element, click } = await setup();
    await click('[data-action="import-context"]');
    await click('[data-action="add-env"]');
    expect(document.activeElement).toBe(paths(element)[0]);
    await click('[data-action="add-env"]');
    expect(document.activeElement).toBe(paths(element)[1]);

    const groups = element.querySelectorAll('.env-row[role="group"]');
    expect(groups[1].getAttribute('aria-label')).toBe('Env-Datei 2');
    const remove = element.querySelectorAll<HTMLButtonElement>('[data-action="remove-env"]');
    expect(remove[1].getAttribute('aria-label')).toBe(`${de['stacks.import.removeEnvFile']}: Env-Datei 2`);

    const second = paths(element)[1];
    remove[0].click();
    TestBed.tick();
    await new Promise(r => setTimeout(r, 0));
    expect(document.activeElement).toBe(second);
    await click('[data-action="remove-env"]');
    expect(document.activeElement?.getAttribute('data-action')).toBe('add-env');
    element.remove();
  });

  it('verknüpft Eingabefehler mit dem Feld, nennt die Zeilennummer und fokussiert es', async () => {
    const { element, get, click, choose, type } = await setup();
    await choose('#stack-import-file', 'services: {}');
    await click('[data-action="import-context"]');
    await type('#stack-project-directory', 'relativ');
    await click('[type="submit"]');
    const directory = get<HTMLInputElement>('#stack-project-directory');
    expect(document.activeElement).toBe(directory);
    expect(directory.getAttribute('aria-invalid')).toBe('true');
    expect(directory.getAttribute('aria-describedby')).toBe('stack-project-directory-help stack-import-error');

    await type('#stack-project-directory', '');
    await click('[data-action="add-env"]');
    await type('.env-row input[type="text"]', 'app.env');
    await click('[type="submit"]');
    const fileInput = get<HTMLInputElement>('.env-row input[type="file"]');
    expect(document.activeElement).toBe(fileInput);
    expect(fileInput.getAttribute('aria-invalid')).toBe('true');
    expect(fileInput.getAttribute('aria-describedby')).toBe('stack-import-error');
    expect(directory.hasAttribute('aria-invalid')).toBe(false);
    expect(get('#stack-import-error').textContent).toBe(`Env-Datei 1: ${de['stacks.import.envFileIncomplete']}`);
    // Sichtbar steht der Text direkt unter dem Feld, die alert-Kopie ist nur für Screenreader.
    expect(get('#stack-import-error').classList).toContain('visually-hidden');
    expect(fileInput.nextElementSibling?.textContent).toContain(de['stacks.import.envFileIncomplete']);
    element.remove();
  });

  it('setzt den Feldfehler beim Korrigieren eines Textfelds zurück', async () => {
    const { element, get, click, choose, type } = await setup();
    await choose('#stack-import-file', 'services: {}');
    await click('[data-action="import-context"]');
    await type('#stack-project-directory', 'relativ');
    await click('[type="submit"]');
    await type('#stack-project-directory', '/srv');
    const directory = get('#stack-project-directory');
    expect(directory.hasAttribute('aria-invalid')).toBe(false);
    expect(directory.getAttribute('aria-describedby')).toBe('stack-project-directory-help');
    expect(element.querySelector('#stack-import-error, [data-field-error]')).toBeNull();
    element.remove();
  });

  it('sagt den laufenden Import an und behält nach 422 den Fokus im Dialog, Listen außerhalb des alert', async () => {
    let fail!: (error: unknown) => void;
    const importCompose = vi.fn(() => new Promise((_, reject) => (fail = reject)));
    const { element, settle, get, click, choose } = await setup(importCompose);
    const live = get('[data-live]');
    expect(live.getAttribute('role')).toBe('status');
    expect(live.textContent!.trim()).toBe('');
    await choose('#stack-import-file', 'services: {}');
    get('[type="submit"]').focus();
    await click('[type="submit"]');
    expect(live.textContent!.trim()).toBe(de['stacks.import.busy']);
    expect(get('[type="submit"]').disabled).toBe(false);
    expect(get('[type="submit"]').getAttribute('aria-disabled')).toBe('true');
    await click('[type="submit"]');
    expect(importCompose).toHaveBeenCalledTimes(1);

    fail(new HttpErrorResponse({ status: 422, error: {
      error: 'stack_invalid', findings: [{ code: 'env_file_outside_project', path: 'services.app.env_file', line: 3, column: 1 }],
    } }));
    await settle();
    expect(document.activeElement).toBe(get('[type="submit"]'));
    expect(live.textContent!.trim()).toBe('');
    const alert = get('[role="alert"]');
    expect(alert.querySelector('ul, app-env-file-hint')).toBeNull();
    expect(element.querySelector('app-env-file-hint')).not.toBeNull();
    element.remove();
  });

  it('sagt „Liste gekürzt“ im Ergebnisschritt in derselben Region an', async () => {
    const importCompose = vi.fn(async () => response({ envFiles: FILES, envFilesTruncated: true }));
    const { element, get, click, choose } = await setup(importCompose);
    const live = get('[data-live]');
    await choose('#stack-import-file', 'services: {}');
    await click('[type="submit"]');
    expect(element.querySelector('table[role="table"]')).not.toBeNull();
    expect(get('[data-live]')).toBe(live);
    expect(live.textContent!.trim()).toBe(de['stacks.import.read.truncated']);
    element.remove();
  });
});

describe('parseImportResult', () => {
  it('verwirft ungültige Einträge und meldet die Liste dann als unvollständig', () => {
    const result = response({ envFiles: [FILES[0], { service: 'app', name: 'x', source: 'other' }, null], envFilesTruncated: false });
    expect(result.envFiles).toEqual([FILES[0]]);
    expect(result.envFilesTruncated).toBe(true);
  });

  it('begrenzt auf 512 Einträge', () => {
    const result = response({ envFiles: Array.from({ length: 513 }, (_, i) => ({ service: 'app', name: `${i}.env`, source: 'ui' })) });
    expect(result.envFiles).toHaveLength(512);
    expect(result.envFilesTruncated).toBe(true);
  });
});
