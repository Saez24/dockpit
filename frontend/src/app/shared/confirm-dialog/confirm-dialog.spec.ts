import { ApplicationRef, provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { MATERIAL_ANIMATIONS } from '@angular/material/core';
import de from '../../../i18n/de.json';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { ConfirmDialogData, ConfirmService } from './confirm.service';

describe('ConfirmDialog', () => {
  const data: ConfirmDialogData = {
    title: 'web stoppen?',
    body: 'Dienste sind danach nicht erreichbar.',
    name: 'web',
    previewCommands: ['POST /containers/abc/stop', '<img src=x onerror=alert(1)>'],
    previewNote: 'Hinweis zur Vorschau',
    submitLabel: 'Stoppen',
  };
  let result: Promise<boolean>;

  const stable = () => TestBed.inject(ApplicationRef).whenStable();
  const dialog = () => document.querySelector<HTMLElement>('mat-dialog-container');
  const input = () => dialog()!.querySelector<HTMLInputElement>('#cf-name')!;
  const submitButton = () => dialog()!.querySelector<HTMLButtonElement>('button[type=submit]')!;
  const type = async (value: string) => {
    input().value = value;
    input().dispatchEvent(new Event('input'));
    await stable();
  };

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: MATERIAL_ANIMATIONS, useValue: { animationsDisabled: true } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    result = TestBed.inject(ConfirmService).ask(data);
    await vi.waitFor(() => expect(dialog()).not.toBeNull());
    await stable();
  });

  it('zeigt Titel (aria-labelledby), Text, Audit-Hinweis und Namensaufforderung', () => {
    const c = dialog()!;
    const title = c.querySelector('h2')!;
    expect(title.textContent?.trim()).toBe(data.title);
    expect(c.getAttribute('aria-labelledby')).toBe(title.id);
    expect(c.getAttribute('aria-describedby')).toBe('cf-body');
    expect(c.textContent).toContain(de['confirm.audit']);
    expect(c.textContent).toContain(de['confirm.previewTitle']);
    expect(c.querySelector('label[for=cf-name]')?.textContent).toBe(de['confirm.typeName'].replace('{name}', 'web'));
    expect(document.activeElement).toBe(input());
  });

  it('rendert die Vorschau nur als Text', () => {
    const code = dialog()!.querySelector('pre > code')!;
    expect(code.textContent).toBe(data.previewCommands.join('\n'));
    expect(code.children.length).toBe(0);
    expect(dialog()!.querySelector('img')).toBeNull();
    expect(dialog()!.textContent).toContain('Hinweis zur Vorschau');
  });

  it('Bestätigen bleibt gesperrt, bis der Name exakt eingegeben ist', async () => {
    expect(submitButton().disabled).toBe(true);
    for (const wrong of ['we', 'Web', 'WEB', 'web ', ' web']) {
      await type(wrong);
      expect(submitButton().disabled, wrong).toBe(true);
    }
    await type('web');
    expect(submitButton().disabled).toBe(false);
  });

  it('Absenden ohne passenden Namen schließt nicht', async () => {
    await type('Web');
    dialog()!.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await stable();
    expect(dialog()).not.toBeNull();
    dialog()!.querySelector<HTMLButtonElement>('button[type=button]')!.click();
    await expect(result).resolves.toBe(false);
  });

  it('liefert true nach exakter Eingabe und Bestätigen', async () => {
    await type('web');
    submitButton().click();
    await expect(result).resolves.toBe(true);
    await stable();
    expect(dialog()).toBeNull();
  });

  it('Abbrechen liefert false', async () => {
    await type('web');
    dialog()!.querySelector<HTMLButtonElement>('button[type=button]')!.click();
    await expect(result).resolves.toBe(false);
  });

  it('Escape liefert false', async () => {
    input().dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', keyCode: 27, bubbles: true }));
    await expect(result).resolves.toBe(false);
  });
});
