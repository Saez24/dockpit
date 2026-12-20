import { HttpErrorResponse } from '@angular/common/http';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { MATERIAL_ANIMATIONS } from '@angular/material/core';
import { MAT_DIALOG_DATA, MatDialogRef } from '@angular/material/dialog';
import de from '../../../../i18n/de.json';
import { JOB_ID } from '../../../core/api/stack.fixtures';
import { StackRemovePreview } from '../../../core/api/stack-remove';
import { REMOVE_PREVIEW } from '../../../core/api/stack-remove.fixtures';
import { StackService } from '../../../core/api/stack.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { StackRemoveDialog } from './stack-remove-dialog';

const WITH_VOLUMES: StackRemovePreview = {
  ...REMOVE_PREVIEW, deleteVolumes: true, confirmNonce: 'vvvvvvvvvvvvvvvvvvvvvv', uncheckedStacks: [],
  volumes: [{ name: 'media_data', remove: true, reason: '' }], warnings: ['volumes_data_loss'],
};

const httpError = (status: number, error: string) => new HttpErrorResponse({ status, error: { error } });

describe('StackRemoveDialog', () => {
  const close = vi.fn();
  const remove = vi.fn();
  const removePreview = vi.fn();
  let fixture: ComponentFixture<StackRemoveDialog>;
  let el: HTMLElement;

  async function settle() {
    await new Promise((r) => setTimeout(r, 0));
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
  }

  async function open(preview: StackRemovePreview | null = REMOVE_PREVIEW) {
    TestBed.configureTestingModule({
      providers: [
        { provide: MAT_DIALOG_DATA, useValue: { name: 'media', preview } },
        { provide: MatDialogRef, useValue: { close } },
        { provide: StackService, useValue: { remove, removePreview } },
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: MATERIAL_ANIMATIONS, useValue: { animationsDisabled: true } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    fixture = TestBed.createComponent(StackRemoveDialog);
    el = fixture.nativeElement;
    await settle();
  }

  const submit = () => el.querySelector<HTMLButtonElement>('[data-action="remove"]')!;
  const input = () => el.querySelector<HTMLInputElement>('#sp-name')!;
  const checkbox = () => el.querySelector<HTMLInputElement>('[data-option="delete-volumes"] input')!;

  function type(value: string) {
    input().value = value;
    input().dispatchEvent(new Event('input'));
    fixture.detectChanges();
  }

  beforeEach(() => {
    close.mockReset();
    remove.mockReset();
    removePreview.mockReset();
  });

  it('zeigt Plan, Gründe, Warnungen und nicht geprüfte Stacks ohne Volume-Häkchen', async () => {
    await open();
    expect(checkbox().checked).toBe(false);
    const removed = el.querySelector('[data-removed]')!.textContent!;
    expect(removed).toContain('media-app-1');
    expect(removed).toContain('ghcr.io/x/app:2.1');
    expect(removed).toContain('/home/admin/media');
    expect(removed).toContain('media_default');
    expect(removed).not.toContain('media_data');
    const kept = el.querySelector('[data-kept]')!.textContent!;
    expect(kept).toContain('media-other-1');
    expect(kept).toContain(de['stacks.remove.reason.external']);
    expect(kept).toContain(de['stacks.remove.reason.keep']);
    const unchecked = el.querySelector('[data-warning="references_unchecked"]')!.textContent!;
    expect(unchecked).toContain('other');
    expect(unchecked).toContain('Netzwerke');
    expect(el.querySelector('[data-calls] pre')).toBeNull();
  });

  it('bestätigt nur mit dem exakten Namen und meldet den Job', async () => {
    remove.mockResolvedValue({ jobId: JOB_ID });
    await open();
    type('media ');
    expect(submit().disabled).toBe(true);
    type('media');
    submit().click();
    await settle();
    expect(remove).toHaveBeenCalledWith('media', { confirmNonce: REMOVE_PREVIEW.confirmNonce, confirmName: 'media' });
    expect(close).toHaveBeenCalledWith({ kind: 'started', jobId: JOB_ID });
  });

  it('holt beim Umschalten eine neue Vorschau und leert die Eingabe', async () => {
    removePreview.mockResolvedValue(WITH_VOLUMES);
    remove.mockResolvedValue({ jobId: JOB_ID });
    await open();
    type('media');
    checkbox().click();
    await settle();
    expect(removePreview).toHaveBeenCalledWith('media', true);
    expect(input().value).toBe('');
    expect(submit().disabled).toBe(true);
    expect(el.querySelector('[data-removed]')!.textContent).toContain('media_data');
    type('media');
    submit().click();
    await settle();
    expect(remove).toHaveBeenCalledWith('media', { confirmNonce: WITH_VOLUMES.confirmNonce, confirmName: 'media' });
  });

  it('bietet bei „nichts zu entfernen“ die Volume-Wahl an', async () => {
    removePreview.mockResolvedValue(WITH_VOLUMES);
    await open(null);
    expect(el.querySelector('[data-nothing]')!.textContent).toContain(de['stacks.remove.nothing']);
    expect(submit().disabled).toBe(true);
    checkbox().click();
    await settle();
    expect(removePreview).toHaveBeenCalledWith('media', true);
    expect(el.querySelector('[data-removed]')!.textContent).toContain('media_data');
  });

  it('nennt mit Volume-Häkchen, dass auch kein Volume gelöscht werden darf', async () => {
    removePreview.mockRejectedValue(httpError(422, 'no_changes'));
    await open(null);
    checkbox().click();
    await settle();
    expect(el.querySelector('[data-nothing]')!.textContent).toContain(de['stacks.remove.nothingWithVolumes']);
  });

  it('leert die Eingabe nach jedem Neuladen, auch nach busy', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      remove.mockRejectedValue(httpError(409, 'busy'));
      removePreview.mockResolvedValue({ ...REMOVE_PREVIEW, confirmNonce: 'nnnnnnnnnnnnnnnnnnnnnn' });
      await open();
      type('media');
      submit().click();
      await settle();
      expect(input().value).toBe('media');
      await vi.advanceTimersByTimeAsync(3000);
      fixture.detectChanges();
      el.querySelector<HTMLButtonElement>('[data-action="reload"]')!.click();
      await settle();
      expect(removePreview).toHaveBeenCalledOnce();
      expect(input().value).toBe('');
      expect(submit().disabled).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });

  it('lädt nach conflict die Vorschau neu', async () => {
    remove.mockRejectedValue(httpError(409, 'conflict'));
    removePreview.mockResolvedValue({ ...REMOVE_PREVIEW, confirmNonce: 'nnnnnnnnnnnnnnnnnnnnnn' });
    await open();
    type('media');
    submit().click();
    await settle();
    expect(removePreview).toHaveBeenCalledWith('media', false);
    expect(input().value).toBe('');
    expect(el.querySelector('[data-error]')!.textContent).toContain(de['stacks.remove.error.conflict']);
  });

  it('wiederholt nach abgelaufenem Zugriff nicht von selbst', async () => {
    remove.mockRejectedValue(httpError(403, 'elevation_required'));
    await open();
    type('media');
    submit().click();
    await settle();
    expect(remove).toHaveBeenCalledOnce();
    expect(removePreview).not.toHaveBeenCalled();
    expect(submit().disabled).toBe(true);
    expect(el.querySelector('[data-action="reload"]')).not.toBeNull();
  });

  it('schließt bei unklarem Ausgang', async () => {
    remove.mockRejectedValue(httpError(502, 'helper_unavailable'));
    await open();
    type('media');
    submit().click();
    await settle();
    expect(close).toHaveBeenCalledWith({ kind: 'uncertain' });
  });
});
