import { registerLocaleData } from '@angular/common';
import localeDe from '@angular/common/locales/de';
import { HttpErrorResponse, provideHttpClient } from '@angular/common/http';
import { provideHttpClientTesting } from '@angular/common/http/testing';
import { LOCALE_ID, Type, provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import de from '../../../../i18n/de.json';
import { Frame } from '../../../core/api/types';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { ContainersTile } from './containers-tile/containers-tile';
import { DisksTile, diskPercent } from './disks-tile/disks-tile';
import { NetTile, utilization } from './net-tile/net-tile';
import { PowerTile, monthlyKwh } from './power-tile/power-tile';
import { RamTile, memSplit } from './ram-tile/ram-tile';

registerLocaleData(localeDe);
const NBSP = ' ';
const GiB = 1024 ** 2; // in KiB

const mem = (p: Partial<Frame['mem']> = {}): Frame['mem'] => ({
  totalKB: 16 * GiB, usedKB: 4 * GiB, availKB: 12 * GiB, cachedKB: 2 * GiB, swapTotalKB: 0, swapUsedKB: 0, ...p,
});

describe('Kachel-Hilfsfunktionen', () => {
  it('memSplit: belegt/Cache/frei, begrenzt auf total', () => {
    expect(memSplit(mem())).toEqual({ used: 25, cache: 12.5, freeKB: 10 * GiB });
    expect(memSplit(mem({ usedKB: 15 * GiB, cachedKB: 4 * GiB }))).toEqual({ used: 93.75, cache: 6.25, freeKB: 0 });
    expect(memSplit(mem({ totalKB: 0 }))).toEqual({ used: 0, cache: 0, freeKB: 0 });
  });

  it('utilization: stärkere Richtung relativ zu speedMbps, ohne Geschwindigkeit null', () => {
    expect(utilization({ name: 'eth0', rxBps: 12_500_000, txBps: 1, physical: true, speedMbps: 1000 })).toBe(10);
    expect(utilization({ name: 'eth0', rxBps: 1, txBps: 1e12, physical: true, speedMbps: 1000 })).toBe(100);
    expect(utilization({ name: 'docker0', rxBps: 1, txBps: 1, physical: false })).toBeNull();
    expect(utilization({ name: 'x', rxBps: 1, txBps: 1, physical: true, speedMbps: 0 })).toBeNull();
  });

  it('monthlyKwh: W × 24 × 30 / 1000', () => {
    expect(monthlyKwh(10)).toBeCloseTo(7.2);
  });

  it('diskPercent wie df', () => {
    expect(diskPercent({ mount: '/', device: '', fsType: '', totalBytes: 100, usedBytes: 30, availBytes: 60, state: 'ok' })).toBeCloseTo(33.33, 1);
    expect(diskPercent({ mount: '/', device: '', fsType: '', totalBytes: 0, usedBytes: 0, availBytes: 0, state: 'timeout' })).toBe(0);
  });
});

describe('Kacheln', () => {
  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: LOCALE_ID, useValue: 'de' },
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
  });

  function render<T>(type: Type<T>, inputs: Record<string, unknown>) {
    const fixture = TestBed.createComponent(type);
    for (const [k, v] of Object.entries(inputs)) fixture.componentRef.setInput(k, v);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelectorAll('[style]').length).toBe(0);
    return { fixture, el, text: () => el.textContent!.replace(/[ \t\n\r]+/g, ' ') };
  }

  it('RAM: Legende mit Zahlen, Swap nur wenn vorhanden', () => {
    const r = render(RamTile, { mem: mem() });
    expect(r.text()).toContain(`${de['tiles.mem.cache']}2,0${NBSP}GiB`);
    expect(r.text()).toContain(`${de['tiles.mem.free']}10,0${NBSP}GiB`);
    expect(r.el.querySelector('rect.cache')?.getAttribute('x')).toBe('25');
    expect(r.el.querySelector('rect.cache')?.getAttribute('width')).toBe('12.5');
    expect(r.text()).not.toContain(de['tiles.mem.swap']);
    r.fixture.componentRef.setInput('mem', mem({ swapTotalKB: 2 * GiB, swapUsedKB: GiB / 2 }));
    r.fixture.detectChanges();
    expect(r.text()).toContain(`512,0${NBSP}MiB von 2,0${NBSP}GiB`);
    expect(r.el.querySelector('app-bar')?.getAttribute('aria-valuenow')).toBe('25');
  });

  it('Netz: Pfeile aria-hidden + Screenreader-Text, physisch zuerst, virtuelle eingeklappt', () => {
    const r = render(NetTile, { net: {
      rxBps: 1024, txBps: 2048,
      ifaces: [
        { name: 'docker0', rxBps: 0, txBps: 0, physical: false },
        { name: '<b>eth0</b>', rxBps: 12_500_000, txBps: 0, physical: true, speedMbps: 1000 },
      ],
    } });
    const big = r.el.querySelector('.big')!;
    expect(big.querySelector('[aria-hidden="true"]')?.textContent).toContain('↓');
    expect(big.querySelector('.visually-hidden')?.textContent).toBe(`Empfangen 1,0${NBSP}KiB/s, gesendet 2,0${NBSP}KiB/s`);
    expect(r.el.querySelector('app-sparkline')?.previousElementSibling?.textContent?.trim())
      .toBe(de['tiles.net.rx']);
    expect(r.el.querySelector('.name')?.textContent).toBe('<b>eth0</b>'); // nur Text, kein HTML
    expect(r.el.querySelector('b')).toBeNull();
    expect(r.text()).toContain(`10${NBSP}% von 1${NBSP}Gbit/s in der stärker ausgelasteten Richtung`);
    expect(r.text()).not.toContain('docker0');
    const btn = r.el.querySelector<HTMLButtonElement>('button.toggle')!;
    expect(btn.getAttribute('aria-expanded')).toBe('false');
    expect(btn.getAttribute('aria-controls')).toBe('net-virtual');
    btn.click();
    r.fixture.detectChanges();
    expect(btn.getAttribute('aria-expanded')).toBe('true');
    expect(btn.textContent?.trim()).toBe(de['tiles.net.hideVirtual']);
    expect(r.text()).toContain('docker0');
  });

  it('Energie verfügbar: Summe, Quelle, Hochrechnung, Unterzonen nur in der Liste', () => {
    const r = render(PowerTile, { power: {
      available: true, totalW: 10, totalSource: 'rapl-package',
      sources: [
        { id: 'intel-rapl:0', name: 'package-0', kind: 'rapl', watts: 10 },
        { id: 'intel-rapl:0:0', name: 'core', kind: 'rapl', watts: 6, nested: true },
      ],
    } });
    expect(r.el.querySelector('.big')?.textContent?.trim()).toBe(`10,0${NBSP}W`);
    expect(r.text()).toContain(de['tiles.power.sourceRaplPackage']);
    expect(r.text()).toContain(`≈${NBSP}7,2${NBSP}kWh pro Monat`);
    expect(r.text()).toContain(de['tiles.power.info']);
    const nested = r.el.querySelector('li.nested')!;
    expect(nested.textContent).toContain(de['tiles.power.nested']);
    expect(nested.textContent).toContain(`6,0${NBSP}W`);
    r.fixture.componentRef.setInput('power', { available: true, totalW: 10, totalSource: 'battery' });
    r.fixture.detectChanges();
    expect(r.text()).toContain(de['tiles.power.sourceBattery']);
    expect(r.text()).not.toContain(de['tiles.power.info']);
  });

  it('Energie nicht verfügbar: neutrale Erklärung aus note (als Text), kein Fehler', () => {
    const r = render(PowerTile, { power: { available: false, note: '<img src=x onerror=alert(1)>' } });
    expect(r.text()).toContain(de['tiles.power.unavailableTitle']);
    expect(r.el.querySelector('.note')?.textContent).toBe('<img src=x onerror=alert(1)>');
    expect(r.el.querySelector('img')).toBeNull();
    expect(r.el.querySelector('.err')).toBeNull();
    r.fixture.componentRef.setInput('power', { available: false });
    r.fixture.detectChanges();
    expect(r.text()).toContain(de['tiles.power.unavailableHint']);
  });

  it('Laufwerke: Meter je Mount, timeout/error als Hinweis ohne Prozent, Ladefehler', () => {
    const r = render(DisksTile, { disks: [
      { mount: '/', device: 'x', fsType: 'ext4', totalBytes: 0, usedBytes: 50, availBytes: 50, state: 'ok' },
      { mount: '/mnt/nfs', device: 'y', fsType: 'nfs4', totalBytes: 0, usedBytes: 0, availBytes: 0, state: 'timeout' },
      { mount: '/mnt/x', device: 'z', fsType: 'cifs', totalBytes: 0, usedBytes: 0, availBytes: 0, state: 'error' },
    ] });
    const meters = r.el.querySelectorAll('[role="meter"]');
    expect(meters.length).toBe(1);
    expect(meters[0].getAttribute('aria-label')).toBe('Belegung von /');
    expect(meters[0].getAttribute('aria-valuenow')).toBe('50');
    expect(r.text()).toContain(de['tiles.disks.timeout']);
    expect(r.text()).toContain(de['tiles.disks.error']);
    r.fixture.componentRef.setInput('disks', null);
    r.fixture.componentRef.setInput('error', new HttpErrorResponse({ status: 0 }));
    r.fixture.detectChanges();
    expect(r.text()).toContain(de['errors.network']);
  });

  it('Container: Zahlen mit Text, Link zur Container-Seite, Docker weg → neutral', () => {
    const r = render(ContainersTile, { summary: { running: 3, paused: 1, stopped: 2, unhealthy: 1, total: 6 } });
    expect(r.text()).toContain(`3 ${de['tiles.docker.running']}`);
    expect(r.text()).toContain('6 insgesamt');
    expect(r.el.querySelector('a')?.getAttribute('href')).toBe('/containers');
    r.fixture.componentRef.setInput('summary', null);
    r.fixture.componentRef.setInput('unavailable', true);
    r.fixture.detectChanges();
    expect(r.text()).toContain(de['tiles.docker.unavailable']);
  });
});
