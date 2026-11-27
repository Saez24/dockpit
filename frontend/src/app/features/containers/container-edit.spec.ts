import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting, TestRequest } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { MAT_DIALOG_DATA, MatDialogRef } from '@angular/material/dialog';
import de from '../../../i18n/de.json';
import type { EditSpec } from '../../core/api/edit-spec';
import { AuthService } from '../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { ContainerEdit } from './container-edit';
import type { EditFormContext } from './edit/edit-form';
import { fullSpec, GiB } from './edit/edit-spec.fixtures';

const SECRET = 'inspect-secret';

/** Gültiger Spec der Inspektion: fullSpec ohne den nicht erlaubten npipe-Mount, plus geheime Variable. */
function inspectedSpec(): EditSpec {
  const s = fullSpec();
  s.name = 'web';
  s.image = 'nginx:1';
  s.mounts = s.mounts!.filter((m) => m.type !== 'npipe');
  s.env!.push({ name: 'PASSWORD', value: SECRET });
  return s;
}

const PLAN = () => ({
  confirmName: 'web', confirmNonce: 'test-nonce', expiresAt: new Date(Date.now() + 60_000).toISOString(),
  impact: { downtime: true, willStart: true, anonymousVolumesKept: [], anonymousVolumesDetached: [], namedVolumesCreated: [] },
  changes: [{ path: 'env.PASSWORD', old: SECRET, new: 'new-secret', sensitive: true }],
  warnings: [], calls: [],
});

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
      id: 'full-id', revision: 'rev', editable: true, violations: [], spec: inspectedSpec(),
    });
    await render();
  });

  afterEach(() => {
    fixture.destroy();
    http.verify();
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
    await vi.waitFor(() => http.expectOne('/api/docker/edit-jobs/job').flush({ outcome, message: '' }));
    await render();
    expect(element.textContent).toContain(de[`edit.${outcome}`]);

    user.set('other');
    fixture.detectChanges();
    expect(close).toHaveBeenCalled();
    expect(element.textContent).not.toContain('Vorgang job');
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

  it('fokussiert nach dem Laden das Feld „Name“', async () => {
    await render();
    expect(document.activeElement?.id).toBe('ef-name');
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
    input(byLabel(`${de['edit.form.security.groupAdd.label']} 1`), 'render'); // Limits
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

  it('eine Live-Region je Dialog: Zeilenlisten melden dorthin', async () => {
    button(`+ ${de['edit.form.env.add']}`).click();
    await render();
    // Keine eigene Region in den Zeilenlisten; Ansage in der Region des Dialogs.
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
    expect(close).toHaveBeenCalled();
    expect(element.querySelector('#ef-name')).toBeNull();
  });
});
