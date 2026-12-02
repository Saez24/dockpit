import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting, TestRequest } from '@angular/common/http/testing';
import { provideZonelessChangeDetection, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { MatDialog } from '@angular/material/dialog';
import { of } from 'rxjs';
import { ActivatedRoute, convertToParamMap, provideRouter, Router } from '@angular/router';
import { FakePullSource, JOB, pullStatus } from '../../core/api/image-pull.fixtures';
import { PULL_EVENT_SOURCE } from '../../core/api/image-pull.service';
import de from '../../../i18n/de.json';
import type { EditSpec } from '../../core/api/edit-spec';
import { AuthService } from '../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { ContainerEdit } from './container-edit';
import { fullSpec } from './edit/edit-spec.fixtures';

type Dict = Record<string, string>;
const t = (key: string) => (de as Dict)[key];
const fmt = (key: string, params: Record<string, string | number>) =>
  Object.entries(params).reduce((text, [k, v]) => text.replaceAll(`{${k}}`, String(v)), t(key));

const PREVIEW_URL = '/api/docker/containers/create/preview';
const APPLY_URL = '/api/docker/containers/create/apply';
const NETWORKS_URL = '/api/docker/networks';
const LIST_URL = '/api/docker/containers';
const FULL_ID = 'f'.repeat(64);

/** Vorlage fürs Duplizieren: feste IP, Host-Port, Compose-/Dockpit-Label, anonymes Volume. */
function templateSpec(): EditSpec {
  const s = fullSpec();
  s.name = 'web';
  s.image = 'nginx:1';
  s.hostname = 'web';
  s.mounts = [
    { type: 'bind', source: '/srv/web', target: '/data', readOnly: true, tmpfsSizeBytes: 0, tmpfsMode: 0 },
    { type: 'volume', source: 'a'.repeat(64), target: '/cache', readOnly: false, tmpfsSizeBytes: 0, tmpfsMode: 0 },
  ];
  s.labels = { 'io.dockpit.edit.job': 'x', 'com.docker.compose.version': '2', 'org.example': 'ok' };
  s.ports = [{ containerPort: 80, protocol: 'tcp', hostIp: '', hostPort: 8080 }];
  s.network = { mode: 'custom', networks: [{ name: 'proxy', aliases: null, ipv4Address: '172.20.0.9', ipv6Address: '', macAddress: '02:42:ac:14:00:09' }] };
  s.devices = [];
  return s;
}

const PLAN = (overrides: Record<string, unknown> = {}) => ({
  confirmName: 'neu', confirmNonce: 'nonce', expiresAt: new Date(Date.now() + 60_000).toISOString(),
  impact: { willStart: true, namedVolumesCreated: ['neu-data'], imageVolumesCreated: ['/cache'] },
  changes: [{ path: 'image', old: '', new: 'nginx:1.27', sensitive: false }],
  adjustments: [],
  warnings: ['shared_named_volume'], calls: ['POST /v1.44/containers/create?name=neu'], createBody: {},
  ...overrides,
});

describe('ContainerEdit im Modus „Anlegen“', () => {
  const user = signal<string | null>('admin');
  const elevated = signal(true);
  let from = '';
  let fixture: ComponentFixture<ContainerEdit>;
  let http: HttpTestingController;
  let element: HTMLElement;
  let navigate: ReturnType<typeof vi.spyOn>;
  let pullSources: FakePullSource[] = [];

  function button(label: string): HTMLButtonElement | undefined {
    return Array.from(element.querySelectorAll('button')).find((b) => b.textContent!.trim() === label);
  }

  function input(field: HTMLInputElement, value: string) {
    field.value = value;
    field.dispatchEvent(new Event('input'));
    field.dispatchEvent(new Event('blur'));
    fixture.detectChanges();
  }

  async function render() {
    await Promise.resolve();
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
  }

  /** Offene Nebenanfragen (Netzwerke, Containerliste) beantworten, sobald sie starten. */
  async function flushSide(names: string[] = []) {
    await Promise.resolve();
    fixture.detectChanges();
    await Promise.resolve();
    fixture.detectChanges();
    http.match(NETWORKS_URL).forEach((r) => r.flush([]));
    http.match(LIST_URL).forEach((r) => r.flush(names.map((n, i) => ({ id: String(i), names: [n], image: '', state: '', status: '', ports: null }))));
    await render();
  }

  async function open(fromId = '', respond?: (req: TestRequest) => void, names: string[] = []) {
    from = fromId;
    fixture = TestBed.createComponent(ContainerEdit);
    element = fixture.nativeElement;
    fixture.detectChanges();
    if (respond) respond(http.expectOne(`/api/docker/containers/${fromId}/edit`));
    await flushSide(names);
  }

  function fillRequired(name = 'neu', image = 'nginx:1.27') {
    input(element.querySelector<HTMLInputElement>('#ef-name')!, name);
    input(element.querySelector<HTMLInputElement>('#ef-image')!, image);
  }

  function previewRequest(): TestRequest {
    button(t('edit.preview'))!.click();
    return http.expectOne({ method: 'POST', url: PREVIEW_URL });
  }

  function previewBody(req: TestRequest): { spec: EditSpec; start: boolean; waitSeconds: number } & Record<string, unknown> {
    return JSON.parse(req.request.body as string);
  }

  async function confirmAndApply(name = 'neu'): Promise<TestRequest> {
    input(element.querySelector<HTMLInputElement>('input[data-confirm-name]')!, name);
    button(t('create.apply'))!.click();
    return http.expectOne({ method: 'POST', url: APPLY_URL });
  }

  beforeEach(async () => {
    pullSources = [];
    user.set('admin');
    elevated.set(true);
    from = '';
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: AuthService, useValue: { user, elevated } },
        { provide: PULL_EVENT_SOURCE, useValue: (url: string) => { const src = new FakePullSource(url); pullSources.push(src); return src; } },
        {
          provide: ActivatedRoute,
          useValue: {
            snapshot: {
              paramMap: convertToParamMap({}),
              data: { mode: 'create' },
              get queryParamMap() { return convertToParamMap(from ? { from } : {}); },
            },
          },
        },
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
    navigate = vi.spyOn(TestBed.inject(Router), 'navigateByUrl').mockResolvedValue(true);
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    vi.useRealTimers();
    fixture?.destroy();
    http.verify();
  });

  describe('leerer Entwurf', () => {
    beforeEach(async () => open());

    it('Unterschiede zum Bearbeiten: Titel, Startoption statt Sicherung, kein Inspect, leere Pflichtfelder', () => {
      expect(element.querySelector('h2')!.textContent!.trim()).toBe(t('create.title'));
      expect(element.textContent).toContain(t('create.start'));
      expect(element.textContent).not.toContain(t('edit.keepBackup'));
      expect(element.textContent).toContain(t('create.help.name'));
      expect(element.querySelector<HTMLInputElement>('#ef-name')!.value).toBe('');
      expect(element.querySelector<HTMLInputElement>('#ef-image')!.value).toBe('');
      expect(element.querySelector<HTMLInputElement>('[data-option="start"] input')!.checked).toBe(true);
      expect(element.querySelector('[data-action="suggest-name"]')).toBeNull();
      http.expectNone(LIST_URL);
    });

    it('Pflichtfelder Name und Image blockieren die Vorschau (Client)', async () => {
      button(t('edit.preview'))!.click();
      await render();
      http.expectNone(PREVIEW_URL);
      expect(element.querySelector('#ef-name')!.getAttribute('aria-invalid')).toBe('true');
      expect(element.querySelector('#ef-image')!.getAttribute('aria-invalid')).toBe('true');
    });

    it('Vorschau → Name eintippen → Apply ohne duplicateOf → Job → zur Liste', async () => {
      fillRequired();
      const preview = previewRequest();
      const body = previewBody(preview);
      expect(Object.keys(body)).toEqual(['start', 'waitSeconds', 'spec']);
      expect(body).toMatchObject({ start: true, waitSeconds: 30, spec: { name: 'neu', image: 'nginx:1.27', restartPolicy: { name: 'unless-stopped' } } });
      preview.flush(PLAN());
      await render();
      expect(element.textContent).toContain(t('create.shared_named_volume'));
      expect(element.textContent).toContain(t('create.imageVolume'));
      expect(element.textContent).toContain('image · nginx:1.27');
      expect(element.textContent).not.toContain(t('edit.downtime'));
      expect(button(t('create.apply'))!.disabled).toBe(true);

      const apply = await confirmAndApply();
      expect(apply.request.body).toEqual({ confirmNonce: 'nonce', confirmName: 'neu' });
      apply.flush({ jobId: 'job' });
      await vi.waitFor(() => http.expectOne('/api/docker/edit-jobs/job').flush({
        jobId: 'job', kind: 'create', containerId: '', name: 'neu', outcome: 'applied', message: 'Container wurde angelegt.',
      }));
      await vi.waitFor(() => expect(navigate).toHaveBeenCalledWith('/containers', { state: { created: 'neu' } }));
    });

    it('„Nach dem Anlegen starten“ aus: start=false; Vorschau-Hinweise passen', async () => {
      fillRequired();
      element.querySelector<HTMLInputElement>('[data-option="start"] input')!.click();
      fixture.detectChanges();
      const preview = previewRequest();
      expect(previewBody(preview).start).toBe(false);
      preview.flush(PLAN({ impact: { willStart: false, namedVolumesCreated: null }, warnings: ['binds_unverified_until_start'] }));
      await render();
      expect(element.textContent).toContain(t('create.staysStopped'));
      expect(element.textContent).toContain(t('create.binds_unverified_until_start'));
    });

    it.each([
      ['name_in_use', 'edit.validation.name.inUse'],
      ['name_reserved', 'edit.validation.name.backup'],
    ])('Vorschau 422 %s: Fehler am Feld „Name“ und in der Übersicht', async (code, key) => {
      fillRequired();
      previewRequest().flush(
        { error: 'invalid_input', violations: [{ code, path: 'name' }] },
        { status: 422, statusText: 'Unprocessable Entity' },
      );
      await render();
      expect(element.querySelector('#ef-name')!.getAttribute('aria-invalid')).toBe('true');
      expect(element.querySelector('#ef-name-err')!.textContent).toContain(t(key));
      expect(element.querySelector('.error-summary')!.textContent).toContain(t(key));
    });

    it('Vorschau 422 image_missing: Hinweis am Image und „Image laden“ darunter', async () => {
      fillRequired();
      previewRequest().flush({ error: 'image_missing' }, { status: 422, statusText: 'Unprocessable Entity' });
      await render();
      expect(element.querySelector('#ef-image')!.getAttribute('aria-invalid')).toBe('true');
      expect(element.querySelector('#ef-image-err')!.textContent).toContain(t('edit.validation.image.missing'));
      expect(element.textContent).toContain(t('errors.image_missing'));
      // Pull-Bereich lädt verzögert (eigener Chunk) und fragt dann die Konfiguration ab.
      await vi.waitFor(async () => { await render(); http.expectOne('/api/docker/images/pull/config').flush({ enabled: true, registries: ['docker.io'] }); });
      await vi.waitFor(async () => { await render(); expect(element.querySelector('app-image-pull [data-action="pull"]')).not.toBeNull(); });
      expect(element.querySelector('app-image-pull')!.textContent).toContain('docker.io/library/nginx:1.27');
      // Aktionsleiste unverändert: Abbrechen und Vorschau.
      const actions = Array.from(element.querySelectorAll('.edit-actions button')).map((b) => b.textContent!.trim());
      expect(actions).toEqual([t('common.cancel'), t('edit.preview')]);
      // Image ändern räumt den Fehler weg, neue Vorschau möglich.
      input(element.querySelector<HTMLInputElement>('#ef-image')!, 'nginx:1.28');
      expect(element.querySelector('#ef-image')!.getAttribute('aria-invalid')).not.toBe('true');
      expect(element.querySelector('app-image-pull [data-action="pull"]')).toBeNull();
      expect(button(t('edit.preview'))!.disabled).toBe(false);
    });

    it('Image geladen → Vorschau läuft erneut (kein automatisches Anlegen)', async () => {
      fillRequired();
      previewRequest().flush({ error: 'image_missing' }, { status: 422, statusText: 'Unprocessable Entity' });
      await render();
      await vi.waitFor(async () => { await render(); http.expectOne('/api/docker/images/pull/config').flush({ enabled: true, registries: ['docker.io'] }); });
      await vi.waitFor(async () => { await render(); expect(element.querySelector('app-image-pull [data-action="pull"]')).not.toBeNull(); });
      element.querySelector<HTMLButtonElement>('app-image-pull [data-action="pull"]')!.click();
      fixture.detectChanges();
      element.querySelector<HTMLButtonElement>('app-image-pull [data-action="pull-start-confirm"]')!.click();
      http.expectOne({ method: 'POST', url: '/api/docker/images/pull' })
        .flush({ jobId: JOB, ref: 'docker.io/library/nginx:1.27', pinnedByDigest: false }, { status: 202, statusText: 'Accepted' });
      await render();
      expect(pullSources).toHaveLength(1);
      pullSources[0].emit('done', pullStatus({ phase: 'done', outcome: 'pulled' }));
      await render();
      const again = http.expectOne({ method: 'POST', url: PREVIEW_URL });
      expect(previewBody(again).spec.image).toBe('nginx:1.27');
      again.flush(PLAN());
      await render();
      http.expectNone(APPLY_URL);
      expect(element.querySelector('#edit-preview-title')).not.toBeNull();
    });

    it('Policy-Befund ohne Zeile (Host-Netzwerk) erscheint in der Übersicht', async () => {
      fillRequired();
      previewRequest().flush(
        { error: 'policy_violation', violations: [{ code: 'network_host_not_allowed', path: 'network.mode' }] },
        { status: 422, statusText: 'Unprocessable Entity' },
      );
      await render();
      expect(element.querySelector('.error-summary')!.textContent).toContain(t('edit.validation.hostNetwork'));
    });

    it('Apply 409 conflict mit name_in_use: Fehler am Namen, neue Vorschau möglich', async () => {
      fillRequired();
      previewRequest().flush(PLAN());
      await render();
      (await confirmAndApply()).flush(
        { error: 'conflict', violations: [{ code: 'name_in_use', path: 'name' }] },
        { status: 409, statusText: 'Conflict' },
      );
      await render();
      expect(element.querySelector('#ef-name')!.getAttribute('aria-invalid')).toBe('true');
      expect(element.textContent).toContain(t('edit.validation.name.inUse'));
      expect(button(t('edit.preview'))!.disabled).toBe(false);
    });

    it('Rollback: Ergebnis, Servermeldung und letzter Zustand mit Exit-Code; bleibt auf der Seite', async () => {
      fillRequired();
      previewRequest().flush(PLAN());
      await render();
      (await confirmAndApply()).flush({ jobId: 'job' });
      await vi.waitFor(() => http.expectOne('/api/docker/edit-jobs/job').flush({
        jobId: 'job', kind: 'create', containerId: '', name: 'neu', outcome: 'rolled_back',
        message: 'Neuer Container läuft nicht stabil und wurde entfernt.', exitCode: 1, lastState: 'exited',
      }));
      await render();
      // Servermeldung nennt den Ausgang: kein zusätzlicher eigener Text (keine Doppelung).
      expect(element.textContent).not.toContain(t('create.rolled_back'));
      expect(element.textContent).toContain('Neuer Container läuft nicht stabil und wurde entfernt.');
      expect(element.textContent).toContain(fmt('create.lastStateExit', { state: t('create.lastState.exited'), code: 1 }));
      expect(navigate).not.toHaveBeenCalled();
    });

    it('fehlende bzw. null-Felder im Status: kein Zustandstext; nur lastState ohne Exit-Code', async () => {
      fillRequired();
      previewRequest().flush(PLAN());
      await render();
      (await confirmAndApply()).flush({ jobId: 'job' });
      await vi.waitFor(() => http.expectOne('/api/docker/edit-jobs/job').flush({
        jobId: 'job', name: 'neu', outcome: 'rolled_back', message: '', exitCode: null, lastState: 'unhealthy',
      }));
      await render();
      expect(element.textContent).toContain(fmt('create.lastState', { state: t('create.lastState.unhealthy') }));
      // Ohne Servermeldung: eigener Text als Ersatz.
      expect(element.textContent).toContain(t('create.rolled_back'));
      expect(element.textContent).not.toContain('Exit-Code');
    });

    it('Verlassen mit Eingaben fragt nach (Text für „Anlegen“), ohne Eingaben nicht', async () => {
      expect(fixture.componentInstance.canLeave('/containers')).toBe(true);
      fillRequired();
      const dialog = vi.spyOn(TestBed.inject(MatDialog), 'open')
        .mockImplementation(() => ({ afterClosed: () => of(false) }) as never);
      await expect(fixture.componentInstance.canLeave('/containers')).resolves.toBe(false);
      expect(dialog.mock.calls[0][1]).toMatchObject({ data: { title: t('edit.leave.title'), body: t('create.leave.body') } });
    });

    it('keine Änderungsmarken und kein Zurücksetzen im leeren Entwurf; Verlassen fragt trotzdem', async () => {
      fillRequired();
      element.querySelector<HTMLInputElement>('[data-option="start"] input')!.click();
      fixture.detectChanges();
      expect(element.querySelector('.is-changed')).toBeNull();
      expect(element.textContent).not.toContain(fmt('edit.form.changes.one', { n: 1 }));
      expect(element.querySelector('button.reset')).toBeNull();
      expect(Array.from(element.querySelectorAll('.visually-hidden')).some((e) => e.textContent!.includes(t('edit.form.changed.aria').replace('{field}: ', '')))).toBe(false);
      vi.spyOn(TestBed.inject(MatDialog), 'open').mockImplementation(() => ({ afterClosed: () => of(false) }) as never);
      await expect(fixture.componentInstance.canLeave('/containers')).resolves.toBe(false);
    });

    it('„Starten“ aus blendet die Wartezeit aus; ungültiger Wert wird dabei ersetzt', async () => {
      const wait = element.querySelector<HTMLInputElement>('#edit-wait')!;
      input(wait, '5');
      element.querySelector<HTMLInputElement>('[data-option="start"] input')!.click();
      fixture.detectChanges();
      expect(wait.closest('.field-row')!.hasAttribute('hidden')).toBe(true);
      fillRequired();
      const preview = previewRequest();
      expect(previewBody(preview)).toMatchObject({ start: false, waitSeconds: 30 });
      preview.flush(PLAN());
      await render();
    });

    it('Wartezeit außerhalb 10–120: kein Request, Feld aria-invalid und fokussiert', async () => {
      fillRequired();
      const wait = element.querySelector<HTMLInputElement>('#edit-wait')!;
      input(wait, '500');
      button(t('edit.preview'))!.click();
      await render();
      http.expectNone(PREVIEW_URL);
      expect(wait.getAttribute('aria-invalid')).toBe('true');
      expect(document.activeElement).toBe(wait);
      input(wait, '40');
      expect(wait.getAttribute('aria-invalid')).not.toBe('true');
    });

    it('nach dem Apply: Fokus auf den Jobstatus', async () => {
      fillRequired();
      previewRequest().flush(PLAN());
      await render();
      (await confirmAndApply()).flush({ jobId: 'job' });
      const job = await vi.waitFor(() => http.expectOne('/api/docker/edit-jobs/job'));
      await render();
      expect(document.activeElement?.id).toBe('edit-job-status');
      expect(document.activeElement?.getAttribute('role')).toBe('status');
      job.flush({ jobId: 'job', outcome: 'rolled_back', message: '' });
      await render();
    });

    it('abgelaufene Vorschau: Fokus auf die Meldung', async () => {
      fillRequired();
      previewRequest().flush(PLAN({ expiresAt: new Date(Date.now() - 1000).toISOString() }));
      await render();
      input(element.querySelector<HTMLInputElement>('input[data-confirm-name]')!, 'neu');
      button(t('create.apply'))!.click();
      await render();
      http.expectNone(APPLY_URL);
      expect(document.activeElement?.id).toBe('edit-error');
      expect(document.activeElement!.textContent).toContain(t('edit.expired'));
    });

    it('Verlust des Verwaltungszugriffs nach dem Erteilen verwirft den Entwurf', () => {
      fillRequired();
      elevated.set(false);
      fixture.detectChanges();
      expect(navigate).toHaveBeenCalledWith('/containers');
    });
  });

  it('ohne Verwaltungszugriff geöffnet: Entwurf bleibt (Erhöhung kommt mit der Vorschau)', async () => {
    elevated.set(false);
    await open();
    expect(element.querySelector('#ef-name')).not.toBeNull();
    expect(navigate).not.toHaveBeenCalled();
  });

  describe('Duplizieren (?from=<id>)', () => {
    const inspect = (violations: { code: string; project?: string }[] = [], spec: EditSpec | null = templateSpec()) =>
      (req: TestRequest) => req.flush({ id: FULL_ID, name: 'web', revision: 'r', editable: true, violations, spec });

    it('übernimmt den Mapper: Name leer mit Vorschlag, IP/MAC/Host-Port/Hostname leer, Labels und anonyme Volumes entfernt', async () => {
      await open('web', inspect(), ['web', 'web-2']);
      expect(element.querySelector('h2')!.textContent!.trim()).toBe(fmt('create.titleDuplicate', { name: 'web' }));
      expect(element.querySelector<HTMLInputElement>('#ef-name')!.value).toBe('');
      const suggest = element.querySelector<HTMLButtonElement>('[data-action="suggest-name"]')!;
      expect(suggest.textContent!.trim()).toBe(fmt('create.name.suggest', { name: 'web-3' }));
      suggest.click();
      fixture.detectChanges();
      expect(element.querySelector<HTMLInputElement>('#ef-name')!.value).toBe('web-3');
      expect(element.querySelector('[data-action="suggest-name"]')).toBeNull();

      const preview = previewRequest();
      const { spec } = previewBody(preview);
      expect(spec.name).toBe('web-3');
      expect(spec.hostname).toBeNull();
      expect(spec.ports).toEqual([{ containerPort: 80, protocol: 'tcp', hostIp: '', hostPort: 0 }]);
      expect(spec.network.networks).toEqual([{ name: 'proxy', aliases: null, ipv4Address: '', ipv6Address: '', macAddress: '' }]);
      expect(spec.labels).toEqual({ 'org.example': 'ok' });
      expect(spec.mounts!.map((m) => m.target)).toEqual(['/data']);
      expect(spec.image).toBe('nginx:1');
      preview.flush(PLAN({ confirmName: 'web-3' }));
      await render();

      const apply = await confirmAndApply('web-3');
      expect(apply.request.body).toEqual({ confirmNonce: 'nonce', confirmName: 'web-3', duplicateOf: FULL_ID });
      apply.flush({ jobId: 'job' });
      await vi.waitFor(() => http.expectOne('/api/docker/edit-jobs/job').flush({ jobId: 'job', outcome: 'applied', message: '' }));
      await vi.waitFor(() => expect(navigate).toHaveBeenCalledWith('/containers', { state: { created: 'web-3' } }));
    });

    it('Vorschlag übernehmen setzt den Fokus ins Namensfeld; Zurücksetzen heißt „Auf Vorlage zurücksetzen“, ohne Zähler', async () => {
      await open('web', inspect(), ['web']);
      element.querySelector<HTMLButtonElement>('[data-action="suggest-name"]')!.click();
      await render();
      expect(document.activeElement?.id).toBe('ef-name');
      expect(element.querySelector('#ef-name-help [data-action="suggest-name"]')).toBeNull();
      // Ohne Änderung gegenüber der Vorlage kein Zurücksetzen; danach ohne Zähler und ohne Marken.
      expect(element.querySelector('#es-ports')?.parentElement?.querySelector('button.reset')).toBeFalsy();
      input(element.querySelector<HTMLInputElement>('#ef-image')!, 'nginx:2');
      const reset = element.querySelector<HTMLButtonElement>('app-edit-basics button.reset')!;
      expect(reset.textContent!.trim()).toBe(t('create.form.section.reset'));
      expect(reset.getAttribute('aria-label')).toBe(fmt('create.form.section.resetAria', { section: t('edit.form.section.basics') }));
      expect(element.querySelector('app-edit-basics .changes')).toBeNull();
      expect(element.querySelector('.is-changed')).toBeNull();
      reset.click();
      fixture.detectChanges();
      expect(element.querySelector<HTMLInputElement>('#ef-image')!.value).toBe('nginx:1');
      expect(element.querySelector<HTMLInputElement>('#ef-name')!.value).toBe('');
    });

    it('Zustand und laufende Bearbeitung der Vorlage blockieren nicht', async () => {
      await open('web', inspect([{ code: 'state_paused' }, { code: 'edit_in_progress' }]));
      expect(element.querySelector('#ef-name')).not.toBeNull();
      expect(element.textContent).not.toContain(t('create.duplicate.blocked'));
    });

    it.each([
      [[{ code: 'compose_managed', project: 'media' }], 'errors.compose_managed'],
      [[{ code: 'swarm_managed' }], 'errors.swarm_managed'],
      [[{ code: 'state_paused' }, { code: 'privileged' }], 'edit.validation.privileged'],
    ])('Policy-Befunde der Vorlage %j: kein Formular, Gründe genannt', async (violations, key) => {
      await open('web', inspect(violations));
      http.expectNone('/api/docker/stacks');
      expect(element.querySelector('[data-compose-notice]')).toBeNull();
      expect(element.querySelector('#ef-name')).toBeNull();
      expect(button(t('edit.preview'))).toBeUndefined();
      const box = element.querySelector('.error-summary')!;
      expect(box.textContent).toContain(t('create.duplicate.blocked'));
      expect(box.textContent).toContain(t(key));
      expect(box.textContent).not.toContain(t('edit.validation.state.paused'));
      http.expectNone(NETWORKS_URL);
    });

    it('unbekannte Vorlage (404): Fehlerzustand mit Zurück-Link', async () => {
      await open('gone', (req) => req.flush({ error: 'not_found' }, { status: 404, statusText: 'Not Found' }));
      expect(element.textContent).toContain(t('edit.page.notFound'));
      expect(element.querySelector('.load-failed a')).not.toBeNull();
    });

    it('ungültige Vorlage-ID: kein Request', async () => {
      await open('../x');
      expect(element.textContent).toContain(t('edit.page.notFound'));
    });
  });

  it('Texte aus den Zuordnungstabellen (Ergebnis, letzter Zustand, Warnungen) stehen in de.json', () => {
    for (const key of [
      'create.applied', 'create.rolled_back', 'create.rollback_failed', 'create.running',
      'create.lastState.created', 'create.lastState.exited', 'create.lastState.restarting', 'create.lastState.unhealthy',
      'create.lastState.unknown', 'create.shared_named_volume', 'create.binds_unverified_until_start',
      'edit.validation.image.missing',
    ]) expect(t(key), key).toBeTruthy();
  });
});
