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
  { cpu: 0, core: 0, package: 0 }, { cpu: 1, core: 1, package: 0 },
  { cpu: 2, core: 0, package: 0 }, { cpu: 3, core: 1, package: 0 },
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
  const meters = (root: Element = el()) => [...root.querySelectorAll('[role="meter"]')];
  const toggle = (name: string) => [...el().querySelectorAll<HTMLButtonElement>('.seg button')].find((b) => b.textContent?.trim() === name)!;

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
    expect(b[0].querySelector('.core-label')?.textContent?.trim()).toBe('Kern 1');
    expect(meters(b[0]).map((m) => m.getAttribute('aria-label'))).toEqual(['Thread 0', 'Thread 2']);
    expect(meters(b[1]).map((m) => m.getAttribute('aria-valuenow'))).toEqual(['20', '40']);
    expect(b[0].textContent).toContain(`3.400${NBSP}MHz`);
    expect(b[0].textContent).toContain(`10${NBSP}%`);
  });

  it('Umschalter „Kerne | Threads“: Kerne = Mittelwert der zugehörigen Threads, aria-pressed', () => {
    set(cpu([10, 20, 30, 40]));
    const cores = toggle(de['tiles.cpu.viewCores']);
    const threads = toggle(de['tiles.cpu.viewThreads']);
    expect(el().querySelector('.seg')?.getAttribute('role')).toBe('group');
    expect(threads.getAttribute('aria-pressed')).toBe('true');
    cores.click();
    fixture.detectChanges();
    expect(cores.getAttribute('aria-pressed')).toBe('true');
    expect(threads.getAttribute('aria-pressed')).toBe('false');
    const m = meters();
    expect(m.map((x) => x.getAttribute('aria-label'))).toEqual(['Kern 1', 'Kern 2']);
    expect(m.map((x) => x.getAttribute('aria-valuenow'))).toEqual(['20', '30']); // (10+30)/2, (20+40)/2
  });

  it('offline-Thread: grau, Text „offline“, kein Meter, Kern-Mittel ohne ihn', () => {
    set(cpu([10, 20, -1, 40]));
    const b0 = boxes()[0];
    expect(meters(b0).length).toBe(1);
    expect(b0.querySelector('.off-bar')).not.toBeNull();
    expect(b0.textContent).toContain(de['tiles.cpu.offline']);
    expect(b0.textContent).toContain('Thread 2: offline');
    toggle(de['tiles.cpu.viewCores']).click();
    fixture.detectChanges();
    expect(meters()[0].getAttribute('aria-valuenow')).toBe('10');
  });

  it('Kern mit allen Threads offline zeigt in der Kernansicht „offline“', () => {
    set(cpu([-1, 20, -1, 40]));
    toggle(de['tiles.cpu.viewCores']).click();
    fixture.detectChanges();
    expect(meters().map((m) => m.getAttribute('aria-label'))).toEqual(['Kern 2']);
    expect(el().textContent).toContain('Kern 1: offline');
  });

  it('ohne Frequenz: keine Frequenzanzeige; 0 MHz = unbekannt → „–“', () => {
    set(cpu([10, 20, 30, 40]));
    expect(el().querySelectorAll('.freq').length).toBe(0);
    expect(el().textContent).not.toContain('MHz');
    set(cpu([10, 20, 30, 40], { freqMHz: [0, 3400, 0, 0] }));
    const f = [...el().querySelectorAll('.freq')].map((x) => x.textContent?.trim());
    expect(f).toEqual([de['common.noValue'], de['common.noValue'], `3.400${NBSP}MHz`, de['common.noValue']]);
  });

  it('ohne SMT kein Umschalter; ohne Topologie ein Kasten je Thread', () => {
    set(cpu([10, 20]), null);
    expect(el().querySelector('.seg')).toBeNull();
    expect(boxes().length).toBe(2);
    expect(el().querySelector('.core-label')).toBeNull();
    expect(meters().map((m) => m.getAttribute('aria-label'))).toEqual(['Thread 0', 'Thread 1']);
  });

  it('zeigt bei mehreren Sockeln die Sockel-ID und kennzeichnet Threads ohne Topologie', () => {
    set(cpu([10, 20, 30, 40]), [
      { cpu: 0, core: 0, package: 0 }, { cpu: 1, core: 0, package: 0 },
      { cpu: 2, core: 0, package: 4 },
    ]);
    expect([...el().querySelectorAll('.core-label')].map((label) => label.textContent?.trim()))
      .toEqual(['Sockel 0, Kern 1', 'Sockel 4, Kern 2']);
    toggle(de['tiles.cpu.viewCores']).click();
    fixture.detectChanges();
    expect(meters().map((m) => m.getAttribute('aria-label')))
      .toEqual(['Sockel 0, Kern 1', 'Sockel 4, Kern 2', 'Thread 3']);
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
