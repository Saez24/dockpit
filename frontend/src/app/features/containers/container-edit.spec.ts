import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { MAT_DIALOG_DATA, MatDialogRef } from '@angular/material/dialog';
import de from '../../../i18n/de.json';
import { AuthService } from '../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { ContainerEdit } from './container-edit';

describe('ContainerEdit', () => {
  const user = signal<string | null>('admin');
  const elevated = signal(true);
  const close = vi.fn();
  const url = '/api/docker/containers/full-id/edit';
  let fixture: ComponentFixture<ContainerEdit>;
  let http: HttpTestingController;
  let element: HTMLElement;

  function button(label: string): HTMLButtonElement {
    return Array.from(element.querySelectorAll('button')).find((item) => item.textContent.trim() === label)!;
  }

  function input(field: HTMLInputElement, value: string) {
    field.value = value;
    field.dispatchEvent(new Event('input'));
    fixture.detectChanges();
  }

  async function render() {
    await Promise.resolve();
    fixture.detectChanges();
  }

  beforeEach(async () => {
    user.set('admin');
    elevated.set(true);
    close.mockClear();
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: AuthService, useValue: { user, elevated } },
        { provide: MAT_DIALOG_DATA, useValue: { id: 'short-id', name: 'web' } },
        { provide: MatDialogRef, useValue: { close } },
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
    fixture = TestBed.createComponent(ContainerEdit);
    http = TestBed.inject(HttpTestingController);
    element = fixture.nativeElement;
    fixture.detectChanges();
    http.expectOne('/api/docker/containers/short-id/edit').flush({
      id: 'full-id', revision: 'rev', editable: true, violations: [],
      spec: { image: 'nginx:1', env: [{ name: 'PASSWORD', value: 'inspect-secret' }] },
    });
    await render();
  });

  afterEach(() => {
    fixture.destroy();
    http.verify();
  });

  it.each(['applied', 'rolled_back'] as const)('bestätigt den Plan und zeigt %s an', async (outcome) => {
    expect(element.textContent).not.toContain('inspect-secret');
    input(element.querySelector('input[type=text]')!, 'nginx:2');
    button(de['edit.preview']).click();
    const preview = http.expectOne({ method: 'POST', url: url + '/preview' });
    expect(JSON.parse(preview.request.body)).toMatchObject({
      spec: { image: 'nginx:2' }, revision: 'rev', keepBackup: false, waitSeconds: 30,
    });
    preview.flush({
      confirmName: 'web', confirmNonce: 'test-nonce', expiresAt: new Date(Date.now() + 60_000).toISOString(),
      impact: { downtime: true, willStart: true, anonymousVolumesKept: [], anonymousVolumesDetached: [], namedVolumesCreated: [] },
      changes: [{ path: 'env.PASSWORD', old: 'inspect-secret', new: 'new-secret', sensitive: true }],
      warnings: [], calls: [],
    });
    await render();
    expect(element.textContent).not.toContain('new-secret');
    expect(button(de['edit.apply']).disabled).toBe(true);
    input(element.querySelector('input[type=text]')!, 'web');
    button(de['edit.apply']).click();
    const apply = http.expectOne({ method: 'POST', url: url + '/apply' });
    expect(apply.request.body).toEqual({ confirmName: 'web', confirmNonce: 'test-nonce' });
    apply.flush({ jobId: 'job' });
    await vi.waitFor(() => http.expectOne('/api/docker/edit-jobs/job').flush({ outcome, message: '' }));
    await render();
    expect(element.textContent).toContain(de[`edit.${outcome}`]);

    user.set('other');
    fixture.detectChanges();
    expect(close).toHaveBeenCalled();
    expect(element.textContent).not.toContain('Vorgang job');
  });
});
