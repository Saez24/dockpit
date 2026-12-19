import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { MAT_DIALOG_DATA, MatDialogRef } from '@angular/material/dialog';
import de from '../../../../i18n/de.json';
import { availableUpdates, ContainerUpdate, parseUpdateList, UpdateList } from '../../../core/api/updates';
import { AuthService } from '../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { OriginsDialog, OriginsDialogData } from './origins-dialog';
import { UpdateBar } from './update-bar';
import { injectUpdates, UPDATES_RUNNING_MS } from './update-state';
import { UpdateStatusView } from './update-status';

const entry = (patch: Partial<ContainerUpdate> = {}): ContainerUpdate => ({
  id: 'a'.repeat(64), name: 'web', stack: '', service: '', ref: 'docker.io/library/nginx:latest', status: 'current',
  code: '', origin: '', hints: [], remoteDigest: '', ...patch,
});
const list = (patch: Partial<UpdateList> = {}): UpdateList => ({ enabled: true, reason: '', running: false, containers: [], ...patch });

describe('Update-Check', () => {
  const canElevate = signal(true);
  const close = vi.fn();
  let data: OriginsDialogData;
  let ctrl: HttpTestingController;

  beforeEach(async () => {
    canElevate.set(true);
    close.mockClear();
    data = { allowed: true, refs: ['docker.io/library/nginx:latest', 'ghcr.io/a/b:1'] };
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: AuthService, useValue: { canElevate } },
        { provide: MAT_DIALOG_DATA, useFactory: () => data },
        { provide: MatDialogRef, useValue: { close } },
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
    ctrl = TestBed.inject(HttpTestingController);
  });

  afterEach(() => ctrl.verify());

  const text = (f: ComponentFixture<unknown>) => (f.nativeElement as HTMLElement).textContent!.replace(/\s+/g, ' ');
  const button = (f: ComponentFixture<unknown>, action: string) =>
    (f.nativeElement as HTMLElement).querySelector<HTMLButtonElement>(`[data-action="${action}"]`);
  const settle = async (f: ComponentFixture<unknown>) => {
    await new Promise((r) => setTimeout(r, 0));
    f.detectChanges();
  };

  function bar(value: UpdateList) {
    const f = TestBed.createComponent(UpdateBar);
    f.componentRef.setInput('data', value);
    f.detectChanges();
    return f;
  }

  it('prüft die Antwortform und zählt nur bei eingeschaltetem Check', () => {
    expect(() => parseUpdateList({ enabled: true })).toThrow();
    expect(() => parseUpdateList(list({ containers: [{ ...entry(), status: 'neu' as never }] }))).toThrow();
    const value = list({ containers: [entry({ status: 'update_available' }), entry()] });
    expect(availableUpdates(parseUpdateList(value))).toHaveLength(1);
    expect(availableUpdates({ ...value, enabled: false })).toHaveLength(0);
  });

  it('fragt während eines Laufs nach, bis `running` false ist', async () => {
    vi.useFakeTimers();
    const updates = TestBed.runInInjectionContext(() => injectUpdates());
    const tick = async (ms = 0) => {
      await vi.advanceTimersByTimeAsync(ms);
      TestBed.tick();
      await vi.advanceTimersByTimeAsync(0);
    };
    await tick();
    ctrl.expectOne('/api/docker/updates').flush(list({ running: true }));
    await tick();
    await tick(UPDATES_RUNNING_MS);
    ctrl.expectOne('/api/docker/updates').flush(list());
    await tick();
    await tick(UPDATES_RUNNING_MS);
    ctrl.expectNone('/api/docker/updates');
    expect(updates.data()?.running).toBe(false);
    TestBed.resetTestingModule();
    vi.useRealTimers();
  });

  it.each([
    [{ status: 'update_available' as const }, de['updates.status.update_available']],
    [{ status: 'unknown' as const }, de['updates.status.unknown']],
    [{ status: 'unknown' as const, code: 'origin_unconfirmed' }, de['updates.code.origin_unconfirmed']],
    [{ status: 'error' as const, code: 'timeout' }, de['updates.code.timeout']],
    [{ status: 'error' as const, code: 'neu' }, de['updates.code.check_failed']],
    [{ status: 'pinned' as const, hints: ['tag_ignored'] }, de['updates.hint.tag_ignored']],
  ])('zeigt den Status als Text: %o', (patch, expected) => {
    const f = TestBed.createComponent(UpdateStatusView);
    f.componentRef.setInput('update', entry(patch));
    f.detectChanges();
    expect(text(f)).toContain(expected);
  });

  it('bietet „Prüfen erlauben“ nur bei unbestätigter Herkunft mit Verwaltungszugriff an', () => {
    const f = TestBed.createComponent(UpdateStatusView);
    f.componentRef.setInput('update', entry({ status: 'unknown', code: 'origin_unconfirmed' }));
    f.detectChanges();
    expect(button(f, 'allow')).toBeNull();
    f.componentRef.setInput('canAllow', true);
    f.detectChanges();
    expect(button(f, 'allow')).not.toBeNull();
  });

  it('ausgeschaltet: nur ein Hinweis, keine Knöpfe', () => {
    const f = bar(list({ enabled: false, reason: 'not_configured' }));
    expect(text(f)).toContain(de['updates.off.not_configured']);
    expect((f.nativeElement as HTMLElement).querySelector('button')).toBeNull();
  });

  it('ohne Verwaltungsrecht gibt es kein „Jetzt prüfen“', () => {
    canElevate.set(false);
    expect(button(bar(list()), 'check')).toBeNull();
  });

  it('„Jetzt prüfen“ sendet ohne Body und meldet den angenommenen Lauf', async () => {
    const f = bar(list());
    const started = vi.fn();
    f.componentInstance.started.subscribe(started);
    button(f, 'check')!.click();
    const req = ctrl.expectOne({ method: 'POST', url: '/api/docker/updates/check' });
    expect(req.request.body).toBeNull();
    req.flush({ running: true }, { status: 202, statusText: 'Accepted' });
    await settle(f);
    expect(started).toHaveBeenCalledOnce();
  });

  it('nennt bei 429 die Wartezeit in Minuten', async () => {
    const f = bar(list());
    button(f, 'check')!.click();
    ctrl.expectOne('/api/docker/updates/check').flush({ error: 'rate_limited' },
      { status: 429, statusText: 'x', headers: { 'Retry-After': '600' } });
    await settle(f);
    expect(text(f)).toContain(de['updates.tooSoon'].replace('{minutes}', '10'));
  });

  it('Zustimmung: Name und Registry, nichts vorausgewählt, nur Angehaktes wird gesendet', async () => {
    const f = TestBed.createComponent(OriginsDialog);
    f.detectChanges();
    const boxes = (f.nativeElement as HTMLElement).querySelectorAll<HTMLInputElement>('input[type="checkbox"]');
    expect([...boxes].map((b) => b.checked)).toEqual([false, false]);
    expect(text(f)).toContain('ghcr.io/a/b:1');
    expect(text(f)).toContain(de['updates.dialog.registry'].replace('{registry}', 'ghcr.io'));
    expect(button(f, 'submit')!.disabled).toBe(true);
    boxes[1].click();
    f.detectChanges();
    button(f, 'submit')!.click();
    const req = ctrl.expectOne({ method: 'POST', url: '/api/docker/updates/origins' });
    expect(req.request.body).toEqual({ refs: ['ghcr.io/a/b:1'], allowed: true });
    req.flush({});
    await settle(f);
    expect(close).toHaveBeenCalledWith(true);
  });

  it('Zurücknehmen: sendet allowed=false und zeigt den Fehlertext', async () => {
    data = { allowed: false, refs: ['ghcr.io/a/b:1'] };
    const f = TestBed.createComponent(OriginsDialog);
    f.detectChanges();
    button(f, 'submit')!.click();
    const req = ctrl.expectOne('/api/docker/updates/origins');
    expect(req.request.body).toEqual({ refs: ['ghcr.io/a/b:1'], allowed: false });
    req.flush({ error: 'origin_list_unavailable' }, { status: 503, statusText: 'x' });
    await settle(f);
    expect(text(f)).toContain(de['errors.origin_list_unavailable']);
    expect(close).not.toHaveBeenCalled();
  });
});
