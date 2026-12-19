import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting, TestRequest } from '@angular/common/http/testing';
import { provideZonelessChangeDetection, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { By } from '@angular/platform-browser';
import { MatDialog } from '@angular/material/dialog';
import { MatSelect } from '@angular/material/select';
import { ActivatedRoute, convertToParamMap, provideRouter, Router } from '@angular/router';
import { of } from 'rxjs';
import de from '../../../i18n/de.json';
import type { EditSpec } from '../../core/api/edit-spec';
import { LIST } from '../../core/api/stack.fixtures';
import { NO_ELEVATION_PROMPT } from '../../core/auth/auth.interceptor';
import { AuthService } from '../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { EDIT_JOB_POLL_MS } from '../../core/api/container-edit.service';
import { ContainerEdit } from './container-edit';
import { EditAvailability } from './edit-availability';
import { RemoveLauncher, RemoveOutcome } from './remove/remove-launcher';
import type { EditFormContext } from './edit/edit-form';
import { fullSpec, GiB } from './edit/edit-spec.fixtures';

const SECRET = 'inspect-secret';

/** i18n-Text mit {platzhaltern}: robust gegen Textänderungen in de.json. */
const fmt = (key: string, params: Record<string, string>) =>
  Object.entries(params).reduce((text, [k, v]) => text.replaceAll(`{${k}}`, v), (de as Record<string, string>)[key]);

/** Gültiger Spec der Inspektion: fullSpec ohne den nicht erlaubten npipe-Mount, plus geheime Variable. */
function inspectedSpec(): EditSpec {
  const s = fullSpec();
  s.name = 'web';
  s.image = 'nginx:1';
  s.mounts = s.mounts!.filter((m) => m.type !== 'npipe');
  s.env!.push({ name: 'PASSWORD', value: SECRET });
  return s;
}

const NETWORKS_URL = '/api/docker/networks';

/** Antwort von GET /api/docker/networks: proxy (v4+v6), media (nur v6), backup (ohne Subnetz), bridge (nicht wählbar). */
const NETWORKS = () => [
  { id: 'a'.repeat(64), name: 'backup', driver: 'bridge', scope: 'local', internal: false, attachable: false, ipam: [], editable: true, fixedIpPossible: false },
  { id: 'b'.repeat(64), name: 'bridge', driver: 'bridge', scope: 'local', internal: false, attachable: false, ipam: [{ subnet: '172.17.0.0/16', gateway: '172.17.0.1' }], editable: false, fixedIpPossible: false },
  { id: 'c'.repeat(64), name: 'media', driver: 'bridge', scope: 'local', internal: false, attachable: false, ipam: [{ subnet: 'fd00::/64' }], editable: true, fixedIpPossible: true },
  { id: 'd'.repeat(64), name: 'proxy', driver: 'bridge', scope: 'local', internal: false, attachable: false,
    ipam: [{ subnet: '172.20.0.0/16', gateway: '172.20.0.1' }, { subnet: 'fd00:1::/64' }], editable: true, fixedIpPossible: true },
];

const PLAN = () => ({
  confirmName: 'web', confirmNonce: 'test-nonce', expiresAt: new Date(Date.now() + 60_000).toISOString(),
  impact: { downtime: true, willStart: true, anonymousVolumesKept: [], anonymousVolumesDetached: [], namedVolumesCreated: [] },
  changes: [{ path: 'env.PASSWORD', old: SECRET, new: 'new-secret', sensitive: true }],
  warnings: [], calls: [],
});

describe('ContainerEdit', () => {
  const user = signal<string | null>('admin');
  const elevated = signal(true);
  /** Routenparameter `:id`; per Getter, damit `recreate` andere IDs prüfen kann. */
  let routeId = 'short-id';
  let navigate: ReturnType<typeof vi.spyOn>;
  const url = '/api/docker/containers/full-id/edit';
  let fixture: ComponentFixture<ContainerEdit>;
  let http: HttpTestingController;
  let element: HTMLElement;

  function button(label: string): HTMLButtonElement {
    return Array.from(element.querySelectorAll('button')).find((item) => item.textContent.trim() === label)!;
  }

  function byLabel(label: string): HTMLInputElement {
    return element.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`)!;
  }

  function input(field: HTMLInputElement | HTMLTextAreaElement, value: string) {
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

  function jsonSwitch(): HTMLButtonElement {
    return element.querySelector<HTMLButtonElement>('[data-action="json"]')!;
  }

  function jsonArea(): HTMLTextAreaElement {
    return element.querySelector<HTMLTextAreaElement>('textarea#edit-json')!;
  }

  function formContext(): EditFormContext {
    return (fixture.componentInstance as unknown as { editForm: () => EditFormContext }).editForm();
  }

  /** CanDeactivate wie der Router: `canLeave(nextUrl)` der Seite. */
  function leaveGuard(nextUrl = '/containers') {
    return fixture.componentInstance.canLeave(nextUrl);
  }

  function disclosure(): HTMLButtonElement {
    return element.querySelector<HTMLButtonElement>('#es-advanced button[data-action="disclosure"]')!;
  }

  /** „Erweitert“ aufklappen und warten, bis der verzögert geladene Inhalt steht. */
  async function openAdvanced() {
    disclosure().click();
    await waitForAdvanced();
  }

  async function waitForAdvanced() {
    await vi.waitFor(async () => {
      fixture.detectChanges();
      await fixture.whenStable();
      expect(element.querySelector('app-edit-advanced #ef-workingDir')).not.toBeNull();
    });
    fixture.detectChanges();
  }

  function check(input: HTMLInputElement) {
    input.click();
    fixture.detectChanges();
  }

  /**
   * GET /api/docker/networks abwarten (startet, sobald das bearbeitbare Formular steht) und beantworten.
   * Vor `render()`: `whenStable` wartet sonst auf die offene httpResource-Anfrage.
   */
  async function networksRequest(): Promise<TestRequest> {
    return vi.waitFor(() => {
      fixture.detectChanges();
      return http.expectOne(NETWORKS_URL);
    });
  }

  function previewRequest(): TestRequest {
    button(de['edit.preview']).click();
    return http.expectOne({ method: 'POST', url: url + '/preview' });
  }

  function body(req: TestRequest): { spec: EditSpec; revision: string; keepBackup: boolean; waitSeconds: number } {
    return JSON.parse(req.request.body as string);
  }

  beforeEach(async () => {
    user.set('admin');
    elevated.set(true);
    routeId = 'short-id';
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: AuthService, useValue: { user, elevated } },
        { provide: ActivatedRoute, useValue: { snapshot: { get paramMap() { return convertToParamMap({ id: routeId }); } } } },
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
    navigate = vi.spyOn(TestBed.inject(Router), 'navigateByUrl').mockResolvedValue(true);
    fixture = TestBed.createComponent(ContainerEdit);
    http = TestBed.inject(HttpTestingController);
    element = fixture.nativeElement;
    fixture.detectChanges();
    http.expectOne('/api/docker/containers/short-id/edit').flush({
      id: 'full-id', name: 'web', revision: 'rev', editable: true, violations: [], spec: inspectedSpec(),
    });
    (await networksRequest()).flush(NETWORKS());
    await render();
  });

  afterEach(() => {
    vi.useRealTimers();
    fixture.destroy();
    http.verify();
  });

  it.each([
    { project: 'media', href: '/stacks/media?service=app' },
    { project: 'proxy', href: null },
    { project: 'Invalid', href: null },
    { project: 'media', href: null, unavailable: true },
  ])('zeigt den Stack-Editor-Link nur bei bestätigter Zuordnung ($project, $href)', async ({ project, href, unavailable }) => {
    fixture.destroy();
    fixture = TestBed.createComponent(ContainerEdit);
    element = fixture.nativeElement;
    fixture.detectChanges();
    const spec = inspectedSpec();
    spec.labels = { ...spec.labels, 'com.docker.compose.service': 'app' };
    http.expectOne('/api/docker/containers/short-id/edit').flush({
      id: 'full-id', name: 'web', revision: 'rev', editable: false,
      violations: [{ code: 'compose_managed', project }], spec,
    });

    if (project !== 'Invalid') {
      const stacks = await vi.waitFor(() => {
        fixture.detectChanges();
        return http.expectOne('/api/docker/stacks');
      });
      if (unavailable) stacks.flush(null, { status: 503, statusText: 'Unavailable' });
      else stacks.flush(LIST);
    }
    await render();

    const notice = element.querySelector('[data-compose-notice]')!;
    expect(notice).not.toBeNull();
    expect(notice.querySelector('a')?.getAttribute('href') ?? null).toBe(href);
    expect(element.querySelector('#ef-name')).toBeNull();
    expect(element.querySelector('#edit-danger-title')).not.toBeNull();
    http.expectNone('/api/docker/stacks');
  });

  it.each(['applied', 'rolled_back'] as const)('bestätigt den Plan und zeigt %s an', async (outcome) => {
    expect(element.textContent).not.toContain(SECRET);
    input(element.querySelector<HTMLInputElement>('#ef-image')!, 'nginx:2');
    const preview = previewRequest();
    expect(body(preview)).toMatchObject({ spec: { image: 'nginx:2' }, revision: 'rev', keepBackup: false, waitSeconds: 30 });
    preview.flush(PLAN());
    await render();
    expect(element.textContent).not.toContain('new-secret');
    expect(button(de['edit.apply']).disabled).toBe(true);
    input(element.querySelector<HTMLInputElement>('input[data-confirm-name]')!, 'web');
    button(de['edit.apply']).click();
    const apply = http.expectOne({ method: 'POST', url: url + '/apply' });
    expect(apply.request.body).toEqual({ confirmName: 'web', confirmNonce: 'test-nonce' });
    apply.flush({ jobId: 'job' });
    // Bearbeiten: Ausgang immer, auch neben einer Servermeldung.
    await vi.waitFor(() => http.expectOne('/api/docker/edit-jobs/job').flush({ outcome, message: 'Neuer Container ist nicht rechtzeitig bereit.' }));
    await render();
    expect(element.textContent).toContain(de[`edit.${outcome}`]);
    expect(element.textContent).toContain('Neuer Container ist nicht rechtzeitig bereit.');

    user.set('other');
    fixture.detectChanges();
    expect(navigate).toHaveBeenCalledWith('/containers');
    expect(element.textContent).not.toContain('Vorgang job');
  });

  it('Seite: Zurück-Link, Überschrift mit Name, Karte und Aktionsleiste; kein Dialog-Markup', () => {
    expect(element.classList).toContain('edit-page');
    const back = element.querySelector<HTMLAnchorElement>(':scope > .edit-head a.back-link')!;
    expect(back.getAttribute('href')).toBe('/containers');
    expect(back.textContent).toContain(de['edit.page.back']);
    const heading = element.querySelector<HTMLElement>('.edit-head h2#edit-heading')!;
    expect(heading.textContent!.trim()).toBe(fmt('edit.title', { name: 'web' }));
    expect(heading.tabIndex).toBe(-1);
    expect(element.querySelector(':scope > .edit-body')).not.toBeNull();
    expect(element.querySelector(':scope > .edit-actions [data-action="preview"]')).not.toBeNull();
    expect(element.querySelector('mat-dialog-content, mat-dialog-actions, [mat-dialog-title]')).toBeNull();
  });

  it('setzt den Seitentitel mit Containername und stellt ihn beim Verlassen wieder her', () => {
    expect(document.title).toBe(fmt('edit.page.docTitle', { title: fmt('edit.title', { name: 'web' }) }));
    fixture.destroy();
    expect(document.title).not.toContain(fmt('edit.title', { name: 'web' }));
  });

  it('Apple-Stil: Primär gefüllt, Schließen/Zurück mit Kontur, Zurücksetzen und JSON als Text-Button', async () => {
    expect(button(de['edit.preview']).classList).toContain('mat-mdc-unelevated-button');
    expect(button(de['common.cancel']).classList).toContain('mat-mdc-outlined-button');
    expect(jsonSwitch().classList).toContain('mat-mdc-button');
    input(element.querySelector<HTMLInputElement>('#ef-image')!, 'nginx:2');
    const reset = element.querySelector<HTMLButtonElement>('app-edit-basics .reset')!;
    expect(reset.classList).toContain('mat-mdc-button');
    expect(reset.classList).not.toContain('mat-mdc-outlined-button');
    previewRequest().flush(PLAN());
    await render();
    expect(button(de['edit.back']).classList).toContain('mat-mdc-outlined-button');
    expect(button(de['edit.apply']).classList).toContain('mat-mdc-unelevated-button');
  });

  it('Select-Panels aller Abschnitte (auch „Erweitert“) liegen im Overlay mit Klasse edit-select-panel', async () => {
    await openAdvanced();
    const selects = fixture.debugElement.queryAll(By.directive(MatSelect)).map((d) => d.componentInstance as MatSelect);
    expect(selects.length).toBeGreaterThan(1);
    // Je eine Select aus einer Abschnittskomponente, einer Zeilenliste und dem verzögert geladenen „Erweitert“.
    const hosts = fixture.debugElement.queryAll(By.directive(MatSelect)).map((d) => d.nativeElement as HTMLElement);
    expect(hosts.some((h) => h.closest('app-row-list'))).toBe(true);
    expect(hosts.some((h) => h.closest('app-edit-advanced'))).toBe(true);
    for (const select of selects.filter((x) => !x.disabled)) {
      select.open();
      fixture.detectChanges();
      await fixture.whenStable();
      expect(select.panel.nativeElement.closest('.cdk-overlay-pane')!.classList).toContain('edit-select-panel');
      select.close();
      fixture.detectChanges();
    }
  });

  it('JSON-Feld ohne feste Zeilenzahl (Höhe folgt dem Inhalt)', async () => {
    jsonSwitch().click();
    await render();
    expect(jsonArea()).not.toBeNull();
    expect(jsonArea().hasAttribute('rows')).toBe(false);
  });

  it('unverändertes Formular sendet den Spec der Inspektion unverändert', () => {
    expect(element.querySelector('textarea')).toBeNull();
    const preview = previewRequest();
    expect(body(preview).spec).toEqual(inspectedSpec());
    preview.flush(PLAN());
  });

  it('Änderungen an Variable, Port und Mount landen im Body', async () => {
    input(byLabel(`${de['edit.form.env.value.label']} · Variable TZ`), 'UTC');
    input(byLabel(`${de['edit.form.port.hostPort.label']} · Port 8096/tcp`), '18096');

    const edit = element.querySelector<HTMLButtonElement>('button[aria-label="Mount /media bearbeiten"]')!;
    edit.click();
    await render();
    const row = edit.closest('li')!;
    input(row.querySelector<HTMLInputElement>('input[id$="-bindSource"]')!, '/mnt/user/filme');

    const req = previewRequest();
    const spec = body(req).spec;
    expect(spec.env!.find((e) => e.name === 'TZ')!.value).toBe('UTC');
    expect(spec.ports!.find((p) => p.containerPort === 8096)!.hostPort).toBe(18096);
    expect(spec.mounts!.find((m) => m.target === '/media')!.source).toBe('/mnt/user/filme');
    // Nicht dargestellte Felder bleiben unverändert.
    expect(spec.healthcheck).toEqual(inspectedSpec().healthcheck);
    req.flush(PLAN());
  });

  it('neuer Mount unter /home/: „Nur lesen“ standardmäßig an, Nutzerwahl bleibt (Spec §5.2 Regel 9)', async () => {
    button(`+ ${de['edit.form.mounts.add']}`).click();
    await render();
    const row = () => [...element.querySelectorAll('section[aria-labelledby="es-mounts"] li')].at(-1)!;
    const source = () => row().querySelector<HTMLInputElement>('input[id$="-bindSource"]')!;
    const readOnly = () => row().querySelector<HTMLInputElement>('mat-checkbox input[type="checkbox"]')!;
    input(source(), '/home/anna/x');
    await render();
    expect(readOnly().checked).toBe(true);
    input(source(), '/srv/x');
    await render();
    expect(readOnly().checked).toBe(false);
    input(source(), '/home/anna/x');
    await render();
    readOnly().click(); // Nutzer schaltet bewusst ab
    await render();
    input(source(), '/home/anna/y');
    await render();
    expect(readOnly().checked).toBe(false);
    // Bestehender Mount (/media, nur lesen aus der Inspektion) unverändert.
    expect(formContext().model().mounts[0].readOnly).toBe(true);
    expect(formContext().spec().mounts!.at(-1)).toMatchObject({ source: '/home/anna/y', readOnly: false });
  });

  it('neue Zeile über „Variable hinzufügen“ wird gesendet', async () => {
    button(`+ ${de['edit.form.env.add']}`).click();
    await render();
    input(byLabel(`${de['edit.form.env.name.label']} · Variable 5`), 'NEW_VAR');
    input(byLabel(`${de['edit.form.env.value.label']} · Variable NEW_VAR`), 'x');
    const req = previewRequest();
    const spec = body(req).spec;
    expect(spec.env!.at(-1)).toEqual({ name: 'NEW_VAR', value: 'x' });
    req.flush(PLAN());
  });

  it('Client-Fehler blockieren die Vorschau und erscheinen in der Übersicht', async () => {
    const name = element.querySelector<HTMLInputElement>('#ef-name')!;
    input(name, '');
    button(de['edit.preview']).click();
    await render();
    http.expectNone({ method: 'POST', url: url + '/preview' });
    const summary = element.querySelector('.error-summary')!;
    expect(summary.getAttribute('role')).toBe('alert');
    expect(summary.textContent).toContain(de['form.required']);
    expect(name.getAttribute('aria-invalid')).toBe('true');
    expect(element.querySelector('#ef-name-err')!.textContent).toContain(de['form.required']);
    expect(document.activeElement?.id).toBe('edit-summary');

    // Link der Übersicht fokussiert das Feld.
    (summary.querySelector('button') as HTMLButtonElement).click();
    expect(document.activeElement).toBe(name);
  });

  it('Server-Verletzung landet in der richtigen Zeile, nicht zuordenbare nur in der Übersicht', async () => {
    previewRequest().flush(
      { error: 'policy_violation', violations: [{ code: 'invalid_value', path: 'env.TZ' }, { code: 'privileged' }] },
      { status: 422, statusText: 'Unprocessable Entity' },
    );
    await render();
    const tz = byLabel(`${de['edit.form.env.value.label']} · Variable TZ`);
    expect(tz.getAttribute('aria-invalid')).toBe('true');
    const rowErr = element.querySelector(`#${tz.id}-err`)!;
    expect(rowErr.textContent).toContain(de['edit.validation.text.invalid']);
    expect(tz.closest('li')!.classList).toContain('is-error');
    const other = byLabel(`${de['edit.form.env.value.label']} · Variable PASSWORD`);
    expect(other.getAttribute('aria-invalid')).toBe('false');

    const summary = element.querySelector('.error-summary')!;
    expect(summary.textContent).toContain(de['edit.validation.privileged']);
    expect(summary.textContent).toContain(`${de['edit.form.section.env']} · TZ · ${de['edit.validation.text.invalid']}`);
    expect(summary.textContent).not.toContain('privileged ');

    // Ändert man die Zeile, verschwindet der Server-Fehler.
    input(tz, 'Europe/Paris');
    expect(element.querySelector(`#${tz.id}-err`)).toBeNull();
  });

  it('Variablenwert ist maskiert, bis er angezeigt wird (nur Anzeige)', async () => {
    const value = byLabel(`${de['edit.form.env.value.label']} · Variable PASSWORD`);
    expect(value.type).toBe('password');
    expect(value.value).toBe(SECRET);
    expect(value.getAttribute('value')).toBeNull();
    expect(element.innerHTML).not.toContain(SECRET);

    const reveal = element.querySelector<HTMLButtonElement>(`button[aria-label="${de['edit.row.env.show'].replace('{name}', 'PASSWORD')}"]`)!;
    expect(reveal.getAttribute('aria-pressed')).toBe('false');
    reveal.click();
    fixture.detectChanges();
    expect(value.type).toBe('text');
    expect(reveal.getAttribute('aria-pressed')).toBe('true');
    expect(element.innerHTML).not.toContain(SECRET);

    // Vorschau setzt die Anzeige zurück; der Wert geht unverändert an den Server.
    const preview = previewRequest();
    expect(body(preview).spec.env!.find((e) => e.name === 'PASSWORD')!.value).toBe(SECRET);
    preview.flush(PLAN());
    await render();
    expect(value.type).toBe('password');
  });

  it('Vorschau maskiert Anpassungen nur über das Server-Feld sensitive (keine Pfad-Regex)', async () => {
    const preview = previewRequest();
    preview.flush({
      ...PLAN(),
      changes: [],
      adjustments: [
        { path: 'env.PLAIN', old: 'adj-env-old', new: 'adj-env-new', sensitive: false },
        { path: 'labels.x', old: 'adj-label-old', new: 'adj-label-new', sensitive: false },
        { path: 'hostname', old: 'adj-secret-old', new: 'adj-secret-new', sensitive: true },
      ],
    });
    await render();
    // sensitive:false an env./labels.-Pfaden: offen sichtbar.
    expect(element.textContent).toContain('env.PLAIN · adj-env-old → adj-env-new');
    expect(element.textContent).toContain('labels.x · adj-label-old → adj-label-new');
    // sensitive:true an einem harmlosen Pfad: maskiert, bis aufgeklappt.
    expect(element.innerHTML).not.toContain('adj-secret-old');
    expect(element.innerHTML).not.toContain('adj-secret-new');
    const details = Array.from(element.querySelectorAll('details'))
      .find((d) => d.querySelector('summary')!.textContent!.includes('hostname'))!;
    expect(details.querySelector('summary')!.textContent).toContain(de['edit.reveal']);
    details.open = true;
    details.dispatchEvent(new Event('toggle'));
    fixture.detectChanges();
    expect(details.textContent).toContain('adj-secret-old → adj-secret-new');
  });

  it('Vorschau maskiert Anpassungen ohne Feld sensitive (fail-closed, Elena S-1)', async () => {
    const preview = previewRequest();
    preview.flush({
      ...PLAN(),
      changes: [],
      adjustments: [{ path: 'hostname', old: 'adj-missing-old', new: 'adj-missing-new' }],
    });
    await render();
    expect(element.innerHTML).not.toContain('adj-missing-old');
    expect(element.innerHTML).not.toContain('adj-missing-new');
    const details = Array.from(element.querySelectorAll('details'))
      .find((d) => d.querySelector('summary')!.textContent!.includes('hostname'));
    expect(details).toBeTruthy();
  });

  it('Variablenwerte: Browser und Passwortmanager speichern und füllen nichts (Elena M-1)', () => {
    const values = Array.from(element.querySelectorAll<HTMLInputElement>('input.env-value'));
    expect(values.length).toBeGreaterThan(0);
    for (const v of values) {
      expect(v.autocomplete).toBe('new-password');
      expect(v.getAttribute('autocomplete')).toBe('new-password');
      expect(v.getAttribute('data-lpignore')).toBe('true');
      expect(v.hasAttribute('data-1p-ignore')).toBe(true);
      expect(v.getAttribute('data-bwignore')).toBe('true');
      expect(v.getAttribute('data-form-type')).toBe('other');
    }
  });

  it('Umbenennen ändert den Spec, bestätigt wird mit dem bisherigen Namen', async () => {
    input(element.querySelector<HTMLInputElement>('#ef-name')!, 'web2');
    expect(element.textContent).toContain(de['edit.form.name.renamed']);
    const preview = previewRequest();
    expect(body(preview).spec.name).toBe('web2');
    preview.flush(PLAN());
    await render();
    expect(element.textContent).toContain(de['confirm.typeName'].replace('{name}', 'web'));
    const confirm = element.querySelector<HTMLInputElement>('input[data-confirm-name]')!;
    input(confirm, 'web2');
    expect(button(de['edit.apply']).disabled).toBe(true);
    input(confirm, 'web');
    expect(button(de['edit.apply']).disabled).toBe(false);
  });

  it('Neustart: Wiederholungen nur bei „Bei Fehler“, Wechsel setzt sie auf 0', async () => {
    expect(element.querySelector('#ef-restartPolicy-maximumRetryCount')).not.toBeNull();
    const select = element.querySelector<HTMLElement>('#ef-restartPolicy-name')!;
    select.click();
    fixture.detectChanges();
    await render();
    const option = Array.from(document.querySelectorAll<HTMLElement>('mat-option'))
      .find((o) => o.textContent!.trim() === de['edit.form.restart.always'])!;
    option.click();
    await render();
    expect(element.querySelector('#ef-restartPolicy-maximumRetryCount')).toBeNull();
    const req = previewRequest();
    const spec = body(req).spec;
    expect(spec.restartPolicy).toEqual({ name: 'always', maximumRetryCount: 0 });
    req.flush(PLAN());
  });

  it('reservierte Labels sind gesperrt und nicht entfernbar', () => {
    const key = byLabel(`${de['edit.form.label.key.label']} · Label com.docker.compose.x`);
    expect(key.readOnly).toBe(true);
    const row = key.closest('li')!;
    expect(row.querySelector('[data-action="remove"]')).toBeNull();
    expect(row.textContent).toContain(de['edit.help.label.reserved']);
  });

  it('reservierte Bestandslabels bleiben gesperrt, auch nach einer Server-Antwort; Hinweis „privilegiert“ fehlt ohne solches Label', async () => {
    expect(element.textContent).not.toContain(de['edit.help.label.privileged']);
    previewRequest().flush(
      { error: 'policy_violation', violations: [{ code: 'privileged' }] },
      { status: 422, statusText: 'Unprocessable Entity' },
    );
    await render();
    const key = byLabel(`${de['edit.form.label.key.label']} · ${fmt('edit.form.item.label', { key: 'com.docker.compose.x' })}`);
    expect(key.readOnly).toBe(true);
    expect(byLabel(`${de['edit.form.label.value.label']} · ${fmt('edit.form.item.label', { key: 'com.docker.compose.x' })}`).readOnly).toBe(true);
    expect(key.closest('li')!.querySelector('[data-action="remove"]')).toBeNull();
  });

  it('entferntes Label + Server-Befund: Abschnittsfehler mit Schlüssel, Übersicht springt zu el-labels, Zurücksetzen räumt auf', async () => {
    const itemLabel = fmt('edit.form.item.label', { key: 'app.name' });
    const removed = fmt('edit.validation.label.privilegedRemoved', { key: 'app.name' });
    byLabel(`${de['edit.form.label.key.label']} · ${itemLabel}`).closest('li')!
      .querySelector<HTMLButtonElement>('[data-action="remove"]')!.click();
    await render();
    const req = previewRequest();
    expect(body(req).spec.labels).not.toHaveProperty('app.name');
    // Server-Antwort gemockt: der Befund betrifft das entfernte Bestandslabel.
    req.flush(
      { error: 'policy_violation', violations: [{ code: 'label_privileged', path: 'labels.app.name' }] },
      { status: 422, statusText: 'Unprocessable Entity' },
    );
    await render();

    expect(element.querySelector('#el-labels-err')!.textContent).toContain(removed);
    const link = Array.from(element.querySelectorAll<HTMLButtonElement>('.error-summary button'))
      .find((b) => b.textContent!.includes(removed))!;
    expect(link).toBeDefined();
    expect(link.textContent).toContain(de['edit.form.section.labels']);
    // Erst landet der Fokus auf der Übersicht (afterNextRender), dann folgt der Klick auf den Link.
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(document.activeElement?.id).toBe('edit-summary');
    });
    link.click();
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(document.activeElement?.id).toBe('el-labels');
    });

    const reset = element.querySelector<HTMLButtonElement>(
      `button.reset[aria-label="${fmt('edit.form.section.resetAria', { section: de['edit.form.section.labels'] })}"]`,
    )!;
    reset.click();
    await render();
    expect(element.querySelector('#el-labels-err')).toBeNull();
    expect(element.querySelector('.error-summary')?.textContent ?? '').not.toContain(removed);
  });

  it('JSON → Formular: reserviertes Label bleibt gesperrt, mehrzeilige Variable nur lesend (Elena L-1)', async () => {
    jsonSwitch().click();
    await render();
    input(jsonArea(), JSON.stringify({ ...inspectedSpec(), image: 'nginx:3' }));
    jsonSwitch().click();
    await render();
    expect(element.querySelector<HTMLInputElement>('#ef-image')!.value).toBe('nginx:3');

    const key = byLabel(`${de['edit.form.label.key.label']} · Label com.docker.compose.x`);
    expect(key.readOnly).toBe(true);
    const row = key.closest('li')!;
    expect(row.classList).toContain('is-locked');
    expect(row.querySelector('[data-action="remove"]')).toBeNull();

    const multi = byLabel(`${de['edit.form.env.value.label']} · Variable MULTI`);
    expect(multi.readOnly).toBe(true);
    expect(multi.closest('li')!.querySelector('[data-action="reveal"]')).toBeNull();
  });

  it('Host-Netzwerk mit Hostname ist ein Fehler, Ports nur ein Hinweis', async () => {
    const host = Array.from(element.querySelectorAll<HTMLButtonElement>('#ef-network-mode button'))
      .find((b) => b.textContent!.trim() === de['edit.form.network.mode.host'])!;
    host.click();
    await render();
    expect(element.textContent).toContain(de['edit.validation.port.hostNetwork']);
    button(de['edit.preview']).click();
    await render();
    http.expectNone({ method: 'POST', url: url + '/preview' });
    expect(element.querySelector('#ef-network-mode-err')!.textContent).toContain(de['edit.validation.hostname.hostNetwork']);
    // Der Hinweis zu Ports zählt nicht als Fehler.
    expect(element.querySelector('.error-summary')!.textContent).not.toContain(de['edit.validation.port.hostNetwork']);
  });

  it('JSON: Formular → JSON → Formular übernimmt Änderungen; ungültiges JSON bleibt', async () => {
    element.querySelector<HTMLButtonElement>('[data-action="json"]')!.click();
    await render();
    const area = element.querySelector<HTMLTextAreaElement>('textarea#edit-json')!;
    expect(JSON.parse(area.value)).toEqual(inspectedSpec());

    input(area, '{ kaputt');
    element.querySelector<HTMLButtonElement>('[data-action="json"]')!.click();
    await render();
    expect(element.querySelector('textarea#edit-json')).not.toBeNull();
    expect(element.textContent).toContain(de['edit.validation.json.invalid']);

    const changed = { ...inspectedSpec(), image: 'nginx:3', stopSignal: 'SIGINT' };
    input(element.querySelector<HTMLTextAreaElement>('textarea#edit-json')!, JSON.stringify(changed));
    element.querySelector<HTMLButtonElement>('[data-action="json"]')!.click();
    await render();
    expect(element.querySelector<HTMLInputElement>('#ef-image')!.value).toBe('nginx:3');
    const req = previewRequest();
    const spec = body(req).spec;
    expect(spec).toEqual(changed);
    req.flush(PLAN());
  });

  it('fokussiert beim Seitenaufruf die Überschrift', async () => {
    await render();
    expect(document.activeElement?.id).toBe('edit-heading');
  });

  it('„Erweitert“ ist zugeklappt und lädt erst beim Aufklappen', async () => {
    expect(disclosure().getAttribute('aria-expanded')).toBe('false');
    expect(element.querySelector('app-edit-advanced')).toBeNull();
    await openAdvanced();
    expect(disclosure().getAttribute('aria-expanded')).toBe('true');
    disclosure().click();
    fixture.detectChanges();
    expect(element.querySelector('app-edit-advanced')).toBeNull();
  });

  it('Round-trip mit geöffnetem „Erweitert“: Body gleicht dem Original', async () => {
    await openAdvanced();
    const req = previewRequest();
    expect(body(req).spec).toEqual(inspectedSpec());
    req.flush(PLAN());
  });

  it('Änderungen in jeder Untergruppe von „Erweitert“ landen im Body', async () => {
    await openAdvanced();
    const q = <T extends HTMLElement = HTMLInputElement>(sel: string) => element.querySelector<T>(sel)!;
    input(q('#ef-workingDir'), '/srv');                                  // Start
    input(q('#ef-resources-memory'), '4');                               // Ressourcen (GiB)
    input(q('#ef-logging-maxSize'), '20m');                              // Protokolle
    input(q('#ef-healthcheck-retries'), '5');                            // Healthcheck
    input(q('#ef-stopSignal'), 'SIGINT');                                // Stoppen
    check(q('#ef-init input'));                                          // Laufzeit
    check(q('#ef-noNewPrivileges input'));                               // Sicherheit
    input(byLabel(`${de['edit.form.dns.ip.label']} · Host-Eintrag nas.local`), '192.168.1.2'); // Hosts und DNS
    input(byLabel(`${de['edit.form.security.groupAdd.label']} 1`), 'render'); // Sicherheit
    expect(element.querySelector('#es-advanced')!.parentElement!.textContent).toContain('9 Änderungen');

    const req = previewRequest();
    const spec = body(req).spec;
    const orig = inspectedSpec();
    expect(spec).toEqual({
      ...orig,
      workingDir: '/srv',
      resources: { ...orig.resources, memoryBytes: 4 * GiB },
      logging: { ...orig.logging, maxSize: '20m' },
      healthcheck: { ...orig.healthcheck!, retries: 5 },
      stopSignal: 'SIGINT',
      init: false,
      securityOpt: [],
      extraHosts: [{ host: 'nas.local', ip: '192.168.1.2' }],
      groupAdd: ['render', '44'],
    });
    req.flush(PLAN());
  });

  it('„Wert aus dem Image“ setzt nullable Felder auf null und gibt sie wieder frei', async () => {
    await openAdvanced();
    const inherit = (labelKey: string) =>
      byLabel(`${de[labelKey as keyof typeof de]}: ${de['edit.form.inherit']}`);
    check(inherit('edit.form.advanced.workingDir.label'));
    check(inherit('edit.form.advanced.command.label'));
    expect(element.querySelector('#ef-workingDir')).toBeNull();
    let req = previewRequest();
    expect(body(req).spec).toMatchObject({ workingDir: null, command: null });
    req.flush(PLAN());
    await render();
    button(de['edit.back']).click();
    await render();

    // Haken entfernen: zuletzt getippter Wert kommt zurück und bekommt den Fokus.
    check(inherit('edit.form.advanced.workingDir.label'));
    await render();
    const field = element.querySelector<HTMLInputElement>('#ef-workingDir')!;
    expect(field.value).toBe('/app');
    expect(document.activeElement).toBe(field);
    req = previewRequest();
    expect(body(req).spec.workingDir).toBe('/app');
    req.flush(PLAN());
  });

  it('Fehlerübersicht: Link zu einem Feld in „Erweitert“ klappt auf und fokussiert', async () => {
    await openAdvanced();
    input(element.querySelector<HTMLInputElement>('#ef-stopSignal')!, 'TERM');
    disclosure().click();
    fixture.detectChanges();
    expect(element.querySelector('#ef-stopSignal')).toBeNull();

    button(de['edit.preview']).click();
    await render();
    http.expectNone({ method: 'POST', url: url + '/preview' });
    // Fehler in „Erweitert“ klappen den Abschnitt auf; der Kopf nennt die Anzahl.
    await waitForAdvanced();
    expect(disclosure().getAttribute('aria-expanded')).toBe('true');
    expect(element.querySelector('#es-advanced')!.parentElement!.textContent).toContain('1 Fehler');

    disclosure().click();
    fixture.detectChanges();
    expect(element.querySelector('#ef-stopSignal')).toBeNull();
    const link = Array.from(element.querySelectorAll<HTMLButtonElement>('.error-summary button'))
      .find((b) => b.textContent!.includes(de['edit.validation.stop.signal']))!;
    expect(link.textContent).toContain(de['edit.form.section.advanced']);
    link.click();
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(document.activeElement?.id).toBe('ef-stopSignal');
    });
    expect(disclosure().getAttribute('aria-expanded')).toBe('true');
  });

  it('JSON-Schalter: Zustand sichtbar über Glyphe und aria-pressed, Label bleibt fest', async () => {
    const glyph = () => jsonSwitch().querySelector('[aria-hidden="true"]')!.textContent!.trim();
    expect(jsonSwitch().getAttribute('aria-pressed')).toBe('false');
    expect(glyph()).toBe('○');
    jsonSwitch().click();
    await render();
    expect(jsonSwitch().getAttribute('aria-pressed')).toBe('true');
    expect(glyph()).toBe('●');
    expect(jsonSwitch().textContent).toContain(de['edit.json.enable']);
  });

  it('Zusatzgruppen stehen in der Gruppe „Sicherheit“', async () => {
    await openAdvanced();
    const group = element.querySelector('#el-groupAdd')!.closest('[role="group"]')!;
    expect(group.getAttribute('aria-labelledby')).toBe('eg-security');
  });

  it('Protokoll-Select hat einen zugänglichen Namen und Fehlerbezug', () => {
    const port = formContext().model().ports[0];
    const select = element.querySelector<HTMLElement>(`[id="${port.rowId}-protocol"]`)!;
    expect(select.getAttribute('aria-label')).toContain(de['edit.form.port.protocol.label']);
    expect(select.getAttribute('aria-describedby')).toContain(`${port.rowId}-protocol-err`);
  });

  it('sr-Text „geändert“ an Neustart, Wiederholungen und „Alle Ports veröffentlichen“', async () => {
    const changed = (key: string) => de['edit.form.changed.aria'].replace('{field}', de[key as keyof typeof de]);
    const hidden = () => Array.from(element.querySelectorAll('.visually-hidden')).map((e) => e.textContent!.trim());
    expect(hidden()).not.toContain(changed('edit.form.port.publishAll.group'));
    expect(hidden()).not.toContain(changed('edit.form.restart.label'));
    formContext().model.update((m) => ({ ...m, restartPolicy: { name: 'always', maximumRetryCount: null } }));
    await render();
    expect(hidden()).toContain(changed('edit.form.restart.label'));
    formContext().reset('basics');
    formContext().model.update((m) => ({
      ...m,
      restartPolicy: { name: 'on-failure', maximumRetryCount: (m.restartPolicy.maximumRetryCount ?? 0) + 1 },
      publishAllPorts: !m.publishAllPorts,
    }));
    await render();
    expect(hidden()).not.toContain(changed('edit.form.restart.label'));
    expect(hidden()).toContain(changed('edit.form.restart.retries.label'));
    expect(hidden()).toContain(changed('edit.form.port.publishAll.group'));
  });

  it('Ports: Listenhinweis nur bei Zeilen, per aria-describedby an Host-IP und Host-Port', async () => {
    const port = formContext().model().ports[0];
    const help = element.querySelector('#el-ports-help')!;
    expect(help.textContent!.trim()).toBe(de['edit.help.ports.list']);
    for (const field of ['hostIp', 'hostPort']) {
      expect(element.querySelector(`[id="${port.rowId}-${field}"]`)!.getAttribute('aria-describedby')).toContain('el-ports-help');
    }
    expect(element.querySelector('app-edit-ports ul')!.getAttribute('aria-labelledby')).toBe('el-ports-label');
    expect(element.querySelector('#el-ports-label')!.textContent!.trim()).toBe(de['edit.form.ports.list.label']);

    formContext().model.update((m) => ({ ...m, ports: [] }));
    await render();
    expect(element.querySelector('#el-ports-help')).toBeNull();
    const ports = element.querySelector('app-edit-ports')!;
    expect(ports.textContent).toContain(de['edit.form.ports.empty']);
    expect(ports.textContent).not.toContain(de['edit.help.ports.list']);
  });

  it('Schalter „Image-Ports“ steht mit Label in der Label-Spalte', () => {
    const toggle = element.querySelector<HTMLButtonElement>('#ef-publishAllPorts button[role="switch"]')!;
    expect(toggle.getAttribute('aria-labelledby')).toBe('ef-publishAllPorts-label ef-publishAllPorts-text');
    expect(toggle.getAttribute('aria-describedby')).toContain('ef-publishAllPorts-help');
    const row = toggle.closest('.field-row')!;
    expect(row.querySelector(':scope > .label')!.textContent!.trim()).toBe(de['edit.form.port.publishAll.group']);
    expect(element.querySelector('#ef-publishAllPorts-text')!.textContent!.trim()).toBe(de['edit.form.port.publishAll.label']);
    // Erst die Einstellung für den Abschnitt, dann die Liste.
    const list = element.querySelector('#el-ports')!;
    expect(row.compareDocumentPosition(list) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  describe('Netzwerk (Spec §13.4)', () => {
    const net = () => element.querySelector('app-edit-network')!;
    const modeButton = (mode: string) => Array.from(net().querySelectorAll<HTMLButtonElement>('#ef-network-mode button'))
      .find((b) => b.textContent!.trim() === de[`edit.form.network.mode.${mode}` as keyof typeof de])!;
    async function setMode(mode: string, networks: [] | null = null) {
      formContext().model.update((m) => ({ ...m, network: { mode, networks: networks ?? m.network.networks } }));
      await render();
    }

    it('eigene Netzwerke: Name, IPv4, IPv6, MAC und Aliase ohne Klick sichtbar', () => {
      const rows = formContext().model().network.networks;
      expect(rows.map((r) => r.name)).toEqual(['proxy', 'media', 'backup']);
      for (const row of rows) {
        for (const key of ['name', 'ipv4Address', 'ipv6Address', 'macAddress']) {
          expect(element.querySelector(`[id="${row.rowId}-${key}"]`), `${row.name} ${key}`).not.toBeNull();
        }
        expect(element.querySelector(`[id="${row.rowId}-aliases"]`)).not.toBeNull();
      }
      expect(element.querySelector<HTMLInputElement>(`[id="${rows[0].rowId}-ipv4Address"]`)!.value).toBe('172.20.0.10');
      expect(element.querySelector(`label[for="${rows[0].rowId}-ipv4Address"]`)!.textContent!.trim()).toBe(de['edit.form.network.ipv4.label']);
      expect(net().querySelector('[data-action="edit"]')).toBeNull();
      const group = net().querySelector('li.row .body')!;
      expect(group.getAttribute('role')).toBe('group');
      expect(group.getAttribute('aria-label')).toBe(fmt('edit.form.item.network', { name: 'proxy' }));
      const detach = net().querySelector('li.row')!.querySelector<HTMLButtonElement>(':scope > .main > .actions [data-action="remove"]')!;
      expect(detach.textContent!.trim()).toBe(de['edit.form.network.detach']);
      expect(detach.getAttribute('aria-label')).toBe(fmt('edit.row.network.remove', { name: 'proxy' }));
      expect(net().querySelector('#el-network-networks > app-row-list > .rl > .foot [data-action="add"]')!.textContent)
        .toContain(de['edit.form.network.addMore']);
      expect(net().querySelector('#ef-network-ip-label')).toBeNull();
    });

    it('Wechsel auf „Eigene Netzwerke“ ohne gemerkte Netzwerke legt einen leeren Block an und fokussiert ihn', async () => {
      await setMode('bridge', []);
      modeButton('custom').click();
      await render();
      const rows = formContext().model().network.networks;
      expect(formContext().model().network.mode).toBe('custom');
      expect(rows.length).toBe(1);
      expect(rows[0].name).toBe('');
      const name = element.querySelector<HTMLInputElement>(`[id="${rows[0].rowId}-name"]`)!;
      expect(document.activeElement).toBe(name);
      expect(element.querySelector(`[id="${rows[0].rowId}-ipv4Address"]`)).not.toBeNull();
      expect(element.querySelector('[data-live]')!.textContent).toContain(fmt('edit.form.status.added', { item: fmt('edit.form.item.network', { name: '1' }) }));
    });

    it('Wechsel weg und zurück stellt die gemerkten Netzwerke wieder her', async () => {
      modeButton('bridge').click();
      await render();
      expect(formContext().model().network.networks).toEqual([]);
      modeButton('custom').click();
      await render();
      expect(formContext().model().network.networks.map((r) => r.name)).toEqual(['proxy', 'media', 'backup']);
    });

    it('Bridge, Host, Kein Netzwerk: Zeile „IP-Adresse“ mit Wert und Begründung', async () => {
      for (const mode of ['bridge', 'host', 'none'] as const) {
        await setMode(mode, []);
        expect(net().querySelector('#ef-network-ip-label')!.textContent!.trim()).toBe(de['edit.form.network.fixedIp.label']);
        expect(net().querySelector('.value')!.textContent!.trim()).toBe(de[`edit.form.network.fixedIp.value.${mode}`]);
        expect(net().querySelector('#ef-network-ip-help')!.textContent!.trim()).toBe(de[`edit.help.network.fixedIp.${mode}`]);
        expect(!!net().querySelector('[data-action="use-custom"]'), mode).toBe(mode === 'bridge');
        expect(net().querySelector('app-row-list')).toBeNull();
      }
    });

    it('„Eigenes Netzwerk verwenden“ schaltet auf „Eigene Netzwerke“ mit offenem Block', async () => {
      await setMode('bridge', []);
      const useCustom = net().querySelector<HTMLButtonElement>('[data-action="use-custom"]')!;
      expect(useCustom.textContent!.trim()).toBe(de['edit.form.network.fixedIp.useCustom']);
      useCustom.click();
      await render();
      const rows = formContext().model().network.networks;
      expect(formContext().model().network.mode).toBe('custom');
      expect(rows.length).toBe(1);
      expect(document.activeElement).toBe(element.querySelector(`[id="${rows[0].rowId}-name"]`));
      expect(net().querySelector('[data-action="use-custom"]')).toBeNull();
    });

    /** Seite neu öffnen und GET /api/docker/networks selbst beantworten. */
    async function reopen(respond: (req: TestRequest) => void, spec = inspectedSpec()) {
      fixture.destroy();
      fixture = TestBed.createComponent(ContainerEdit);
      element = fixture.nativeElement;
      fixture.detectChanges();
      http.expectOne('/api/docker/containers/short-id/edit').flush({ id: 'full-id', name: 'web', revision: 'rev', editable: true, violations: [], spec });
      respond(await networksRequest());
      await render();
    }
    const nameEl = (i = 0) => element.querySelector<HTMLElement>(`[id="${formContext().model().network.networks[i].rowId}-name"]`)!;
    const help = (i: number, key: string) =>
      element.querySelector(`[id="${formContext().model().network.networks[i].rowId}-${key}-help"]`)?.textContent?.trim();

    it('Netzwerk als Auswahl: nur wählbare Netzwerke, Label und Fehlerbezug', async () => {
      const select = nameEl(0);
      expect(select.tagName).toBe('MAT-SELECT');
      expect(select.getAttribute('aria-labelledby')!.trim()).toBe(`${formContext().model().network.networks[0].rowId}-name-label`);
      expect(select.getAttribute('aria-describedby')).toContain(`${formContext().model().network.networks[0].rowId}-name-err`);
      expect(select.textContent).toContain('proxy');
      select.click();
      fixture.detectChanges();
      await fixture.whenStable();
      const options = Array.from(document.querySelectorAll('.edit-select-panel mat-option')).map((o) => o.textContent!.trim());
      expect(options).toEqual(['backup', 'media', 'proxy']);
      expect(help(0, 'name')).toBeUndefined();
    });

    it('Subnetz-Hinweis aus IPAM: IPv4 und IPv6; ohne Subnetz der Familie Vorwarnung', () => {
      expect(help(0, 'ipv4Address')).toBe(fmt('edit.help.network.ipv4.subnet', { subnet: '172.20.0.0/16' }));
      expect(help(0, 'ipv6Address')).toBe(fmt('edit.help.network.ipv6.subnet', { subnet: 'fd00:1::/64' }));
      expect(help(1, 'ipv4Address')).toBe(de['edit.validation.network.noSubnet']);
      expect(help(1, 'ipv6Address')).toBe(fmt('edit.help.network.ipv6.subnet', { subnet: 'fd00::/64' }));
      expect(help(2, 'ipv4Address')).toBe(de['edit.validation.network.noSubnet']);
      expect(help(2, 'ipv6Address')).toBe(de['edit.validation.network.noSubnet']);
    });

    it('unbekannter Name bleibt als Option mit Hinweis', async () => {
      const spec = inspectedSpec();
      spec.network!.networks![2].name = 'gone';
      await reopen((req) => req.flush(NETWORKS()), spec);
      expect(nameEl(2).textContent).toContain('gone');
      expect(help(2, 'name')).toBe(de['edit.help.network.unknown']);
      expect(nameEl(2).getAttribute('aria-describedby')).toContain(`${formContext().model().network.networks[2].rowId}-name-help`);
      expect(help(2, 'ipv4Address')).toBe(de['edit.help.network.ipv4']);
    });

    it('Endpunkt fällt aus: Freitext wie bisher mit dezentem Hinweis, kein Fehlerzustand', async () => {
      await reopen((req) => req.flush({ error: 'docker_unavailable' }, { status: 503, statusText: 'Service Unavailable' }));
      const name = nameEl(0) as HTMLInputElement;
      expect(name.tagName).toBe('INPUT');
      expect(name.value).toBe('proxy');
      expect(help(0, 'name')).toBe(de['edit.help.network.listUnavailable']);
      expect(name.getAttribute('aria-describedby')).toContain(`${formContext().model().network.networks[0].rowId}-name-help`);
      expect(help(0, 'ipv4Address')).toBe(de['edit.help.network.ipv4']);
      expect(element.querySelector('.edit-body > [role="alert"]')).toBeNull();
      expect(element.querySelector('.error-summary')).toBeNull();
    });

    it('keine wählbaren Netzwerke: Hinweis, zuerst ein Docker-Netzwerk anzulegen', async () => {
      await reopen((req) => req.flush(NETWORKS().filter((n) => !n.editable)));
      expect(nameEl(0).tagName).toBe('INPUT');
      expect(help(0, 'name')).toBe(de['edit.form.network.noneAvailable']);
    });

    it('Fehlerübersicht: ip_requires_subnet (Pfad mit Namen) landet am IPv4-Feld der Zeile', async () => {
      const backup = formContext().model().network.networks[2];
      previewRequest().flush(
        { error: 'policy_violation', violations: [{ code: 'ip_requires_subnet', path: 'network.networks[backup].ipv4Address' }] },
        { status: 422, statusText: 'Unprocessable Entity' },
      );
      await render();
      const field = element.querySelector<HTMLInputElement>(`[id="${backup.rowId}-ipv4Address"]`)!;
      expect(element.querySelector(`[id="${backup.rowId}-ipv4Address-err"]`)!.textContent).toContain(de['edit.validation.network.noSubnet']);
      const link = Array.from(element.querySelectorAll<HTMLButtonElement>('.error-summary button'))
        .find((b) => b.textContent!.includes(de['edit.validation.network.noSubnet']))!;
      link.click();
      await vi.waitFor(() => expect(document.activeElement).toBe(field));
    });

    it('Fehlerübersicht: Server-Fehler an IPv4 fokussiert das sichtbare Feld', async () => {
      const proxy = formContext().model().network.networks[0];
      previewRequest().flush(
        { error: 'policy_violation', violations: [{ code: 'invalid_value', path: 'network.networks[proxy].ipv4Address' }] },
        { status: 422, statusText: 'Unprocessable Entity' },
      );
      await render();
      const field = element.querySelector<HTMLInputElement>(`[id="${proxy.rowId}-ipv4Address"]`)!;
      expect(field.getAttribute('aria-describedby')).toContain(`${proxy.rowId}-ipv4Address-err`);
      const link = Array.from(element.querySelectorAll<HTMLButtonElement>('.error-summary button'))
        .find((b) => b.textContent!.includes(de['edit.validation.ipv4']))!;
      link.click();
      await vi.waitFor(() => expect(document.activeElement).toBe(field));
    });

    it('Client-Fehler an IPv4: aria-invalid am Feld, Link fokussiert es', async () => {
      const proxy = formContext().model().network.networks[0];
      const field = element.querySelector<HTMLInputElement>(`[id="${proxy.rowId}-ipv4Address"]`)!;
      input(field, '172.20.0.300');
      button(de['edit.preview']).click();
      await render();
      http.expectNone({ method: 'POST', url: url + '/preview' });
      expect(field.getAttribute('aria-invalid')).toBe('true');
      const link = Array.from(element.querySelectorAll<HTMLButtonElement>('.error-summary button'))
        .find((b) => b.textContent!.includes(de['edit.validation.ipv4']))!;
      link.click();
      await vi.waitFor(() => expect(document.activeElement).toBe(field));
    });
  });

  it('Healthcheck-Argument mit ungültigem Text: aria-invalid und Fehler an der Zeile', async () => {
    await openAdvanced();
    const row = element.querySelector('#ef-healthcheck-args')!.closest('.field-row')!;
    const arg = row.querySelectorAll<HTMLInputElement>('input')[1];
    input(arg, 'bad\u0001');
    button(de['edit.preview']).click();
    await render();
    http.expectNone({ method: 'POST', url: url + '/preview' });
    expect(arg.getAttribute('aria-invalid')).toBe('true');
    const errId = `${arg.id}-err`;
    expect(arg.getAttribute('aria-describedby')).toContain(errId);
    expect(element.querySelector(`[id="${errId}"]`)!.textContent).toContain(de['edit.validation.text.invalid']);
  });

  it('eine Live-Region je Seite: nach dem Laden der Name, Zeilenlisten melden dorthin', async () => {
    expect(element.querySelector('[data-live]')!.textContent).toContain(fmt('edit.title', { name: 'web' }));
    button(`+ ${de['edit.form.env.add']}`).click();
    await render();
    // Keine eigene Region in den Zeilenlisten; Ansage in der Region der Seite.
    expect(element.querySelectorAll('app-row-list p[role="status"]').length).toBe(0);
    const region = element.querySelector('[data-live]')!;
    expect(region.getAttribute('aria-live')).toBe('polite');
    expect(region.textContent).toContain(de['edit.form.status.added'].replace('{item}', 'Variable 5'));
  });

  it('JSON: Formular → JSON → Formular ohne Änderung behält das Modell', async () => {
    const before = formContext().model();
    jsonSwitch().click();
    await render();
    expect(jsonSwitch().getAttribute('aria-pressed')).toBe('true');
    expect(JSON.parse(jsonArea().value)).toEqual(inspectedSpec());
    jsonSwitch().click();
    await render();
    expect(jsonArea()).toBeNull();
    expect(formContext().model()).toBe(before);
  });

  it('JSON: unbekannter Schlüssel blockiert den Wechsel und wird genannt; Fokus bleibt am Schalter', async () => {
    jsonSwitch().click();
    await render();
    input(jsonArea(), JSON.stringify({ ...inspectedSpec(), imag: 'x', resources: { ...inspectedSpec().resources, foo: 1 } }));
    jsonSwitch().focus();
    jsonSwitch().click();
    await render();
    expect(jsonArea()).not.toBeNull();
    const alert = element.querySelector('#edit-json-err')!;
    expect(alert.getAttribute('role')).toBe('alert');
    expect(alert.textContent).toContain(de['edit.validation.json.unknownKeys'].replace('{keys}', 'imag, resources.foo'));
    expect(jsonArea().getAttribute('aria-invalid')).toBe('true');
    expect(jsonArea().getAttribute('aria-describedby')).toContain('edit-json-err');
    expect(document.activeElement).toBe(jsonSwitch());
  });

  it('JSON: Typfehler und Parse-Fehler blockieren den Wechsel', async () => {
    jsonSwitch().click();
    await render();
    input(jsonArea(), JSON.stringify({ ...inspectedSpec(), tty: 'ja' }));
    jsonSwitch().click();
    await render();
    expect(element.querySelector('#edit-json-err')!.textContent).toContain('tty');
    input(jsonArea(), '{ "name": ');
    jsonSwitch().click();
    await render();
    expect(jsonArea()).not.toBeNull();
    expect(element.querySelector('#edit-json-err')!.textContent).toContain(de['edit.validation.json.invalid']);
  });

  it('JSON: Vorschau sendet den Rohtext unverändert, auch mit doppelten Schlüsseln', async () => {
    jsonSwitch().click();
    await render();
    const raw = JSON.stringify(inspectedSpec(), null, 1).replace('"image": "nginx:1"', '"image": "nginx:0", "image": "nginx:1"');
    expect(raw).toContain('"image": "nginx:0", "image": "nginx:1"');
    input(jsonArea(), raw);
    const req = previewRequest();
    expect(req.request.body as string).toContain(`"spec":${raw}}`);
    req.flush(PLAN());
  });

  it('JSON: Client-Prüfung blockiert die Vorschau und zeigt die Übersicht ohne Sprünge', async () => {
    jsonSwitch().click();
    await render();
    input(jsonArea(), JSON.stringify({ ...inspectedSpec(), name: '' }));
    button(de['edit.preview']).click();
    await render();
    http.expectNone({ method: 'POST', url: url + '/preview' });
    const summary = element.querySelector('.error-summary')!;
    expect(summary.textContent).toContain(de['form.required']);
    expect(summary.querySelector('button')).toBeNull();
  });

  it('verwirft den Entwurf beim Verlust der Erhöhung', () => {
    expect(element.querySelector('#ef-name')).not.toBeNull();
    elevated.set(false);
    fixture.detectChanges();
    expect(navigate).toHaveBeenCalledWith('/containers');
    expect(element.querySelector('#ef-name')).toBeNull();
  });
  describe('Ablauf nach der Vorschau und Sonderfälle', () => {
    const jobUrl = '/api/docker/edit-jobs/job';

    /** Seite neu aufrufen, mit eigener Antwort auf die Inspektion. */
    async function recreate(respond: (req: TestRequest) => void) {
      fixture.destroy();
      navigate.mockClear();
      fixture = TestBed.createComponent(ContainerEdit);
      element = fixture.nativeElement;
      fixture.detectChanges();
      respond(http.expectOne('/api/docker/containers/short-id/edit'));
      // Netzwerkliste nur bei bearbeitbarem Formular; sonst kommt keine Anfrage.
      await Promise.resolve();
      fixture.detectChanges();
      await Promise.resolve();
      fixture.detectChanges();
      http.match(NETWORKS_URL).forEach((req) => req.flush(NETWORKS()));
      await render();
    }

    /** Vorschau anfordern und den Namen eintippen. */
    async function toConfirm(plan = PLAN()) {
      previewRequest().flush(plan);
      await render();
      input(element.querySelector<HTMLInputElement>('input[data-confirm-name]')!, 'web');
    }

    /** Sekundärbutton der Aktionsleiste („Abbrechen“ bzw. „Zur Container-Liste“). */
    function closeButton() {
      return element.querySelector<HTMLButtonElement>('.edit-actions [data-action="leave"]')!;
    }

    it.each([
      ['502', (req: TestRequest) => req.flush({ error: 'internal' }, { status: 502, statusText: 'Bad Gateway' })],
      ['Netzwerkfehler', (req: TestRequest) => req.error(new ProgressEvent('error'))],
    ])('Apply mit %s: Ergebnis unsicher, keine neue Vorschau, zurück zur Liste ohne Rückfrage', async (_, fail) => {
      await toConfirm();
      button(de['edit.apply']).click();
      fail(http.expectOne({ method: 'POST', url: url + '/apply' }));
      await render();
      expect(element.querySelector('[role="alert"]')!.textContent).toContain(de['edit.applyUncertain']);
      expect(button(de['edit.preview'])).toBeUndefined();
      expect(button(de['edit.apply'])).toBeUndefined();
      expect(closeButton().textContent!.trim()).toBe(de['edit.page.back']);
      closeButton().click();
      expect(navigate).toHaveBeenCalledWith('/containers');
      expect(leaveGuard()).toBe(true);
    });

    it('Apply mit 4xx: nicht unsicher, neue Vorschau möglich, „Abbrechen“ bleibt', async () => {
      await toConfirm();
      button(de['edit.apply']).click();
      http.expectOne({ method: 'POST', url: url + '/apply' })
        .flush({ error: 'conflict' }, { status: 409, statusText: 'Conflict' });
      await render();
      expect(element.textContent).not.toContain(de['edit.applyUncertain']);
      expect(button(de['edit.preview']).disabled).toBe(false);
      expect(closeButton().textContent!.trim()).toBe(de['common.cancel']);
      closeButton().click();
      expect(navigate).toHaveBeenCalledWith('/containers');
    });

    it('Fokus nach dem Apply auf den Jobstatus, bei abgelaufener Vorschau auf die Meldung', async () => {
      await toConfirm({ ...PLAN(), expiresAt: new Date(Date.now() - 1000).toISOString() });
      button(de['edit.apply']).click();
      await render();
      expect(document.activeElement?.id).toBe('edit-error');
      await toConfirm();
      button(de['edit.apply']).click();
      http.expectOne({ method: 'POST', url: url + '/apply' }).flush({ jobId: 'job' });
      const job = await vi.waitFor(() => http.expectOne(jobUrl));
      await render();
      expect(document.activeElement?.id).toBe('edit-job-status');
      job.flush({ outcome: 'applied', message: '' });
      await render();
    });

    it('abgelaufene Vorschau: kein Apply-Request, Hinweis, neue Vorschau möglich', async () => {
      await toConfirm({ ...PLAN(), expiresAt: new Date(Date.now() - 1000).toISOString() });
      button(de['edit.apply']).click();
      await render();
      http.expectNone({ method: 'POST', url: url + '/apply' });
      expect(element.textContent).toContain(de['edit.expired']);
      expect(button(de['edit.preview'])).toBeDefined();
    });

    it('Job läuft: fragt alle 2 s ab, bis ein Ergebnis kommt, dann nicht mehr', async () => {
      await toConfirm();
      vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
      button(de['edit.apply']).click();
      http.expectOne({ method: 'POST', url: url + '/apply' }).flush({ jobId: 'job' });
      await vi.waitFor(async () => {
        await vi.advanceTimersByTimeAsync(0);
        http.expectOne(jobUrl).flush({ outcome: null, message: '' });
      });
      await render();
      expect(element.querySelector('[role="status"]')!.textContent).toContain(de['edit.running']);
      expect(closeButton().disabled).toBe(true);

      await vi.advanceTimersByTimeAsync(EDIT_JOB_POLL_MS - 1);
      http.expectNone(jobUrl);
      await vi.advanceTimersByTimeAsync(1);
      http.expectOne(jobUrl).flush({ outcome: 'applied', message: '' });
      await render();
      expect(element.textContent).toContain(de['edit.applied']);
      await vi.advanceTimersByTimeAsync(EDIT_JOB_POLL_MS * 3);
      http.expectNone(jobUrl);
      expect(closeButton().disabled).toBe(false);
      expect(closeButton().textContent!.trim()).toBe(de['edit.page.back']);
      expect(leaveGuard()).toBe(true);
      closeButton().click();
      expect(navigate).toHaveBeenCalledWith('/containers');
    });

    it('Job-Status 404: Hinweis und „Status erneut abrufen“', async () => {
      await toConfirm();
      button(de['edit.apply']).click();
      http.expectOne({ method: 'POST', url: url + '/apply' }).flush({ jobId: 'job' });
      await vi.waitFor(() => http.expectOne(jobUrl).flush({ error: 'not_found' }, { status: 404, statusText: 'Not Found' }));
      await render();
      expect(element.textContent).toContain(de['edit.jobMissing']);
      button(de['edit.retryStatus']).click();
      await vi.waitFor(() => http.expectOne(jobUrl).flush({ outcome: 'rollback_failed', message: '' }));
      await render();
      expect(element.textContent).toContain(de['edit.rollback_failed']);
      expect(button(de['edit.retryStatus'])).toBeUndefined();
    });

    it('Job-Status 403: kein Passwort-Dialog beim Polling, erst „Status erneut abrufen“ (D4-3)', async () => {
      const requestElevation = vi.fn(async () => false);
      Object.assign(TestBed.inject(AuthService), { requestElevation });
      await toConfirm();
      button(de['edit.apply']).click();
      http.expectOne({ method: 'POST', url: url + '/apply' }).flush({ jobId: 'job' });
      await vi.waitFor(() => {
        const request = http.expectOne(jobUrl);
        expect(request.request.context.get(NO_ELEVATION_PROMPT)).toBe(true);
        request.flush({ error: 'elevation_required' }, { status: 403, statusText: 'Forbidden' });
      });
      await render();
      expect(element.textContent).toContain(de['edit.poll.elevation']);
      expect(requestElevation).not.toHaveBeenCalled();

      // Abgebrochener Dialog: keine weitere Abfrage.
      button(de['edit.retryStatus']).click();
      await render();
      expect(requestElevation).toHaveBeenLastCalledWith({ forcePrompt: true });
      http.expectNone(jobUrl);

      requestElevation.mockResolvedValue(true);
      button(de['edit.retryStatus']).click();
      await vi.waitFor(() => http.expectOne(jobUrl).flush({ outcome: 'applied', message: '' }));
      await render();
      expect(element.textContent).toContain(de['edit.applied']);
    });

    it('Benutzerwechsel im Formular verwirft den Entwurf und verlässt die Seite ohne Rückfrage', () => {
      input(element.querySelector<HTMLInputElement>('#ef-image')!, 'nginx:2');
      user.set('other');
      fixture.detectChanges();
      expect(navigate).toHaveBeenCalledWith('/containers');
      expect(leaveGuard()).toBe(true);
      expect(element.querySelector('#ef-name')).toBeNull();
      expect(element.querySelector('[data-action="json"]')).toBeNull();
      expect(button(de['edit.preview'])).toBeUndefined();
      expect(element.innerHTML).not.toContain('nginx:2');
    });

    it('Benutzerwechsel während der Vorschau: späte Antwort wird verworfen', async () => {
      const req = previewRequest();
      user.set('other');
      fixture.detectChanges();
      req.flush(PLAN());
      await render();
      expect(navigate).toHaveBeenCalledWith('/containers');
      expect(element.querySelector('input[data-confirm-name]')).toBeNull();
      expect(element.textContent).not.toContain(de['confirm.previewTitle']);
    });

    it('Benutzerwechsel während der Inspektion: Antwort erzeugt kein Formular', async () => {
      await recreate((req) => {
        user.set('other');
        fixture.detectChanges();
        req.flush({ id: 'full-id', revision: 'rev', editable: true, violations: [], spec: inspectedSpec() });
      });
      expect(navigate).toHaveBeenCalledWith('/containers');
      expect(element.querySelector('#ef-name')).toBeNull();
      expect(element.innerHTML).not.toContain(SECRET);
    });

    it('„Zurück“ behält die Änderungen und fokussiert „Vorschau“', async () => {
      input(element.querySelector<HTMLInputElement>('#ef-image')!, 'nginx:2');
      previewRequest().flush(PLAN());
      await render();
      button(de['edit.back']).click();
      await render();
      expect(element.querySelector('input[data-confirm-name]')).toBeNull();
      expect(element.querySelector<HTMLInputElement>('#ef-image')!.value).toBe('nginx:2');
      expect(document.activeElement).toBe(button(de['edit.preview']));
    });

    it('Prüfdauer außerhalb 10–120 blockiert; Optionen landen im Body; während der Anfrage gesperrt', async () => {
      const wait = element.querySelector<HTMLInputElement>('#edit-wait')!;
      input(wait, '9');
      button(de['edit.preview']).click();
      await render();
      http.expectNone({ method: 'POST', url: url + '/preview' });
      expect(element.textContent).toContain(de['edit.invalid']);

      input(wait, '120');
      element.querySelector<HTMLInputElement>('.apply-options mat-checkbox input')!.click();
      fixture.detectChanges();
      const req = previewRequest();
      fixture.detectChanges();
      expect(element.querySelector<HTMLInputElement>('#ef-image')!.disabled).toBe(true);
      expect(button(de['edit.preview']).disabled).toBe(true);
      expect(body(req)).toMatchObject({ keepBackup: true, waitSeconds: 120 });
      req.flush(PLAN());
      await render();
    });

    it('JSON: Server-Verletzungen erscheinen nur als Text in der Übersicht', async () => {
      jsonSwitch().click();
      await render();
      previewRequest().flush(
        { error: 'policy_violation', violations: [{ code: 'invalid_value', path: 'env.TZ' }] },
        { status: 422, statusText: 'Unprocessable Entity' },
      );
      await render();
      const summary = element.querySelector('.error-summary')!;
      expect(summary.textContent).toContain(de['edit.validation.text.invalid']);
      expect(summary.querySelector('button')).toBeNull();
      expect(jsonArea()).not.toBeNull();
    });

    it('JSON: Parse-Fehler bei der Vorschau → Meldung, Fokus im Textfeld, kein Request', async () => {
      jsonSwitch().click();
      await render();
      input(jsonArea(), '{');
      button(de['edit.preview']).click();
      await render();
      http.expectNone({ method: 'POST', url: url + '/preview' });
      expect(element.querySelector('#edit-json-err')!.textContent).toContain(de['edit.validation.json.invalid']);
      expect(document.activeElement).toBe(jsonArea());
    });

    it('nicht bearbeitbar: Formular schreibgeschützt, Verletzungen in der Übersicht, keine Vorschau', async () => {
      await recreate((req) => req.flush({
        id: 'full-id', revision: 'rev', editable: false, violations: [{ code: 'privileged' }], spec: inspectedSpec(),
      }));
      expect(element.querySelector('.error-summary')!.textContent).toContain(de['edit.validation.privileged']);
      expect(element.querySelector<HTMLInputElement>('#ef-name')!.readOnly).toBe(true);
      expect(element.querySelector('[data-action="json"]')).toBeNull();
      expect(element.querySelector('[data-action="preview"]')).toBeNull();
      expect(element.querySelector('#edit-wait')).toBeNull();
    });

    it.each([
      [501, 'unsupported'],
      [503, 'unavailable'],
    ] as const)('Inspektion mit edit_unsupported (%i): Fehlerzustand mit Zurück-Link, Liste erfährt %s', async (status, result) => {
      await recreate((req) => req.flush({ error: 'edit_unsupported' }, { status, statusText: 'x' }));
      expect(element.querySelector('#ef-name')).toBeNull();
      expect(element.querySelector('[role="alert"]')).not.toBeNull();
      expect(element.querySelector('.edit-body .load-failed a')!.getAttribute('href')).toBe('/containers');
      expect(element.querySelector('.edit-actions')).toBeNull();
      const availability = TestBed.inject(EditAvailability);
      expect(availability.unavailable()).toBe(result === 'unavailable');
      expect(availability.unsupported().has('short-id')).toBe(result === 'unsupported');
    });

    it('unbekannte ID (404): verständlicher Fehlerzustand mit Zurück-Link, Überschrift ohne Namen', async () => {
      await recreate((req) => req.flush({ error: 'not_found' }, { status: 404, statusText: 'Not Found' }));
      expect(element.querySelector('[role="alert"]')!.textContent).toContain(de['edit.page.notFound']);
      expect(element.querySelector('#edit-heading')!.textContent!.trim()).toBe(de['edit.page.titleLoading']);
      expect(element.querySelector('.edit-body .load-failed a')!.textContent).toContain(de['edit.page.back']);
      expect(element.querySelector('.edit-actions')).toBeNull();
      expect(leaveGuard()).toBe(true);
    });

    it('ungültige ID: kein Request, gleicher Fehlerzustand', async () => {
      fixture.destroy();
      routeId = '../../auth/logout';
      fixture = TestBed.createComponent(ContainerEdit);
      element = fixture.nativeElement;
      await render();
      http.expectNone(() => true);
      expect(element.querySelector('[role="alert"]')!.textContent).toContain(de['edit.page.notFound']);
      expect(element.querySelector('.load-failed a')).not.toBeNull();
    });

    describe('Verlassen (CanDeactivate)', () => {
      let open: ReturnType<typeof vi.spyOn>;
      let answer: boolean;

      beforeEach(() => {
        answer = false;
        open = vi.spyOn(TestBed.inject(MatDialog), 'open')
          .mockImplementation(() => ({ afterClosed: () => of(answer) }) as never);
      });

      it('ohne Änderungen: ohne Rückfrage', () => {
        expect(leaveGuard()).toBe(true);
        expect(open).not.toHaveBeenCalled();
      });

      it('mit Änderungen: fragt nach; „Weiter bearbeiten“ bleibt, „Verwerfen“ verlässt', async () => {
        input(element.querySelector<HTMLInputElement>('#ef-image')!, 'nginx:2');
        await expect(leaveGuard()).resolves.toBe(false);
        expect(open).toHaveBeenCalledTimes(1);
        expect(open.mock.calls[0][1]).toMatchObject({
          data: {
            title: de['edit.leave.title'], body: fmt('edit.leave.body', { name: 'web' }),
            stayLabel: de['edit.leave.stay'], leaveLabel: de['edit.leave.discard'],
          },
        });
        answer = true;
        await expect(leaveGuard()).resolves.toBe(true);
      });

      it('geänderter JSON-Text zählt als Änderung', async () => {
        jsonSwitch().click();
        await render();
        input(jsonArea(), '{}');
        await expect(leaveGuard()).resolves.toBe(false);
        expect(open).toHaveBeenCalledTimes(1);
      });

      it('Abmeldung bzw. Sitzungsende (Ziel /login): ohne Rückfrage', () => {
        input(element.querySelector<HTMLInputElement>('#ef-image')!, 'nginx:2');
        expect(leaveGuard('/login')).toBe(true);
        expect(open).not.toHaveBeenCalled();
      });

      it('laufender Job: Hinweis, dass der Vorgang auf dem Server weiterläuft', async () => {
        await toConfirm();
        button(de['edit.apply']).click();
        http.expectOne({ method: 'POST', url: url + '/apply' }).flush({ jobId: 'job' });
        const job = await vi.waitFor(() => http.expectOne(jobUrl));
        await expect(leaveGuard()).resolves.toBe(false);
        expect(open.mock.calls[0][1]).toMatchObject({
          data: {
            title: de['edit.leave.runningTitle'], body: fmt('edit.leave.runningBody', { name: 'web' }),
            stayLabel: de['edit.leave.runningStay'], leaveLabel: de['edit.leave.runningLeave'],
          },
        });
        job.flush({ outcome: 'applied', message: '' });
        await render();
        expect(leaveGuard()).toBe(true);
      });

      it('beforeunload: verhindert Neuladen nur mit Änderungen', () => {
        const clean = new Event('beforeunload', { cancelable: true });
        window.dispatchEvent(clean);
        expect(clean.defaultPrevented).toBe(false);
        input(element.querySelector<HTMLInputElement>('#ef-image')!, 'nginx:2');
        const dirty = new Event('beforeunload', { cancelable: true });
        window.dispatchEvent(dirty);
        expect(dirty.defaultPrevented).toBe(true);
      });
    });
  });

  describe('Entfernen (Gefahrenzone, container-remove §12)', () => {
    const removeButton = () => element.querySelector<HTMLButtonElement>('.danger-zone button[data-action="remove"]')!;
    const hint = () => element.querySelector('#edit-danger-hint')!.textContent!.trim();

    async function reopen(extra: Record<string, unknown>, networks = true) {
      fixture.destroy();
      fixture = TestBed.createComponent(ContainerEdit);
      element = fixture.nativeElement;
      fixture.detectChanges();
      http.expectOne('/api/docker/containers/short-id/edit').flush({
        id: 'full-id', name: 'web', revision: 'rev', editable: true, violations: [], spec: inspectedSpec(), ...extra,
      });
      if (networks) (await networksRequest()).flush(NETWORKS());
      await render();
    }

    it('laufender Container: gesperrt, aber fokussierbar, mit Grund', async () => {
      await reopen({ state: 'running' });
      expect(removeButton().getAttribute('aria-disabled')).toBe('true');
      expect(removeButton().getAttribute('aria-describedby')).toBe('edit-danger-hint');
      expect(hint()).toBe(de['edit.danger.notStopped']);
    });

    it('Compose/Swarm-Befund: gesperrt mit Hinweis auf den Stack', async () => {
      await reopen({ state: 'exited', editable: false, violations: [{ code: 'swarm_managed', path: '' }] }, false);
      expect(removeButton().getAttribute('aria-disabled')).toBe('true');
      expect(hint()).toBe(de['edit.danger.stack']);
    });

    it('gestoppt: Erfolg verwirft den Entwurf und geht mit Meldung zur Liste', async () => {
      await reopen({ state: 'exited' });
      const open = vi.spyOn(TestBed.inject(RemoveLauncher), 'open')
        .mockResolvedValue({ kind: 'removed', name: 'web' } satisfies RemoveOutcome);
      expect(hint()).toBe(de['edit.danger.removeHint']);
      input(element.querySelector<HTMLInputElement>('#ef-image')!, 'nginx:2');
      removeButton().click();
      await vi.waitFor(() => expect(navigate).toHaveBeenCalledWith('/containers', { state: { removed: 'web' } }));
      expect(open).toHaveBeenCalledWith({ id: 'full-id', name: 'web', canStop: false });
      expect(fixture.componentInstance.canLeave('/containers')).toBe(true);
    });

    it('Fehler (z. B. remove_refused): Meldung auf der Seite, kein Seitenwechsel', async () => {
      await reopen({ state: 'exited' });
      vi.spyOn(TestBed.inject(RemoveLauncher), 'open')
        .mockResolvedValue({ kind: 'failed', text: 'Dieser Container gehört zum Stack „media“.' });
      removeButton().click();
      await vi.waitFor(() => { fixture.detectChanges(); expect(element.querySelector('#edit-error')!.textContent).toContain('„media“'); });
      expect(navigate).not.toHaveBeenCalled();
    });

    it.each([
      ['gone', 'remove.error.not_found', false],
      ['uncertain', 'remove.error.remove_timeout', true],
    ] as const)('%s: Entwurf verworfen, Fehlerzustand mit Zurück-Link und Fokus', async (kind, key, warn) => {
      await reopen({ state: 'exited' });
      input(element.querySelector<HTMLInputElement>('#ef-image')!, 'nginx:2');
      vi.spyOn(TestBed.inject(RemoveLauncher), 'open').mockResolvedValue({ kind, text: de[key] });
      removeButton().click();
      await vi.waitFor(() => { fixture.detectChanges(); expect(document.activeElement?.id).toBe('edit-error'); });
      const error = element.querySelector('#edit-error')!;
      expect(error.textContent).toContain(de[key]);
      expect(error.classList.contains('edit-warn')).toBe(warn);
      expect(error.classList.contains('err')).toBe(!warn);
      expect(element.querySelector('.load-failed a')!.getAttribute('href')).toBe('/containers');
      expect(element.querySelector('.danger-zone')).toBeNull();
      expect(element.querySelector('#ef-image')).toBeNull();
      expect(fixture.componentInstance.canLeave('/containers')).toBe(true);
      expect(navigate).not.toHaveBeenCalled();
    });

    it('ungespeicherte Änderungen: zusätzlicher Satz im Hinweis', async () => {
      await reopen({ state: 'exited' });
      expect(element.querySelector('#edit-danger-hint [data-dirty]')).toBeNull();
      input(element.querySelector<HTMLInputElement>('#ef-image')!, 'nginx:2');
      expect(element.querySelector('#edit-danger-hint [data-dirty]')!.textContent).toBe(de['edit.danger.dirty']);
    });

    it('während der Vorschau ausgeblendet', async () => {
      await reopen({ state: 'exited' });
      previewRequest().flush(PLAN());
      await render();
      expect(element.querySelector('.danger-zone')).toBeNull();
    });
  });
});
