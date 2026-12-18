import { HttpErrorResponse } from '@angular/common/http';
import { Injector } from '@angular/core';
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
        { provide: AuthService, useValue: { requestElevation: async () => true } },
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

async function configure(importCompose: unknown, providers: unknown[] = []) {
  TestBed.configureTestingModule({
    providers: [
      { provide: StackService, useValue: { importCompose } },
      { provide: AuthService, useValue: { requestElevation: async () => true } },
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
  async function run(extra: object) {
    const close = vi.fn();
    const importCompose = vi.fn().mockResolvedValue(response(extra));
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

  it.each([
    ['leere Liste', { envFiles: [], envFilesTruncated: false }],
    ['fehlende Felder', {}],
    ['unerwarteter Typ', { envFiles: 'x', envFilesTruncated: 'ja' }],
  ])('schließt wie bisher sofort: %s', async (_label, extra) => {
    const { close, element } = await run(extra);
    await vi.waitFor(() => expect(close).toHaveBeenCalledWith(true));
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

  it('meldet Escape vor dem Import weiterhin als Abbruch', async () => {
    await configure(vi.fn());
    const result = openStackImport(TestBed.inject(Injector), 'media');
    TestBed.tick();
    document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', keyCode: 27, bubbles: true }));
    await expect(result).resolves.toBe(false);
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
