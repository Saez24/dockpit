import { provideZonelessChangeDetection } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import de from '../../../i18n/de.json';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { Bar, clampPercent } from './bar';

describe('clampPercent', () => {
  it('begrenzt auf 0–100, ungültig → 0', () => {
    expect(clampPercent(0)).toBe(0);
    expect(clampPercent(42.4)).toBe(42.4);
    expect(clampPercent(100)).toBe(100);
    expect(clampPercent(150)).toBe(100);
    expect(clampPercent(-3)).toBe(0);
    expect(clampPercent(NaN)).toBe(0);
    expect(clampPercent(Infinity)).toBe(0);
    expect(clampPercent(null)).toBe(0);
    expect(clampPercent(undefined)).toBe(0);
  });
});

describe('Bar', () => {
  let fixture: ComponentFixture<Bar>;

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [provideZonelessChangeDetection(), { provide: LOCALE_LOADER, useValue: async () => de }],
    });
    await TestBed.inject(LocaleService).init();
    fixture = TestBed.createComponent(Bar);
  });

  const el = () => fixture.nativeElement as HTMLElement;
  const set = (inputs: Record<string, unknown>) => {
    for (const [k, v] of Object.entries(inputs)) fixture.componentRef.setInput(k, v);
    fixture.detectChanges();
  };

  it('role="meter" mit Wertebereich, Wert und Text', () => {
    set({ value: 42.6, label: '/mnt/data' });
    expect(el().getAttribute('role')).toBe('meter');
    expect(el().getAttribute('aria-valuemin')).toBe('0');
    expect(el().getAttribute('aria-valuemax')).toBe('100');
    expect(el().getAttribute('aria-valuenow')).toBe('43');
    expect(el().getAttribute('aria-valuetext')).toBe(de['units.percent'].replace('{value}', '43'));
    expect(el().getAttribute('aria-label')).toBe('/mnt/data');
  });

  it('Breite über SVG-rect, begrenzt, ohne style-Attribut', () => {
    const rect = () => el().querySelector('rect')!;
    set({ value: 37.5 });
    expect(rect().getAttribute('width')).toBe('37.5');
    set({ value: 250 });
    expect(rect().getAttribute('width')).toBe('100');
    expect(el().getAttribute('aria-valuenow')).toBe('100');
    set({ value: NaN });
    expect(rect().getAttribute('width')).toBe('0');
    expect(el().getAttribute('aria-valuenow')).toBe('0');
    expect(el().querySelector('[style]')).toBeNull();
    expect(el().hasAttribute('style')).toBe(false);
  });

  it('ohne Beschriftung kein leeres aria-label', () => {
    set({ value: 1 });
    expect(el().hasAttribute('aria-label')).toBe(false);
  });

  it('Schwellen gelten einschließlich des Grenzwerts', () => {
    set({ warnAt: 40, badAt: 80, value: 39.9 });
    expect(el().classList).not.toContain('warn');
    set({ value: 40 });
    expect(el().classList).toContain('warn');
    expect(el().classList).not.toContain('bad');
    set({ value: 79.9 });
    expect(el().classList).toContain('warn');
    set({ value: 80 });
    expect(el().classList).toContain('bad');
    expect(el().classList).not.toContain('warn');
  });

  it('ohne Schwellen nie warn/bad', () => {
    set({ value: 100 });
    expect(el().classList).not.toContain('warn');
    expect(el().classList).not.toContain('bad');
  });
});
