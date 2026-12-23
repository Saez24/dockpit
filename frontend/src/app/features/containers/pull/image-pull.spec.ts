import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import de from '../../../../i18n/de.json';
import { FakePullSource, JOB, pullStatus } from '../../../core/api/image-pull.fixtures';
import { ImagePullService, PULL_EVENT_SOURCE } from '../../../core/api/image-pull.service';
import { AuthService } from '../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { ImagePull, progressText } from './image-pull';
import { PullHost } from './pull-host';

const dict: Readonly<Record<string, string>> = de;
const DIGEST = `sha256:${'d'.repeat(64)}`;

describe('ImagePull', () => {
  let fixture: ComponentFixture<ImagePull>;
  let ctrl: HttpTestingController;
  let el: HTMLElement;
  let sources: FakePullSource[];
  let retryPreview: ReturnType<typeof vi.fn>;
  const last = () => sources[sources.length - 1];

  beforeEach(async () => {
    sources = [];
    retryPreview = vi.fn();
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(), provideHttpClient(), provideHttpClientTesting(), provideRouter([]),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: AuthService, useValue: { user: signal('admin'), elevated: signal(true), expire: vi.fn(), rejectElevation: vi.fn() } },
        { provide: PULL_EVENT_SOURCE, useValue: (url: string) => { const s = new FakePullSource(url); sources.push(s); return s; } },
        { provide: PullHost, useFactory: () => Object.assign(new PullHost(), { retryPreview }) },
      ],
    });
    await TestBed.inject(LocaleService).init();
    ctrl = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    fixture?.destroy();
    ctrl.verify();
  });

  async function render(ref: string, missing = true, config: object = { enabled: true, registries: ['docker.io', 'ghcr.io'] }) {
    fixture = TestBed.createComponent(ImagePull);
    el = fixture.nativeElement;
    fixture.componentRef.setInput('ref', ref);
    fixture.componentRef.setInput('missing', missing);
    fixture.detectChanges();
    if (missing) {
      ctrl.expectOne('/api/docker/images/pull/config').flush(config);
      await settle();
    }
  }

  async function settle() {
    for (let i = 0; i < 3; i++) {
      await new Promise((r) => setTimeout(r, 0));
      fixture.detectChanges();
    }
  }

  const button = (action: string) => el.querySelector<HTMLButtonElement>(`[data-action="${action}"]`);
  const text = () => el.textContent ?? '';

  async function startPull() {
    button('pull')!.click();
    fixture.detectChanges();
    button('pull-start-confirm')!.click();
    const req = ctrl.expectOne({ method: 'POST', url: '/api/docker/images/pull' });
    req.flush({ jobId: JOB, ref: 'docker.io/library/nginx:1.27', pinnedByDigest: false }, { status: 202, statusText: 'Accepted' });
    await settle();
    return req;
  }

  it('zeigt die normalisierte Referenz und lädt erst nach kurzer Bestätigung', async () => {
    await render('nginx:1.27');
    expect(text()).toContain('docker.io/library/nginx:1.27');
    expect(text()).toContain(dict['pull.platform']);
    button('pull')!.click();
    fixture.detectChanges();
    ctrl.expectNone('/api/docker/images/pull');
    expect(text()).toContain(dict['pull.start.question']);
    button('pull-start-keep')!.click();
    fixture.detectChanges();
    const req = await startPull();
    expect(req.request.body).toEqual({ ref: 'nginx:1.27' });
    expect(last().url).toBe(`/api/docker/images/pull/${JOB}/stream`);
    expect(el.querySelector('[role="status"]')!.textContent).toBe(dict['pull.phase.starting']);
  });

  it('Fortschritt: Phase, „mindestens“, Layer; Balken ohne aria-valuenow beim Herunterladen', async () => {
    await render('nginx:1.27');
    await startPull();
    last().emit('status', pullStatus({ layers: { total: 3, done: 1, cached: 1 } }));
    fixture.detectChanges();
    const bar = el.querySelector('[role="progressbar"]')!;
    expect(bar.hasAttribute('aria-valuenow')).toBe(false);
    expect(bar.getAttribute('aria-valuetext')).toContain('von mindestens');
    expect(bar.getAttribute('aria-valuetext')).toContain('(1 bereits vorhanden)');
    expect(text()).toContain(dict['pull.phase.downloading']);

    last().emit('status', pullStatus({ phase: 'extracting', layers: { total: 4, done: 2, cached: 0 } }));
    fixture.detectChanges();
    expect(bar.getAttribute('aria-valuenow')).toBe('50');
    expect(bar.getAttribute('aria-valuetext')).not.toContain('mindestens');
  });

  it('abgelaufene Erhöhung: erst der Knopf öffnet den Passwort-Dialog', async () => {
    const requestElevation = vi.fn(async () => false);
    Object.assign(TestBed.inject(AuthService), { requestElevation });
    await render('nginx:1.27');
    await startPull();
    last().emit('error', { error: 'elevation_required' });
    await settle();
    expect(requestElevation).not.toHaveBeenCalled();

    button('pull-resume')!.click();
    await settle();
    expect(requestElevation).toHaveBeenLastCalledWith();
    ctrl.expectNone(`/api/docker/images/pull/${JOB}`);

    requestElevation.mockResolvedValue(true);
    button('pull-resume')!.click();
    await settle();
    ctrl.expectOne(`/api/docker/images/pull/${JOB}`).flush(pullStatus({ phase: 'extracting' }));
    await settle();
    expect(sources).toHaveLength(2);
  });

  it('pulled → Vorschau erneut (einmal), solange das Feld unverändert ist', async () => {
    await render('nginx:1.27');
    await startPull();
    last().emit('done', pullStatus({ phase: 'done', outcome: 'pulled' }));
    await settle();
    expect(text()).toContain(dict['pull.code.pulled']);
    expect(retryPreview).toHaveBeenCalledTimes(1);
    last().emit('done', pullStatus({ phase: 'done', outcome: 'pulled' }));
    await settle();
    expect(retryPreview).toHaveBeenCalledTimes(1);
  });

  it('Feld während des Pulls geändert: Pull bleibt sichtbar, aber keine Vorschau', async () => {
    await render('nginx:1.27');
    await startPull();
    fixture.componentRef.setInput('ref', 'nginx:1.28');
    fixture.componentRef.setInput('missing', false);
    fixture.detectChanges();
    last().emit('done', pullStatus({ phase: 'done', outcome: 'pulled' }));
    await settle();
    expect(text()).toContain('docker.io/library/nginx:1.27');
    expect(retryPreview).not.toHaveBeenCalled();
  });

  it('failed zeigt den Katalogtext und bietet den Button wieder an', async () => {
    await render('nginx:1.27');
    await startPull();
    last().emit('done', pullStatus({ phase: 'done', outcome: 'failed', code: 'image_not_found' }));
    await settle();
    expect(text()).toContain(dict['pull.code.image_not_found']);
    expect(button('pull')!.getAttribute('aria-disabled')).not.toBe('true');
    expect(retryPreview).not.toHaveBeenCalled();
  });

  it('Abbrechen fragt nach und sendet erst dann', async () => {
    await render('nginx:1.27');
    await startPull();
    button('pull-cancel')!.click();
    fixture.detectChanges();
    expect(text()).toContain(dict['pull.cancel.question']);
    button('pull-cancel-keep')!.click();
    fixture.detectChanges();
    ctrl.expectNone(`/api/docker/images/pull/${JOB}/cancel`);
    button('pull-cancel')!.click();
    fixture.detectChanges();
    button('pull-cancel-confirm')!.click();
    ctrl.expectOne({ method: 'POST', url: `/api/docker/images/pull/${JOB}/cancel` }).flush({}, { status: 202, statusText: 'Accepted' });
    await settle();
    last().emit('done', pullStatus({ phase: 'done', outcome: 'cancelled', code: 'cancelled' }));
    await settle();
    expect(text()).toContain(dict['pull.code.cancelled']);
  });

  it('409 image_present → Vorschau erneut statt Fehler', async () => {
    await render('nginx:1.27');
    button('pull')!.click();
    fixture.detectChanges();
    button('pull-start-confirm')!.click();
    ctrl.expectOne('/api/docker/images/pull').flush({ error: 'image_present' }, { status: 409, statusText: 'Conflict' });
    await settle();
    expect(retryPreview).toHaveBeenCalledTimes(1);
    expect(el.querySelector('[data-pull-error]')).toBeNull();
  });

  it('Startfehler auf Deutsch, ohne Rohtext', async () => {
    await render('nginx:1.27');
    button('pull')!.click();
    fixture.detectChanges();
    button('pull-start-confirm')!.click();
    ctrl.expectOne('/api/docker/images/pull').flush({ error: 'pull_busy', message: 'raw' }, { status: 409, statusText: 'Conflict' });
    await settle();
    expect(el.querySelector('[data-pull-error]')!.textContent).toBe(dict['errors.pull_busy']);
  });

  it('ohne Tag: Button gesperrt mit Hinweis; fremde Registry nennt die Liste', async () => {
    await render('nginx');
    // disabledInteractive: fokussierbar, gesperrt über aria-disabled; Klick tut nichts.
    expect(button('pull')!.getAttribute('aria-disabled')).toBe('true');
    button('pull')!.click();
    fixture.detectChanges();
    expect(button('pull-start-confirm')).toBeNull();
    expect(text()).toContain(dict['pull.ref.ref_tag_required']);
    fixture.componentRef.setInput('ref', 'quay.io/a/b:1');
    fixture.detectChanges();
    expect(text()).toContain(dict['pull.ref.registry_not_allowed']);
    expect(text()).toContain('docker.io, ghcr.io');
  });

  it('name:tag@digest weist darauf hin, dass der Tag nicht geprüft wird', async () => {
    await render(`nginx:1.27@${DIGEST}`);
    expect(text()).toContain(dict['pull.pinned'].replace('{tag}', '1.27'));
  });

  it('enabled=false: Hinweis statt Button', async () => {
    await render('nginx:1.27', true, { enabled: false, registries: [], reason: 'registries_not_set' });
    expect(button('pull')).toBeNull();
    expect(el.querySelector('[data-pull-disabled]')!.textContent).toBe(dict['pull.disabled.notConfigured']);
    expect(el.querySelector('a[data-settings]')!.getAttribute('href')).toBe('/settings');
  });

  it('gesperrte Registry-Liste (registries_empty): kein Link, eine Anmeldung hilft nicht', async () => {
    await render('nginx:1.27', true, { enabled: false, registries: [], reason: 'registries_empty' });
    expect(el.querySelector('[data-pull-disabled]')!.textContent).toBe(dict['pull.disabled.policy']);
    expect(el.querySelector('a[data-settings]')).toBeNull();
  });

  it('ohne image_missing keine Konfigurationsabfrage; laufender Pull der Sitzung wird wieder angezeigt', async () => {
    const service = TestBed.inject(ImagePullService);
    const started = service.start('nginx:1.27');
    ctrl.expectOne('/api/docker/images/pull').flush({ jobId: JOB, ref: 'docker.io/library/nginx:1.27', pinnedByDigest: false });
    await started;
    await render('anderes:1', false);
    expect(last().url).toBe(`/api/docker/images/pull/${JOB}/stream`);
    expect(text()).toContain('docker.io/library/nginx:1.27');
    fixture.destroy();
    expect(last().closed).toBe(true);
  });

  it('Job unbekannt (404): Hinweis und Vorschau erneut', async () => {
    await render('nginx:1.27');
    await startPull();
    last().emit('error', { error: 'not_found' });
    await settle();
    expect(text()).toContain(dict['pull.stream.lost']);
    expect(retryPreview).toHaveBeenCalledTimes(1);
  });

  it('progressText ohne Daten wartet', () => {
    const locale = TestBed.inject(LocaleService);
    const units = { localeId: 'de', t: (k: string) => locale.t(k), format: locale.format.bind(locale) };
    expect(progressText(locale, units, null)).toBe(dict['pull.progress.waiting']);
    expect(progressText(locale, units, pullStatus({ bytes: { current: 0, total: 0 }, layers: { total: 0, done: 0, cached: 0 } })))
      .toBe(dict['pull.progress.waiting']);
  });

  describe('Abfolge-Modus (Stack-Pull-Kette, F-2)', () => {
    it('Standard unverändert: Rückfrage vor dem Start, kein automatischer Start, settled nach dem Ergebnis', async () => {
      await render('nginx:1.27');
      const settled = vi.fn();
      fixture.componentInstance.settled.subscribe(settled);
      ctrl.expectNone('/api/docker/images/pull');
      button('pull')!.click();
      fixture.detectChanges();
      expect(text()).toContain(dict['pull.start.question']);
      button('pull-start-confirm')!.click();
      ctrl.expectOne({ method: 'POST', url: '/api/docker/images/pull' })
        .flush({ jobId: JOB, ref: 'docker.io/library/nginx:1.27', pinnedByDigest: false }, { status: 202, statusText: 'Accepted' });
      await settle();
      last().emit('done', pullStatus({ phase: 'done', outcome: 'pulled' }));
      await settle();
      expect(retryPreview).toHaveBeenCalledOnce();
      expect(settled).toHaveBeenCalledExactlyOnceWith({ kind: 'pulled' });
    });

    it('confirm=false: Klick startet ohne Rückfrage', async () => {
      fixture = TestBed.createComponent(ImagePull);
      el = fixture.nativeElement;
      fixture.componentRef.setInput('ref', 'nginx:1.27');
      fixture.componentRef.setInput('missing', true);
      fixture.componentRef.setInput('confirm', false);
      fixture.detectChanges();
      ctrl.expectOne('/api/docker/images/pull/config').flush({ enabled: true, registries: ['docker.io'] });
      await settle();
      button('pull')!.click();
      ctrl.expectOne({ method: 'POST', url: '/api/docker/images/pull' })
        .flush({ jobId: JOB, ref: 'docker.io/library/nginx:1.27', pinnedByDigest: false }, { status: 202, statusText: 'Accepted' });
      await settle();
      expect(text()).not.toContain(dict['pull.start.question']);
    });

    async function auto(config: object, ref = 'nginx:1.27') {
      fixture = TestBed.createComponent(ImagePull);
      el = fixture.nativeElement;
      const settled = vi.fn();
      fixture.componentInstance.settled.subscribe(settled);
      fixture.componentRef.setInput('ref', ref);
      fixture.componentRef.setInput('missing', true);
      fixture.componentRef.setInput('confirm', false);
      fixture.componentRef.setInput('autoStart', true);
      fixture.detectChanges();
      // Konfiguration lädt der Dienst einmal je Sitzung.
      ctrl.match('/api/docker/images/pull/config').forEach((r) => r.flush(config));
      await settle();
      return settled;
    }

    it('autoStart: startet genau einmal, meldet failed', async () => {
      const settled = await auto({ enabled: true, registries: ['docker.io'] });
      ctrl.expectOne({ method: 'POST', url: '/api/docker/images/pull' })
        .flush({ jobId: JOB, ref: 'docker.io/library/nginx:1.27', pinnedByDigest: false }, { status: 202, statusText: 'Accepted' });
      await settle();
      last().emit('done', pullStatus({ phase: 'done', outcome: 'failed', code: 'image_not_found' }));
      await settle();
      ctrl.expectNone('/api/docker/images/pull');
      expect(settled).toHaveBeenCalledExactlyOnceWith({ kind: 'failed' });
    });

    it('autoStart: Policy aus → disabled, kein Start', async () => {
      const settled = await auto({ enabled: false, registries: [], reason: 'registries_not_set' });
      ctrl.expectNone('/api/docker/images/pull');
      expect(settled).toHaveBeenCalledExactlyOnceWith({ kind: 'disabled' });
    });

    it('autoStart: 409 image_present → present; 429 → error mit Wartezeit', async () => {
      let settled = await auto({ enabled: true, registries: ['docker.io'] });
      ctrl.expectOne('/api/docker/images/pull').flush({ error: 'image_present' }, { status: 409, statusText: 'Conflict' });
      await settle();
      expect(settled).toHaveBeenCalledExactlyOnceWith({ kind: 'present' });
      fixture.destroy();
      settled = await auto({ enabled: true, registries: ['docker.io'] });
      ctrl.expectOne('/api/docker/images/pull').flush({ error: 'rate_limited' }, {
        status: 429, statusText: 'Too Many', headers: { 'Retry-After': '17' },
      });
      await settle();
      expect(settled).toHaveBeenCalledWith(expect.objectContaining({ kind: 'error', retryAfter: 17 }));
    });
  });

});
