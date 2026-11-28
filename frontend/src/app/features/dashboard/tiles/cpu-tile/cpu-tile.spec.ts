import { registerLocaleData } from '@angular/common';
import localeDe from '@angular/common/locales/de';
import { provideHttpClient } from '@angular/common/http';
import { provideHttpClientTesting } from '@angular/common/http/testing';
import { LOCALE_ID, provideZonelessChangeDetection } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import de from '../../../../../i18n/de.json';
import { Frame, StaticInfo } from '../../../../core/api/types';
import { LOCALE_LOADER } from '../../../../core/i18n/locale-messages';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { CpuTile } from './cpu-tile';

registerLocaleData(localeDe);

const NBSP = ' ';
const cpu = (threads: number[], extra: Partial<Frame['cpu']> = {}): Frame['cpu'] => ({
  total: 30, user: 20, system: 10, iowait: 0, steal: 0, threads, load: [0, 0, 0], ...extra,
});
/** SMT: 2 Kerne × 2 Threads; Geschwister 0/2 und 1/3 wie unter Linux üblich. */
const SMT: StaticInfo['topology'] = [
  { cpu: 0, core: 0, package: 0, coreType: 'performance' }, { cpu: 1, core: 1, package: 0, coreType: 'performance' },
  { cpu: 2, core: 0, package: 0, coreType: 'performance' }, { cpu: 3, core: 1, package: 0, coreType: 'performance' },
];

