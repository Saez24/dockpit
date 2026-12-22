import { HttpErrorResponse, HttpHeaders } from '@angular/common/http';
import { provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import de from '../../../../i18n/de.json';
import type { PullStatus } from '../../../core/api/image-pull';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { isImagePresent, PULL_PHASE_KEYS, PULL_REF_KEYS, pinnedTag, pullResultText, pullStartErrorText } from './pull-messages';

const dict: Readonly<Record<string, string>> = de;

function status(patch: Partial<PullStatus>): PullStatus {
  return {
    jobId: 'A'.repeat(22), kind: 'pull', ref: 'docker.io/library/nginx:1.27', pinnedByDigest: false, phase: 'done',
    outcome: 'failed', code: '', bytes: { current: 0, total: 0 }, layers: { total: 0, done: 0, cached: 0 }, imageId: null, ...patch,
  };
}

const httpError = (status: number, body: unknown, headers?: Record<string, string>) =>
  new HttpErrorResponse({ status, error: body, headers: new HttpHeaders(headers) });

describe('Pull-Meldungen', () => {
  let locale: LocaleService;

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [provideZonelessChangeDetection(), { provide: LOCALE_LOADER, useValue: async () => de }],
    });
    locale = TestBed.inject(LocaleService);
    await locale.init();
  });

  it('alle Schlüssel der Tabellen stehen in de.json', () => {
    for (const key of [...Object.values(PULL_REF_KEYS), ...Object.values(PULL_PHASE_KEYS)]) expect(dict[key], key).toBeTruthy();
  });

  it.each([
    ['image_not_found', 'pull.code.image_not_found'],
    ['registry_rate_limited', 'pull.code.registry_rate_limited'],
    ['registry_unreachable', 'pull.code.registry_unreachable'],
    ['registry_auth_failed', 'pull.code.registry_auth_failed'],
    ['size_limit_exceeded', 'pull.code.size_limit_exceeded'],
    ['insufficient_space', 'pull.code.insufficient_space'],
    ['timeout', 'pull.code.timeout'],
    ['verify_failed', 'pull.code.pull_failed'],
    ['pull_failed', 'pull.code.pull_failed'],
    ['irgendwas_neues', 'pull.code.pull_failed'],
  ])('failed/%s → eigener Text', (code, key) => {
    expect(pullResultText(locale, status({ code }))).toBe(dict[key]);
  });

  it('pulled, cancelled und shutdown', () => {
    expect(pullResultText(locale, status({ outcome: 'pulled' }))).toBe(dict['pull.code.pulled']);
    expect(pullResultText(locale, status({ outcome: 'cancelled', code: 'cancelled' }))).toBe(dict['pull.code.cancelled']);
    expect(pullResultText(locale, status({ outcome: 'cancelled', code: 'shutdown' }))).toBe(dict['pull.code.shutdown']);
    expect(pullResultText(locale, status({ outcome: 'cancelled', code: '' }))).toBe(dict['pull.code.cancelled']);
  });

  it('platform_unavailable nach dem Laden nennt das gespeicherte Image', () => {
    expect(pullResultText(locale, status({ code: 'platform_unavailable' }))).toBe(dict['pull.code.platform_unavailable']);
    expect(pullResultText(locale, status({ code: 'platform_unavailable', imageId: `sha256:${'b'.repeat(64)}` })))
      .toBe(`${dict['pull.code.platform_unavailable']} ${dict['pull.code.imageKept']}`);
  });

  it.each(['ref_invalid', 'ref_tag_required', 'registry_not_allowed'])('422 invalid_input mit Befund %s', (code) => {
    const err = httpError(422, { error: 'invalid_input', violations: [{ code, path: 'ref' }] });
    expect(pullStartErrorText(locale, err)).toBe(dict[`pull.ref.${code}`]);
  });

  it.each(['pull_unsupported', 'registry_insecure', 'insufficient_space', 'pull_busy', 'too_many_streams', 'helper_unavailable', 'internal'])(
    'Startfehler %s → errors.<code>', (code) => {
      expect(pullStartErrorText(locale, httpError(422, { error: code }))).toBe(dict[`errors.${code}`]);
    },
  );

  it('rate_limited nennt die Wartezeit, unbekannte Befunde und Rohtexte erscheinen nie', () => {
    expect(pullStartErrorText(locale, httpError(429, { error: 'rate_limited' }, { 'Retry-After': '10' })))
      .toBe(dict['errors.rate_limited_wait'].replace('{seconds}', '10'));
    expect(pullStartErrorText(locale, httpError(400, { error: 'invalid_input', violations: [{ code: '<b>x</b>' }] })))
      .toBe(dict['errors.invalid_input']);
    expect(pullStartErrorText(locale, httpError(500, 'stack trace'))).toBe(dict['errors.unknown']);
  });

  it('image_present nur bei 409', () => {
    expect(isImagePresent(httpError(409, { error: 'image_present', imageId: 'x' }))).toBe(true);
    expect(isImagePresent(httpError(422, { error: 'image_present' }))).toBe(false);
    expect(isImagePresent(new Error('x'))).toBe(false);
  });

  it('pinnedTag liest den Tag vor dem Digest', () => {
    const digest = `sha256:${'c'.repeat(64)}`;
    expect(pinnedTag(`docker.io/library/nginx:1.27@${digest}`)).toBe('1.27');
    expect(pinnedTag(`docker.io/library/nginx@${digest}`)).toBe('');
    expect(pinnedTag('docker.io/library/nginx:1.27')).toBe('');
  });
});
