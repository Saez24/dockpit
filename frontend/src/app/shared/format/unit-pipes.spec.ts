import { registerLocaleData } from '@angular/common';
import localeDe from '@angular/common/locales/de';
import { Component, LOCALE_ID, provideZonelessChangeDetection, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import de from '../../../i18n/de.json';
import { LOCALE_LOADER } from '../../core/i18n/locale-messages';
import { LocaleService } from '../../core/i18n/locale.service';
import { BytesPerSecPipe, BytesPipe, KibPipe, LinkSpeedPipe, NumPipe, PctPipe, UptimePipe, WattPipe } from './unit-pipes';

registerLocaleData(localeDe);

@Component({
  imports: [BytesPipe, BytesPerSecPipe, KibPipe, PctPipe, UptimePipe, WattPipe],
  template: `<span id="b">{{ v() | bytes }}</span><span id="k">{{ v() | kib }}</span><span id="r">{{ v() | bytesPerSec }}</span><span id="p">{{ v() | pct }}</span><span id="p1">{{ v() | pct: 1 }}</span><span id="w">{{ v() | watt }}</span><span id="u">{{ v() | uptime }}</span>`,
})
class Host {
  readonly v = signal<number | null>(1536);
}

describe('Einheiten-Pipes', () => {
  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        { provide: LOCALE_ID, useValue: 'de' },
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
  });

  const text = (el: HTMLElement, id: string) => el.querySelector(`#${id}`)?.textContent;

  it('formatieren im Template mit LOCALE_ID und i18n-Einheiten', () => {
    const fixture = TestBed.createComponent(Host);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(text(el, 'b')).toBe('1,5\u00a0KiB');
    expect(text(el, 'k')).toBe('1,5\u00a0MiB');
    expect(text(el, 'r')).toBe('1,5\u00a0KiB/s');
    expect(text(el, 'p')).toBe('1.536\u00a0%');
    expect(text(el, 'p1')).toBe('1.536,0\u00a0%');
    expect(text(el, 'w')).toBe('1.536,0\u00a0W');
    expect(text(el, 'u')).toBe('25\u00a0Min.');
  });

  it('pure: neuer Wert → neue Ausgabe; null → Platzhalter', () => {
    const fixture = TestBed.createComponent(Host);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    fixture.componentInstance.v.set(0);
    fixture.detectChanges();
    expect(text(el, 'b')).toBe('0\u00a0B');
    expect(text(el, 'p')).toBe('0\u00a0%');
    fixture.componentInstance.v.set(null);
    fixture.detectChanges();
    for (const id of ['b', 'k', 'r', 'p', 'p1', 'w', 'u']) expect(text(el, id), id).toBe(de['common.noValue']);
  });

  it('Pipes direkt im Injection-Kontext', () => {
    TestBed.runInInjectionContext(() => {
      expect(new BytesPipe().transform(1024)).toBe('1,0\u00a0KiB');
      expect(new KibPipe().transform(1024)).toBe('1,0\u00a0MiB');
      expect(new BytesPerSecPipe().transform(NaN)).toBe(de['common.noValue']);
      expect(new PctPipe().transform(33.333, 2)).toBe('33,33\u00a0%');
      expect(new WattPipe().transform(-5)).toBe(de['common.noValue']);
      expect(new UptimePipe().transform(86400)).toBe('1\u00a0Tg. 0\u00a0Std.');
      expect(new NumPipe().transform(1.254, 2)).toBe('1,25');
      expect(new NumPipe().transform(null, 2)).toBe(de['common.noValue']);
      expect(new LinkSpeedPipe().transform(1000)).toBe('1\u00a0Gbit/s');
    });
  });
});
