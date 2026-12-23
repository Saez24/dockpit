import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import de from '../../../i18n/de.json';
import { UpdateAllStatus, updateUnitCount, UpdateUnit } from '../../core/api/update-all';
import { UpdateAllService } from '../../core/api/update-all.service';
import { ContainerUpdate, UpdateList } from '../../core/api/updates';
import { AuthService } from '../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { UpdateAll } from './update-all';
import { UpdateAllEntry } from './update-all-entry';

const URL = '/api/docker/updates/all';
const JOB = 'j'.repeat(22);
const NONCE = 'n'.repeat(22);
const dict = de as Record<string, string>;

const unit = (id: string, patch: Partial<UpdateUnit> = {}): UpdateUnit => ({
  id, kind: 'container', name: `c-${id}`, services: [], stoppedServices: [], selected: true, acknowledge: [], warnings: [],
  step: '', outcome: '', reason: '', jobId: '', ...patch,
});
const run = (patch: Partial<UpdateAllStatus> = {}): UpdateAllStatus => ({
  jobId: JOB, phase: 'ready', outcome: '', reason: '', startedBy: 'saez', startedAt: '2026-12-23T12:00:00Z', finishedAt: null,
  confirmNonce: NONCE, expiresAt: new Date(Date.now() + 900_000).toISOString(),
  units: [
    unit('u1', { kind: 'stack', name: 'paperless', services: ['web', 'db'], stoppedServices: ['db'], acknowledge: ['inputs_changed'] }),
    unit('u2', { name: 'nginx', selected: false, acknowledge: ['writable_layer'] }),
    unit('u3', { name: 'whoami' }),
  ],
  skipped: [{ kind: 'container', name: 'alt', reason: 'dockpit_stack' }, { kind: 'container', name: 'neu', reason: 'brand_new_code' }],
  ...patch,
});

