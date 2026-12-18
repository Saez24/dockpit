import { HttpErrorResponse } from '@angular/common/http';
import { TestBed } from '@angular/core/testing';
import { MAT_DIALOG_DATA, MatDialogRef } from '@angular/material/dialog';
import de from '../../../../i18n/de.json';
import { StackService } from '../../../core/api/stack.service';
import { AuthService } from '../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { StackImportDialog } from './stack-import-dialog';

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