describe('CpuTile – Gruppierung nach Topologie', () => {
  let fixture: ComponentFixture<CpuTile>;
  const el = () => fixture.nativeElement as HTMLElement;
  const set = (c: Frame['cpu'], topo: StaticInfo['topology'] | null = SMT) => {
    fixture.componentRef.setInput('cpu', c);
    fixture.componentRef.setInput('topology', topo);
    fixture.detectChanges();
  };
  const boxes = () => [...el().querySelectorAll('.cores > li')];
  const meters = (root: Element = el().querySelector('.cores')!) => [...root.querySelectorAll('[role="meter"]')];

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: LOCALE_ID, useValue: 'de' },
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: Router, useValue: { navigate: vi.fn() } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    fixture = TestBed.createComponent(CpuTile);
  });

  it('SMT 2 Threads/Kern: ein Kasten je physischem Kern, Threads als Meter', () => {
    set(cpu([10, 20, 30, 40], { freqMHz: [3400, 3612, 800, 1200] }));
    const b = boxes();
    expect(b.length).toBe(2);
    expect(b[0].querySelector('.core-label')?.textContent?.trim()).toBe('CPU 0 (P-Core) – HT 2');
    expect(meters(b[0]).map((m) => m.getAttribute('aria-label'))).toEqual(['Thread 0', 'Thread 2']);
    expect(meters(b[1]).map((m) => m.getAttribute('aria-valuenow'))).toEqual(['20', '40']);
    expect(b[0].textContent).toContain(`3.400${NBSP}MHz`);
    expect(b[0].textContent).toContain(`10${NBSP}%`);
  });

  it('zeigt gemeldete P- und E-Kerne samt logischer HT-CPU in derselben Zeile', () => {
    set(cpu([5, 2, 5, 1, 6, 6, 6, 6]), [0, 1, 2, 3, 4, 5, 6, 7].map((id) => ({
      cpu: id,
      core: id < 4 ? Math.floor(id / 2) : id - 2,
      package: 0,
      coreType: id < 4 ? 'performance' : 'efficiency',
    })));
    expect(boxes().map((box) => box.querySelector('.core-label')?.textContent?.trim())).toEqual([
      'CPU 0 (P-Core) – HT 1', 'CPU 2 (P-Core) – HT 3', 'CPU 4 (E-Core)',
      'CPU 5 (E-Core)', 'CPU 6 (E-Core)', 'CPU 7 (E-Core)',
    ]);
    expect(meters(boxes()[0]).map((meter) => meter.getAttribute('aria-valuenow'))).toEqual(['5', '2']);
  });

  it('zeigt die Gesamtlast und klappt vier beschriftete Teilwerte mit Erläuterungen auf', () => {
    set(cpu([10, 20], { total: 35, user: 20, system: 10, iowait: 3, steal: 2 }));
    const total = el().querySelector('.total-bar')!;
    expect(total.getAttribute('aria-label')).toBe(de['tiles.cpu.total']);
    expect(total.getAttribute('aria-valuenow')).toBe('35');
    const details = el().querySelector('details')!;
    expect(details.open).toBe(false);
    details.querySelector('summary')!.click();
    expect(details.open).toBe(true);
    const breakdown = meters(details);
    expect(breakdown.map((meter) => meter.getAttribute('aria-label'))).toEqual([
      de['tiles.cpu.user'], de['tiles.cpu.system'], de['tiles.cpu.iowait'], de['tiles.cpu.steal'],
    ]);
    expect(breakdown.map((meter) => meter.getAttribute('aria-valuenow'))).toEqual(['20', '10', '3', '2']);
    expect(details.querySelector('#cpu-iowait-help')?.textContent?.trim()).toBe(de['tiles.cpu.iowaitHelp']);
    expect(details.querySelector('#cpu-steal-help')?.textContent?.trim()).toBe(de['tiles.cpu.stealHelp']);
    details.querySelector('summary')!.click();
    expect(details.open).toBe(false);
  });

  it('offline-Thread: grau, Text „offline“, kein Meter', () => {
    set(cpu([10, 20, -1, 40]));
    const b0 = boxes()[0];
    expect(meters(b0).length).toBe(1);
    expect(b0.querySelector('.off-bar')).not.toBeNull();
    expect(b0.textContent).toContain(de['tiles.cpu.offline']);
    expect(b0.textContent).toContain('Thread 2: offline');
    expect(meters(b0)[0].getAttribute('aria-valuenow')).toBe('10');
  });

  it('zeigt trotz gleicher Kern-IDs jede untypisierte logische CPU einzeln', () => {
    set(cpu([10, 20, 30, 40]), SMT.map(({ cpu, core, package: pkg }) => ({ cpu, core, package: pkg })));
    expect(boxes().map((box) => box.querySelector('.core-label')?.textContent?.trim()))
      .toEqual(['CPU 0', 'CPU 1', 'CPU 2', 'CPU 3']);
    expect(boxes().map((box) => meters(box).length)).toEqual([1, 1, 1, 1]);
  });

  it('ohne Frequenz: keine Frequenzanzeige; 0 MHz = unbekannt → „–“', () => {
    set(cpu([10, 20, 30, 40]));
    expect(el().querySelectorAll('.freq').length).toBe(0);
    expect(el().textContent).not.toContain('MHz');
    set(cpu([10, 20, 30, 40], { freqMHz: [0, 3400, 0, 0] }));
    const f = [...el().querySelectorAll('.freq')].map((x) => x.textContent?.trim());
    expect(f).toEqual([de['common.noValue'], de['common.noValue'], `3.400${NBSP}MHz`, de['common.noValue']]);
  });

  it('ohne Topologie ein Kasten je Thread', () => {
    set(cpu([10, 20]), null);
    expect(boxes().length).toBe(2);
    expect(el().querySelector('.core-label')?.textContent?.trim()).toBe('CPU 0');
    expect(meters().map((m) => m.getAttribute('aria-label'))).toEqual(['Thread 0', 'Thread 1']);
  });

  it('zeigt bei mehreren Sockeln die Sockel-ID und kennzeichnet Threads ohne Topologie', () => {
    set(cpu([10, 20, 30, 40]), [
      { cpu: 0, core: 0, package: 0, coreType: 'performance' }, { cpu: 1, core: 0, package: 0, coreType: 'performance' },
      { cpu: 2, core: 0, package: 4, coreType: 'efficiency' },
    ]);
    expect(boxes()[0].querySelector('.topology')?.textContent?.trim()).toBe('Sockel 0');
    expect(boxes()[1].querySelector('.topology')?.textContent?.trim()).toBe('Sockel 4');
    expect(boxes()[2].querySelector('.topology')).toBeNull();
    expect(boxes()[2].querySelector('.core-label')?.textContent?.trim()).toBe('CPU 3');
  });

  it('> 16 Threads kompakt: Wert im Tooltip, im Meter und auf Wunsch sichtbar', () => {
    const n = 18;
    const topo = Array.from({ length: n }, (_, i) => ({ cpu: i, core: i % 9, package: 0 }));
    const threads = Array.from({ length: n }, (_, i) => i * 5);
    threads[3] = -1;
    set(cpu(threads), topo);
    expect(el().querySelector('.cores.compact')).not.toBeNull();
    expect(el().querySelectorAll('.val').length).toBe(0);
    const m = meters();
    expect(m.length).toBe(n - 1);
    const t1 = m.find((x) => x.getAttribute('aria-label') === 'Thread 1')!;
    expect(t1.getAttribute('title')).toBe(`Thread 1: 5${NBSP}%`);
    const off = el().querySelector('.off-bar[role="img"]')!;
    expect(off.getAttribute('aria-label')).toBe('Thread 3: offline');
    expect(off.getAttribute('title')).toBe('Thread 3: offline');
    const details = el().querySelector<HTMLButtonElement>('.detail-toggle')!;
    expect(details.getAttribute('aria-pressed')).toBe('false');
    details.click();
    fixture.detectChanges();
    expect(details.getAttribute('aria-pressed')).toBe('true');
    expect(el().querySelector('.cores.compact')).toBeNull();
    expect(el().querySelectorAll('.val')).toHaveLength(n);
  });

  it('Gruppierung nur bei Änderung von Topologie/Thread-Anzahl, nicht pro Frame', () => {
    const groups = () => (fixture.componentInstance as unknown as { groups: () => unknown }).groups();
    set(cpu([10, 20, 30, 40]));
    const first = groups();
    set(cpu([11, 21, 31, 41]));
    set(cpu([12, 22, 32, 42]));
    expect(groups()).toBe(first); // gleiche Referenz: nicht neu berechnet
    set(cpu([12, 22, 32, 42]), [...SMT]);
    expect(groups()).not.toBe(first);
  });

  it('keine style-Attribute (CSP)', () => {
    set(cpu([10, 20, -1, 40], { freqMHz: [1, 2, 3, 4] }));
    expect(el().querySelectorAll('[style]').length).toBe(0);
  });
});

