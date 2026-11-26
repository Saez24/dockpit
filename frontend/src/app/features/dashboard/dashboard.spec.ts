import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { registerLocaleData } from '@angular/common';
import localeDe from '@angular/common/locales/de';
import { LOCALE_ID, provideZonelessChangeDetection } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import de from '../../../i18n/de.json';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { EVENT_SOURCE_FACTORY, EventSourceLike } from '../../core/monitor/monitor.service';
import { DASHBOARD_REFRESH_MS, Dashboard } from './dashboard';

registerLocaleData(localeDe);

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
        { provide: LOCALE_ID, useValue: 'de' },
        { provide: LOCALE_LOADER, useValue: async () => de },
        provideRouter([]),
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

  it('formatiert Frame-Werte über die Einheiten-Pipes (Zahlen de, Einheiten aus i18n)', async () => {
    ctrl.expectOne('/api/system/static').flush({ hostname: 'nas', osPrettyName: 'D', kernel: '6', cpuModel: '', threads: 1, cores: 1, packages: 1, memTotalKB: 1, topology: [] });
    ctrl.expectOne('/api/system/disks').flush([{ mount: '/', device: 'x', fsType: 'ext4', totalBytes: 0, usedBytes: 1536, availBytes: 1024 ** 3 - 1536, state: 'ok' }]);
    ctrl.expectOne('/api/docker/summary').flush({ running: 0, paused: 0, stopped: 0, unhealthy: 0, total: 0 });
    const es = sources[0] as unknown as { onmessage: ((e: { data: string }) => void) | null };
    es.onmessage?.({ data: JSON.stringify({
      t: 1, dt: 1000, uptime: 3 * 86400 + 4 * 3600,
      cpu: { total: 42.6, user: 30, system: 12.6, iowait: 0, steal: 0, threads: [42.6], load: [0.5, 1.254, 3.07] },
      mem: { totalKB: 16 * 1024 ** 2, usedKB: 4 * 1024 ** 2, availKB: 12 * 1024 ** 2, cachedKB: 2 * 1024 ** 2, swapTotalKB: 0, swapUsedKB: 0 },
      net: { rxBps: 1536, txBps: 2.5 * 1024 ** 2, ifaces: [] },
      power: { available: true, totalW: 12.34 },
    }) });
    await settle();
    const text = (fixture.nativeElement as HTMLElement).textContent!.replace(/[ \t\n\r]+/g, ' ');
    expect(text).toContain('3\u00a0Tg. 4\u00a0Std.');
    expect(text).toContain('43\u00a0%');
    expect(text).toContain('4,0\u00a0GiB von 16,0\u00a0GiB belegt');
    expect(text).toContain('↓\u00a01,5\u00a0KiB/s · ↑\u00a02,5\u00a0MiB/s');
    expect(text).toContain('Empfangen 1,5\u00a0KiB/s, gesendet 2,5\u00a0MiB/s');
    expect(text).toContain('Last 0,50 / 1,25 / 3,07');
    const el = fixture.nativeElement as HTMLElement;
    for (const tag of ['app-cpu-tile', 'app-ram-tile', 'app-net-tile', 'app-power-tile', 'app-containers-tile', 'app-disks-tile']) {
      expect(el.querySelector(tag), tag).not.toBeNull();
    }
    // CSP: keine Inline-Styles, Balken nur als SVG-Meter; Pfeile nur visuell
    expect(el.querySelectorAll('[style]').length).toBe(0);
    expect(el.querySelectorAll('.bar').length).toBe(0);
    const arrows = [...el.querySelectorAll('app-net-tile .big > span')];
    expect(arrows[0].getAttribute('aria-hidden')).toBe('true');
    expect(arrows[1].classList.contains('visually-hidden')).toBe(true);
    expect(text).toContain('12,3\u00a0W');
    expect(text).toContain('1,5\u00a0KiB von 1,0\u00a0GiB belegt');
    fixture.destroy();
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
