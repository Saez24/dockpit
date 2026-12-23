import { HttpErrorResponse } from '@angular/common/http';
import { TestBed } from '@angular/core/testing';
import de from '../../../../../i18n/de.json';
import { LOCALE_LOADER } from '../../../../core/i18n/locale-messages';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { composeErrorText, findingText, isTruncated, mergeNoService, sortWarnings, warningList, warningText, warningValue } from './compose-texts';

interface FsLike {
  readFileSync(path: string, encoding: 'utf8'): string;
}
const NODE_FS = 'node:fs';
const cwd = (globalThis as unknown as { process: { cwd(): string } }).process.cwd();
const warning = (code: string, value: string, level = 'normal', isNew = true) => ({ code, value, level, new: isNew });

describe('Compose-Texte', () => {
  let locale: LocaleService;
  beforeEach(async () => {
    TestBed.configureTestingModule({ providers: [{ provide: LOCALE_LOADER, useValue: async () => de }] });
    locale = TestBed.inject(LocaleService);
    await locale.init();
  });

  it('jeder Befund- und Warncode aus docs/API.md hat einen Text', async () => {
    const fs = (await import(/* @vite-ignore */ NODE_FS)) as FsLike;
    const doc = fs.readFileSync(`${cwd}/../docs/API.md`, 'utf8');
    const section = (from: string, to: string) => doc.slice(doc.indexOf(from), doc.indexOf(to));
    // Nur die erste Spalte der Tabellen.
    const codes = (text: string) => text.split('\n').filter((l) => l.startsWith('| `'))
      .flatMap((l) => [...l.split('|')[1].matchAll(/`([a-z_]+)`/g)].map((m) => m[1]));
    const findings = codes(section('**Befundcodes**', '**Warncodes**'));
    const warnings = codes(section('**Warncodes**', '### Update-Check'));
    expect(findings.length).toBeGreaterThan(30);
    expect(warnings.length).toBeGreaterThan(30);
    expect(findings.filter((c) => !locale.has(`composeFindings.${c}`))).toEqual([]);
    expect(warnings.filter((c) => !locale.has(`composeWarnings.${c}`))).toEqual([]);
  });

  it('jeder Grund, Zustand und Ausgang hat einen Text', () => {
    const keys = [
      ...['state', 'folders', 'sandbox', 'unit', 'up', 'timeout', 'verify', 'stop', 'start', 'remove'].map((r) => `compose.job.reason.${r}`),
      ...['folders', 'up', 'verify', 'done', 'stopping', 'starting', 'removing'].map((p) => `compose.job.phase.${p}`),
      ...['running', 'completed', 'disabled', 'starting', 'unhealthy', 'restarting', 'exited', 'created', 'paused', 'dead', 'missing', 'unknown'].map((s) => `compose.job.state.${s}`),
      ...['stopped', 'started', 'unchanged', 'removed', 'already_gone', 'kept', 'failed', 'open'].map((s) => `compose.job.result.${s}`),
      ...['network_kept', 'volume_kept', 'restart_failed'].map((n) => `compose.job.note.${n}`),
      ...['others_writable', 'not_owner', 'owner_changed', 'container_writable', 'bind_contains_project'].map((r) => `compose.draft.reason.${r}`),
      ...['compose_missing', 'compose_untrusted', 'compose_outdated', 'dbus_missing', 'docker_socket_unusable'].map((r) => `compose.unavailable.reason.${r}`),
      ...['not_deployed', 'running', 'partial', 'stopped', 'unknown'].map((s) => `compose.list.state.${s}`),
      ...['form', 'outside_home', 'hidden', 'symlink', 'not_directory', 'in_use'].map((r) => `compose.error.dir.${r}`),
      ...['exists', 'name', 'driver', 'parent', 'subnet', 'gateway', 'ip_range', 'overlap'].map((r) => `compose.create.error.${r}`),
      ...['applied', 'failed', 'cancelled', 'interrupted', 'removed', 'remove_partial'].map((o) => `compose.outcome.${o}`),
    ];
    expect(keys.filter((k) => !locale.has(k))).toEqual([]);
  });

  it('erkennt gekürzte Werte nur, wenn sie kein JSON mehr sind', () => {
    expect(isTruncated('{"source":"/a…')).toBe(true);
    expect(isTruncated('"Ende…"')).toBe(false);
    expect(isTruncated('true')).toBe(false);
    expect(warningValue(locale, warning('bind', '{"source":"/a…'))).toBe('{"source":"/a…');
  });

  it('formatiert Binds und füllt Platzhalter aus dem Wert', () => {
    const bind = warning('bind', '{"source":"/srv/a","target":"/data","mode":"ro"}');
    expect(warningValue(locale, bind)).toBe(`/srv/a → /data (${de['compose.bind.ro']})`);
    expect(warningText(locale, warning('network_driver', '{"name":"n","driver":"macvlan"}'))).toContain('macvlan');
    expect(warningText(locale, warning('unbekannt_neu', 'true'))).toBe(de['compose.warning.unknown']);
    expect(findingText(locale, { code: 'constructor' })).toBe(de['compose.finding.unknown']);
  });

  it('fehlende .env hat einen eigenen Text', () => {
    const missing = (reason?: string) => composeErrorText(locale,
      new HttpErrorResponse({ status: 404, error: { error: 'compose_file_missing', reason } }));
    expect(missing('dotenv')).toBe(de['compose.error.file_missing.dotenv']);
    expect(missing()).toBe(de['errors.compose_file_missing']);
  });

  it('fasst no_service_selected zu einer Meldung zusammen', () => {
    const code = 'no_service_selected';
    const merged = mergeNoService([{ code, name: 'db' }, { code, name: 'web' }]);
    expect(merged.profiles).toEqual(['db', 'web']);
    expect(merged.findings.length).toBe(1);
    expect(findingText(locale, merged.findings[0])).toBe(de['composeFindings.no_service_selected']);
    expect(findingText(locale, { code })).toBe(de['composeFindings.no_service_selected.none']);
  });

  it('sortiert hoch vor normal, neu vor alt', () => {
    const rows = [warning('a', '', 'normal', false), warning('b', '', 'high', false), warning('c', '', 'normal', true), warning('d', '', 'high', true)];
    expect(sortWarnings(rows).map((w) => w.code)).toEqual(['d', 'b', 'c', 'a']);
  });

  it('container_reference_external: Namen, Gesamtzahl, „nicht vollständig prüfbar“; kaputter Wert bleibt roh', () => {
    const refs = (containers: string[], total: number, complete: boolean) =>
      warning('container_reference_external', JSON.stringify({ containers, total, complete }), 'high');
    expect(warningList(locale, refs(['a', 'b'], 2, true))).toEqual({ items: ['a', 'b'], notes: [] });
    expect(warningList(locale, refs(['a'], 5, false))).toEqual({
      items: ['a'], notes: ['Dockpit zeigt 1 von 5 Containern.', de['compose.references.incomplete']],
    });
    expect(warningText(locale, refs([], 0, false))).toBe(de['compose.references.unknown']);
    expect(warningText(locale, refs(['a'], 1, true))).toBe(de['composeWarnings.container_reference_external']);
    expect(warningList(locale, warning('container_reference_external', '{"containers":["abc…'))).toBeNull();
    expect(warningList(locale, warning('inputs_changed', '{"names":["configs/x"]}'))).toEqual({ items: ['configs/x'], notes: [] });
    expect(warningList(locale, warning('privileged', 'true'))).toBeNull();
  });
});
