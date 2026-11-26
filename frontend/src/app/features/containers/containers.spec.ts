import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import de from '../../../i18n/de.json';
import { ContainerInfo } from '../../core/api/api.service';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { ConfirmService } from '../../shared/confirm-dialog/confirm.service';
import { Containers, containerActionPreview } from './containers';

describe('Containers', () => {
  let fixture: ComponentFixture<Containers>;
  let ctrl: HttpTestingController;
  let ask: ReturnType<typeof vi.fn>;
  let el: HTMLElement;

  const running: ContainerInfo = { id: 'abc123', names: ['web'], image: 'nginx:1.27', state: 'running', status: 'Up 2 hours', ports: [] };
  const stopped: ContainerInfo = { ...running, id: 'def456', names: ['db'], state: 'exited', status: 'Exited (0)' };
  const button = (label: string) => el.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`)!;

  beforeEach(async () => {
    ask = vi.fn(async () => false);
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: ConfirmService, useValue: { ask } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    ctrl = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(Containers);
    el = fixture.nativeElement;
    fixture.detectChanges();
    ctrl.expectOne('/api/docker/containers').flush([running, stopped]);
    ctrl.expectOne('/api/docker/containers/abc123/stats').flush({ cpuPercent: 1, memUsageBytes: 1048576, memLimitBytes: 0 });
    await fixture.whenStable();
  });

  afterEach(() => {
    fixture.destroy(); // stoppt das 5-s-Intervall
    ctrl.verify();
  });

  it('Stoppen fragt nach und ruft bei Abbruch die API nicht auf', async () => {
    button(de['containers.ariaStop'].replace('{name}', 'web')).click();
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
    expect(button(de['containers.ariaStop'].replace('{name}', 'web')).disabled).toBe(false);
  });

  it('zeigt einen Fehler, wenn der Bestätigungsdialog nicht geladen werden kann', async () => {
    ask.mockRejectedValueOnce(new Error('chunk load failed'));
    button(de['containers.ariaStop'].replace('{name}', 'web')).click();
    await vi.waitFor(() => expect(el.querySelector('.err')?.textContent).toBe(de['errors.unknown']));
    ctrl.expectNone((r) => r.method === 'POST');
    expect(button(de['containers.ariaStop'].replace('{name}', 'web')).disabled).toBe(false);
  });

  it('Neu starten nach Bestätigung ruft die API auf', async () => {
    ask.mockResolvedValueOnce(true);
    button(de['containers.ariaRestart'].replace('{name}', 'web')).click();
    await vi.waitFor(() => ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/abc123/restart' }).flush(null));
    expect(ask.mock.calls[0][0].submitLabel).toBe(de['confirm.restartSubmit']);
    ctrl.expectOne('/api/docker/containers').flush([running, stopped]);
    ctrl.expectOne('/api/docker/containers/abc123/stats').flush({ cpuPercent: 1, memUsageBytes: 1, memLimitBytes: 0 });
  });

  it('Starten braucht keine Bestätigung', async () => {
    button(de['containers.ariaStart'].replace('{name}', 'db')).click();
    ctrl.expectOne({ method: 'POST', url: '/api/docker/containers/def456/start' }).flush(null);
    expect(ask).not.toHaveBeenCalled();
    ctrl.expectOne('/api/docker/containers').flush([]);
  });

  it('Vorschau entspricht dem Docker-Engine-Aufruf von dockpitd', () => {
    expect(containerActionPreview(running, 'stop')).toEqual(['POST /containers/abc123/stop']);
    expect(containerActionPreview(running, 'restart')).toEqual(['POST /containers/abc123/restart']);
  });
});