describe('Alle aktualisieren', () => {
  let ctrl: HttpTestingController;
  let fixture: ComponentFixture<unknown>;
  let el: HTMLElement;
  const user = signal('saez');
  const elevated = signal(false);
  let requestElevation: ReturnType<typeof vi.fn>;

  async function settle() {
    for (let i = 0; i < 4; i++) {
      TestBed.tick();
      await new Promise((r) => setTimeout(r, 0));
    }
    fixture.detectChanges();
  }

  beforeEach(async () => {
    user.set('saez');
    elevated.set(false);
    requestElevation = vi.fn(async () => true);
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(), provideHttpClient(), provideHttpClientTesting(), provideRouter([]),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: AuthService, useValue: { user, elevated, canElevate: signal(true), requestElevation } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    ctrl = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    fixture.destroy();
    ctrl.verify();
    vi.useRealTimers();
  });

  async function open(value: UpdateAllStatus | null, wanted = false) {
    if (wanted) TestBed.inject(UpdateAllService).requestList();
    fixture = TestBed.createComponent(UpdateAll);
    el = fixture.nativeElement;
    await settle();
    const req = ctrl.expectOne(URL);
    if (value) req.flush(value);
    else req.flush({ error: 'not_found' }, { status: 404, statusText: 'x' });
    await settle();
  }

  const q = <T extends HTMLElement = HTMLButtonElement>(selector: string) => el.querySelector<T>(selector);
  const box = (id: string, kind: 'select' | 'ack') => q<HTMLInputElement>(`[data-unit="${id}"] [data-${kind}]`);
  const click = async (target: HTMLElement | null) => {
    target!.click();
    await settle();
  };

  it('liest zuerst den Status; ein bestehendes `ready` wird nicht neu vorbereitet', async () => {
    await open(run(), true);
    ctrl.expectNone(`${URL}/prepare`);
    expect(el.querySelectorAll('[data-unit]')).toHaveLength(3);
  });

  it.each([['ohne Lauf', null], ['nach `done`', run({ phase: 'done', outcome: 'completed' })],
    ['eigenes `ready` ohne Nonce', run({ confirmNonce: undefined, expiresAt: undefined })]])(
    'mit Merker wird %s eine neue Liste erstellt', async (_, value) => {
      await open(value, true);
      ctrl.expectOne({ method: 'POST', url: `${URL}/prepare` }).flush({ jobId: JOB }, { status: 202, statusText: 'x' });
      await settle();
      ctrl.expectOne(URL).flush(run({ phase: 'preparing', confirmNonce: undefined, expiresAt: undefined, units: [], skipped: [] }));
      await settle();
      expect(q<HTMLElement>('progress')).not.toBeNull();
    });

  it('ohne Merker und ohne Lauf wird nur angeboten', async () => {
    await open(null);
    ctrl.expectNone(`${URL}/prepare`);
    expect(q('[data-action="prepare"]')!.textContent).toContain(dict['updateAll.create']);
  });

  it('Liste eines anderen Admins: nur lesen, auch mit Merker nicht neu vorbereiten', async () => {
    await open(run({ startedBy: 'anna', confirmNonce: undefined, expiresAt: undefined }), true);
    ctrl.expectNone(`${URL}/prepare`);
    expect(el.querySelector('input')).toBeNull();
    expect(q('[data-action="apply"]')).toBeNull();
    expect(q<HTMLElement>('[data-foreign]')!.textContent).toContain('anna');
    expect(q('[data-action="prepare"]')!.textContent).toContain(dict['updateAll.createOwn']);
    expect(q('[data-action="cancel"]')).not.toBeNull();
  });

  it('übernimmt die Vorauswahl, hakt nie eine Bestätigung vor und zeigt Texte für jeden Code', async () => {
    await open(run());
    expect(['u1', 'u2', 'u3'].map((id) => box(id, 'select')!.checked)).toEqual([true, false, true]);
    expect(box('u1', 'ack')!.checked).toBe(false);
    expect(box('u2', 'ack')).toBeNull();
    expect(box('u3', 'ack')).toBeNull();
    expect(q<HTMLElement>('[data-unit="u1"] [data-unlisted]')!.textContent).toContain(dict['composeWarnings.inputs_changed']);
    expect(q<HTMLElement>('[data-unit="u2"] [data-not-preselected]')!.textContent)
      .toContain(dict['updateAll.notPreselectedReason.writable_layer']);
    const skipped = q<HTMLElement>('[data-skipped]')!.textContent!;
    expect(skipped).toContain(dict['updateAll.reason.dockpit_stack']);
    expect(skipped).toContain(`${dict['updateAll.reason.unknown']} (brand_new_code)`);
  });

  it('der Hinweis zur Abwahl passt sich der Auswahl an und nennt weiter den Grund', async () => {
    await open(run());
    const note = () => q<HTMLElement>('[data-unit="u2"] [data-not-preselected]')!.textContent!;
    expect(note()).toContain(dict['updateAll.notPreselected']);
    await click(box('u2', 'select'));
    expect(note()).not.toContain(dict['updateAll.notPreselected']);
    expect(note()).toContain(dict['updateAll.notPreselectedChosen']);
    expect(note()).toContain(dict['updateAll.notPreselectedReason.writable_layer']);
  });

  it('gekürzte Stack-Werte verlinken auf den Stack; „Übersprungen“ trennt Name und Art', async () => {
    const warning = { code: 'bind', level: 'normal' as const, service: 'web', key: 'volumes', value: '{"source":"/srv…', line: 1, new: true };
    await open(run({ units: [unit('u1', { kind: 'stack', name: 'media', acknowledge: ['warnings'], warnings: [warning] })] }));
    expect(q<HTMLElement>('[data-truncated-link]')!.getAttribute('href')).toBe('/stacks/media');
    expect(q<HTMLElement>('[data-skipped] li')!.textContent).toMatch(/alt\s+Container/);
  });

  it('verlangt jede Bestätigung; Abwählen setzt sie zurück; `apply` sendet Einheiten und Codes', async () => {
    await open(run());
    const apply = () => q('[data-action="apply"]')!;
    expect(apply().getAttribute('aria-disabled')).toBe('true');
    await click(apply());
    ctrl.expectNone(`${URL}/apply`);
    expect(document.activeElement).toBe(box('u1', 'ack'));

    await click(box('u1', 'ack'));
    await click(box('u1', 'select'));
    await click(box('u1', 'select'));
    expect(box('u1', 'ack')!.checked).toBe(false);

    await click(box('u1', 'ack'));
    expect(apply().getAttribute('aria-disabled')).not.toBe('true');
    await click(apply());
    const request = ctrl.expectOne({ method: 'POST', url: `${URL}/apply` });
    expect(request.request.body).toEqual({
      confirmNonce: NONCE, units: ['u1', 'u3'], acknowledged: [{ unit: 'u1', codes: ['inputs_changed'] }],
    });
    await click(apply());
    ctrl.expectNone(`${URL}/apply`);
    request.flush({ jobId: JOB }, { status: 202, statusText: 'x' });
    await settle();
    ctrl.expectOne(`${URL}/${JOB}`).flush(run({
      phase: 'applying', confirmNonce: undefined, expiresAt: undefined,
      units: [unit('u1', { step: 'pull' }), unit('u2', { outcome: 'skipped', reason: 'not_selected' }), unit('u3')],
    }));
    await settle();
    expect(q<HTMLElement>('[data-progress]')!.textContent).toContain('0 von 2');
    expect(q<HTMLElement>('[data-unit="u3"] [data-state]')!.textContent).toContain(dict['updateAll.waiting']);
    expect(el.querySelector('input')).toBeNull();
  });

  async function confirmAndApply(error: string, statusCode: number) {
    await open(run({ units: [unit('u3')] }));
    await click(q('[data-action="apply"]'));
    ctrl.expectOne(`${URL}/apply`).flush({ error }, { status: statusCode, statusText: 'x' });
    await settle();
  }

  it('`busy` lässt die Liste bestätigbar', async () => {
    await confirmAndApply('busy', 409);
    expect(q<HTMLElement>('[data-action-error]')!.textContent).toContain(dict['compose.action.busy']);
    expect(q('[data-action="apply"]')!.getAttribute('aria-disabled')).not.toBe('true');
    ctrl.expectNone(`${URL}/apply`);
  });

  it.each([['ack_required', 409, 'errors.ack_required'], ['invalid_input', 422, 'updateAll.error.consumed'],
    ['denied', 403, 'updateAll.error.denied']])('`%s` verbraucht die Liste', async (code, statusCode, key) => {
    await confirmAndApply(code, statusCode as number);
    expect(q<HTMLElement>('[data-action-error]')!.textContent).toContain(dict[key]);
    expect(q('[data-action="apply"]')).toBeNull();
    expect(q('[data-action="prepare"]')!.textContent).toContain(dict['updateAll.recreate']);
  });

  it('unklare Antwort: nur der Status wird gelesen, nichts erneut gesendet', async () => {
    await open(run({ units: [unit('u3')] }));
    await click(q('[data-action="apply"]'));
    ctrl.expectOne(`${URL}/apply`).flush({ error: 'helper_unavailable' }, { status: 502, statusText: 'x' });
    await settle();
    ctrl.expectOne(`${URL}/${JOB}`).flush(run({ units: [unit('u3')] }));
    await settle();
    ctrl.expectNone(`${URL}/apply`);
  });

  it('abgelaufene Liste ist nicht bestätigbar', async () => {
    await open(run({ expiresAt: new Date(Date.now() - 1000).toISOString() }));
    expect(q<HTMLElement>('[data-expired]')!.textContent).toContain(dict['updateAll.expired']);
    expect(q('[data-action="apply"]')).toBeNull();
    expect(el.querySelector('input')).toBeNull();
  });

  it('`done`: Fehlschläge zuerst, Zähler, Rollback-Hinweis und Link zum Stack', async () => {
    await open(run({
      phase: 'done', outcome: 'failed', reason: 'rollback_failed', confirmNonce: undefined, expiresAt: undefined,
      units: [unit('u1', { outcome: 'updated' }), unit('u2', { kind: 'stack', name: 'media', outcome: 'failed', reason: 'verify' }),
        unit('u3', { outcome: 'failed', reason: 'rollback_failed' })],
    }));
    expect([...el.querySelectorAll('[data-unit]')].map((a) => a.getAttribute('data-unit'))).toEqual(['u2', 'u3', 'u1']);
    expect(q<HTMLElement>('[data-summary]')!.textContent).toContain('2 fehlgeschlagen');
    expect(q<HTMLElement>('[role="alert"] [data-rollback-failed]')).not.toBeNull();
    expect(q<HTMLElement>('[data-run-outcome]')!.textContent).not.toContain(dict['updateAll.reason.rollback_failed']);
    expect(q<HTMLElement>('[data-unit="u2"] [data-reason]')!.textContent).toContain(dict['compose.job.reason.verify']);
    expect(q<HTMLElement>('[data-unit="u2"] a')!.getAttribute('href')).toBe('/stacks/media');
  });

  describe('Einstieg', () => {
    const entry = (patch: Partial<ContainerUpdate>): ContainerUpdate => ({
      id: 'a', name: 'a', stack: '', service: '', ref: 'r', status: 'update_available', code: '', managed: true, hints: [],
      remoteDigest: '', ...patch,
    });
    const list: UpdateList = {
      enabled: true, reason: '', running: false, containers: [
        entry({}), entry({}), entry({ stack: 'media', service: 'web', compose: true }),
        entry({ stack: 'media', service: 'db', compose: true }), entry({ stack: 'alt', service: 'x' }),
        entry({ managed: false }), entry({ status: 'current' }),
      ],
    };

    async function mount(value: UpdateList) {
      fixture = TestBed.createComponent(UpdateAllEntry);
      el = fixture.nativeElement;
      fixture.componentRef.setInput('list', value);
      await settle();
    }

    it('zählt Einheiten; kein Knopf bei fremden', async () => {
      expect(updateUnitCount(list)).toBe(3);
      await mount({ ...list, containers: [entry({ managed: false })] });
      expect(q('[data-action="update-all"]')).toBeNull();
      expect(q<HTMLElement>('[data-action="show-run"]')).not.toBeNull();
    });

    it('Klick: Verwaltungszugriff, Merker, Seite', async () => {
      const navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
      await mount(list);
      expect(q('[data-action="update-all"]')!.textContent).toContain('(3)');
      await click(q('[data-action="update-all"]'));
      expect(requestElevation).toHaveBeenCalled();
      expect(navigate).toHaveBeenCalledWith(['/updates']);
      expect(TestBed.inject(UpdateAllService).takeListRequest()).toBe(true);
      expect(TestBed.inject(UpdateAllService).takeListRequest()).toBe(false);
    });

    it('findet einen offenen Lauf wieder, sobald der Verwaltungszugriff besteht', async () => {
      await mount(list);
      ctrl.expectNone(URL);
      elevated.set(true);
      await settle();
      ctrl.expectOne(URL).flush(run({ phase: 'applying' }));
      await settle();
      expect(q<HTMLElement>('[data-run-open]')).not.toBeNull();
    });
  });
});
