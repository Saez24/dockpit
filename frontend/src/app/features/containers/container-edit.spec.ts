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
import { fullSpec } from './edit/edit-spec.fixtures';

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

  it('JSON-Rückfall: Formular → JSON → Formular übernimmt Änderungen; ungültiges JSON bleibt', async () => {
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

  it('verwirft den Entwurf beim Verlust der Erhöhung', () => {
    expect(element.querySelector('#ef-name')).not.toBeNull();
    elevated.set(false);
    fixture.detectChanges();
    expect(close).toHaveBeenCalled();
    expect(element.querySelector('#ef-name')).toBeNull();
  });
});
