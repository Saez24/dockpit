import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import de from '../../../../i18n/de.json';
import { availableUpdates, ContainerUpdate, parseUpdateList, UpdateList } from '../../../core/api/updates';
import { AuthService } from '../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { UpdateBar } from './update-bar';
import { injectUpdates, UPDATES_RUNNING_MS } from './update-state';
import { UpdateStatusView } from './update-status';

const entry = (patch: Partial<ContainerUpdate> = {}): ContainerUpdate => ({
  id: 'a'.repeat(64), name: 'web', stack: '', service: '', ref: 'docker.io/library/nginx:latest', status: 'current',
  code: '', managed: true, hints: [], remoteDigest: '', ...patch,
});
const list = (patch: Partial<UpdateList> = {}): UpdateList => ({ enabled: true, reason: '', running: false, containers: [], ...patch });

describe('Update-Check', () => {
  const canElevate = signal(true);
  let ctrl: HttpTestingController;

  beforeEach(async () => {
    canElevate.set(true);
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: AuthService, useValue: { canElevate } },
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
    [{ status: 'error' as const, code: 'timeout' }, de['updates.code.timeout']],
    [{ status: 'error' as const, code: 'neu' }, de['updates.code.check_failed']],
    [{ status: 'pinned' as const, hints: ['tag_ignored'] }, de['updates.hint.tag_ignored']],
  ])('zeigt den Status als Text: %o', (patch, expected) => {
    const f = TestBed.createComponent(UpdateStatusView);
    f.componentRef.setInput('update', entry(patch));
    f.detectChanges();
    expect(text(f)).toContain(expected);
  });

  it('fremde Container: Status mit Zusatz, kein Knopf und nicht im Zähler', () => {
    const foreign = entry({ status: 'update_available', managed: false });
    const f = TestBed.createComponent(UpdateStatusView);
    f.componentRef.setInput('update', foreign);
    f.componentRef.setInput('canUpdate', true);
    f.detectChanges();
    expect(text(f)).toContain(de['updates.status.update_available']);
    expect(text(f)).toContain(de['updates.unmanaged']);
    expect(button(f, 'update')).toBeNull();
    expect(availableUpdates(list({ containers: [foreign] }))).toEqual([]);
  });

  it('Swarm: der Status nennt die fremde Verwaltung nur einmal', () => {
    const f = TestBed.createComponent(UpdateStatusView);
    f.componentRef.setInput('update', entry({ status: 'unmanaged_compose', managed: false }));
    f.detectChanges();
    expect(text(f).trim()).toBe(de['updates.status.unmanaged_compose']);
  });

  it('verlangt `managed`, aber kein `origin`', () => {
    const { managed: _, ...rest } = entry();
    expect(() => parseUpdateList({ ...list(), containers: [rest] })).toThrow();
    expect(parseUpdateList(list({ containers: [entry()] })).containers).toHaveLength(1);
  });

  it('ausgeschaltet: nur ein Hinweis, keine Knöpfe', () => {
    const f = bar(list({ enabled: false, reason: 'registries_not_set' }));
    expect(text(f)).toContain(de['updates.off.registries_not_set']);
    expect((f.nativeElement as HTMLElement).querySelector('button')).toBeNull();
    expect((f.nativeElement as HTMLElement).querySelector('a')!.getAttribute('href')).toBe('/settings');
  });

  it('Zeile: Knopf für Einzelcontainer und Compose-Dienst, sonst keiner', () => {
    const f = TestBed.createComponent(UpdateStatusView);
    f.componentRef.setInput('canUpdate', true);
    const compose = { compose: true, stack: 'media', service: 'web', status: 'update_available' as const };
    const cases: [Partial<ContainerUpdate>, boolean][] = [
      [{ status: 'update_available' }, true],
      [compose, true],
      [{ ...compose, service: '' }, false],
      [{ ...compose, managed: false }, false],
      [{ ...compose, status: 'pinned' }, false],
      [{ status: 'local' }, false],
      [{ status: 'update_available', stack: 'alt', service: 'web' }, false],
      [{ status: 'unmanaged_compose', managed: false }, false],
    ];
    for (const [patch, shown] of cases) {
      f.componentRef.setInput('update', entry(patch));
      f.detectChanges();
      expect(!!button(f, 'update'), JSON.stringify(patch)).toBe(shown);
    }
    f.componentRef.setInput('update', entry(compose));
    f.detectChanges();
    expect(button(f, 'update')!.getAttribute('aria-label')).toBe('Dienst web im Stack media aktualisieren');
  });

  it.each([['image_not_found', true], ['registry_auth_failed', true], ['registry_unreachable', false]])(
    'Fehler %s: Link zu den Einstellungen %s', (code, linked) => {
      const f = TestBed.createComponent(UpdateStatusView);
      f.componentRef.setInput('update', entry({ status: 'error', code }));
      f.detectChanges();
      expect((f.nativeElement as HTMLElement).querySelector('a[href="/settings"]') !== null).toBe(linked);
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

});
