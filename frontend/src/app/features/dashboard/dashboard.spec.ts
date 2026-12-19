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
import { DashboardLayout } from '../../core/layout/dashboard-layout';
import { EVENT_SOURCE_FACTORY, EventSourceLike } from '../../core/monitor/monitor.service';
import { DASHBOARD_REFRESH_MS, Dashboard } from './dashboard';

registerLocaleData(localeDe);
const ORDER_STORAGE = 'dockpit-dashboard-order';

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
    localStorage.removeItem(ORDER_STORAGE);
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
    localStorage.removeItem(ORDER_STORAGE);
    ctrl.match('/api/docker/updates'); // Update-Check: eigene Tests in update.spec.ts
    ctrl.verify();
  });

  it('genau ein Stream, keine veralteten Endpunkte, Laufwerke und Container höchstens alle 30 s', async () => {
    expect(sources.length).toBe(1);
    expect(sources[0].url).toBe('/api/system/stream');
    ctrl.expectOne('/api/system/static').flush({ hostname: 'nas', osPrettyName: 'Debian', kernel: '6', cpuModel: '', threads: 1, cores: 1, packages: 1, memTotalKB: 1, topology: [] });
    ctrl.expectOne('/api/system/drives').flush([{ device: '/dev/sda', capacityBytes: 10 }]);
    ctrl.expectOne('/api/docker/containers').flush({ error: 'docker_unavailable' }, { status: 503, statusText: 'Service Unavailable' });
    ctrl.expectNone((r) => ['/api/system/metrics', '/api/system/info', '/api/system/disks', '/api/docker/summary'].includes(r.url));
    await settle();
    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('/dev/sda');
    expect(text).toContain(de['tiles.docker.unavailable']);

    vi.advanceTimersByTime(DASHBOARD_REFRESH_MS - 1);
    await settle();
    ctrl.expectNone('/api/system/drives');
    ctrl.expectNone('/api/docker/containers');
    vi.advanceTimersByTime(1);
    await settle();
    ctrl.expectOne('/api/system/drives').flush([]);
    ctrl.expectOne('/api/docker/containers').flush([]);
    expect(sources.length).toBe(1);

    fixture.destroy();
    expect(sources[0].closed).toBe(true);
  });

  it('formatiert Frame-Werte über die Einheiten-Pipes (Zahlen de, Einheiten aus i18n)', async () => {
    ctrl.expectOne('/api/system/static').flush({ hostname: 'nas', osPrettyName: 'D', kernel: '6', cpuModel: '', threads: 1, cores: 1, packages: 1, memTotalKB: 1, topology: [] });
    ctrl.expectOne('/api/system/drives').flush([{ device: '/dev/sda', capacityBytes: 1024 ** 3, usedBytes: 1536, filesystemBytes: 1024 ** 3 }]);
    ctrl.expectOne('/api/docker/containers').flush([]);
    const es = sources[0] as unknown as { onmessage: ((e: { data: string }) => void) | null };
    es.onmessage?.({ data: JSON.stringify({
      t: 1, dt: 1000, uptime: 3 * 86400 + 4 * 3600,
      cpu: { total: 42.6, user: 30, system: 12.6, iowait: 0, steal: 0, threads: [42.6], load: [0.5, 1.254, 3.07] },
      mem: { totalKB: 16 * 1024 ** 2, usedKB: 4 * 1024 ** 2, availKB: 12 * 1024 ** 2, cachedKB: 2 * 1024 ** 2, swapTotalKB: 0, swapUsedKB: 0 },
      net: { rxBps: 1536, txBps: 2.5 * 1024 ** 2, ifaces: [] },
      temperatures: { cpuC: 48.5, boardC: 0 },
      power: {
        available: true, totalW: 42, totalSource: 'rapl-psys',
        sources: [
          { id: 'intel-rapl:0', name: 'package-0', kind: 'rapl', watts: 12.34 },
          { id: 'intel-rapl:1', name: 'package-1', kind: 'rapl', watts: 5 },
          { id: 'intel-rapl:0:0', name: 'package-child', kind: 'rapl', watts: 9, nested: true },
          { id: 'hwmon0/power1_average', name: 'MAINBOARD', kind: 'hwmon', watts: 7 },
          { id: 'hwmon1/power1_average', name: 'GPU', kind: 'hwmon', watts: 18 },
        ],
      },
    }) });
    await settle();
    const text = (fixture.nativeElement as HTMLElement).textContent!.replace(/[ \t\n\r]+/g, ' ');
    expect(text).toContain('3\u00a0Tg. 4\u00a0Std.');
    expect(text).toContain('43\u00a0%');
    expect(text).toContain('4,0\u00a0GiB von 16,0\u00a0GiB belegt');
    expect(text).toContain('↓\u00a01,5\u00a0KiB/s · ↑\u00a02,5\u00a0MiB/s');
    expect(text).toContain('Empfangen 1,5\u00a0KiB/s, gesendet 2,5\u00a0MiB/s');
    const el = fixture.nativeElement as HTMLElement;
    const system = el.querySelector('app-motherboard-tile')!;
    expect(system.textContent).toContain('nas');
    expect(system.textContent).toContain('Kernel 6');
    expect(system.textContent).toContain('Last 0,50 / 1,25 / 3,07');
    expect(system.textContent).toContain('0,0\u00a0°C');
    expect(system.textContent).toContain('42,0\u00a0W');
    expect(system.textContent).toContain('7,0\u00a0W');
    expect(system.textContent).not.toContain('18,0\u00a0W');
    const cpu = el.querySelector('app-cpu-tile')!;
    expect(cpu.textContent).toContain('48,5\u00a0°C');
    expect(cpu.textContent).toContain('17,3\u00a0W');
    expect(cpu.textContent).toContain('12,3\u00a0W');
    expect(cpu.textContent).not.toContain('9,0\u00a0W');
    expect(cpu.textContent).not.toContain('42,0\u00a0W');
    expect(el.querySelector('h2')).toBeNull();
    expect(el.querySelector('app-power-tile')).toBeNull();
    for (const tag of ['app-cpu-tile', 'app-ram-tile', 'app-net-tile', 'app-containers-tile', 'app-disks-tile', 'app-motherboard-tile']) {
      expect(el.querySelector(tag), tag).not.toBeNull();
    }
    // CSP: keine Inline-Styles, Balken nur als SVG-Meter; Pfeile nur visuell
    expect(el.querySelectorAll('[style]').length).toBe(0);
    expect(el.querySelectorAll('.bar').length).toBe(0);
    const arrows = [...el.querySelectorAll('app-net-tile .big > span')];
    expect(arrows[0].getAttribute('aria-hidden')).toBe('true');
    expect(arrows[1].classList.contains('visually-hidden')).toBe(true);
    expect(text).toContain('1,5\u00a0KiB von 1,0\u00a0GiB belegt');
    fixture.destroy();
  });

  it('Mainboard ohne Sensor: ACPI-Systemtemperatur statt „Nicht verfügbar“, keine leere Leistungszeile', async () => {
    ctrl.expectOne('/api/system/static').flush({ hostname: 'debian-server', boardVendor: 'Acer', boardName: 'EA70_BE' });
    ctrl.expectOne('/api/system/drives').flush([]);
    ctrl.expectOne('/api/docker/containers').flush([]);
    const es = sources[0] as unknown as { onmessage: ((e: { data: string }) => void) | null };
    const frame = (temperatures: object) => JSON.stringify({
      t: 1, dt: 1000, uptime: 60,
      cpu: { total: 1, user: 1, system: 0, iowait: 0, steal: 0, threads: [1], load: [0, 0, 0] },
      mem: { totalKB: 1, usedKB: 0, availKB: 1, cachedKB: 0, swapTotalKB: 0, swapUsedKB: 0 },
      net: { rxBps: 0, txBps: 0, ifaces: [] },
      temperatures,
      power: { available: true, sources: [{ id: 'hwmon3/power1_average', name: 'fam15h_power 1', kind: 'hwmon', watts: 18 }] },
    });
    const board = () => (fixture.nativeElement as HTMLElement).querySelector('app-motherboard-tile')!.textContent!.replace(/[ \t\n\r]+/g, ' ');

    es.onmessage?.({ data: frame({ cpuC: 51.1, acpiC: 51 }) });
    await settle();
    expect(board()).toContain(de['tiles.motherboard.acpiTemperature']);
    expect(board()).toContain('51,0 °C');
    expect(board()).not.toContain(de['common.unavailable']);
    expect(board()).not.toContain('Mainboard-Leistung');

    // Ein echter Mainboard-Sensor hat Vorrang vor ACPI.
    es.onmessage?.({ data: frame({ cpuC: 51.1, boardC: 33.5, acpiC: 51 }) });
    await settle();
    expect(board()).toContain('33,5 °C');
    expect(board()).not.toContain(de['tiles.motherboard.acpiTemperature']);
  });

  it('verschiebt Kacheln mit Tasten, speichert die Reihenfolge und ergänzt fehlende gültige Kacheln', async () => {
    ctrl.expectOne('/api/system/static').flush({ hostname: 'nas' });
    ctrl.expectOne('/api/system/drives').flush([]);
    ctrl.expectOne('/api/docker/containers').flush([]);
    const layout = TestBed.inject(DashboardLayout);
    expect(layout.available()).toBe(true);
    const toggleEditing = () => {
      const el = fixture.nativeElement as HTMLElement;
      layout.toggle();
      fixture.detectChanges();
      return el;
    };
    const el = toggleEditing();
    const first = el.querySelector('.tile-tools')!;
    const earlier = first.querySelector<HTMLButtonElement>('button:first-of-type')!;
    const later = first.querySelector<HTMLButtonElement>('button:last-of-type')!;
    expect(earlier.getAttribute('aria-disabled')).toBe('true');
    earlier.click();
    expect(localStorage.getItem(ORDER_STORAGE)).toBeNull();
    later.click();
    fixture.detectChanges();
    expect(JSON.parse(localStorage.getItem(ORDER_STORAGE)!)).toEqual([
      'ram', 'cpu', 'net', 'containers', 'disks', 'motherboard',
    ]);
    expect(el.querySelector('[role="status"]')?.textContent).toContain('Position 2');

    fixture.destroy();
    expect(layout.available()).toBe(false);
    expect(layout.editing()).toBe(false);
    localStorage.setItem(ORDER_STORAGE, JSON.stringify(['disks', 'disks', 'power', '__proto__', 'ram']));
    fixture = TestBed.createComponent(Dashboard);
    await settle();
    const restored = toggleEditing();
    const positions = [...restored.querySelectorAll('.position')].map((node) => node.textContent?.trim());
    expect(positions[0]).toContain(de['tiles.disks.title']);
    expect(positions[1]).toContain(de['tiles.mem.title']);
    expect(positions).toHaveLength(6);
    ctrl.expectOne('/api/system/drives').flush([]);
    ctrl.expectOne('/api/docker/containers').flush([]);
  });

  it('nur der Status steht in der Live-Region, der Hinweis außerhalb', async () => {
    ctrl.expectOne('/api/system/static').flush({ hostname: 'nas', osPrettyName: 'D', kernel: '6', cpuModel: '', threads: 1, cores: 1, packages: 1, memTotalKB: 1, topology: [] });
    ctrl.expectOne('/api/system/drives').flush([]);
    ctrl.expectOne('/api/docker/containers').flush([]);
    const es = sources[0] as unknown as { readyState: number; onerror: (() => void) | null };
    es.readyState = 0;
    es.onerror?.(); // Verbindung weg → reconnecting
    await settle();
    const el = fixture.nativeElement as HTMLElement;
    const live = el.querySelectorAll('app-motherboard-tile [aria-live="polite"]');
    expect(live.length).toBe(1);
    expect(live[0].textContent?.trim()).toBe(de['stream.ariaStatus'].replace('{state}', de['stream.state.reconnecting']));
    expect(el.textContent).toContain(de['stream.hint.reconnecting']);
    expect(live[0].textContent).not.toContain(de['stream.hint.reconnecting']);
    fixture.destroy();
  });
});
