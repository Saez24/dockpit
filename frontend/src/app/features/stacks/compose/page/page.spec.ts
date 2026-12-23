import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, TestRequest, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { ActivatedRoute, Router, convertToParamMap, provideRouter } from '@angular/router';
import de from '../../../../../i18n/de.json';
import { JOB, composeCheck, composeDetail, composeJob, composeList, composeProject } from '../../../../core/api/compose.fixtures';
import { AuthService } from '../../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../../core/i18n/locale-messages';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { ComposeStackPage } from './page';

const BASE = '/api/docker/compose/web';

describe('ComposeStackPage', () => {
  let fixture: ComponentFixture<ComposeStackPage>;
  let http: HttpTestingController;
  let el: HTMLElement;
  const elevated = signal(true);

  async function settle() {
    for (let i = 0; i < 4; i++) {
      TestBed.tick();
      await new Promise((r) => setTimeout(r, 0));
    }
    fixture.detectChanges();
  }
  const request = async (url: string, method = 'GET'): Promise<TestRequest> => {
    const found = await vi.waitFor(() => http.expectOne({ method, url }));
    return found;
  };
  const reply = async (url: string, method: string, body: object, status = 200) => {
    const r = await request(url, method);
    r.flush(body, status === 200 ? undefined : { status, statusText: 'x' });
    await settle();
    return r;
  };
  const click = async (selector: string) => {
    const button = (el.querySelector(selector) ?? document.querySelector(selector)) as HTMLButtonElement;
    button.click();
    await settle();
  };
  const type = async (input: HTMLInputElement | HTMLTextAreaElement, value: string) => {
    input.value = value;
    input.dispatchEvent(new Event('input'));
    await settle();
  };

  async function open(detail: object, status = 200, project = composeProject('web')) {
    fixture = TestBed.createComponent(ComposeStackPage);
    el = fixture.nativeElement;
    await settle();
    http.match('/api/docker/compose').forEach((r) => r.flush(composeList({ projects: [project] })));
    await reply(BASE, 'GET', detail, status);
  }

  beforeEach(async () => {
    elevated.set(true);
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(), provideHttpClientTesting(), provideRouter([]),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: AuthService, useValue: { user: signal('alex'), canElevate: signal(true), elevated, requestElevation: async () => true } },
        { provide: ActivatedRoute, useValue: { snapshot: { paramMap: convertToParamMap({ name: 'web' }) } } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    fixture.destroy();
    document.querySelectorAll('.cdk-overlay-container').forEach((e) => e.remove());
  });

  it('ein Klick ohne needsAck: speichern, prüfen, bereitstellen ohne Dialog', async () => {
    await open(composeDetail());
    await type(el.querySelector('textarea')!, 'services:\n  a: {}\n');
    await click('[data-action="deploy"]');
    const save = await reply(BASE, 'PUT', { revision: 'r2' });
    expect(save.request.body).toEqual({ yaml: 'services:\n  a: {}\n', baseRevision: 'r1' });
    const check = await reply(`${BASE}/check`, 'POST', composeCheck());
    expect(check.request.body).toEqual({ source: 'file', revision: 'r2', profiles: [], pull: 'missing', waitSeconds: 60 });
    const deploy = await reply(`${BASE}/deploy`, 'POST', { jobId: JOB }, 200);
    expect(deploy.request.body).toEqual({ confirmNonce: 'n'.repeat(22), acknowledged: [] });
    expect(document.querySelector('app-compose-check-dialog')).toBeNull();
    expect(el.querySelector('app-compose-job')).not.toBeNull();
    http.match((r) => r.url.includes('compose-jobs')).forEach((r) => r.flush(composeJob()));
  });

  const WARNED = composeCheck({
    needsAck: ['warnings'],
    warnings: [{ code: 'bind', level: 'normal', value: '{"source":"/a‮…', new: true, line: 3 }],
  });

  const LOGINS = {
    used: ['ghcr.io'], skipped: [{ registry: 'docker.io', reason: 'paused' }], storeUnreadable: false,
  };
  const loginsIn = (scope: string) => (el.querySelector(scope) ?? document.querySelector(scope))
    ?.querySelector('[data-registry-logins]') ?? null;

  it('registryLogins: im Prüfergebnis auch ohne Warnungen, mit Link zu den Einstellungen', async () => {
    await open(composeDetail());
    await click('[data-action="check"]');
    await reply(`${BASE}/check`, 'POST', composeCheck({ registryLogins: LOGINS }));
    const section = loginsIn('section.warnings')!;
    expect(section.textContent).toContain('ghcr.io');
    expect(section.textContent).toContain(de['compose.registryLogins.reason.paused']);
    expect(section.querySelector('a')?.getAttribute('href')).toBe('/settings');
  });

  it('registryLogins: leere Listen zeigen nichts, storeUnreadable sagt „unbekannt“', async () => {
    await open(composeDetail());
    await click('[data-action="check"]');
    await reply(`${BASE}/check`, 'POST', composeCheck());
    expect(el.querySelector('section.warnings')).toBeNull();
    expect(el.querySelector('[data-registry-logins]')).toBeNull();
    await click('[data-action="check"]');
    await reply(`${BASE}/check`, 'POST', composeCheck({ registryLogins: { used: [], skipped: [], storeUnreadable: true } }));
    expect(el.querySelector('[data-unreadable]')?.textContent).toContain(de['compose.registryLogins.storeUnreadable']);
  });

  it('registryLogins: im Bestätigungsdialog ohne Link', async () => {
    await open(composeDetail());
    await click('[data-action="deploy"]');
    await reply(`${BASE}/check`, 'POST', composeCheck({
      needsAck: ['warnings'], warnings: [{ code: 'privileged', level: 'high', value: 'true', new: true }], registryLogins: LOGINS,
    }));
    await vi.waitFor(() => expect(loginsIn('app-compose-check-dialog')).not.toBeNull());
    expect(loginsIn('app-compose-check-dialog')!.textContent).toContain('docker.io');
    expect(loginsIn('app-compose-check-dialog')!.querySelector('a')).toBeNull();
    await click('app-compose-check-dialog [data-action="cancel"]');
  });

  it('registryLogins: ohne Dialog bleibt die weggelassene Anmeldung in der Job-Ansicht', async () => {
    await open(composeDetail());
    await click('[data-action="deploy"]');
    await reply(`${BASE}/check`, 'POST', composeCheck({ registryLogins: LOGINS }));
    await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
    expect(document.querySelector('app-compose-check-dialog')).toBeNull();
    expect(el.querySelector('app-compose-job')).not.toBeNull();
    expect(el.querySelector('[data-registry-logins]')?.textContent).toContain('docker.io');
    http.match((r) => r.url.includes('compose-jobs')).forEach((r) => r.flush(composeJob()));
  });

  it('needsAck: Dialog, gekürzter Wert und Bidi-Zeichen sichtbar, deploy erst nach dem Klick', async () => {
    await open(composeDetail());
    await click('[data-action="deploy"]');
    await reply(`${BASE}/check`, 'POST', WARNED);
    const dialog = await vi.waitFor(() => {
      const d = document.querySelector('app-compose-check-dialog');
      // Das Element steht vor seinem Inhalt im DOM.
      expect(d?.querySelector('[data-truncated]')).toBeTruthy();
      return d!;
    });
    expect(dialog.querySelector('.ctl-chip')?.textContent).toBe('U+202E');
    expect(dialog.textContent).not.toContain('‮');
    http.expectNone(`${BASE}/deploy`);
    await click('app-compose-check-dialog [data-action="deploy"]');
    const deploy = await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
    expect(deploy.request.body.acknowledged).toEqual(['warnings']);
    http.match((r) => r.url.includes('compose-jobs')).forEach((r) => r.flush(composeJob()));
  });

  it('origin_unverified: Text mit Image, deploy sendet die eigene Bestätigung', async () => {
    await open(composeDetail());
    await click('[data-action="deploy"]');
    await reply(`${BASE}/check`, 'POST', composeCheck({
      needsAck: ['origin_unverified'],
      warnings: [{ code: 'origin_unverified', level: 'high', service: 'a', key: 'image',
        value: '{"image":"ghcr.io/a/b:1"}', new: true }],
    }));
    const dialog = await vi.waitFor(() => {
      const d = document.querySelector('app-compose-check-dialog');
      expect(d?.querySelector('[data-warning="origin_unverified"] pre')).toBeTruthy();
      return d!;
    });
    expect(dialog.textContent).toContain(de['composeWarnings.origin_unverified']);
    expect(dialog.querySelector('[data-warning="origin_unverified"] pre')!.textContent!.trim()).toBe('ghcr.io/a/b:1');
    http.expectNone(`${BASE}/deploy`);
    await click('app-compose-check-dialog [data-action="deploy"]');
    const deploy = await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
    expect(deploy.request.body.acknowledged).toEqual(['origin_unverified']);
    http.match((r) => r.url.includes('compose-jobs')).forEach((r) => r.flush(composeJob()));
  });

  it('writable_layer: Text und Dateiliste, deploy sendet die eigene Bestätigung', async () => {
    await open(composeDetail());
    await click('[data-action="deploy"]');
    await reply(`${BASE}/check`, 'POST', composeCheck({
      needsAck: ['writable_layer'],
      warnings: [{ code: 'writable_layer', level: 'high', service: 'a', value: '{"service":"a"}', new: true,
        changes: { paths: ['/etc/app.conf'], total: 1, complete: true } }],
    }));
    const dialog = await vi.waitFor(() => {
      const d = document.querySelector('app-compose-check-dialog');
      expect(d?.querySelector('[data-warning="writable_layer"] [data-layer-paths]')).toBeTruthy();
      return d!;
    });
    expect(dialog.textContent).toContain(de['composeWarnings.writable_layer']);
    expect(dialog.querySelector('[data-layer-paths]')!.textContent!.trim()).toBe('/etc/app.conf');
    expect(dialog.querySelector('[data-warning="writable_layer"] pre')).toBeNull();
    await click('app-compose-check-dialog [data-action="deploy"]');
    const deploy = await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
    expect(deploy.request.body.acknowledged).toEqual(['writable_layer']);
    http.match((r) => r.url.includes('compose-jobs')).forEach((r) => r.flush(composeJob()));
  });

  it('Übernahme: erst nach Eingabe des Namens', async () => {
    await open(composeDetail());
    await click('[data-action="deploy"]');
    await reply(`${BASE}/check`, 'POST', composeCheck({
      needsAck: ['takeover'],
      takeover: { originDirs: [], remaining: [], emptyVolumes: [], foreignVolumes: [], services: [] },
    }));
    const button = () => document.querySelector<HTMLButtonElement>('app-compose-check-dialog [data-action="deploy"]')!;
    await vi.waitFor(() => expect(button()).not.toBeNull());
    expect(button().disabled).toBe(true);
    await type(document.querySelector<HTMLInputElement>('#compose-confirm-name')!, 'web');
    expect(button().disabled).toBe(false);
    await click('app-compose-check-dialog [data-action="deploy"]');
    const deploy = await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
    expect(deploy.request.body.confirmName).toBe('web');
    http.match((r) => r.url.includes('compose-jobs')).forEach((r) => r.flush(composeJob()));
  });

  it('409 conflict beim Bereitstellen: neu prüfen und fragen, nie automatisch erneut', async () => {
    await open(composeDetail());
    await click('[data-action="deploy"]');
    await reply(`${BASE}/check`, 'POST', composeCheck());
    await reply(`${BASE}/deploy`, 'POST', { error: 'conflict' }, 409);
    await reply(`${BASE}/check`, 'POST', composeCheck());
    await vi.waitFor(() => expect(document.querySelector('app-compose-check-dialog [data-changed]')).not.toBeNull());
    http.expectNone(`${BASE}/deploy`);
  });

  it('Variablen löschen nur nach Namenseingabe; Abbruch stoppt die Kette', async () => {
    await open(composeDetail({ variables: ['TOKEN'], varsRevision: 'v1' }));
    await click('[data-action="delete-var"]');
    expect(el.querySelector('[data-pending-delete]')?.textContent).toContain('TOKEN');
    await click('[data-action="deploy"]');
    const confirm = () => document.querySelector<HTMLButtonElement>('app-confirm-name-dialog [data-action="confirm"]')!;
    await vi.waitFor(() => expect(confirm()).not.toBeNull());
    expect(confirm().disabled).toBe(true);
    await click('app-confirm-name-dialog [data-action="cancel"]');
    await new Promise((r) => setTimeout(r, 50));
    http.expectNone(`${BASE}/vars`);
    http.expectNone(`${BASE}/check`);
  });

  it('angezeigter Wert wird beim Ende des Verwaltungszugriffs verworfen', async () => {
    await open(composeDetail({ variables: ['TOKEN'] }));
    await click('[data-action="reveal"]');
    await reply(`${BASE}/vars/reveal`, 'POST', { value: 'geheim' });
    expect(el.querySelector<HTMLInputElement>('[data-revealed]')?.value).toBe('geheim');
    elevated.set(false);
    await settle();
    expect(el.querySelector('[data-revealed]')).toBeNull();
  });

  it('fehlendes Netzwerk: macvlan anlegen, neu prüfen und weiter bereitstellen', async () => {
    await open(composeDetail());
    await click('[data-action="deploy"]');
    await reply(`${BASE}/check`, 'POST', composeCheck({
      findings: [{ code: 'network_missing', name: 'lan' }], parentInterfaces: ['eno1'],
    }));
    http.expectNone(`${BASE}/deploy`);
    el.querySelectorAll<HTMLInputElement>('[data-missing="lan"] input[type="radio"]')[1].click();
    await settle();
    const select = el.querySelector('select')!;
    select.value = 'eno1';
    select.dispatchEvent(new Event('change'));
    await type(el.querySelector<HTMLInputElement>('[id="subnet-lan"]')!, '192.168.1.0/24');
    await type(el.querySelector<HTMLInputElement>('[id="gateway-lan"]')!, '192.168.1.1');
    await click('[data-action="create-resource"]');
    const created = await reply(`${BASE}/networks`, 'POST', { network: 'lan' });
    expect(created.request.body).toEqual({
      network: 'lan', driver: 'macvlan', parent: 'eno1', subnet: '192.168.1.0/24', gateway: '192.168.1.1',
      confirmNonce: 'n'.repeat(22),
    });
    await reply(`${BASE}/check`, 'POST', composeCheck());
    await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
    http.match((r) => r.url.includes('compose-jobs')).forEach((r) => r.flush(composeJob()));
  });

  it('Nicht-Eigentümer: nur lesen, kein Speichern', async () => {
    await open(composeDetail({ writable: false, readonlyReason: 'not_owner' }));
    expect(el.querySelector('textarea')!.readOnly).toBe(true);
    expect(el.querySelector('[data-action="save"]')).toBeNull();
    expect(el.querySelector('[data-note="readonly"]')?.textContent).toContain('alex');
  });

  it('compose_file_unreadable: Kopf aus der Liste, kein Editor', async () => {
    await open({ error: 'compose_file_unreadable' }, 403);
    expect(el.querySelector('[data-state="unreadable"]')).not.toBeNull();
    expect(el.querySelector('textarea')).toBeNull();
    expect(el.querySelector('header')!.textContent).toContain('/home/alex/compose/web');
  });

  const jobs = () => http.match((r) => r.url.includes('compose-jobs'));
  const dialog = <T extends Element>(selector: string) => vi.waitFor(() => {
    const found = document.querySelector<T>(selector);
    expect(found).not.toBeNull();
    return found!;
  });
  const DEPLOYED = { at: '2026-12-22T10:00:00Z', by: 'alex', revision: 'r0', varsRevision: '', profiles: [] };

  it('vorherigen Stand bereitstellen: nur nach Fehlschlag, Quelle deployed, pull missing', async () => {
    await open(composeDetail({ lastOutcome: 'failed', deployed: DEPLOYED }));
    await click('[data-action="previous"]');
    const check = await reply(`${BASE}/check`, 'POST', composeCheck());
    expect(check.request.body).toEqual({ source: 'deployed', pull: 'missing', waitSeconds: 60 });
    await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
    jobs().forEach((r) => r.flush(composeJob()));
  });

  it('kein Dienst: Profile aus den Befunden werden wählbar, eine Meldung, auch nach dem Anlegen', async () => {
    vi.spyOn(TestBed.inject(Router), 'currentNavigation').mockReturnValue(
      { trigger: 'imperative', previousNavigation: {}, extras: { state: { compose: { deploy: true, pull: 'missing', wait: 60 } } } } as never);
    await open(composeDetail());
    const code = 'no_service_selected';
    await reply(`${BASE}/check`, 'POST', { error: 'compose_invalid', findings: [{ code, name: 'db' }, { code, name: 'tools' }] }, 422);
    expect(el.querySelectorAll('[data-findings] li').length).toBe(1);
    expect(el.querySelector('[data-findings]')!.textContent).toContain(de['composeFindings.no_service_selected']);
    const boxes = el.querySelectorAll<HTMLInputElement>('.choices input[type="checkbox"]');
    expect(boxes.length).toBe(2);
    boxes[0].click();
    await settle();
    await click('[data-action="deploy"]');
    const check = await reply(`${BASE}/check`, 'POST', composeCheck({ availableProfiles: ['db', 'tools'] }));
    expect(check.request.body.profiles).toEqual(['db']);
    await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
    jobs().forEach((r) => r.flush(composeJob()));
  });

  const stepStates = () => [...el.querySelectorAll('[data-step]')].map((s) => s.getAttribute('data-step'));

  it.each([
    ['folders', '', ['failed', 'open', 'open', 'open']],
    ['up', '', ['done', 'failed', 'open', 'open']],
    ['verify', '', ['done', 'done', 'failed', 'open']],
    ['state', 'x', ['done', 'done', 'done', 'failed']],
  ])('gescheiterter Job (%s): Schritt markiert, Überschrift nennt den Ausgang', async (reason, line, states) => {
    await open(composeDetail());
    await click('[data-action="deploy"]');
    await reply(`${BASE}/check`, 'POST', composeCheck());
    await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
    jobs().forEach((r) => r.flush(composeJob({ phase: 'done', outcome: 'failed', reason, next: line.length })));
    await settle();
    expect(stepStates()).toEqual(states);
    expect(el.querySelector('app-compose-job h3')!.textContent).toBe('Bereitstellen von web fehlgeschlagen');
  });

  it('abgebrochen: die zuletzt gesehene Phase ist der offene Schritt; Aktualisieren hat eigene Überschrift', async () => {
    await open(composeDetail({ deployed: DEPLOYED }));
    await click('[data-action="update"]');
    await reply(`${BASE}/check`, 'POST', composeCheck());
    await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
    jobs().forEach((r) => r.flush(composeJob({ phase: 'verify' })));
    await settle();
    expect(el.querySelector('app-compose-job h3')!.textContent).toBe('web wird aktualisiert');
    const next = await vi.waitFor(() => {
      const [r] = jobs();
      expect(r).toBeDefined();
      return r;
    }, { timeout: 3000 });
    next.flush(composeJob({ phase: 'done', outcome: 'cancelled' }));
    await settle();
    expect(stepStates()).toEqual(['done', 'done', 'failed', 'open']);
    expect(el.querySelector('app-compose-job h3')!.textContent).toBe('Aktualisieren von web abgebrochen');
  });

  it('ohne Stand kein Rückweg und kein Aktualisieren', async () => {
    await open(composeDetail({ lastOutcome: 'failed' }));
    expect(el.querySelector('[data-action="previous"]')).toBeNull();
    expect(el.querySelector('[data-action="update"]')).toBeNull();
  });

  it('Aktualisieren: deployed mit pull always, ohne zu speichern', async () => {
    await open(composeDetail({ deployed: DEPLOYED }));
    await type(el.querySelector('textarea')!, 'services:\n  b: {}\n');
    await click('[data-action="update"]');
    const check = await reply(`${BASE}/check`, 'POST', composeCheck());
    expect(check.request.body).toEqual({ source: 'deployed', pull: 'always', waitSeconds: 60 });
    await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
    jobs().forEach((r) => r.flush(composeJob({ outcome: 'applied', phase: 'done' })));
    await settle();
    expect(el.querySelector('[data-job-note]')?.textContent).toContain(de['compose.update.notEffective']);
    await click('[data-action="close-job"]');
    await reply(BASE, 'GET', composeDetail({ deployed: DEPLOYED, revision: 'r9' }));
    expect(el.querySelector('textarea')!.value).toBe('services:\n  b: {}\n');
  });

  it('abgelehntes Starten zeigt die Befunde', async () => {
    await open(composeDetail(), 200, composeProject('web', { state: 'stopped', containers: { total: 1, running: 0 } }));
    await click('[data-action="start"]');
    await reply(`${BASE}/start`, 'POST', { error: 'compose_invalid', findings: [{ code: 'path_protected', path: '/root' }] }, 422);
    expect(el.querySelector('[data-findings]')?.textContent).toContain('/root');
    expect(el.querySelector('[data-intro]')?.textContent).toContain(de['compose.start.findingsIntro']);
  });

  it('gescheiterter Start: Hinweis und erneut starten', async () => {
    await open(composeDetail(), 200, composeProject('web', { state: 'partial' }));
    await click('[data-action="start"]');
    await reply(`${BASE}/start`, 'POST', { jobId: JOB });
    jobs().forEach((r) => r.flush(composeJob({ kind: 'start', outcome: 'failed', reason: 'start', phase: 'done' })));
    await settle();
    expect(el.querySelector('[data-start-hint]')).not.toBeNull();
    expect(el.querySelector('[data-action="start-again"]')).not.toBeNull();
  });

  it('compose_file_unreadable: Stoppen und Entfernen bleiben nutzbar', async () => {
    await open({ error: 'compose_file_unreadable' }, 403);
    expect(el.querySelector('[data-action="remove"]')).not.toBeNull();
    await click('[data-action="stop"]');
    await reply(`${BASE}/stop`, 'POST', { jobId: JOB });
    expect(el.querySelector('app-compose-job')).not.toBeNull();
    jobs().forEach((r) => r.flush(composeJob({ kind: 'stop' })));
  });

  const PREVIEW = {
    name: 'web', deleteVolumes: false, containers: [{ service: 'a', name: 'web-a-1', class: 'own', state: 'running', stopTimeout: 10 }],
    networks: [], volumes: [{ name: 'web_data', remove: false, reason: 'keep' }], warnings: [], uncheckedStacks: [], calls: [],
    keepsState: false, confirmNonce: 'p'.repeat(22), expiresAt: new Date(Date.now() + 120_000).toISOString(),
  };

  it('Entfernen: warnt vor dem Verlust des Stands, Volumes mit neuer Vorschau, nur mit Namen', async () => {
    await open(composeDetail());
    await click('[data-action="remove"]');
    await reply(`${BASE}/remove/preview`, 'POST', PREVIEW);
    expect(document.querySelector('[data-state-warning]')?.textContent).toContain(de['compose.remove.stateWarning']);
    const confirm = () => document.querySelector<HTMLButtonElement>('app-compose-remove-dialog [data-action="confirm"]')!;
    const name = () => document.querySelector<HTMLInputElement>('#compose-remove-name')!;
    await type(name(), 'web');
    await click('[data-option="delete-volumes"]');
    const second = await reply(`${BASE}/remove/preview`, 'POST', { ...PREVIEW, deleteVolumes: true });
    expect(second.request.body).toEqual({ deleteVolumes: true });
    expect(confirm().disabled).toBe(true);
    await type(name(), 'web');
    await click('app-compose-remove-dialog [data-action="confirm"]');
    const remove = await reply(`${BASE}/remove`, 'POST', { jobId: JOB });
    expect(remove.request.body).toEqual({ confirmNonce: 'p'.repeat(22), confirmName: 'web' });
    await vi.waitFor(() => expect(el.querySelector('app-compose-job')).not.toBeNull());
    jobs().forEach((r) => r.flush(composeJob({ kind: 'remove' })));
  });

  it('Entfernen ohne Objekte: eigener Text statt errors.no_changes', async () => {
    await open(composeDetail());
    await click('[data-action="remove"]');
    await reply(`${BASE}/remove/preview`, 'POST', { error: 'no_changes' }, 422);
    const nothing = await dialog('[data-nothing]');
    expect(nothing.textContent).toContain(de['compose.remove.nothing']);
    expect(document.body.textContent).not.toContain(de['errors.no_changes']);
  });

  it('Registrierung löschen: gesperrt mit Containern, sonst nur mit Namen', async () => {
    await open(composeDetail({ variables: ['TOKEN'] }), 200,
      composeProject('web', { state: 'not_deployed', containers: { total: 0, running: 0 } }));
    await click('[data-action="unregister"]');
    expect((await dialog('app-confirm-name-dialog')).textContent).toContain('TOKEN');
    await type(document.querySelector<HTMLInputElement>('#confirm-name')!, 'web');
    await click('app-confirm-name-dialog [data-action="confirm"]');
    const del = await vi.waitFor(() => http.expectOne({ method: 'DELETE', url: BASE }));
    expect(del.request.body).toEqual({ confirmName: 'web' });
    const navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
    del.flush({ name: 'web' });
    await settle();
    expect(navigate).toHaveBeenCalledWith(['/stacks'], { state: { composeUnregistered: 'web' } });
  });

  it('Registrierung löschen: fremder erhöhter Admin darf fragen, der Server entscheidet', async () => {
    await open(composeDetail({ owner: 'bob', writable: false, readonlyReason: 'not_owner' }), 200,
      composeProject('web', { owner: 'bob', state: 'not_deployed', containers: { total: 0, running: 0 } }));
    await click('[data-action="unregister"]');
    await dialog('app-confirm-name-dialog');
    await type(document.querySelector<HTMLInputElement>('#confirm-name')!, 'web');
    await click('app-confirm-name-dialog [data-action="confirm"]');
    await reply(BASE, 'DELETE', { error: 'compose_file_readonly', reason: 'not_owner' }, 403);
    expect(el.querySelector('[data-error]')?.textContent).toContain(de['compose.unregister.owner']);
  });

  it('Variable speichern, dann Registrierung löschen: der Dialog nennt den neuen Namen', async () => {
    await open(composeDetail(), 200,
      composeProject('web', { state: 'not_deployed', containers: { total: 0, running: 0 } }));
    await click('[data-action="add-var"]');
    const inputs = () => el.querySelectorAll<HTMLInputElement>('app-compose-vars [data-added] input');
    await type(inputs()[0], 'NEW_TOKEN');
    await type(inputs()[1], 'x');
    await click('[data-action="save"]');
    await reply(`${BASE}/vars`, 'PUT', { varsRevision: 'v2', variables: ['NEW_TOKEN'] });
    await click('[data-action="unregister"]');
    expect((await dialog('app-confirm-name-dialog')).textContent).toContain('NEW_TOKEN');
  });

  it.each([['popstate', 0], ['imperative', 1]])('State {deploy:true} bei %s: %i Prüfung(en)', async (trigger, checks) => {
    vi.spyOn(TestBed.inject(Router), 'currentNavigation').mockReturnValue(
      { trigger, extras: { state: { compose: { deploy: true, pull: 'missing', wait: 60 } } } } as never);
    await open(composeDetail());
    const sent = http.match({ method: 'POST', url: `${BASE}/check` });
    expect(sent.length).toBe(checks);
    http.expectNone(`${BASE}/deploy`);
  });

  it('nach dem Neuladen (erste Navigation) wird nicht erneut bereitgestellt', async () => {
    vi.spyOn(TestBed.inject(Router), 'currentNavigation').mockReturnValue(
      { trigger: 'imperative', previousNavigation: null, extras: { state: { compose: { deploy: true, pull: 'missing', wait: 60 } } } } as never);
    await open(composeDetail());
    expect(http.match({ method: 'POST', url: `${BASE}/check` }).length).toBe(0);
  });

  it('popstate mit composeJob öffnet keine Job-Ansicht', async () => {
    vi.spyOn(TestBed.inject(Router), 'currentNavigation').mockReturnValue(
      { trigger: 'popstate', extras: { state: { composeJob: JOB } } } as never);
    await open(composeDetail());
    expect(el.querySelector('app-compose-job')).toBeNull();
  });

  it('aufgedeckter Wert: unsichtbare Zeichen werden gemeldet, Neuladen verwirft ihn', async () => {
    await open(composeDetail({ variables: ['TOKEN'], varsRevision: 'v1' }));
    await click('[data-action="reveal"]');
    await reply(`${BASE}/vars/reveal`, 'POST', { value: 'a\u202Eb' });
    expect(el.querySelector('[data-hidden-chars]')?.textContent).toContain(de['compose.text.hidden']);
    (fixture.componentInstance as unknown as { vars: { load(v: string[], r: string): void } }).vars.load(['TOKEN'], 'v2');
    await settle();
    expect(el.querySelector('[data-revealed]')).toBeNull();
  });

  it('Überschreiben gilt nur für einen Import', async () => {
    await open(composeDetail());
    const box = () => el.querySelector<HTMLInputElement>('app-compose-vars .import input[type="checkbox"]')!;
    box().click();
    await settle();
    await click('[data-action="import"]');
    const imported = await reply(`${BASE}/vars/import`, 'POST', { imported: [], skipped: [], varsRevision: 'v1' });
    expect(imported.request.body).toEqual({ overwrite: true });
    expect(box().checked).toBe(false);
  });

  it('ungültiger Name aus der URL steht nicht in der Überschrift', async () => {
    (TestBed.inject(ActivatedRoute) as { snapshot: unknown }).snapshot = { paramMap: convertToParamMap({ name: 'Bad Name' }) };
    fixture = TestBed.createComponent(ComposeStackPage);
    el = fixture.nativeElement;
    await settle();
    expect(el.querySelector('#compose-heading')?.textContent).not.toContain('Bad');
  });

  describe('Dienst aktualisieren', () => {
    const entry = (service: string, patch: object = {}) => ({
      id: service.padEnd(64, '0'), name: `web-${service}-1`, stack: 'web', service, compose: true, managed: true,
      ref: 'docker.io/library/nginx:1', status: 'update_available', code: '', hints: [], remoteDigest: '', ...patch,
    });
    const flushUpdates = async (containers: object[]) => {
      http.match('/api/docker/updates').forEach((r) => r.flush({ enabled: true, reason: '', running: false, containers }));
      await settle();
    };
    const deployed = () => composeDetail({ deployed: DEPLOYED });
    const checkFor = (patch: object = {}) => composeCheck({
      source: 'deployed', pull: 'always', selection: { selected: ['app'], added: [], stopped: [] }, ...patch,
    });
    const navigated = (state: object, trigger = 'imperative') => vi.spyOn(TestBed.inject(Router), 'currentNavigation')
      .mockReturnValue({ trigger, previousNavigation: {}, extras: { state } } as never);

    it('je Dienst ein Knopf, nur bei verfügbarem Update eines verwalteten Compose-Dienstes', async () => {
      await open(deployed());
      await flushUpdates([
        entry('app'), entry('app', { id: '1'.repeat(64) }), entry('db', { status: 'pinned' }), entry('x', { managed: false }),
        entry('y', { stack: 'other' }), entry('z', { status: 'local' }),
      ]);
      const buttons = el.querySelectorAll('[data-action="service-update"]');
      expect(buttons).toHaveLength(1);
      expect(buttons[0].getAttribute('aria-label')).toBe('Dienst app im Stack web aktualisieren');
    });

    it('ein Klick ohne Warnung: check mit services, deploy, mitgewählte und gestoppte Dienste werden genannt', async () => {
      await open(deployed());
      await flushUpdates([entry('app')]);
      await click('[data-action="service-update"]');
      const check = await reply(`${BASE}/check`, 'POST',
        checkFor({ selection: { selected: ['app'], added: ['proxy'], stopped: ['proxy'] } }));
      expect(check.request.body).toEqual({ source: 'deployed', pull: 'always', waitSeconds: 60, services: ['app'] });
      const deploy = await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
      expect(deploy.request.body).toEqual({ confirmNonce: 'n'.repeat(22), acknowledged: [] });
      expect(document.querySelector('app-compose-check-dialog')).toBeNull();
      expect(el.querySelector('[data-selection="added"]')!.textContent).toContain('proxy');
      expect(el.querySelector('[data-selection="stopped"]')!.textContent).toContain('proxy');
      http.match((r) => r.url.includes('compose-jobs')).forEach((r) => r.flush(composeJob()));
    });

    it('Warnungen: „Trotzdem aktualisieren“ ohne Namenseingabe, alle needsAck gehen zurück', async () => {
      const needsAck = ['warnings', 'foreign_draft', 'origin_unverified', 'writable_layer', 'inputs_changed', 'container_reference_external'];
      await open(deployed());
      await flushUpdates([entry('app')]);
      await click('[data-action="service-update"]');
      await reply(`${BASE}/check`, 'POST', checkFor({
        needsAck,
        warnings: [
          { code: 'inputs_changed', level: 'normal', service: 'app', value: '{"names":["secrets/token"]}', new: true },
          {
            code: 'container_reference_external', level: 'high',
            value: '{"complete":false,"containers":["<img src=x>"],"total":3}', new: true,
          },
        ],
      }));
      const dialog = await vi.waitFor(() => {
        const found = document.querySelector('app-compose-check-dialog');
        expect(found).not.toBeNull();
        return found!;
      });
      const text = dialog.textContent!;
      expect(text).toContain('Dienste in Stack web aktualisieren?');
      expect(text).toContain('secrets/token');
      expect(text).toContain('<img src=x>');
      expect(dialog.querySelector('img')).toBeNull();
      expect(text).toContain('Dockpit zeigt 1 von 3 Containern.');
      expect(text).toContain(de['compose.references.incomplete']);
      expect(dialog.querySelector('input')).toBeNull();
      expect(dialog.querySelector('[data-action="deploy"]')!.textContent).toContain(de['update.submitAnyway']);
      http.expectNone(`${BASE}/deploy`);
      await click('app-compose-check-dialog [data-action="deploy"]');
      const deploy = await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
      expect(deploy.request.body).toEqual({ confirmNonce: 'n'.repeat(22), acknowledged: needsAck });
      http.match((r) => r.url.includes('compose-jobs')).forEach((r) => r.flush(composeJob()));
    });

    it('nach ungültiger Bestätigung prüft die Seite dieselben Dienste neu', async () => {
      await open(deployed());
      await flushUpdates([entry('app')]);
      await click('[data-action="service-update"]');
      await reply(`${BASE}/check`, 'POST', checkFor());
      await reply(`${BASE}/deploy`, 'POST', { error: 'conflict' }, 409);
      const again = await reply(`${BASE}/check`, 'POST', checkFor());
      expect(again.request.body.services).toEqual(['app']);
      await vi.waitFor(() => expect(document.querySelector('app-compose-check-dialog')).not.toBeNull());
      await click('app-compose-check-dialog [data-action="cancel"]');
      http.expectNone(`${BASE}/deploy`);
    });

    it.each(['service_unknown', 'service_container_reference', 'service_dependency_unavailable'])(
      'Befund %s: eigener Text, nichts wird bereitgestellt', async (code) => {
        await open(deployed());
        await flushUpdates([entry('app')]);
        await click('[data-action="service-update"]');
        await reply(`${BASE}/check`, 'POST', { error: 'compose_invalid', findings: [{ code, service: 'app', name: 'db' }] }, 422);
        const text = el.querySelector('[data-findings]')!.textContent!;
        expect(text).toContain(de['compose.services.findingsIntro']);
        expect(text).toContain(de[`composeFindings.${code}` as keyof typeof de].replace('{name}', 'db'));
        http.expectNone(`${BASE}/deploy`);
      });

    it('Auftrag aus der Containerliste: prüft die genannten Dienste ohne weiteren Klick', async () => {
      navigated({ composeUpdate: ['app'] });
      await open(deployed());
      const check = await reply(`${BASE}/check`, 'POST', checkFor());
      expect(check.request.body.services).toEqual(['app']);
      await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
      http.match((r) => r.url.includes('compose-jobs')).forEach((r) => r.flush(composeJob()));
    });

    /** Wie `settle`, aber ohne `detectChanges` auf der zerstörten Seite. */
    const drain = async () => {
      for (let i = 0; i < 4; i++) {
        TestBed.tick();
        await new Promise((r) => setTimeout(r, 0));
      }
    };

    it('Seite während der Job-Abfrage verlassen: keine Prüfung', async () => {
      navigated({ composeUpdate: ['app'] });
      await open(composeDetail({ deployed: DEPLOYED, lastJobId: JOB }));
      const job = await vi.waitFor(() => http.expectOne((r) => r.url.includes('compose-jobs')));
      fixture.destroy();
      job.flush(composeJob({ outcome: 'applied', phase: 'done' }));
      await drain();
      http.expectNone(`${BASE}/check`);
    });

    it('Seite während der Prüfung verlassen: nichts wird bereitgestellt', async () => {
      await open(deployed());
      await flushUpdates([entry('app')]);
      await click('[data-action="service-update"]');
      const check = await request(`${BASE}/check`, 'POST');
      fixture.destroy();
      check.flush(checkFor());
      await drain();
      http.expectNone(`${BASE}/deploy`);
    });

    it.each([
      ['fehlt', null],
      ['nennt den Dienst nicht', { selected: ['db'], added: ['app'], stopped: [] }],
    ])('selection %s: nichts wird bereitgestellt', async (_, selection) => {
      await open(deployed());
      await flushUpdates([entry('app')]);
      await click('[data-action="service-update"]');
      await reply(`${BASE}/check`, 'POST', checkFor({ selection }));
      http.expectNone(`${BASE}/deploy`);
      expect(document.querySelector('app-compose-check-dialog')).toBeNull();
      expect(el.querySelector('[data-error]')).not.toBeNull();
    });

    it('Auftrag bei laufendem Job: Job-Ansicht und Hinweis, keine Prüfung', async () => {
      navigated({ composeUpdate: ['app'] });
      await open(composeDetail({ deployed: DEPLOYED, lastJobId: JOB }));
      http.match((r) => r.url.includes('compose-jobs')).forEach((r) => r.flush(composeJob()));
      await settle();
      expect(el.querySelector('[data-update-skipped]')!.textContent).toContain(de['compose.services.skipped.job']);
      http.expectNone(`${BASE}/check`);
      http.match((r) => r.url.includes('compose-jobs')).forEach((r) => r.flush(composeJob()));
    });

    it.each([
      ['unreadable', { error: 'compose_file_unreadable', reason: 'account' }, 403],
      ['elevation', { error: 'elevation_required' }, 403],
      ['other', { error: 'internal' }, 500],
    ] as const)('Auftrag nicht ausführbar (%s): Hinweis, keine Prüfung', async (reason, body, status) => {
      navigated({ composeUpdate: ['app'] });
      await open(body, status);
      expect(el.querySelector('[data-update-skipped]')!.textContent).toContain(de[`compose.services.skipped.${reason}`]);
      http.expectNone(`${BASE}/check`);
    });

    it.each([
      ['popstate', ['app']], ['imperative', []], ['imperative', ['a b']], ['imperative', 'app'], ['imperative', Array(65).fill('a')],
    ])('State bei %s mit %j löst nichts aus', async (trigger, value) => {
      navigated({ composeUpdate: value }, trigger);
      await open(deployed());
      http.expectNone(`${BASE}/check`);
    });
  });
});
