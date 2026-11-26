import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import de from '../../../i18n/de.json';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { EVENT_SOURCE_FACTORY, EventSourceLike } from '../../core/monitor/monitor.service';
import { DASHBOARD_REFRESH_MS, Dashboard } from './dashboard';

describe('Dashboard', () => {
  let fixture: ComponentFixture<Dashboard>;
  let ctrl: HttpTestingController;
  let sources: { url: string; closed: boolean }[];

  async function settle() {
    // Nicht `whenStable()`: offene httpResource-Ladevorgänge zählen als Pending Task.
    for (let i = 0; i < 3; i++) {
      TestBed.tick();
      await new Promise((r) => setTimeout(r, 0));
    }
    fixture.detectChanges();
  }

  beforeEach(async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    sources = [];
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: Router, useValue: { navigate: vi.fn() } },
        {
          provide: EVENT_SOURCE_FACTORY,
          useValue: (url: string): EventSourceLike => {
            const s = { url, closed: false, readyState: 0, onmessage: null, onerror: null, addEventListener: () => undefined, close: () => { s.closed = true; } };
            sources.push(s);
            return s;
          },
        },
      ],
    });
    await TestBed.inject(LocaleService).init();
    ctrl = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(Dashboard);
    await settle();
  });

  afterEach(() => {
    vi.useRealTimers();
    ctrl.verify();
  });

  it('genau ein Stream, keine veralteten Endpunkte, disks/summary höchstens alle 30 s', async () => {
    expect(sources.length).toBe(1);
    expect(sources[0].url).toBe('/api/system/stream');
    ctrl.expectOne('/api/system/static').flush({ hostname: 'nas', osPrettyName: 'Debian', kernel: '6', cpuModel: '', threads: 1, cores: 1, packages: 1, memTotalKB: 1, topology: [] });
    ctrl.expectOne('/api/system/disks').flush([{ mount: '/mnt/nfs', device: 'x', fsType: 'nfs4', totalBytes: 0, usedBytes: 0, availBytes: 0, state: 'timeout' }]);
    ctrl.expectOne('/api/docker/summary').flush({ error: 'docker_unavailable' }, { status: 503, statusText: 'Service Unavailable' });
    ctrl.expectNone((r) => r.url === '/api/system/metrics' || r.url === '/api/system/info');
    await settle();
    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain(de['tiles.disks.timeout']);
    expect(text).toContain(de['tiles.docker.unavailable']);

    vi.advanceTimersByTime(DASHBOARD_REFRESH_MS - 1);
    await settle();
    ctrl.expectNone('/api/system/disks');
    vi.advanceTimersByTime(1);
    await settle();
    ctrl.expectOne('/api/system/disks').flush([]);
    ctrl.expectOne('/api/docker/summary').flush({ running: 1, paused: 0, stopped: 0, unhealthy: 0, total: 1 });
    expect(sources.length).toBe(1);

    fixture.destroy();
    expect(sources[0].closed).toBe(true);
  });

  it('nur der Status steht in der Live-Region, der Hinweis außerhalb', async () => {
    ctrl.expectOne('/api/system/static').flush({ hostname: 'nas', osPrettyName: 'D', kernel: '6', cpuModel: '', threads: 1, cores: 1, packages: 1, memTotalKB: 1, topology: [] });
    ctrl.expectOne('/api/system/disks').flush([]);
    ctrl.expectOne('/api/docker/summary').flush({ running: 0, paused: 0, stopped: 0, unhealthy: 0, total: 0 });
    const es = sources[0] as unknown as { readyState: number; onerror: (() => void) | null };
    es.readyState = 0;
    es.onerror?.(); // Verbindung weg → reconnecting
    await settle();
    const el = fixture.nativeElement as HTMLElement;
    const live = el.querySelectorAll('[aria-live="polite"]');
    expect(live.length).toBe(1);
    expect(live[0].textContent?.trim()).toBe(de['stream.ariaStatus'].replace('{state}', de['stream.state.reconnecting']));
    expect(el.textContent).toContain(de['stream.hint.reconnecting']);
    expect(live[0].textContent).not.toContain(de['stream.hint.reconnecting']);
    fixture.destroy();
  });
});
