import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import de from '../../../i18n/de.json';
import { ContainerInfo } from '../../core/api/api.service';
import { composeList } from '../../core/api/compose.fixtures';
import { AuthService } from '../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { ConfirmService } from '../../shared/confirm-dialog/confirm.service';
import { CONTAINERS_REFRESH_MS, Containers, containerActionPreview } from './containers';
import { EditAvailability } from './edit-availability';
import { RemoveLauncher, RemoveOutcome } from './remove/remove-launcher';

describe('Containers', () => {
  let fixture: ComponentFixture<Containers>;
  let ctrl: HttpTestingController;
  let ask: ReturnType<typeof vi.fn>;
  let removeOpen: ReturnType<typeof vi.fn<(t: unknown) => Promise<RemoveOutcome>>>;
  let el: HTMLElement;

  const running: ContainerInfo = { id: 'abc123', names: ['web'], image: 'nginx:1.27', state: 'running', status: 'Up 2 hours', ports: [] };
  const stopped: ContainerInfo = { ...running, id: 'def456', names: ['db'], state: 'exited', status: 'Exited (0)' };
  const menuTrigger = (name: string) => el.querySelector<HTMLButtonElement>(
    `button[aria-label="${de['containers.menuLabel'].replace('{name}', name)}"]`,
  )!;
  const menuAction = (action: 'Start' | 'Stop' | 'Restart', name: string) => {
    menuTrigger(name).click();
    fixture.detectChanges();
    const label = de[`containers.aria${action}`].replace('{name}', name);
    const item = document.querySelector<HTMLButtonElement>(`[role="menuitem"][aria-label="${label}"]`)!;
    expect(item.querySelector('svg')).not.toBeNull();
    item.click();
    fixture.detectChanges();
  };

  beforeEach(async () => {
    ask = vi.fn(async () => false);
    removeOpen = vi.fn(async () => ({ kind: 'cancelled' }) as RemoveOutcome);
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: ConfirmService, useValue: { ask } },
        { provide: RemoveLauncher, useValue: { open: removeOpen } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    ctrl = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(Containers);
    el = fixture.nativeElement;
    await settle();
    ctrl.expectOne('/api/docker/containers').flush([running, stopped]);
    ctrl.expectOne('/api/docker/compose').flush(composeList());
    // Offene Anfragen zählen für `whenStable()`; ohne Stand keine Update-Zeilen.
    ctrl.expectOne('/api/docker/updates').flush({ enabled: false, reason: 'registries_not_set', running: false, containers: [] });
    await settle();
    ctrl.expectOne('/api/docker/containers/abc123/stats').flush({ cpuPercent: 1, memUsageBytes: 1048576, memLimitBytes: 0 });
    await settle();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
    fixture.destroy(); // stoppt das Refresh-Intervall
    ctrl.match('/api/docker/updates'); // Update-Check: eigene Tests in update.spec.ts
    ctrl.verify();
  });

  /** Effekte (httpResource) laufen lassen und rendern. */
  async function settle() {
    // Nicht `whenStable()`: offene httpResource-Ladevorgänge zählen als Pending Task.
    for (let i = 0; i < 3; i++) {
      TestBed.tick();
      await new Promise((r) => setTimeout(r, 0));
    }
    fixture.detectChanges();
  }
  const alertRegion = () => el.querySelector('[role="alert"]')!;
  const failingAction = async () => {
    menuAction('Start', 'db');
    await vi.waitFor(() => ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/def456/start' })
      .flush({ error: 'docker_error' }, { status: 502, statusText: 'Bad Gateway' }));
    await vi.waitFor(() => { fixture.detectChanges(); expect(alertRegion().textContent).toContain(de['errors.docker_error']); });
  };

  it('verlinkt bekannte Stack-Projekte und kennzeichnet fremde Projekte', async () => {
    const list = (fixture.componentInstance as unknown as { list: { reload(): boolean } }).list;
    list.reload();
    await settle();
    ctrl.expectOne('/api/docker/containers').flush([
      { ...running, composeProject: 'media' }, { ...stopped, composeProject: 'proxy' },
    ]);
    await settle();
    ctrl.expectOne('/api/docker/containers/abc123/stats').flush({ cpuPercent: 0, memUsageBytes: 0, memLimitBytes: 0 });
    await settle();

    expect(el.querySelector('.stack a')?.getAttribute('href')).toBe('/stacks/media');
    expect(el.querySelectorAll('.stack')[1].textContent).toContain(de['stacks.integration.unmanaged']);
    menuTrigger('web').click();
    fixture.detectChanges();
    const editor = document.querySelector<HTMLAnchorElement>('[role="menuitem"][data-action="edit"]');
    expect(editor?.getAttribute('href')).toMatch(/^\/stacks\/media(?:\?|$)/);
  });

  it('zeigt schnelle Messwerte trotz eines offenen Stats-Abrufs und eines neuen Listenstands', async () => {
    const list = (fixture.componentInstance as unknown as { list: { reload(): boolean } }).list;
    const another = { ...running, id: 'another', names: ['another'] };
    list.reload();
    await settle();
    ctrl.expectOne('/api/docker/containers').flush([running, another]);
    await settle();
    const slow = ctrl.expectOne('/api/docker/containers/another/stats');
    ctrl.expectOne('/api/docker/containers/abc123/stats').flush({
      cpuPercent: 12, memUsageBytes: 1048576, memLimitBytes: 0,
    });
    await settle();
    expect(el.querySelector('.metric .cpu')?.textContent).toContain('12');
    expect(el.querySelector('.metric .ram')?.textContent).toContain('MiB');

    list.reload();
    await settle();
    ctrl.expectOne('/api/docker/containers').flush([running, another]);
    await settle();
    ctrl.expectNone((request) => request.url.endsWith('/stats'));
    expect(slow.cancelled).toBe(false);
    slow.flush({ cpuPercent: 7, memUsageBytes: 2048, memLimitBytes: 0 });
    await settle();
    expect(el.querySelectorAll('.metric .cpu')).toHaveLength(2);
  });

  it('Stoppen fragt nach und ruft bei Abbruch die API nicht auf', async () => {
    menuAction('Stop', 'web');
    await vi.waitFor(() => expect(ask).toHaveBeenCalledOnce());
    await fixture.whenStable();
    expect(ask.mock.calls[0][0]).toEqual({
      title: de['confirm.stopTitle'].replace('{name}', 'web'),
      body: de['confirm.stopBody'],
      name: 'web',
      previewCommands: ['POST /containers/abc123/stop'],
      previewNote: de['confirm.stopPreviewNote'],
      submitLabel: de['confirm.stopSubmit'],
    });
    ctrl.expectNone((r) => r.method === 'POST');
    expect(menuTrigger('web').getAttribute('aria-expanded')).toBe('false');
  });

  it('zeigt einen Fehler, wenn der Bestätigungsdialog nicht geladen werden kann', async () => {
    ask.mockRejectedValueOnce(new Error('chunk load failed'));
    menuAction('Stop', 'web');
    await vi.waitFor(() => { fixture.detectChanges(); expect(alertRegion().textContent).toContain(de['errors.unknown']); });
    ctrl.expectNone((r) => r.method === 'POST');
    expect(menuTrigger('web').getAttribute('aria-expanded')).toBe('false');
  });

  it('Neu starten nach Bestätigung ruft die API auf', async () => {
    ask.mockResolvedValueOnce(true);
    menuAction('Restart', 'web');
    await vi.waitFor(() => ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/abc123/restart' }).flush(null));
    expect(ask.mock.calls[0][0].submitLabel).toBe(de['confirm.restartSubmit']);
    await vi.waitFor(() => { TestBed.tick(); ctrl.expectOne('/api/docker/containers').flush([running, stopped]); });
    await vi.waitFor(() => { TestBed.tick(); ctrl.expectOne('/api/docker/containers/abc123/stats').flush({ cpuPercent: 1, memUsageBytes: 1, memLimitBytes: 0 }); });
  });

  it('Starten braucht keine Bestätigung', async () => {
    menuAction('Start', 'db');
    ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/def456/start' }).flush(null);
    expect(ask).not.toHaveBeenCalled();
    await vi.waitFor(() => { TestBed.tick(); ctrl.expectOne('/api/docker/containers').flush([]); });
  });

  describe('geprüfter Start (image-pull §10)', () => {
    const statusRegion = () => el.querySelectorAll('[role="status"]')[0];
    const flushRefresh = async () => {
      await vi.waitFor(() => { TestBed.tick(); ctrl.expectOne('/api/docker/containers').flush([running, stopped]); });
      await vi.waitFor(() => { TestBed.tick(); ctrl.expectOne('/api/docker/containers/abc123/stats').flush({ cpuPercent: 1, memUsageBytes: 1, memLimitBytes: 0 }); });
    };

    it('200 unverified: Warnhinweis in der Statusregion, schließbar', async () => {
      menuAction('Start', 'db');
      ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/def456/start' }).flush({ result: 'unverified' });
      const notice = de['containers.startUnverified'].replace('{name}', 'db');
      await vi.waitFor(() => { fixture.detectChanges(); expect(statusRegion().textContent).toContain(notice); });
      expect(alertRegion().textContent?.trim()).toBe('');
      await flushRefresh();
      statusRegion().querySelector<HTMLButtonElement>('[data-unverified] button')!.click();
      fixture.detectChanges();
      expect(statusRegion().textContent).not.toContain(notice);
    });

    it('422 policy_violation: „Start verweigert“ mit Befunden, unbekannte Codes generisch', async () => {
      menuAction('Start', 'db');
      ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/def456/start' }).flush({
        error: 'policy_violation',
        violations: [{ code: 'bind_identity_mismatch', path: 'mounts[0].source' }, { code: '<script>', path: 'x' }, { code: 'neu_unbekannt' }],
      }, { status: 422, statusText: 'Unprocessable' });
      await vi.waitFor(() => { fixture.detectChanges(); expect(alertRegion().textContent).toContain(de['containers.startRefused']); });
      const items = [...alertRegion().querySelectorAll('[data-violations] li')].map((li) => li.textContent);
      expect(items).toEqual([de['edit.validation.mount.bind.identityMismatch'], de['form.invalid']]);
      expect(alertRegion().textContent).not.toContain('bind_identity_mismatch');
    });

    it.each([
      [422, 'edit_unsupported', 'containers.startUnsupported'],
      [503, 'start_check_unavailable', 'errors.start_check_unavailable'],
      [409, 'busy', 'errors.busy'],
      [409, 'edit_in_progress', 'errors.edit_in_progress'],
    ])('%i %s → eigener Text', async (status, error, key) => {
      menuAction('Start', 'db');
      ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/def456/start' }).flush({ error }, { status, statusText: 'x' });
      await vi.waitFor(() => { fixture.detectChanges(); expect(alertRegion().textContent).toContain(de[key as keyof typeof de]); });
      expect(alertRegion().querySelector('[data-violations]')).toBeNull();
    });

    it('422 edit_unsupported mit restart_stop_timeout beim Neustart: eigener Text', async () => {
      ask.mockResolvedValueOnce(true);
      menuAction('Restart', 'web');
      await vi.waitFor(() => ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/abc123/restart' }).flush({
        error: 'edit_unsupported', violations: [{ code: 'restart_stop_timeout', path: 'stopTimeoutSeconds' }],
      }, { status: 422, statusText: 'x' }));
      await vi.waitFor(() => { fixture.detectChanges(); expect(alertRegion().textContent).toContain(de['containers.restartStopTimeout']); });
      expect(alertRegion().textContent).not.toContain(de['containers.startUnsupported']);
    });
  });

  it('zeigt den Update-Status je Zeile, bei ausgeschaltetem Check nur den Hinweis', async () => {
    const updates = (enabled: boolean) => ({
      enabled, reason: enabled ? '' : 'registries_not_set', running: false,
      containers: [{
        id: 'abc123', name: 'web', stack: '', service: '', ref: 'docker.io/library/nginx:1.27', status: 'update_available',
        code: '', managed: true, hints: [], remoteDigest: '',
      }],
    });
    const view = fixture.componentInstance as unknown as { updates: { reload(): void }; canElevate: () => boolean };
    view.canElevate = () => true;
    view.updates.reload();
    await settle();
    ctrl.expectOne('/api/docker/updates').flush(updates(true));
    await settle();
    expect(el.querySelectorAll('app-update-status')).toHaveLength(1);
    expect(el.querySelector('tbody td:nth-child(2)')?.textContent).toContain(de['updates.status.update_available']);
    view.updates.reload();
    await settle();
    ctrl.expectOne('/api/docker/updates').flush(updates(false));
    await settle();
    expect(el.querySelector('app-update-status')).toBeNull();
    expect(el.querySelector('[data-updates-off]')?.textContent).toContain(de['updates.off.registries_not_set']);
  });

  it('Compose-Dienst: „Aktualisieren“ fordert Verwaltungszugriff an und übergibt den Dienst an die Stack-Seite', async () => {
    const view = fixture.componentInstance as unknown as { updates: { reload(): void }; canElevate: () => boolean };
    view.canElevate = () => true;
    const elevate = vi.spyOn(TestBed.inject(AuthService), 'requestElevation').mockResolvedValue(true);
    const navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
    view.updates.reload();
    await settle();
    ctrl.expectOne('/api/docker/updates').flush({
      enabled: true, reason: '', running: false,
      containers: [{
        id: 'abc123', name: 'web', stack: 'media', service: 'app', compose: true, ref: 'docker.io/library/nginx:1.27',
        status: 'update_available', code: '', managed: true, hints: [], remoteDigest: '',
      }],
    });
    await settle();
    el.querySelector<HTMLButtonElement>('[data-action="update"]')!.click();
    await settle();
    expect(elevate).toHaveBeenCalledOnce();
    expect(navigate).toHaveBeenCalledWith(['/stacks', 'media'], { state: { composeUpdate: ['app'] } });
  });

  it('zeigt einen laufenden Container mit null für Namen und Ports und verwendet seine ID für Aktionen', async () => {
    fixture.destroy();
    fixture = TestBed.createComponent(Containers);
    el = fixture.nativeElement;
    await settle();
    ctrl.expectOne('/api/docker/compose').flush(null, { status: 503, statusText: 'Unavailable' });
    ctrl.expectOne('/api/docker/containers').flush([{
      ...running, names: null, ports: null, composeProject: 'proxy', status: 'Up 2 hours (healthy)',
      networks: [{ name: 'proxy-net', ip: '172.20.0.2', mac: '02:42:ac:14:00:02' }],
    }]);
    await settle();
    ctrl.expectOne('/api/docker/containers/abc123/stats').flush({ cpuPercent: 1, memUsageBytes: 1, memLimitBytes: 0 });
    await settle();

    const cells = el.querySelectorAll('tbody td');
    expect(cells[0].textContent).toContain(running.id);
    expect(cells[0].querySelector('.image')?.textContent).toBe(running.image);
    expect(cells[1].textContent).toContain('1.27');
    expect(cells[1].textContent?.trim()).toBe('1.27'); // ohne Update-Stand keine Zeile
    expect(cells[2].textContent?.trim()).toBe('proxy');
    expect(cells[0].textContent).toContain(de['containers.started']);
    expect(cells[0].querySelector('[role="img"]')?.getAttribute('title')).toBe(de['containers.healthy']);
    expect(cells[3].textContent).toBe('proxy-net');
    expect(cells[4].textContent).toContain('172.20.0.2');
    expect(cells[4].textContent).toContain('02:42:ac:14:00:02');
    expect(cells[5].textContent).toBe('');
    expect(cells[6].querySelector('[role="meter"]')?.getAttribute('aria-valuenow')).toBe('1');
    expect(cells[6].querySelector('.ram')?.textContent).toContain('B');
    expect(menuTrigger(running.id).textContent?.trim()).toBe('AB');
    menuAction('Stop', running.id);
    await vi.waitFor(() => expect(ask).toHaveBeenCalledWith(expect.objectContaining({
      name: running.id,
      title: de['confirm.stopTitle'].replace('{name}', running.id),
    })));
  });

  it('zeigt den Ladestatus bis zum ersten Ergebnis und dann den Leerzustand', async () => {
    fixture.destroy();
    fixture = TestBed.createComponent(Containers);
    await settle();
    ctrl.expectOne('/api/docker/compose').flush(composeList());
    const page: HTMLElement = fixture.nativeElement;
    const status = page.querySelector('[role="status"]');
    expect(status?.textContent).toContain(de['common.loading']);
    expect(page.textContent).not.toContain(de['containers.empty']);

    ctrl.expectOne('/api/docker/containers').flush([]);
    await settle();
    expect(status?.textContent?.trim()).toBe('');
    expect(page.textContent).toContain(de['containers.empty']);
  });

  describe('Fehlerregion', () => {
    it('ist immer im DOM und anfangs leer', () => {
      expect(alertRegion()).not.toBeNull();
      expect(alertRegion().textContent?.trim()).toBe('');
    });

    it('Aktionsfehler übersteht den periodischen Refresh', async () => {
      await failingAction();
      (fixture.componentInstance as unknown as { list: { reload(): boolean } }).list.reload();
      await settle();
      ctrl.expectOne('/api/docker/containers').flush([running, stopped]);
      await settle();
      ctrl.expectOne('/api/docker/containers/abc123/stats').flush({ cpuPercent: 1, memUsageBytes: 1, memLimitBytes: 0 });
      await settle();
      expect(alertRegion().textContent).toContain(de['errors.docker_error']);
    });

    it('Aktionsfehler übersteht den Refresh über das Intervall', async () => {
      vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
      fixture.destroy();
      fixture = TestBed.createComponent(Containers);
      el = fixture.nativeElement;
      await settle();
      ctrl.expectOne('/api/docker/compose').flush(composeList());
      ctrl.expectOne('/api/docker/containers').flush([running, stopped]);
      await settle();
      ctrl.expectOne('/api/docker/containers/abc123/stats').flush({ cpuPercent: 1, memUsageBytes: 1, memLimitBytes: 0 });
      await settle();
      await failingAction();
      vi.advanceTimersByTime(CONTAINERS_REFRESH_MS);
      await settle();
      ctrl.expectOne('/api/docker/containers').flush([running, stopped]);
      await settle();
      ctrl.expectOne('/api/docker/containers/abc123/stats').flush({ cpuPercent: 1, memUsageBytes: 1, memLimitBytes: 0 });
      await settle();
      expect(alertRegion().textContent).toContain(de['errors.docker_error']);
    });

    it('„Meldung schließen“ leert die Meldung', async () => {
      await failingAction();
      [...alertRegion().querySelectorAll('button')].find((b) => b.textContent === de['containers.dismissError'])!.click();
      fixture.detectChanges();
      expect(alertRegion().textContent?.trim()).toBe('');
    });

    it('eine erfolgreiche Folgeaktion leert die Meldung', async () => {
      await failingAction();
      menuAction('Start', 'db');
      await vi.waitFor(() => ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/def456/start' }).flush(null));
      await vi.waitFor(() => { fixture.detectChanges(); expect(alertRegion().textContent).not.toContain(de['errors.docker_error']); });
      await vi.waitFor(() => { TestBed.tick(); ctrl.expectOne('/api/docker/containers').flush([running, stopped]); });
      await vi.waitFor(() => { TestBed.tick(); ctrl.expectOne('/api/docker/containers/abc123/stats').flush({ cpuPercent: 1, memUsageBytes: 1, memLimitBytes: 0 }); });
    });

    it('Ladefehler steht in der Region, Liste bleibt, erfolgreicher Refresh räumt ihn weg', async () => {
      const list = (fixture.componentInstance as unknown as { list: { reload(): boolean } }).list;
      list.reload();
      await settle();
      ctrl.expectOne('/api/docker/containers').flush({ error: 'docker_unavailable' }, { status: 503, statusText: 'Service Unavailable' });
      await settle();
      expect(alertRegion().textContent).toContain(de['errors.docker_unavailable']);
      expect(el.textContent).toContain('web'); // letzte bekannte Liste bleibt
      list.reload();
      await settle();
      expect(alertRegion().textContent).toContain(de['errors.docker_unavailable']); // während des Ladens kein Flackern
      ctrl.expectOne('/api/docker/containers').flush([running, stopped]);
      await settle();
      ctrl.expectOne('/api/docker/containers/abc123/stats').flush({ cpuPercent: 1, memUsageBytes: 1, memLimitBytes: 0 });
      await settle();
      expect(alertRegion().textContent?.trim()).toBe('');
    });
  });

  it('Vorschau entspricht dem Docker-Engine-Aufruf von dockpitd', () => {
    expect(containerActionPreview(running, 'stop')).toEqual(['POST /containers/abc123/stop']);
    expect(containerActionPreview(running, 'restart')).toEqual(['POST /containers/abc123/restart']);
  });

  describe('Bearbeiten', () => {
    /** Menü des Containers öffnen und den Eintrag „Bearbeiten“ (bzw. Variante) liefern. */
    function editItem(name: string): HTMLButtonElement {
      menuTrigger(name).click();
      fixture.detectChanges();
      return [...document.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')]
        .find((item) => item.textContent!.includes(de['containers.edit'].split(' ')[0]))!;
    }

    it('navigiert zur Bearbeitungsseite statt einen Dialog zu öffnen', async () => {
      const navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
      const item = editItem('web');
      expect(item.textContent!.trim()).toBe(de['containers.edit']);
      item.click();
      await vi.waitFor(() => expect(navigate).toHaveBeenCalledWith(['/containers', 'abc123', 'edit']));
      expect(document.querySelector('mat-dialog-container')).toBeNull();
    });

    it('Seite nicht ladbar: Meldung in der Liste', async () => {
      vi.spyOn(TestBed.inject(Router), 'navigate').mockRejectedValue(new Error('chunk'));
      editItem('web').click();
      await vi.waitFor(() => { fixture.detectChanges(); expect(alertRegion().textContent).toContain(de['errors.unknown']); });
    });

    it.each([
      ['Bearbeitung fehlt (503)', (a: EditAvailability) => a.unavailable.set(true)],
      ['Container nicht unterstützt (501)', (a: EditAvailability) => a.markUnsupported('abc123')],
    ])('%s: Eintrag gesperrt', (_, mark) => {
      const navigate = vi.spyOn(TestBed.inject(Router), 'navigate');
      mark(TestBed.inject(EditAvailability));
      fixture.detectChanges();
      const item = editItem('web');
      expect(item.textContent!.trim()).toBe(de['containers.editUnavailable']);
      // disabledInteractive: fokussierbar, als gesperrt angesagt, Klick ohne Wirkung.
      expect(item.getAttribute('aria-disabled')).toBe('true');
      expect(item.disabled).toBe(false);
      item.click();
      expect(navigate).not.toHaveBeenCalled();
    });
  });

  describe('Anlegen und Duplizieren', () => {
    function duplicateItem(name: string): HTMLButtonElement {
      menuTrigger(name).click();
      fixture.detectChanges();
      return document.querySelector<HTMLButtonElement>('[role="menuitem"][data-action="duplicate"]')!;
    }

    it('„Neu“ ist ein Link auf /containers/new mit zugänglichem Namen (kein gesperrter Button mehr)', () => {
      const link = el.querySelector<HTMLAnchorElement>('.page-head a[data-action="create"]')!;
      expect(link.textContent!.trim()).toBe(de['containers.new']);
      expect(link.getAttribute('aria-label')).toBe(de['containers.newAria']);
      expect(link.getAttribute('href')).toBe('/containers/new');
      expect(el.querySelector('.page-head button')).toBeNull();
    });

    it('„Duplizieren“ öffnet die Anlegen-Seite mit der Vorlage', async () => {
      const navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
      const item = duplicateItem('web');
      expect(item.textContent!.trim()).toBe(de['containers.duplicate']);
      expect(item.disabled).toBe(false);
      item.click();
      await vi.waitFor(() => expect(navigate).toHaveBeenCalledWith(['/containers/new'], { queryParams: { from: 'abc123' } }));
    });

    it('Compose-Container: Duplizieren gesperrt mit Begründung', async () => {
      const list = (fixture.componentInstance as unknown as { list: { reload(): boolean } }).list;
      list.reload();
      await settle();
      ctrl.expectOne('/api/docker/containers').flush([{ ...running, composeProject: 'proxy' }, stopped]);
      await settle();
      ctrl.match('/api/docker/containers/abc123/stats').forEach((r) => r.flush({ cpuPercent: 1, memUsageBytes: 1, memLimitBytes: 0 }));
      await settle();
      const navigate = vi.spyOn(TestBed.inject(Router), 'navigate');
      const item = duplicateItem('web');
      expect(item.textContent!.trim()).toBe(de['containers.duplicateCompose']);
      expect(item.getAttribute('aria-disabled')).toBe('true');
      item.click();
      expect(navigate).not.toHaveBeenCalled();
    });

    it('Bearbeitung nicht verfügbar: Duplizieren ebenfalls gesperrt', () => {
      TestBed.inject(EditAvailability).markUnsupported('abc123');
      fixture.detectChanges();
      const item = duplicateItem('web');
      expect(item.textContent!.trim()).toBe(de['containers.duplicateUnavailable']);
      expect(item.getAttribute('aria-disabled')).toBe('true');
    });

    it('Bearbeitung fehlt (503): „Neu“ gesperrt, aber fokussierbar, mit sichtbarem Grund', () => {
      TestBed.inject(EditAvailability).unavailable.set(true);
      fixture.detectChanges();
      expect(el.querySelector('.page-head a[data-action="create"]')).toBeNull();
      const btn = el.querySelector<HTMLButtonElement>('.page-head button[data-action="create"]')!;
      expect(btn.getAttribute('aria-disabled')).toBe('true');
      expect(btn.getAttribute('aria-label')).toBe(de['containers.newAria']);
      expect(btn.getAttribute('aria-describedby')).toBe('container-create-hint');
      expect(el.querySelector('#container-create-hint')!.textContent!.trim()).toBe(de['containers.newUnavailable']);
    });

    it('nach dem Anlegen: Erfolgsmeldung aus dem Router-State in der Statusregion', async () => {
      const router = TestBed.inject(Router);
      vi.spyOn(router, 'currentNavigation').mockReturnValue({ extras: { state: { created: 'neu-2' } } } as never);
      fixture.destroy();
      fixture = TestBed.createComponent(Containers);
      el = fixture.nativeElement;
      await settle();
      ctrl.expectOne('/api/docker/compose').flush(composeList());
      ctrl.expectOne('/api/docker/containers').flush([stopped]);
      await settle();
      expect(el.querySelector('[role="status"] [data-created]')!.textContent!.trim())
        .toBe(de['containers.createdNotice'].replace('{name}', 'neu-2'));
    });

    it('Router-State mit ungültigem Namen: keine Meldung', async () => {
      vi.spyOn(TestBed.inject(Router), 'currentNavigation').mockReturnValue({ extras: { state: { created: '<b>x</b>' } } } as never);
      fixture.destroy();
      fixture = TestBed.createComponent(Containers);
      el = fixture.nativeElement;
      await settle();
      ctrl.expectOne('/api/docker/compose').flush(composeList());
      ctrl.expectOne('/api/docker/containers').flush([stopped]);
      await settle();
      expect(el.querySelector('[data-created]')).toBeNull();
    });
  });

  describe('Entfernen', () => {
    function removeItem(name: string): HTMLButtonElement {
      menuTrigger(name).click();
      fixture.detectChanges();
      return document.querySelector<HTMLButtonElement>('[role="menuitem"][data-action="remove"]')!;
    }
    const statusRegion = () => el.querySelector('[role="status"]')!;
    const reloadList = async (rows: ContainerInfo[]) => {
      await settle();
      ctrl.expectOne('/api/docker/containers').flush(rows);
      await settle();
      ctrl.match((r) => r.url.endsWith('/stats')).forEach((r) => r.flush({ cpuPercent: 1, memUsageBytes: 1, memLimitBytes: 0 }));
    };

    it('laufender Container: gesperrt mit Hinweis, Klick ohne Wirkung', () => {
      const item = removeItem('web');
      expect(item.textContent!.trim()).toBe(de['containers.removeRunning']);
      expect(item.getAttribute('aria-disabled')).toBe('true');
      item.click();
      expect(removeOpen).not.toHaveBeenCalled();
    });

    it('Compose-Container: gesperrt mit Hinweis auf den Stack', async () => {
      const list = (fixture.componentInstance as unknown as { list: { reload(): boolean } }).list;
      list.reload();
      await reloadList([running, { ...stopped, composeProject: 'media' }]);
      const item = removeItem('db');
      expect(item.textContent!.trim()).toBe(de['containers.removeCompose']);
      expect(item.getAttribute('aria-disabled')).toBe('true');
      item.click();
      expect(removeOpen).not.toHaveBeenCalled();
    });

    it('gestoppter Container: öffnet den Ablauf; Erfolg → Meldung und Liste neu laden', async () => {
      removeOpen.mockResolvedValue({ kind: 'removed', name: 'db' });
      const item = removeItem('db');
      expect(item.textContent!.trim()).toBe(de['containers.remove']);
      expect(item.disabled).toBe(false);
      item.click();
      await vi.waitFor(() => expect(removeOpen).toHaveBeenCalledWith({ id: 'def456', name: 'db', canStop: true }));
      await reloadList([running]);
      expect(statusRegion().querySelector('[data-removed]')!.textContent).toContain(
        de['containers.removedNotice'].replace('{name}', 'db'));
      // D-13: Zeile weg, Fokus auf der Seitenüberschrift.
      await vi.waitFor(() => expect(document.activeElement).toBe(el.querySelector('h2#containers-title')));
      expect(el.querySelector('h2#containers-title')!.getAttribute('tabindex')).toBe('-1');
    });

    it('aktiver Eintrag: Trennlinie davor und Warnfarbe-Klasse', () => {
      const item = removeItem('db');
      expect(item.previousElementSibling?.getAttribute('role')).toBe('separator');
      expect(item.classList).toContain('remove-item');
      expect(item.getAttribute('aria-disabled')).not.toBe('true');
    });

    it('Vorschau verweigert (remove_refused): Text in der Fehlerregion, kein Neuladen', async () => {
      removeOpen.mockResolvedValue({ kind: 'failed', text: 'Dieser Container gehört zum Stack „media“.' });
      removeItem('db').click();
      await vi.waitFor(() => { fixture.detectChanges(); expect(alertRegion().textContent).toContain('Stack „media“'); });
      ctrl.expectNone('/api/docker/containers');
    });

    it('Ausgang unklar (remove_timeout): Hinweis und Liste neu laden', async () => {
      removeOpen.mockResolvedValue({ kind: 'uncertain', text: de['remove.error.remove_timeout'] });
      removeItem('db').click();
      await vi.waitFor(() => expect(removeOpen).toHaveBeenCalled());
      await reloadList([running, stopped]);
      expect(statusRegion().querySelector('[data-unverified]')!.textContent).toContain(de['remove.error.remove_timeout']);
    });

    it('Container schon weg: Meldung und Liste neu laden', async () => {
      removeOpen.mockResolvedValue({ kind: 'gone', text: de['remove.error.not_found'] });
      removeItem('db').click();
      await vi.waitFor(() => expect(removeOpen).toHaveBeenCalled());
      await reloadList([running]);
      expect(alertRegion().textContent).toContain(de['remove.error.not_found']);
    });

    it('„Container stoppen“ aus dem Dialog startet die Stopp-Bestätigung (kein automatisches Stoppen)', async () => {
      removeOpen.mockResolvedValue({ kind: 'stop' });
      removeItem('db').click();
      await vi.waitFor(() => expect(ask).toHaveBeenCalledWith(expect.objectContaining({ name: 'db' })));
      ctrl.expectNone('/api/docker/containers/def456/stop');
    });

    it('Dialog-Chunk nicht ladbar: Meldung in der Liste', async () => {
      removeOpen.mockRejectedValue(new Error('chunk'));
      removeItem('db').click();
      await vi.waitFor(() => { fixture.detectChanges(); expect(alertRegion().textContent).toContain(de['errors.unknown']); });
    });

    it('nach dem Entfernen auf der Bearbeiten-Seite: Meldung aus dem Router-State', async () => {
      vi.spyOn(TestBed.inject(Router), 'currentNavigation').mockReturnValue({ extras: { state: { removed: 'db' } } } as never);
      fixture.destroy();
      fixture = TestBed.createComponent(Containers);
      el = fixture.nativeElement;
      await reloadList([running]);
      ctrl.expectOne('/api/docker/compose').flush(composeList());
      expect(el.querySelector('[data-removed]')!.textContent).toContain(de['containers.removedNotice'].replace('{name}', 'db'));
      expect(document.activeElement).toBe(el.querySelector('h2#containers-title'));
    });
  });
});