describe('CpuTile – Leistung', () => {
  let fixture: ComponentFixture<CpuTile>;
  const sensors = () => (fixture.nativeElement as HTMLElement).querySelector('.sensors')!.textContent!.replace(/[ \t\n\r]+/g, ' ');
  const set = (power: Frame['power']) => {
    fixture.componentRef.setInput('cpu', cpu([10]));
    fixture.componentRef.setInput('power', power);
    fixture.detectChanges();
  };

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: LOCALE_ID, useValue: 'de' },
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: Router, useValue: { navigate: vi.fn() } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    fixture = TestBed.createComponent(CpuTile);
  });

  it('AMD vor Ryzen: zeigt fam15h_power als geschätzte CPU-Leistung', () => {
    set({ available: true, sources: [
      { id: 'hwmon3/power1_average', name: 'fam15h_power 1', kind: 'hwmon', watts: 18.002098 },
      { id: 'hwmon9/power1_input', name: 'GPU', kind: 'hwmon', watts: 30 },
    ] });
    expect(sensors()).toContain(de['tiles.cpu.estimatedPower']);
    expect(sensors()).toContain(`18,0${NBSP}W`);
    expect(sensors()).not.toContain(de['tiles.cpu.packagePower']);
    expect(sensors()).not.toContain(`30,0${NBSP}W`);
  });

  it('RAPL hat Vorrang vor fam15h_power', () => {
    set({ available: true, sources: [
      { id: 'intel-rapl:0', name: 'package-0', kind: 'rapl', watts: 12 },
      { id: 'hwmon3/power1_average', name: 'fam15h_power 1', kind: 'hwmon', watts: 18 },
    ] });
    expect(sensors()).toContain(de['tiles.cpu.packagePower']);
    expect(sensors()).toContain(`12,0${NBSP}W`);
    expect(sensors()).not.toContain(de['tiles.cpu.estimatedPower']);
  });

  it('ohne Quelle: nicht verfügbar mit RAPL-Bezeichnung', () => {
    set({ available: false, sources: [] });
    expect(sensors()).toContain(de['tiles.cpu.packagePower']);
    expect(sensors()).toContain(de['common.unavailable']);
  });
});
