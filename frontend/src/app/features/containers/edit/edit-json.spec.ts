import { parseSpecJson } from './edit-json';
import { fullSpec, nullSpec } from './edit-spec.fixtures';

describe('parseSpecJson', () => {
  it('akzeptiert vollständige Specs mit null und Werten', () => {
    for (const spec of [nullSpec(), fullSpec()]) {
      expect(parseSpecJson(JSON.stringify(spec))).toEqual({ ok: true, spec });
    }
  });

  it('meldet Parse-Fehler und Nicht-Objekte', () => {
    expect(parseSpecJson('{ "name": ')).toEqual({ ok: false, reason: 'parse' });
    expect(parseSpecJson('[]')).toEqual({ ok: false, reason: 'parse' });
    expect(parseSpecJson('null')).toEqual({ ok: false, reason: 'parse' });
  });

  it('nennt unbekannte Schlüssel auf jeder Ebene (vor Typfehlern)', () => {
    const spec = { ...fullSpec(), imag: 'x', tty: 'ja', __proto__x: 1 } as Record<string, unknown>;
    (spec['ports'] as Record<string, unknown>[])[0]['hostport'] = 1;
    expect(parseSpecJson(JSON.stringify(spec))).toEqual({
      ok: false, reason: 'unknown', keys: ['imag', '__proto__x', 'ports[0].hostport'],
    });
    expect(parseSpecJson('{"__proto__": {}}')).toEqual(expect.objectContaining({ reason: 'unknown', keys: ['__proto__'] }));
  });

  it('nennt falsche Typen und fehlende Schlüssel', () => {
    const spec = { ...fullSpec(), tty: 'ja', labels: { a: 1 }, healthcheck: { ...fullSpec().healthcheck!, retries: '3' } } as Record<string, unknown>;
    delete spec['groupAdd'];
    expect(parseSpecJson(JSON.stringify(spec))).toEqual({
      ok: false, reason: 'type', keys: ['labels.a', 'healthcheck.retries', 'tty', 'groupAdd'],
    });
  });
});
