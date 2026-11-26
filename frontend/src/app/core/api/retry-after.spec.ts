import { HttpErrorResponse, HttpHeaders } from '@angular/common/http';
import { EnvironmentInjector, createEnvironmentInjector, provideZonelessChangeDetection, runInInjectionContext } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { Countdown, RETRY_AFTER_MAX_SECONDS, createCountdown, retryAfterSeconds } from './retry-after';

function err(status: number, retryAfter?: string): HttpErrorResponse {
  const headers = new HttpHeaders(retryAfter === undefined ? {} : { 'Retry-After': retryAfter });
  return new HttpErrorResponse({ status, error: { error: 'rate_limited' }, headers });
}

describe('retryAfterSeconds', () => {
  it('liest Ganzzahl-Sekunden aus einer 429-Antwort', () => {
    expect(retryAfterSeconds(err(429, '30'))).toBe(30);
    expect(retryAfterSeconds(err(429, ' 7 '))).toBe(7);
  });

  it('begrenzt sehr große Werte auf die Obergrenze', () => {
    expect(retryAfterSeconds(err(429, '999999'))).toBe(RETRY_AFTER_MAX_SECONDS);
    expect(retryAfterSeconds(err(429, '120'), 60)).toBe(60);
  });

  it.each([
    ['fehlender Header', undefined],
    ['leer', ''],
    ['null', '0'],
    ['negativ', '-5'],
    ['Dezimalzahl', '1.5'],
    ['Exponent', '1e3'],
    ['HTTP-Datum', 'Wed, 21 Oct 2026 07:28:00 GMT'],
    ['zu viele Stellen', '1234567'],
    ['Text', 'abc'],
  ])('ignoriert ungültigen Header (%s)', (_label, value) => {
    expect(retryAfterSeconds(err(429, value))).toBeNull();
  });

  it('ignoriert andere Status und Nicht-HTTP-Fehler', () => {
    expect(retryAfterSeconds(err(401, '30'))).toBeNull();
    expect(retryAfterSeconds(err(503, '30'))).toBeNull();
    expect(retryAfterSeconds(new Error('x'))).toBeNull();
    expect(retryAfterSeconds(null)).toBeNull();
  });
});

describe('createCountdown', () => {
  let injector: EnvironmentInjector;
  let countdown: Countdown;

  beforeEach(() => {
    vi.useFakeTimers();
    TestBed.configureTestingModule({ providers: [provideZonelessChangeDetection()] });
    injector = createEnvironmentInjector([], TestBed.inject(EnvironmentInjector));
    countdown = runInInjectionContext(injector, () => createCountdown());
  });

  afterEach(() => {
    try { injector.destroy(); } catch { /* im Test bereits zerstört */ }
    vi.useRealTimers();
  });

  it('startet bei 0', () => {
    expect(countdown.seconds()).toBe(0);
  });

  it('zählt sekundengenau herunter und stoppt bei 0', () => {
    countdown.start(3);
    expect(countdown.seconds()).toBe(3);
    vi.advanceTimersByTime(1000);
    expect(countdown.seconds()).toBe(2);
    vi.advanceTimersByTime(2000);
    expect(countdown.seconds()).toBe(0);
    expect(vi.getTimerCount()).toBe(0);
  });

  it('ersetzt einen laufenden Countdown ohne zweiten Timer', () => {
    countdown.start(10);
    countdown.start(2);
    expect(vi.getTimerCount()).toBe(1);
    expect(countdown.seconds()).toBe(2);
  });

  it('stop() setzt auf 0 und räumt den Timer auf', () => {
    countdown.start(5);
    countdown.stop();
    expect(countdown.seconds()).toBe(0);
    expect(vi.getTimerCount()).toBe(0);
  });

  it.each([0, -3, Number.NaN, Number.POSITIVE_INFINITY])('ignoriert ungültigen Startwert %s', (value) => {
    countdown.start(value);
    expect(countdown.seconds()).toBe(0);
    expect(vi.getTimerCount()).toBe(0);
  });

  it('räumt den Timer beim Zerstören des Besitzers auf', () => {
    countdown.start(30);
    expect(vi.getTimerCount()).toBe(1);
    injector.destroy();
    expect(vi.getTimerCount()).toBe(0);
  });

  it('muss im Injection-Kontext erzeugt werden', () => {
    expect(() => createCountdown()).toThrow();
  });
});
