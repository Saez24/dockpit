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
import { DisksTile } from './disks-tile/disks-tile';
import { NetTile, utilization } from './net-tile/net-tile';
import { RamTile, memSplit } from './ram-tile/ram-tile';

registerLocaleData(localeDe);
const NBSP = ' ';
const GiB = 1024 ** 2; // in KiB

const mem = (p: Partial<Frame['mem']> = {}): Frame['mem'] => ({
  totalKB: 16 * GiB, usedKB: 4 * GiB, availKB: 12 * GiB, cachedKB: 2 * GiB, swapTotalKB: 0, swapUsedKB: 0, ...p,
});

describe('Kachel-Hilfsfunktionen', () => {
  it('memSplit: belegt/Cache/frei, begrenzt auf total', () => {
    expect(memSplit(mem())).toEqual({ usedKB: 4 * GiB, cacheKB: 2 * GiB, freeKB: 10 * GiB });
    expect(memSplit(mem({ usedKB: 15 * GiB, cachedKB: 4 * GiB }))).toEqual({ usedKB: 15 * GiB, cacheKB: GiB, freeKB: 0 });
    expect(memSplit(mem({ totalKB: 0 }))).toEqual({ usedKB: 0, cacheKB: 0, freeKB: 0 });
  });

  it('utilization: stärkere Richtung relativ zu speedMbps, ohne Geschwindigkeit null', () => {
    expect(utilization({ name: 'eth0', rxBps: 12_500_000, txBps: 1, physical: true, speedMbps: 1000 })).toBe(10);
    expect(utilization({ name: 'eth0', rxBps: 1, txBps: 1e12, physical: true, speedMbps: 1000 })).toBe(100);
    expect(utilization({ name: 'docker0', rxBps: 1, txBps: 1, physical: false })).toBeNull();
    expect(utilization({ name: 'x', rxBps: 1, txBps: 1, physical: true, speedMbps: 0 })).toBeNull();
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

  it('RAM: Ringdiagramm und Legende mit Zahlen, Swap nur wenn vorhanden', () => {
    const r = render(RamTile, { mem: mem() });
    expect(r.text()).toContain(`${de['tiles.mem.cache']}2,0${NBSP}GiB`);
    expect(r.text()).toContain(`${de['tiles.mem.free']}10,0${NBSP}GiB`);
    expect(r.el.querySelector('circle.used')?.getAttribute('stroke-dasharray')).toBe('25 100');
    expect(r.el.querySelector('circle.cache')?.getAttribute('stroke-dashoffset')).toBe('-25');
    expect(r.el.querySelector('circle.cache')?.getAttribute('stroke-dasharray')).toBe('12.5 100');
    expect(r.text()).not.toContain(de['tiles.mem.swap']);
    expect(r.el.querySelector('.ram')?.classList.contains('critical')).toBe(false);
    r.fixture.componentRef.setInput('mem', mem({ usedKB: 16 * GiB * .8 }));
    r.fixture.detectChanges();
    expect(r.el.querySelector('.ram')?.classList.contains('critical')).toBe(true);
    r.fixture.componentRef.setInput('mem', mem({ swapTotalKB: 2 * GiB, swapUsedKB: GiB / 2 }));
    r.fixture.detectChanges();
    const swap = r.el.querySelector('.swap')!;
    expect(swap.textContent).toContain(`512,0${NBSP}MiB`);
    expect(swap.textContent).toContain(`1,5${NBSP}GiB`);
    expect(swap.querySelector('circle.used')?.getAttribute('stroke-dasharray')).toBe('25 100');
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

  it('Laufwerke: eine Zeile je Gerät, Dateisystembelegung und verfügbare SMART-/Temperaturwerte', () => {
    const r = render(DisksTile, { drives: [
      { device: '/dev/nvme0n1', model: 'SSD', capacityBytes: 200, usedBytes: 50, filesystemBytes: 100, smart: 'failed', temperatureC: 33.5 },
      { device: '/dev/sdb', capacityBytes: 500 },
    ] });
    const rows = r.el.querySelectorAll('li');
    expect(rows.length).toBe(2);
    expect(rows[0].textContent).toContain('SSD');
    expect(rows[0].querySelector('dd.err')?.textContent).toBe(de['tiles.disks.smartFailed']);
    expect(rows[0].textContent).toContain(`33,5${NBSP}°C`);
    expect(rows[1].querySelectorAll('dd')).toHaveLength(2);
    expect([...rows[1].querySelectorAll('dd')].map((value) => value.textContent?.trim()))
      .toEqual([de['common.unavailable'], de['common.unavailable']]);
    const meters = r.el.querySelectorAll('[role="meter"]');
    expect(meters.length).toBe(1);
    expect(meters[0].getAttribute('aria-label')).toBe('Belegung von /dev/nvme0n1');
    expect(meters[0].getAttribute('aria-valuenow')).toBe('50');
    expect(r.text()).toContain(de['tiles.disks.usageUnavailable']);
    r.fixture.componentRef.setInput('drives', null);
    r.fixture.componentRef.setInput('error', new HttpErrorResponse({ status: 0 }));
    r.fixture.detectChanges();
    expect(r.text()).toContain(de['errors.network']);
  });

  it('Container: Namen und Status, Filter, Link zur Container-Seite und Docker-Fehler', () => {
    const r = render(ContainersTile, { containers: [
      { id: 'web', names: ['Web'], state: 'running' },
      { id: 'db', names: null, state: 'exited' },
    ] });
    expect([...r.el.querySelectorAll('.name')].map((name) => name.textContent?.trim())).toEqual(['Web', 'db']);
    expect([...r.el.querySelectorAll('.state')].map((state) => state.textContent?.trim()))
      .toEqual([de['tiles.docker.started'], de['tiles.docker.stopped']]);
    expect(r.el.querySelector('a')?.getAttribute('href')).toBe('/containers');
    r.el.querySelector<HTMLInputElement>('input')?.click();
    r.fixture.detectChanges();
    expect(r.text()).not.toContain('db');
    r.fixture.componentRef.setInput('containers', null);
    r.fixture.componentRef.setInput('unavailable', true);
    r.fixture.detectChanges();
    expect(r.text()).toContain(de['tiles.docker.unavailable']);
  });
});
