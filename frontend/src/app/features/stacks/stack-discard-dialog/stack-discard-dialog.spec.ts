import { HttpErrorResponse } from '@angular/common/http';
import { TestBed } from '@angular/core/testing';
import { MAT_DIALOG_DATA, MatDialogRef } from '@angular/material/dialog';
import { REV_A, REV_B } from '../../../core/api/stack.fixtures';
import { StackService } from '../../../core/api/stack.service';
import { StackDiscardDialog } from './stack-discard-dialog';

describe('StackDiscardDialog', () => {
  it('fordert nach abgelehnter Bestätigung eine neue Vorschau und akzeptiert nur den exakten Namen', async () => {
    const preview = {
      name: 'media', revision: REV_B, size: 23, savedAt: '2026-11-30T13:02:00Z',
      savedBy: 'admin', confirmNonce: 'first', expiresAt: new Date(Date.now() + 60_000).toISOString(),
      volumes: ['media_data'], warnings: ['imported_volumes_block_name'],
    };
    const close = vi.fn();
    const discard = vi.fn()
      .mockRejectedValueOnce(new HttpErrorResponse({ status: 403, error: { error: 'denied' } }))
      .mockResolvedValueOnce(undefined);
    const discardPreview = vi.fn().mockResolvedValue({ ...preview, confirmNonce: 'second' });
    TestBed.configureTestingModule({
      providers: [
        { provide: MAT_DIALOG_DATA, useValue: { preview, revision: REV_A } },
        { provide: MatDialogRef, useValue: { close } },
        { provide: StackService, useValue: { discard, discardPreview } },
      ],
    });
    const fixture = TestBed.createComponent(StackDiscardDialog);
    const element = fixture.nativeElement as HTMLElement;
    fixture.detectChanges();
    expect(element.querySelector('[data-volumes]')).not.toBeNull();
    expect(element.querySelector('[data-volumes-block]')).not.toBeNull();

    function typeName(value: string) {
      const input = element.querySelector<HTMLInputElement>('#stack-discard-name')!;
      input.value = value;
      input.dispatchEvent(new Event('input'));
      fixture.detectChanges();
    }

    typeName('media ');
    expect(element.querySelector<HTMLButtonElement>('[type="submit"]')?.disabled).toBe(true);
    typeName('media');
    element.querySelector<HTMLButtonElement>('[type="submit"]')!.click();
    await fixture.whenStable();
    expect(discard).toHaveBeenLastCalledWith('media', { confirmName: 'media', confirmNonce: 'first' });
    expect(element.querySelector('[type="submit"]')).toBeNull();

    element.querySelectorAll<HTMLButtonElement>('mat-dialog-actions button')[1].click();
    await fixture.whenStable();
    expect(discardPreview).toHaveBeenCalledWith('media');
    typeName('media');
    element.querySelector<HTMLButtonElement>('[type="submit"]')!.click();
    await fixture.whenStable();
    expect(discard).toHaveBeenLastCalledWith('media', { confirmName: 'media', confirmNonce: 'second' });
    expect(close).toHaveBeenCalledWith('discarded');
  });
});
