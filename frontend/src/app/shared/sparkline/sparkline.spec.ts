import { provideZonelessChangeDetection, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import de from '../../../i18n/de.json';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { HistoryKey, MonitorService } from '../../core/monitor/monitor.service';
import { RingBuffer } from '../../core/monitor/ring-buffer';
import { SPARK_H, SPARK_W, Sparkline, sparklinePath } from './sparkline';

function filled(capacity: number, values: number[]): RingBuffer {
  const b = new RingBuffer(capacity);
  values.forEach((v) => b.push(v));
  return b;
}

describe('sparklinePath', () => {
  it('weniger als zwei Punkte oder max ≤ 0 → leer', () => {
    expect(sparklinePath(filled(5, []), 100)).toBe('');
    expect(sparklinePath(filled(5, [50]), 100)).toBe('');
    expect(sparklinePath(filled(5, [1, 2]), 0)).toBe('');
    expect(sparklinePath(filled(5, [1, 2]), NaN)).toBe('');
  });

  it('voller Puffer: über die ganze Breite, 0 unten, max oben', () => {
    const d = sparklinePath(filled(3, [0, 50, 100]), 100);
    expect(d).toBe(`M0.0 ${SPARK_H.toFixed(1)}L50.0 ${(SPARK_H / 2).toFixed(1)}L${SPARK_W.toFixed(1)} 0.0`);
  });

  it('halb voller Puffer: neuester Wert rechts', () => {
    const d = sparklinePath(filled(5, [100, 100]), 100);
    expect(d).toBe('M75.0 0.0L100.0 0.0');
  });

  it('Werte außerhalb 0…max werden abgeschnitten', () => {
    const d = sparklinePath(filled(2, [-10, 500]), 100);
    expect(d).toBe(`M0.0 ${SPARK_H.toFixed(1)}L100.0 0.0`);
  });

  it('NaN erzeugt eine Lücke (neuer Teilpfad)', () => {
    const d = sparklinePath(filled(5, [0, 0, NaN, 0, 0]), 1);
    expect(d.match(/M/g)?.length).toBe(2);
    expect(d).toBe('M0.0 30.0L25.0 30.0M75.0 30.0L100.0 30.0');
  });

  it('nach Überlauf in zeitlicher Reihenfolge', () => {
    const d = sparklinePath(filled(2, [100, 0, 100]), 100); // 100 fällt heraus
    expect(d).toBe(`M0.0 ${SPARK_H.toFixed(1)}L100.0 0.0`);
  });
});

describe('Sparkline', () => {
  let fixture: ComponentFixture<Sparkline>;
  let history: Record<HistoryKey, RingBuffer>;
  let version: ReturnType<typeof signal<number>>;

  beforeEach(async () => {
    history = { cpu: new RingBuffer(5), rx: new RingBuffer(5), tx: new RingBuffer(5), power: new RingBuffer(5), memPct: new RingBuffer(5) };
    version = signal(0);
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: MonitorService, useValue: { history, historyVersion: version } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    fixture = TestBed.createComponent(Sparkline);
    fixture.componentRef.setInput('series', 'cpu');
    fixture.componentRef.setInput('max', 100);
  });

  const el = () => fixture.nativeElement as HTMLElement;
  const path = () => el().querySelector('path');
  const push = (key: HistoryKey, ...vals: number[]) => {
    vals.forEach((v) => history[key].push(v));
    version.update((v) => v + 1);
    fixture.detectChanges();
  };

  it('ist ein Bild mit Beschriftung aus i18n, SVG selbst versteckt', () => {
    fixture.detectChanges();
    expect(el().getAttribute('role')).toBe('img');
    expect(el().getAttribute('aria-label')).toBe(de['common.historyLabel']);
    fixture.componentRef.setInput('label', 'CPU');
    fixture.detectChanges();
    expect(el().getAttribute('aria-label')).toBe(de['common.historyAria'].replace('{label}', 'CPU'));
    const svg = el().querySelector('svg')!;
    expect(svg.getAttribute('aria-hidden')).toBe('true');
    expect(svg.getAttribute('viewBox')).toBe(`0 0 ${SPARK_W} ${SPARK_H}`);
  });

  it('zeichnet neu, wenn historyVersion steigt (Puffer in-place beschrieben)', () => {
    fixture.detectChanges();
    expect(path()).toBeNull();
    push('cpu', 0, 100);
    const first = path()?.getAttribute('d');
    expect(first).toBe('M75.0 30.0L100.0 0.0');
    push('cpu', 50);
    expect(path()?.getAttribute('d')).not.toBe(first);
    expect(path()?.getAttribute('d')).toBe('M50.0 30.0L75.0 0.0L100.0 15.0');
  });

  it('ohne max: Skalierung auf das Maximum der Reihe', () => {
    fixture.componentRef.setInput('series', 'rx');
    fixture.componentRef.setInput('max', undefined);
    push('rx', 1000, 4000);
    expect(path()?.getAttribute('d')).toBe('M75.0 22.5L100.0 0.0');
  });

  it('Puffer geleert → Pfad verschwindet', () => {
    push('cpu', 1, 2, 3);
    expect(path()).not.toBeNull();
    history.cpu.clear();
    version.update((v) => v + 1);
    fixture.detectChanges();
    expect(path()).toBeNull();
  });

  it('kein style-Attribut im DOM (CSP)', () => {
    push('cpu', 10, 20);
    expect(el().querySelector('[style]')).toBeNull();
    expect(el().hasAttribute('style')).toBe(false);
  });
});
