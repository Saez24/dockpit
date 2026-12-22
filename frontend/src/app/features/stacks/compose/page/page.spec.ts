import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, TestRequest, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { ActivatedRoute, convertToParamMap, provideRouter } from '@angular/router';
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

  async function open(detail: object, status = 200) {
    fixture = TestBed.createComponent(ComposeStackPage);
    el = fixture.nativeElement;
    await settle();
    http.match('/api/docker/compose').forEach((r) => r.flush(composeList({ projects: [composeProject('web')] })));
    await reply(BASE, 'GET', detail, status);
  }

  beforeEach(async () => {
    elevated.set(true);
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(), provideHttpClientTesting(), provideRouter([]),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: AuthService, useValue: { user: signal('alex'), elevated, requestElevation: async () => true } },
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

  it('needsAck: Dialog, gekürzter Wert und Bidi-Zeichen sichtbar, deploy erst nach dem Klick', async () => {
    await open(composeDetail());
    await click('[data-action="deploy"]');
    await reply(`${BASE}/check`, 'POST', WARNED);
    const dialog = await vi.waitFor(() => {
      const d = document.querySelector('app-compose-check-dialog');
      expect(d).not.toBeNull();
      return d!;
    });
    expect(dialog.querySelector('[data-truncated]')).not.toBeNull();
    expect(dialog.querySelector('.ctl-chip')?.textContent).toBe('U+202E');
    expect(dialog.textContent).not.toContain('‮');
    http.expectNone(`${BASE}/deploy`);
    await click('app-compose-check-dialog [data-action="deploy"]');
    const deploy = await reply(`${BASE}/deploy`, 'POST', { jobId: JOB });
    expect(deploy.request.body.acknowledged).toEqual(['warnings']);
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
});
