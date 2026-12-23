import { OverlayContainer } from '@angular/cdk/overlay';
import { HttpHeaders, provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting, TestRequest } from '@angular/common/http/testing';
import { provideZonelessChangeDetection, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { MATERIAL_ANIMATIONS } from '@angular/material/core';
import { MatDialog } from '@angular/material/dialog';
import { By, Title } from '@angular/platform-browser';
import { ActivatedRoute, convertToParamMap, provideRouter, Router } from '@angular/router';
import { of } from 'rxjs';
import de from '../../../../i18n/de.json';
import type { StackPreview } from '../../../core/api/stack';
import { JOB_ID, LIST, MEDIA_DETAIL, MEDIA_YAML, REV_A, REV_B } from '../../../core/api/stack.fixtures';
import { StackJobs } from '../../../core/api/stack-jobs';
import { REMOVE_PREVIEW } from '../../../core/api/stack-remove.fixtures';
import { AuthService } from '../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { StackPullChain } from '../stack-pull-chain/stack-pull-chain';
import { StackEditor } from './stack-editor';

const t = de as Record<string, string>;
const fmt = (key: string, params: Record<string, string | number>) =>
  Object.entries(params).reduce((text, [k, v]) => text.replaceAll(`{${k}}`, String(v)), t[key]);
const SECRET = 'geheim-123';
const SCAFFOLD = '# Dienste hier eintragen.\nservices:\n  app:\n    image: ""\n';

describe('StackEditor', () => {
  const user = signal<string | null>('admin');
  const requestElevation = vi.fn(async () => true);
  let routeName = 'media';
  let routeData: Record<string, unknown> = {};
  let query: Record<string, string> = {};
  let navState: Record<string, unknown> | undefined;
  let fixture: ComponentFixture<StackEditor>;
  let http: HttpTestingController;
  let el: HTMLElement;
  let navigate: ReturnType<typeof vi.spyOn>;
  /** Antwort auf die stille Abfrage der Secrets-Ordner (Vorschlag für den Projektordner). */
  let folders: unknown;
  const NO_FOLDERS = { enabled: true, changesUnavailable: false, home: '', interrupted: [], folders: [] };

  async function settle() {
    for (let i = 0; i < 3; i++) {
      await new Promise((r) => setTimeout(r, 0));
      fixture.detectChanges();
      for (const r of http.match('/api/docker/stack-folders')) if (!r.cancelled) r.flush(folders as object);
      // Update-Status bereitgestellter Stacks: sofort beantworten, sonst wird die App nie stabil.
      for (const r of http.match('/api/docker/updates')) {
        r.flush({ enabled: false, reason: 'registries_not_set', running: false, containers: [] });
      }
    }
    await fixture.whenStable();
    fixture.detectChanges();
  }

  async function open(name = 'media', flush: object | null = MEDIA_DETAIL) {
    routeName = name;
    fixture = TestBed.createComponent(StackEditor);
    el = fixture.nativeElement;
    fixture.detectChanges();
    if (flush !== null) {
      http.expectOne({ method: 'GET', url: `/api/docker/stacks/${name}` }).flush(flush);
    }
    await settle();
  }

  const area = () => el.querySelector<HTMLTextAreaElement>('textarea#stack-yaml')!;
  const btn = (action: string) => el.querySelector<HTMLButtonElement>(`[data-action="${action}"]`)!;
  const live = () => el.querySelector('[aria-live="polite"]')!.textContent!.replace(/ $/, '');
  const alert = () => el.querySelector('.alerts')!.textContent!;

  function type(value: string) {
    const ta = area();
    ta.value = value;
    ta.dispatchEvent(new Event('input'));
    fixture.detectChanges();
  }

  function key(init: KeyboardEventInit): boolean {
    const notPrevented = area().dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init }));
    fixture.detectChanges();
    return !notPrevented;
  }

  function select(start: number, end = start) {
    area().focus();
    area().setSelectionRange(start, end);
  }

  function saveRequest(): TestRequest {
    return http.expectOne({ method: 'PUT', url: `/api/docker/stacks/${routeName}` });
  }

  beforeEach(async () => {
    user.set('admin');
    folders = NO_FOLDERS;
    requestElevation.mockClear();
    routeName = 'media';
    routeData = {};
    query = {};
    navState = undefined;
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: AuthService, useValue: { user, elevated: signal(true), requestElevation } },
        {
          provide: ActivatedRoute,
          useValue: {
            snapshot: {
              get data() { return routeData; },
              get paramMap() { return convertToParamMap({ name: routeName }); },
              get queryParamMap() { return convertToParamMap(query); },
            },
          },
        },
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: MATERIAL_ANIMATIONS, useValue: { animationsDisabled: true } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    const router = TestBed.inject(Router);
    navigate = vi.spyOn(router, 'navigate').mockResolvedValue(true);
    vi.spyOn(router, 'navigateByUrl').mockResolvedValue(true);
    vi.spyOn(router, 'currentNavigation').mockImplementation(() => (navState ? { extras: { state: navState } } : null) as never);
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    vi.useRealTimers();
    fixture?.destroy();
    http.match('/api/docker/updates');
    http.match('/api/docker/stack-folders');
    http.verify();
  });

  describe('Laden', () => {
    it('zeigt Entwurf, Metadaten und Titel; Fokus auf der Überschrift', async () => {
      await open();
      expect(area().value).toBe(MEDIA_YAML);
      expect(el.querySelector('#stack-heading')!.textContent).toContain('media');
      expect(el.querySelector('[data-meta="draft"]')!.textContent).toContain(fmt('stacks.editor.revision', { revision: REV_A.slice(0, 8) }));
      expect(el.querySelector('[data-meta="deployed"]')!.textContent).toContain(fmt('stacks.editor.revision', { revision: REV_B.slice(0, 8) }));
      expect(TestBed.inject(Title).getTitle()).toBe(fmt('stacks.docTitle', { title: fmt('stacks.editor.title', { name: 'media' }) }));
      expect(document.activeElement?.id).toBe('stack-heading');
      expect(el.querySelector('#stack-yaml-status')!.textContent).toContain(fmt('stacks.editor.position', { line: 1, column: 1 }));
    });

    it('ungültiger Name: Fehlerzustand ohne Anfrage', async () => {
      await open('Bad..Name', null);
      http.expectNone(() => true);
      expect(el.querySelector('[data-state="not-found"]')!.textContent).toContain(t['stacks.editor.notFound']);
      expect(el.querySelector('[data-state="not-found"] a')!.getAttribute('href')).toBe('/stacks');
    });

    it('stack_not_found: Fehlerzustand mit Zurück-Link', async () => {
      await open('media', null);
      http.expectOne('/api/docker/stacks/media').flush({ error: 'stack_not_found' }, { status: 404, statusText: 'Not Found' });
      await settle();
      expect(el.querySelector('[data-state="not-found"]')).not.toBeNull();
      expect(area()).toBeNull();
    });

    it('ohne Verwaltungszugriff (Dialog abgebrochen): Zustand mit Button, danach erneutes Laden', async () => {
      await open('media', null);
      http.expectOne('/api/docker/stacks/media').flush({ error: 'elevation_required' }, { status: 403, statusText: 'Forbidden' });
      await settle();
      btn('elevate').click();
      await settle();
      expect(requestElevation).toHaveBeenCalledOnce();
      http.expectOne('/api/docker/stacks/media').flush(MEDIA_DETAIL);
      await settle();
      expect(area().value).toBe(MEDIA_YAML);
    });

    it('state broken ohne Entwurf: Meldung, Textfeld schreibgeschützt, Aktionen gesperrt', async () => {
      await open('media', { ...MEDIA_DETAIL, draft: undefined, state: 'broken' });
      expect(alert()).toContain(t['errors.stack_storage_invalid']);
      expect(area().readOnly).toBe(true);
      expect(btn('save').getAttribute('aria-disabled')).toBe('true');
      expect(btn('check').getAttribute('aria-disabled')).toBe('true');
    });

    it('?service= springt zur Zeile des Diensts und entfernt den Parameter', async () => {
      query = { service: 'db' };
      await open();
      const { selectionStart, selectionEnd, value } = area();
      expect(value.slice(selectionStart, selectionEnd)).toBe('  db:');
      expect(document.activeElement).toBe(area());
      expect(live()).toBe(fmt('stacks.integration.editorOpened', { service: 'db' }));
      expect(navigate).toHaveBeenCalledWith([], expect.objectContaining({ queryParams: {}, replaceUrl: true }));
    });

    it('?service= ohne Treffer: Hinweis, Fokus auf der Überschrift; ungültiger Wert wird ignoriert', async () => {
      query = { service: 'nope' };
      await open();
      expect(el.querySelector('[data-status]')!.textContent).toBe(fmt('stacks.editor.serviceNotFound', { service: 'nope' }));
      expect(document.activeElement?.id).toBe('stack-heading');
      fixture.destroy();
      query = { service: '../x' };
      await open();
      expect(el.querySelector('[data-status]')).toBeNull();
    });

    it('nach dem Anlegen: Befunde aus dem Router-State (geprüft) und Ansage', async () => {
      navState = { created: true, findings: [{ code: 'invalid_value', path: 'services.app.image', line: 4, column: 12, service: 'app' }] };
      await open();
      expect(el.querySelectorAll('li.finding')).toHaveLength(1);
      expect(live()).toBe(fmt('stacks.new.created', { name: 'media' }));
    });
  });

  describe('Tastatur im Textfeld', () => {
    beforeEach(async () => open());

    it('Tab fügt zwei Leerzeichen an der Einfügemarke ein', () => {
      select(0);
      expect(key({ key: 'Tab' })).toBe(true);
      expect(area().value.startsWith('  # Medien')).toBe(true);
      expect(area().selectionStart).toBe(2);
      expect(btn('save').getAttribute('aria-disabled')).not.toBe('true');
    });

    it('Tab über mehrere Zeilen rückt jede Zeile ein, Umschalt+Tab nimmt es zurück', () => {
      const end = MEDIA_YAML.indexOf('\n', MEDIA_YAML.indexOf('\n') + 1);
      select(0, end);
      key({ key: 'Tab' });
      expect(area().value.split('\n').slice(0, 3)).toEqual(['  # Medien', '  services:', '  app:']);
      select(0, area().value.indexOf('\n', area().value.indexOf('\n') + 1));
      key({ key: 'Tab', shiftKey: true });
      expect(area().value).toBe(MEDIA_YAML);
    });

    it('Esc, dann Tab: Fokus darf das Feld verlassen; Hinweis hervorgehoben und angesagt', () => {
      select(0);
      expect(key({ key: 'Escape' })).toBe(false);
      expect(el.querySelector('[data-hint="tab"]')!.classList.contains('hint-active')).toBe(true);
      expect(live()).toBe(t['stacks.editor.tabEscapes']);
      expect(key({ key: 'Shift' })).toBe(false); // Umschalt allein hebt den Modus nicht auf
      expect(key({ key: 'Tab', shiftKey: true })).toBe(false);
      expect(area().value).toBe(MEDIA_YAML);
      // Danach rückt Tab wieder ein.
      expect(key({ key: 'Tab' })).toBe(true);
    });

    it('jede andere Taste nach Esc hebt den Modus auf', () => {
      select(0);
      key({ key: 'Escape' });
      key({ key: 'a' });
      expect(el.querySelector('[data-hint="tab"]')!.classList.contains('hint-active')).toBe(false);
      expect(key({ key: 'Tab' })).toBe(true);
    });

    it('Strg+S speichert; ohne Änderungen nur Ansage des Grunds', async () => {
      expect(key({ key: 's', ctrlKey: true })).toBe(true);
      http.expectNone({ method: 'PUT' });
      expect(live()).toBe(t['stacks.editor.noChanges']);
      type(MEDIA_YAML + '# neu\n');
      expect(key({ key: 's', metaKey: true })).toBe(true);
      saveRequest().flush({ revision: REV_B, findings: [] });
      await settle();
      expect(live()).toBe(t['stacks.editor.saved']);
    });

    it('Zeile:Spalte folgt der Einfügemarke', () => {
      select(MEDIA_YAML.indexOf('app:'));
      area().dispatchEvent(new Event('keyup'));
      fixture.detectChanges();
      expect(el.querySelector('#stack-yaml-status')!.textContent).toContain(fmt('stacks.editor.position', { line: 3, column: 3 }));
    });
  });

  describe('Speichern, Prüfen, Befunde', () => {
    beforeEach(async () => open());

    it('ohne Änderungen gesperrt mit Grund; Vorschau in D6a gesperrt', () => {
      expect(btn('save').getAttribute('aria-disabled')).toBe('true');
      const reason = el.querySelector(`#${btn('save').getAttribute('aria-describedby')}`)!;
      expect(reason.textContent).toBe(t['stacks.editor.noChanges']);
      type(MEDIA_YAML + 'x: 1\n');
      expect(btn('preview').getAttribute('aria-disabled')).toBe('true');
      expect(el.querySelector(`#${btn('preview').getAttribute('aria-describedby')}`)!.textContent).toBe(t['stacks.editor.previewDisabled']);
    });

    it('Speichern mit baseRevision; Befunde blockieren nicht; Klick setzt die Auswahl auf die Zeile', async () => {
      type(MEDIA_YAML + 'version: "3"\n');
      btn('save').click();
      const req = saveRequest();
      expect(req.request.body).toEqual({ yaml: MEDIA_YAML + 'version: "3"\n', baseRevision: REV_A, projectDirectory: '' });
      req.flush({
        revision: REV_B,
        findings: [
          { code: 'version_obsolete', path: 'version', line: 9, column: 1 },
          { code: 'invalid_value', path: 'services.app.image', line: 4, column: 12, service: 'app' },
        ],
      });
      await settle();
      expect(live()).toBe(fmt('stacks.editor.savedWithFindings.other', { n: 2 }));
      expect(btn('save').getAttribute('aria-disabled')).toBe('true'); // gespeichert = sauber
      const section = el.querySelector('[data-findings]')!;
      expect(section.classList.contains('findings-bad')).toBe(false);
      expect(section.textContent).toContain(t['stackFindings.invalid_value']);
      expect(section.textContent).toContain(fmt('stacks.images.service', { service: 'app' }));
      expect(section.textContent).not.toContain('invalid_value');
      const goto = section.querySelectorAll<HTMLButtonElement>('[data-action="goto"]')[1];
      expect(goto.getAttribute('aria-label')).toBe(fmt('stacks.editor.finding.goto', { line: 4, column: 12, message: t['stackFindings.invalid_value'] }));
      goto.click();
      fixture.detectChanges();
      expect(document.activeElement).toBe(area());
      expect(area().value.slice(area().selectionStart, area().selectionEnd)).toBe('ghcr.io/x/app:2.1');
      // Nach Änderung: Hinweis „veraltet“.
      type(area().value + '\n');
      expect(el.querySelector('[data-stale]')).not.toBeNull();
    });

    it('yaml_invalid: Befunde mit Fehlerrahmen, Feld aria-invalid, Fokus auf die Überschrift', async () => {
      type('a: [\n');
      btn('save').click();
      saveRequest().flush(
        { error: 'yaml_invalid', findings: [{ code: 'yaml_syntax', path: '', line: 1, column: 0 }] },
        { status: 422, statusText: 'Unprocessable' },
      );
      await settle();
      expect(el.querySelector('[data-findings]')!.classList.contains('findings-bad')).toBe(true);
      expect(area().getAttribute('aria-invalid')).toBe('true');
      expect(alert()).toContain(t['errors.yaml_invalid']);
      expect(document.activeElement?.id).toBe('stack-findings-title');
      expect(btn('save').getAttribute('aria-disabled')).not.toBe('true'); // nichts gespeichert
    });

    it('stack_revision_conflict: Hinweis mit „Neu laden“; bei Änderungen erst die Rückfrage', async () => {
      const open = vi.spyOn(TestBed.inject(MatDialog), 'open').mockImplementation(() => ({ afterClosed: () => of(false) }) as never);
      type(MEDIA_YAML + 'x: 1\n');
      btn('save').click();
      saveRequest().flush({ error: 'stack_revision_conflict' }, { status: 409, statusText: 'Conflict' });
      await settle();
      expect(alert()).toContain(t['stacks.conflict.title']);
      expect(document.activeElement?.id).toBe('stack-error');
      btn('reload').click();
      // Dialog-Chunk wird erst jetzt geladen (dynamischer Import).
      await vi.waitFor(() => expect(open).toHaveBeenCalledOnce());
      await settle();
      http.expectNone('/api/docker/stacks/media'); // „Weiter bearbeiten“: kein Neuladen
    });

    it('busy: Erneut versuchen erst nach Retry-After', async () => {
      vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
      type(MEDIA_YAML + 'x: 1\n');
      btn('save').click();
      saveRequest().flush({ error: 'busy' }, { status: 409, statusText: 'Conflict', headers: new HttpHeaders({ 'Retry-After': '3' }) });
      await settle();
      expect(btn('retry').getAttribute('aria-disabled')).toBe('true');
      expect(alert()).toContain(fmt('common.retryIn', { seconds: 3 }));
      vi.advanceTimersByTime(3500);
      fixture.detectChanges();
      btn('retry').click();
      saveRequest().flush({ revision: REV_B, findings: [] });
      await settle();
    });

    it('Prüfen sendet den ungespeicherten Text; gültig → Statusmeldung; fehlende Images als Hinweis', async () => {
      type(MEDIA_YAML + '# geprüft\n');
      btn('check').click();
      const req = http.expectOne({ method: 'POST', url: '/api/docker/stacks/media/validate' });
      expect(req.request.body).toEqual({ yaml: MEDIA_YAML + '# geprüft\n', projectDirectory: '' });
      req.flush({ valid: true, findings: [], missingImages: [{ service: 'app', ref: 'ghcr.io/x/app:2.1' }] });
      await settle();
      expect(el.querySelector('[data-status]')!.textContent).toBe(t['stacks.editor.validOk']);
      expect(el.querySelector('[data-missing-images]')!.textContent).toContain('ghcr.io/x/app:2.1');
      expect(btn('save').getAttribute('aria-disabled')).not.toBe('true'); // Prüfen speichert nicht
    });

    it('neu anzulegendes externes Netzwerk erscheint als Hinweis, nicht als Fehler', async () => {
      type(MEDIA_YAML + '# netz\n');
      btn('check').click();
      http.expectOne({ method: 'POST', url: '/api/docker/stacks/media/validate' }).flush({
        valid: true, missingImages: [],
        findings: [{ code: 'network_external_create', path: 'networks.proxy', line: 0, column: 0 }],
      });
      await settle();
      const section = el.querySelector('[data-findings]')!;
      expect(section.textContent).toContain(t['stackFindings.network_external_create']);
      expect(section.querySelector('li')!.classList.contains('finding-note')).toBe(true);
      expect(section.textContent).not.toContain(t['stacks.editor.findingsNoBlock']);
    });

    it('über 256 KiB: Größe rot, Speichern und Prüfen gesperrt', () => {
      type('a'.repeat(256 * 1024 + 1));
      expect(el.querySelector('#stack-yaml-status')!.classList.contains('err')).toBe(true);
      expect(btn('save').getAttribute('aria-disabled')).toBe('true');
      expect(btn('check').getAttribute('aria-disabled')).toBe('true');
      expect(el.querySelector('.reasons')!.textContent).toContain(t['stackFindings.yaml_too_large']);
    });

    it('Codes ohne stackFindings-Text: Katalog der Bearbeiten-Seite, nie der rohe Code', async () => {
      type(MEDIA_YAML + 'x: 1\n');
      btn('save').click();
      saveRequest().flush({ revision: REV_B, findings: [{ code: 'cap_forbidden', path: 'services.app.cap_add[0]', line: 2, column: 1 }, { code: 'zz_unknown', path: '', line: 0, column: 0 }] });
      await settle();
      await vi.waitFor(() => {
        fixture.detectChanges();
        expect(el.querySelector('[data-findings]')!.textContent).toContain(t['edit.validation.capability.forbidden']);
      });
      expect(el.querySelector('[data-findings]')!.textContent).not.toContain('zz_unknown');
      expect(el.querySelector('[data-findings]')!.textContent).toContain(t['form.invalid']);
    });
  });

  it('übernimmt vorbereiteten Text aus dem Editor als ungespeicherten Entwurf', async () => {
    await open();
    const yaml = MEDIA_YAML + '# Eingefügter Text\n';
    type(yaml);
    btn('prepare').click();
    const overlay = TestBed.inject(OverlayContainer).getContainerElement();
    await vi.waitFor(() => expect(overlay.querySelector('#stack-import-file')).not.toBeNull());
    // Erst nach dem ersten Rendern hat `FormField` seine Eingaben (sonst NG0950 beim Tippen).
    await settle();
    const dir = overlay.querySelector<HTMLInputElement>('#stack-project-directory')!;
    dir.value = '/home/ops/Compose/media';
    dir.dispatchEvent(new Event('input', { bubbles: true }));
    overlay.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await settle();
    const req = http.expectOne({ method: 'POST', url: '/api/docker/stacks/media/prepare' });
    expect(req.request.body).toEqual({ yaml, projectDirectory: dir.value, envFiles: {} });
    const prepared = 'services:\n  app:\n    image: nginx\n';
    req.flush({ yaml: prepared, findings: [], availableProfiles: [] });
    await vi.waitFor(() => expect(area().value).toBe(prepared));
    expect(el.querySelector('[data-mark="unsaved"]')).not.toBeNull();
    http.expectNone({ method: 'PUT', url: '/api/docker/stacks/media' });
  });

  describe('Projektordner', () => {
    const DIR = '/home/saez/compose/media';
    const RELEASED = {
      enabled: true, changesUnavailable: false, home: '/home/saez', interrupted: [],
      folders: [{ id: '0123456789abcdef', owner: 'saez', ownerUid: 1000, own: true, path: 'compose/secrets', source: 'ui', state: 'active', codes: [] }],
    };
    const field = () => el.querySelector<HTMLInputElement>('#stack-directory')!;
    const saveUrl = { method: 'PUT', url: '/api/docker/stacks/media' };

    function typeDirectory(value: string) {
      field().value = value;
      field().dispatchEvent(new Event('input'));
      fixture.detectChanges();
    }

    it('zeigt den gespeicherten Ordner; eine reine Änderung ist speicherbar und wird gesendet', async () => {
      await open('media', { ...MEDIA_DETAIL, projectDirectory: DIR });
      expect(field().value).toBe(DIR);
      expect(btn('save').getAttribute('aria-disabled')).toBe('true');
      typeDirectory('');
      expect(el.querySelector('[data-mark="unsaved"]')).not.toBeNull();
      expect(btn('preview').getAttribute('aria-disabled')).toBe('true');
      btn('save').click();
      const req = http.expectOne(saveUrl);
      expect(req.request.body).toEqual({ yaml: MEDIA_YAML, baseRevision: REV_A, projectDirectory: '' });
      req.flush({ revision: REV_A, findings: [] });
      await settle();
      expect(el.querySelector('[data-mark="unsaved"]')).toBeNull();
    });

    it('Prüfen sendet den Feldwert; abgelehnter Ordner steht am Feld', async () => {
      await open();
      typeDirectory('/etc');
      btn('check').click();
      const req = http.expectOne({ method: 'POST', url: '/api/docker/stacks/media/validate' });
      expect(req.request.body).toEqual({ yaml: MEDIA_YAML, projectDirectory: '/etc' });
      req.flush({ valid: false, findings: [{ code: 'invalid_value', path: 'projectDirectory', line: 0, column: 0 }], missingImages: [] });
      await settle();
      expect(field().getAttribute('aria-invalid')).toBe('true');
      expect(el.querySelector('#stack-directory-err')!.textContent).toBe(t['stackFindings.project_directory_invalid']);
    });

    it('schlägt Elternordner der Freigabe plus Stack-Name vor, übernimmt ihn aber erst auf Klick', async () => {
      folders = RELEASED;
      await open();
      expect(field().value).toBe('');
      expect(btn('suggest-directory').textContent).toContain(DIR);
      expect(el.querySelector('[data-mark="unsaved"]')).toBeNull();
      btn('suggest-directory').click();
      await settle();
      expect(field().value).toBe(DIR);
      expect(el.querySelector('[data-mark="unsaved"]')).not.toBeNull();
      http.expectNone(saveUrl);
    });

    it('B-1: speichert einen unveränderten Entwurf nie, auch nicht per Strg+S, Vorschau oder Vorschlag', async () => {
      folders = RELEASED;
      await open('media', { ...MEDIA_DETAIL, draft: { ...MEDIA_DETAIL.draft!, savedBy: 'other' } });
      key({ key: 's', ctrlKey: true });
      btn('save').click();
      http.expectNone(saveUrl);
      btn('preview').click();
      http.expectOne('/api/docker/stacks/media/preview').flush({ error: 'no_changes' }, { status: 422, statusText: 'Unprocessable Entity' });
      await settle();
      // Zurückgenommene Eingaben zählen nicht als Änderung.
      type(MEDIA_YAML + 'x');
      type(MEDIA_YAML);
      typeDirectory('/home/saez/x');
      typeDirectory('');
      key({ key: 's', ctrlKey: true });
      await settle();
      http.expectNone(saveUrl);
    });
  });

  describe('Entwurf verwerfen', () => {
    it('öffnet die Bestätigung nur für unveröffentlichte Entwürfe und leitet nach Erfolg ohne Leave-Guard weiter', async () => {
      await open('media', { ...MEDIA_DETAIL, deployed: null });
      const textarea = area();
      type('services: {}');
      expect(el.querySelector('#stack-discard-help')?.textContent).toContain(t['stacks.discard.dirty']);
      const dialog = vi.spyOn(TestBed.inject(MatDialog), 'open').mockImplementation(() =>
        ({ afterClosed: () => of('discarded') }) as never);

      btn('discard').click();
      const request = http.expectOne({ method: 'POST', url: '/api/docker/stacks/media/discard/preview' });
      expect(request.request.body).toBeNull();
      request.flush({
        name: 'media', revision: REV_A, size: 12, savedAt: '2026-11-30T13:02:00Z',
        savedBy: 'admin', confirmNonce: 'a'.repeat(22), expiresAt: new Date(Date.now() + 60_000).toISOString(),
      });
      await vi.waitFor(() => expect(navigate).toHaveBeenCalledWith(['/stacks'], { state: { discarded: 'media' } }));
      expect(dialog).toHaveBeenCalledOnce();
      expect(fixture.componentInstance.canLeave('/stacks')).toBe(true);
      expect(textarea.value).toBe('');
    });

    it('blendet die Aktion für bereitgestellte Stacks aus', async () => {
      await open();
      expect(btn('discard')).toBeNull();
    });

    it('bietet die Aktion auch für importierte, nicht bereitgestellte Stacks an', async () => {
      await open('media', { ...MEDIA_DETAIL, deployed: null, imported: true, lastOutcome: '' });
      expect(btn('discard')).not.toBeNull();
      expect(el.querySelector('.marks')?.textContent).toContain(t['stacks.list.imported']);
    });
  });

  describe('Stack entfernen', () => {
    const url = '/api/docker/stacks/media/remove/preview';

    async function start(outcome: object) {
      const dialog = vi.spyOn(TestBed.inject(MatDialog), 'open').mockReturnValue({ afterClosed: () => of(outcome) } as never);
      btn('remove-stack').click();
      await settle();
      return dialog;
    }

    it('fehlt bei einem neuen Entwurf ohne Ressourcen', async () => {
      await open('media', { ...MEDIA_DETAIL, deployed: null, lastOutcome: '' });
      expect(btn('remove-stack')).toBeNull();
      expect(btn('discard')).not.toBeNull();
    });

    it('holt die Vorschau ohne Volumes und zeigt nach dem Start den Fortschritt', async () => {
      await open();
      const dialog = await start({ kind: 'started', jobId: JOB_ID });
      const request = http.expectOne({ method: 'POST', url });
      expect(request.request.body).toEqual({ deleteVolumes: false });
      request.flush(REMOVE_PREVIEW);
      await vi.waitFor(() => expect(dialog).toHaveBeenCalled());
      await vi.waitFor(() => expect(TestBed.inject(StackJobs).kind(JOB_ID)).toBe('remove'));
      fixture.detectChanges();
      expect(el.querySelector('#stack-job-title')!.textContent).toContain('wird entfernt');
      http.expectOne(`/api/docker/stack-jobs/${JOB_ID}`);
    });

    it('öffnet den Dialog auch bei no_changes', async () => {
      await open();
      const dialog = await start({ kind: 'cancelled' });
      http.expectOne({ method: 'POST', url }).flush({ error: 'no_changes' }, { status: 422, statusText: 'x' });
      await vi.waitFor(() => expect(dialog).toHaveBeenCalled());
      expect((dialog.mock.calls[0][1] as { data: unknown }).data).toEqual({ name: 'media', preview: null });
    });

    it('zeigt Fehler der Vorschau mit dem Text zum Entfernen', async () => {
      await open();
      await start({ kind: 'cancelled' });
      http.expectOne({ method: 'POST', url }).flush({ error: 'stack_name_foreign' }, { status: 409, statusText: 'x' });
      await settle();
      expect(alert()).toContain(t['stacks.remove.error.stack_name_foreign']);
    });
  });

  describe('Bereitstellen', () => {
    const previewUrl = '/api/docker/stacks/media/preview';
    const jobUrl = `/api/docker/stack-jobs/${JOB_ID}`;
    const confirmNonce = 'a'.repeat(22);
    const plan = (): StackPreview => ({
      stack: 'media', revision: REV_A, confirmName: 'media', confirmNonce,
      expiresAt: new Date(Date.now() + 120_000).toISOString(),
      order: ['app'], keepBackup: false, estimatedSeconds: 30, budgetSeconds: 2700,
      services: [{ service: 'app', containerName: 'media-app-1', action: 'create', image: 'nginx:1' }],
      networksCreated: [], volumesCreated: [], orphanedServices: [], warnings: [], calls: [],
    });

    it('sperrt eine ungültige Wartezeit und zeigt das Zeitbudget nach abgelehnter Vorschau', async () => {
      await open();
      const wait = el.querySelector<HTMLInputElement>('#stack-wait')!;
      expect(wait.value).toBe('30');
      expect(wait.min).toBe('10');
      expect(wait.max).toBe('120');
      for (const invalid of ['', '9', '30.5', '121']) {
        wait.value = invalid;
        wait.dispatchEvent(new Event('input'));
        fixture.detectChanges();
        expect(btn('preview').getAttribute('aria-disabled')).toBe('true');
        expect(el.querySelector('#stack-wait-error')?.textContent).toBe(t['stacks.editor.waitInvalid']);
      }

      wait.value = '47';
      wait.dispatchEvent(new Event('input'));
      fixture.detectChanges();
      btn('preview').click();
      const request = http.expectOne({ method: 'POST', url: previewUrl });
      expect(request.request.body).toEqual({ revision: REV_A, waitSeconds: 47, keepBackup: false });
      request.flush({ error: 'stack_budget_exceeded', estimatedSeconds: 3070, budgetSeconds: 2700 }, { status: 422, statusText: 'Unprocessable Entity' });
      await settle();
      expect(el.querySelector('[data-budget]')?.textContent).toContain(fmt('stacks.budget.duration', { estimated: 52, allowed: 45 }));
      expect(document.activeElement?.id).toBe('stack-error');
      el.querySelector<HTMLButtonElement>('[data-budget] button')!.click();
      expect(document.activeElement).toBe(wait);
    });

    it('übermittelt die gewählten Compose-Profile erst mit der Vorschau', async () => {
      await open('media', { ...MEDIA_DETAIL, availableProfiles: ['migration'] });
      const checkbox = el.querySelector<HTMLInputElement>('.profiles mat-checkbox input')!;
      checkbox.click();
      await settle();
      http.expectNone(previewUrl);
      btn('preview').click();
      const request = http.expectOne({ method: 'POST', url: previewUrl });
      expect(request.request.body).toEqual({ revision: REV_A, waitSeconds: 30, keepBackup: false, profiles: ['migration'] });
      request.flush({ ...plan(), profiles: ['migration'] });
      await vi.waitFor(() => expect(document.querySelector('[data-summary]')?.textContent).toContain('migration'));
      http.expectNone({ method: 'POST', url: '/api/docker/stacks/media/apply' });
      TestBed.inject(MatDialog).closeAll();
      await settle();
    });

    it.each([false, true])('fragt nach dem Laden nur bei unverändertem Entwurf erneut an (bearbeitet: %s)', async (edited) => {
      await open();
      const missing = { error: 'image_missing', missingImages: [{ service: 'app', ref: 'nginx:1' }] };
      btn('preview').click();
      http.expectOne(previewUrl).flush(missing, { status: 422, statusText: 'Unprocessable Entity' });
      const config = await vi.waitFor(() => {
        fixture.detectChanges();
        return http.expectOne('/api/docker/images/pull/config');
      });
      config.flush({ enabled: true, registries: ['docker.io'] });
      await settle();
      const chain = fixture.debugElement.query(By.directive(StackPullChain)).componentInstance as StackPullChain;
      if (edited) type('services: {}');
      chain.completed.emit();

      if (edited) {
        http.expectNone(previewUrl);
        await settle();
        expect(el.textContent).toContain(t['stacks.editor.previewDisabled']);
      } else {
        const retry = http.expectOne(previewUrl);
        expect(retry.request.body).toEqual({ revision: REV_A, waitSeconds: 30, keepBackup: false });
        retry.flush(missing, { status: 422, statusText: 'Unprocessable Entity' });
        await settle();
        http.expectNone(previewUrl);
        expect(alert()).toContain(t['stacks.images.stillMissing']);
      }
    });

    it('öffnet die Vorschau, zeigt Fortschritt ohne Servertext und behält bei einem Revisionskonflikt den Entwurf', async () => {
      await open();
      btn('preview').click();
      http.expectOne(previewUrl).flush(plan());
      await vi.waitFor(() => expect(document.querySelector('app-stack-preview-dialog')).not.toBeNull());
      const confirm = document.querySelector<HTMLInputElement>('app-stack-preview-dialog #sp-name')!;
      confirm.value = 'media';
      confirm.dispatchEvent(new Event('input'));
      await settle();
      document.querySelector<HTMLButtonElement>('app-stack-preview-dialog [data-action="apply"]')!.click();
      const request = http.expectOne({ method: 'POST', url: '/api/docker/stacks/media/apply' });
      expect(request.request.body).toEqual({ confirmName: 'media', confirmNonce });
      request.flush({ jobId: JOB_ID }, { status: 202, statusText: 'Accepted' });

      const job = await vi.waitFor(() => http.expectOne(jobUrl));
      expect(TestBed.inject(StackJobs).get('media')).toBe(JOB_ID);
      await settle();
      expect(area()).toBeNull();
      expect(btn('preview')).toBeNull();
      expect(document.activeElement?.id).toBe('stack-job-title');
      job.flush({
        jobId: JOB_ID, kind: 'stack', stack: 'media', phase: 'committed', outcome: 'applied', message: SECRET,
      });
      await settle();
      expect(el.textContent).not.toContain(SECRET);
      expect(TestBed.inject(StackJobs).get('media')).toBeNull();
      expect(document.activeElement?.id).toBe('stack-job-result');

      btn('job-close').click();
      http.expectOne('/api/docker/stacks/media').flush({
        ...MEDIA_DETAIL, draft: { ...MEDIA_DETAIL.draft, revision: REV_B, yaml: 'services: {}\n' },
      });
      await settle();
      expect(area().value).toBe(MEDIA_YAML);
      expect(alert()).toContain(t['errors.stack_revision_conflict']);
    });

    it('nimmt einen gespeicherten Job ohne YAML-Abruf wieder auf und wartet nach 403 auf den Button', async () => {
      const jobs = TestBed.inject(StackJobs);
      jobs.set('media', JOB_ID);
      await open('media', null);
      http.expectNone('/api/docker/stacks/media');
      const request = http.expectOne(jobUrl);
      request.flush({ error: 'elevation_required' }, { status: 403, statusText: 'Forbidden' });
      await settle();
      expect(area()).toBeNull();
      expect(requestElevation).not.toHaveBeenCalled();
      expect(el.querySelector('[data-job-alert="elevation"]')?.textContent).toContain(t['stacks.job.elevationExpired']);

      btn('job-elevate').click();
      const retried = await vi.waitFor(() => http.expectOne(jobUrl));
      expect(requestElevation).toHaveBeenCalledOnce();
      retried.flush({ error: 'not_found' }, { status: 404, statusText: 'Not Found' });
      await settle();
      expect(jobs.get('media')).toBeNull();
    });

    it('schließt eine Vorschau beim Wechsel des angemeldeten Benutzers', async () => {
      await open();
      btn('preview').click();
      http.expectOne(previewUrl).flush(plan());
      await vi.waitFor(() => expect(document.querySelector('app-stack-preview-dialog')).not.toBeNull());
      user.set('other-user');
      await vi.waitFor(() => expect(document.querySelector('app-stack-preview-dialog')).toBeNull());
      expect(area().value).toBe('');
    });
  });

  describe('Verlassen (CanDeactivate, beforeunload)', () => {
    let dialog: ReturnType<typeof vi.spyOn>;
    let answer: boolean;

    beforeEach(async () => {
      answer = false;
      dialog = vi.spyOn(TestBed.inject(MatDialog), 'open').mockImplementation(() => ({ afterClosed: () => of(answer) }) as never);
      await open();
    });

    it('ohne Änderungen ohne Rückfrage', () => {
      expect(fixture.componentInstance.canLeave('/stacks')).toBe(true);
      const event = new Event('beforeunload', { cancelable: true });
      window.dispatchEvent(event);
      expect(event.defaultPrevented).toBe(false);
    });

    it('mit Änderungen: Rückfrage mit stacks.leave.*, beforeunload hält auf', async () => {
      type(MEDIA_YAML + 'x: 1\n');
      await expect(fixture.componentInstance.canLeave('/stacks')).resolves.toBe(false);
      expect(dialog.mock.calls[0][1]).toMatchObject({
        data: { title: t['stacks.leave.title'], body: t['stacks.leave.body'], stayLabel: t['stacks.leave.stay'], leaveLabel: t['stacks.leave.discard'] },
      });
      answer = true;
      await expect(fixture.componentInstance.canLeave('/stacks')).resolves.toBe(true);
      const event = new Event('beforeunload', { cancelable: true });
      window.dispatchEvent(event);
      expect(event.defaultPrevented).toBe(true);
    });

    it('Sitzungsende (Ziel /login) ohne Rückfrage', () => {
      type(MEDIA_YAML + 'x: 1\n');
      expect(fixture.componentInstance.canLeave('/login')).toBe(true);
      expect(dialog).not.toHaveBeenCalled();
    });

    it('Benutzerwechsel: Text sofort geleert, zurück zur Liste', async () => {
      type(MEDIA_YAML + 'x: 1\n');
      user.set('other');
      await settle();
      expect(area().value).toBe('');
      expect(TestBed.inject(Router).navigateByUrl).toHaveBeenCalledWith('/stacks');
    });
  });

  describe('E5: Entwurf nur im Komponentenspeicher', () => {
    it('nichts in Storage, URL, history.state oder Titel; beim Zerstören geleert', async () => {
      const setItem = vi.spyOn(Storage.prototype, 'setItem');
      const push = vi.spyOn(history, 'pushState');
      const replace = vi.spyOn(history, 'replaceState');
      const urlBefore = location.href;
      await open();
      type(MEDIA_YAML.replace(SECRET, SECRET + '-neu'));
      btn('check').click();
      http.expectOne('/api/docker/stacks/media/validate').flush({ valid: true, findings: [], missingImages: [] });
      await settle();
      expect(setItem).not.toHaveBeenCalled();
      expect(push).not.toHaveBeenCalled();
      expect(replace).not.toHaveBeenCalled();
      expect(location.href).toBe(urlBefore);
      expect(JSON.stringify(history.state ?? null)).not.toContain(SECRET);
      expect(TestBed.inject(Title).getTitle()).not.toContain(SECRET);
      for (const call of navigate.mock.calls) expect(JSON.stringify(call)).not.toContain(SECRET);
      const ta = area();
      fixture.destroy();
      expect(ta.value).toBe('');
      setItem.mockRestore();
    });
  });

  describe('Neuanlage (/stacks/new)', () => {
    beforeEach(async () => {
      routeData = { mode: 'create' };
      fixture = TestBed.createComponent(StackEditor);
      el = fixture.nativeElement;
      fixture.detectChanges();
      http.expectOne({ method: 'GET', url: '/api/docker/stacks' }).flush(LIST);
      await settle();
    });

    const name = () => el.querySelector<HTMLInputElement>('#stack-name')!;
    function setName(value: string) {
      name().value = value;
      name().dispatchEvent(new Event('input'));
      name().dispatchEvent(new Event('blur'));
      fixture.detectChanges();
    }
    const nameError = () => el.querySelector('#stack-name-err')?.textContent?.trim() ?? '';

    it('Gerüst, Fokus aufs Namensfeld, keine Vorschau', () => {
      expect(area().value).toBe(SCAFFOLD);
      expect(document.activeElement).toBe(name());
      expect(btn('preview')).toBeNull();
      expect(fixture.componentInstance.canLeave('/stacks')).toBe(true);
      expect(TestBed.inject(Title).getTitle()).toBe(fmt('stacks.docTitle', { title: t['stacks.new.title'] }));
    });

    it.each([
      ['new', 'stacks.validation.name.reserved'],
      ['Media', 'stacks.validation.name.format'],
      ['media', 'errors.stack_exists'],
      ['nextcloud', 'errors.stack_name_foreign'],
    ])('Name %j → %s, Prüfen gesperrt', (value, message) => {
      setName(value);
      expect(nameError()).toBe(t[message]);
      expect(name().getAttribute('aria-invalid')).toBe('true');
      expect(btn('check').getAttribute('aria-disabled')).toBe('true');
      expect(el.querySelector(`#${btn('check').getAttribute('aria-describedby')}`)!.textContent).toBe(t['stacks.new.nameFirst']);
    });

    it('Anlegen ohne Namen: Fehler am Feld, keine Anfrage', async () => {
      btn('save').click();
      await settle();
      http.expectNone({ method: 'PUT' });
      expect(nameError()).toBe(t['form.required']);
      expect(document.activeElement).toBe(name());
    });

    it('Anlegen: PUT mit leerer baseRevision, danach zum Editor; im State nur Befunde, nie YAML', async () => {
      setName('web');
      type(SCAFFOLD.replace('""', `"nginx:1" # ${SECRET}`));
      btn('save').click();
      const req = http.expectOne({ method: 'PUT', url: '/api/docker/stacks/web' });
      expect(req.request.body.baseRevision).toBe('');
      const findings = [{ code: 'invalid_value', path: 'services.app.image', line: 4, column: 12, service: 'app' }];
      req.flush({ revision: REV_A, findings });
      await settle();
      expect(navigate).toHaveBeenCalledWith(['/stacks', 'web'], { replaceUrl: true, state: { created: true, findings } });
      expect(JSON.stringify(navigate.mock.calls)).not.toContain(SECRET);
      expect(fixture.componentInstance.canLeave('/stacks/web')).toBe(true);
    });

    it('stack_exists vom Server: Fehler am Namensfeld, bis der Name geändert wird', async () => {
      setName('fresh');
      btn('save').click();
      http.expectOne({ method: 'PUT', url: '/api/docker/stacks/fresh' }).flush({ error: 'stack_exists' }, { status: 409, statusText: 'Conflict' });
      await settle();
      expect(nameError()).toBe(t['errors.stack_exists']);
      setName('fresh2');
      expect(nameError()).toBe('');
    });

    it('Prüfen mit gültigem Namen nutzt den Namen der Eingabe', () => {
      setName('web');
      btn('check').click();
      http.expectOne({ method: 'POST', url: '/api/docker/stacks/web/validate' }).flush({ valid: true, findings: [], missingImages: [] });
    });

    it('geänderter Name zählt als ungespeichert', async () => {
      vi.spyOn(TestBed.inject(MatDialog), 'open').mockImplementation(() => ({ afterClosed: () => of(false) }) as never);
      setName('web');
      await expect(fixture.componentInstance.canLeave('/stacks')).resolves.toBe(false);
    });
  });
});
