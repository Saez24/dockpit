import { HttpErrorResponse, HttpHeaders } from '@angular/common/http';
import { provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import de from '../../../../i18n/de.json';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { removeErrorInfo } from './remove-errors';

const dict: Record<string, string> = de;

describe('removeErrorInfo', () => {
  let locale: LocaleService;
  const err = (status: number, body: unknown, headers: Record<string, string> = {}) =>
    new HttpErrorResponse({ status, error: body, headers: new HttpHeaders(headers) });

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [provideZonelessChangeDetection(), { provide: LOCALE_LOADER, useValue: async () => de }],
    });
    locale = TestBed.inject(LocaleService);
    await locale.init();
  });

  it('jeder Code aus §9 hat einen eigenen Text', () => {
    const cases: [number, string][] = [
      [400, 'invalid_input'], [400, 'bad_request'], [403, 'denied'], [404, 'not_found'], [409, 'container_not_stopped'],
      [409, 'edit_in_progress'], [409, 'busy'], [409, 'conflict'], [422, 'remove_refused'], [422, 'remove_unsupported'],
      [429, 'rate_limited'], [429, 'too_many_confirmations'], [502, 'docker_error'], [503, 'remove_unavailable'],
    ];
    for (const [status, code] of cases) {
      const text = removeErrorInfo(err(status, { error: code }), 'preview', locale).text;
      expect(Object.values(dict), code).toContain(text);
      expect(text, code).not.toBe(de['errors.unknown']);
    }
  });

  it('bestehende Codes über den allgemeinen Katalog', () => {
    expect(removeErrorInfo(err(502, { error: 'helper_unavailable' }), 'remove', locale).text).toBe(de['errors.helper_unavailable']);
    expect(removeErrorInfo(err(503, { error: 'docker_unavailable' }), 'remove', locale).text).toBe(de['errors.docker_unavailable']);
    expect(removeErrorInfo(err(403, { error: 'elevation_required' }), 'remove', locale).text).toBe(de['errors.elevation_required']);
    expect(removeErrorInfo(err(500, { error: 'internal' }), 'remove', locale).text).toBe(de['errors.internal']);
    expect(removeErrorInfo(err(500, 'kaputt'), 'remove', locale).text).toBe(de['errors.unknown']);
    expect(removeErrorInfo(new Error('x'), 'remove', locale).text).toBe(de['errors.unknown']);
  });

  it('Folgeaktionen', () => {
    const action = (status: number, code: string, op: 'preview' | 'remove' = 'remove') =>
      removeErrorInfo(err(status, { error: code }), op, locale).action;
    expect(action(403, 'denied')).toBe('reload');
    expect(action(409, 'conflict')).toBe('reload');
    expect(action(409, 'busy')).toBe('retry');
    expect(action(429, 'rate_limited', 'preview')).toBe('retry');
    expect(action(404, 'not_found')).toBe('gone');
    expect(action(504, 'remove_timeout')).toBe('uncertain');
    expect(action(504, 'x')).toBe('uncertain');
    expect(action(409, 'container_not_stopped')).toBe('stop');
    expect(action(409, 'edit_in_progress')).toBe('none');
  });

  it('keine Antwort: beim Entfernen unklar, bei der Vorschau Netzfehler', () => {
    expect(removeErrorInfo(err(0, null), 'remove', locale)).toMatchObject({ action: 'uncertain', text: de['remove.error.uncertain'] });
    expect(removeErrorInfo(err(0, null), 'preview', locale)).toMatchObject({ action: 'none', text: de['errors.network'] });
  });

  it('Retry-After: Ganzzahl, begrenzt, sonst 2 s', () => {
    const wait = (h: Record<string, string>) => removeErrorInfo(err(409, { error: 'busy' }, h), 'remove', locale).retryAfter;
    expect(wait({ 'Retry-After': '5' })).toBe(5);
    expect(wait({ 'Retry-After': '9999' })).toBe(30);
    expect(wait({ 'Retry-After': 'Wed, 21 Oct 2026 07:28:00 GMT' })).toBe(2);
    expect(wait({})).toBe(2);
  });

  it('container_not_stopped: Text nach Zustand, unbekannter Zustand allgemein', () => {
    const info = (state: unknown) => removeErrorInfo(err(409, { error: 'container_not_stopped', state }), 'remove', locale);
    expect(info('paused').text).toBe(de['remove.error.not_stopped_paused']);
    expect(info('removing')).toMatchObject({ text: de['remove.error.not_stopped_removing'], action: 'none' });
    expect(info('running').text).toBe(de['remove.error.container_not_stopped']);
    expect(info('<x>').text).toBe(de['remove.error.container_not_stopped']);
  });

  it('remove_refused: Projektname nur nach Compose-Regel, Swarm und ohne Befund', () => {
    const text = (violations: unknown) => removeErrorInfo(err(422, { error: 'remove_refused', violations }), 'preview', locale).text;
    expect(text([{ code: 'compose_managed', project: 'media' }])).toBe('Dieser Container gehört zum Stack „media“. Entferne ihn über den Stack.');
    expect(text([{ code: 'compose_managed', project: 'Media<script>' }])).toBe(de['remove.error.refused_compose']);
    expect(text([{ code: 'compose_managed' }])).toBe(de['remove.error.refused_compose']);
    expect(text([{ code: 'swarm_managed' }])).toBe(de['remove.error.refused_swarm']);
    expect(text(undefined)).toBe(de['remove.error.remove_refused']);
    expect(text('kaputt')).toBe(de['remove.error.remove_refused']);
  });
});
