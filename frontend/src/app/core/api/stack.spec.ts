import {
  isStackName, parseFindings, parseSaveResult, parseStackDetail, parseStackJobStatus, parseStackList, parseStackPreview,
  parseValidateResult, StackResponseError, utf8Length,
} from './stack';
import { parseStackUpdatePreview } from './stack-update';
import { JOB_ID, LIST, MEDIA_DETAIL, REV_A } from './stack.fixtures';

describe('stack: Namen', () => {
  it.each(['media', 'a', '0x', 'a_b-c', 'a'.repeat(32)])('%s ist gültig', (name) => {
    expect(isStackName(name)).toBe(true);
  });

  it.each(['', 'Media', '-a', '_a', 'a'.repeat(33), 'a b', 'a.b', 'app-dockpit-bak-1', 'ä', 'a/b', 'a\n'])('%j ist ungültig', (name) => {
    expect(isStackName(name)).toBe(false);
  });
});

describe('stack: Prüfung der Antworten', () => {
  it('Liste: gültige Antwort, lastOutcome leer vereinheitlicht', () => {
    const raw = structuredClone(LIST) as unknown as Record<string, unknown>;
    (raw['stacks'] as Record<string, unknown>[])[1]['lastOutcome'] = undefined;
    const list = parseStackList(raw);
    expect(list.stacks.map((s) => s.name)).toEqual(['media', 'test']);
    expect(list.stacks[1].lastOutcome).toBe('');
    expect(list.dockerUnavailable).toBeUndefined();
    expect(parseStackList({ ...LIST, dockerUnavailable: true }).dockerUnavailable).toBe(true);
  });

  it.each([
    ['kein Objekt', null],
    ['ungültiger Stack-Name', { ...LIST, stacks: [{ ...LIST.stacks[0], name: 'Bad' }] }],
    ['unbekannter Dienstzustand', { ...LIST, stacks: [{ ...LIST.stacks[0], services: [{ ...LIST.stacks[0].services[0], state: 'zombie' }] }] }],
    ['unbekannter sync', { ...LIST, stacks: [{ ...LIST.stacks[0], services: [{ ...LIST.stacks[0].services[0], sync: 'x' }] }] }],
    ['negative Anzahl', { ...LIST, stacks: [{ ...LIST.stacks[0], orphanedServices: -1 }] }],
    ['fremdes Projekt mit ungültigem Namen', { ...LIST, unmanagedProjects: ['<b>'] }],
    ['zu viele Dienste', { ...LIST, stacks: [{ ...LIST.stacks[0], services: Array(17).fill(LIST.stacks[0].services[0]) }] }],
  ])('Liste: %s → Fehler', (_, raw) => {
    expect(() => parseStackList(raw)).toThrow(StackResponseError);
  });

  it('Entwurf: Name muss passen, YAML ≤ 256 KiB', () => {
    expect(parseStackDetail(MEDIA_DETAIL, 'media').draft?.yaml).toBe(MEDIA_DETAIL.draft?.yaml);
    expect(() => parseStackDetail(MEDIA_DETAIL, 'other')).toThrow(StackResponseError);
    const big = { ...MEDIA_DETAIL, draft: { ...MEDIA_DETAIL.draft!, yaml: 'ä'.repeat(128 * 1024 + 1) } };
    expect(() => parseStackDetail(big, 'media')).toThrow(StackResponseError);
    const broken = parseStackDetail({ ...MEDIA_DETAIL, draft: undefined, state: 'broken', deployed: null }, 'media');
    expect(broken.draft).toBeUndefined();
    expect(broken.deployed).toBeNull();
  });

  it('Befunde: nur bekannte Felder, Steuerzeichen und Codes geprüft', () => {
    const findings = parseFindings([{ code: 'yaml_duplicate_key', path: 'services.web', line: 4, column: 3, relatedLine: 2, extra: 'x' }]);
    expect(findings).toEqual([{ code: 'yaml_duplicate_key', path: 'services.web', line: 4, column: 3, relatedLine: 2 }]);
    expect(parseFindings([{ code: 'Bad Code', path: '', line: 0, column: 0 }])).toBeNull();
    expect(parseFindings([{ code: 'x', path: 'a\u0007b', line: 0, column: 0 }])).toBeNull();
    expect(parseFindings([{ code: 'x', path: 'p', line: -1, column: 0 }])).toBeNull();
    expect(parseFindings('nope')).toBeNull();
  });

  it('Speichern und Prüfen', () => {
    expect(parseSaveResult({ revision: REV_A, findings: [] })).toEqual({ revision: REV_A, findings: [] });
    expect(() => parseSaveResult({ revision: 'short', findings: [] })).toThrow(StackResponseError);
    expect(parseValidateResult({ valid: false, findings: [], missingImages: [{ service: 'app', ref: 'nginx:1' }] }).missingImages)
      .toEqual([{ service: 'app', ref: 'nginx:1' }]);
    expect(() => parseValidateResult({ valid: 'yes' })).toThrow(StackResponseError);
  });

  it('Vorschau: Name und Nonce werden geprüft', () => {
    const preview = {
      confirmNonce: 'n'.repeat(22), expiresAt: '2026-11-30T14:00:00Z', confirmName: 'media', stack: 'media', revision: REV_A,
      order: ['app'], services: [{ service: 'app', containerName: 'media-app-1', action: 'create', image: 'nginx:1' }],
      keepBackup: false, estimatedSeconds: 40, budgetSeconds: 2700,
    };
    expect(parseStackPreview(preview, 'media').calls).toEqual([]);
    expect(() => parseStackPreview({ ...preview, confirmName: 'other' }, 'media')).toThrow(StackResponseError);
    expect(() => parseStackPreview({ ...preview, services: [{ ...preview.services[0], action: 'delete' }] }, 'media')).toThrow();
  });

  it('erkennt nur den festen E8-Rollbackmarker, ohne die Servermeldung zu übernehmen', () => {
    const message = 'Stack wurde nicht bereitgestellt, alle Dienste wurden zurückgesetzt.'
      + ' Neue Dienstversionen können Daten in Volumes bereits migriert haben. Prüfe die betroffenen Dienste.';
    const job = { jobId: JOB_ID, kind: 'stack', stack: 'media', phase: 'rolling_back', outcome: 'rolled_back' };
    const parsed = parseStackJobStatus({ ...job, message }, JOB_ID);
    expect(parsed.dataMayBeMigrated).toBe(true);
    expect(parsed).not.toHaveProperty('message');
    expect(parseStackJobStatus({ ...job, message: message + 'x' }, JOB_ID).dataMayBeMigrated).toBeUndefined();
  });

  it('Jobstatus: Kataloge, message wird nicht übernommen', () => {
    const job = parseStackJobStatus({
      jobId: JOB_ID, kind: 'stack', stack: 'media', phase: 'services', outcome: null, currentService: 'app',
      services: [{ service: 'app', action: 'replace', phase: 'new_started' }], code: '', message: 'Text', step: '', notes: [],
    }, JOB_ID);
    expect(job).not.toHaveProperty('message');
    expect(job.currentService).toBe('app');
    expect(() => parseStackJobStatus({ ...job, phase: 'exploded' }, JOB_ID)).toThrow(StackResponseError);
    expect(() => parseStackJobStatus(job, 'zzzzzzzzzzzzzzzzzzzzzz')).toThrow(StackResponseError);
  });

  it('utf8Length zählt wie TextEncoder', () => {
    for (const text of ['', 'abc', 'äöü', '€', '😀', 'a\ud800b', 'x😀ä€']) {
      expect(utf8Length(text), text).toBe(new TextEncoder().encode(text).length);
    }
  });
});

describe('Vorschau: fremder Autor', () => {
  const base = {
    stack: 'media', revision: 'A'.repeat(43), confirmName: 'media', confirmNonce: 'a'.repeat(22), expiresAt: '2026-12-20T10:00:00Z',
    order: [], services: [], keepBackup: false, estimatedSeconds: 0, budgetSeconds: 1,
  };
  const author = { draftSavedBy: 'other', draftSavedAt: '2026-12-19T10:00:00Z' };

  it('nimmt neue Ordner nur mit einem Befehl der erwarteten Form an', () => {
    const folder = { path: '/home/ops/data', owner: 'ops', mode: '0700', services: ['db'] };
    const chownCommand = "sudo chown -h 999 -- '/home/ops/data'";
    expect(parseStackPreview({ ...base, foldersCreated: [{ ...folder, chownCommand }] }, 'media').foldersCreated).toHaveLength(1);
    for (const bad of [{ chownCommand: 'rm -rf /' }, { chownCommand: "sudo chown -h ; id -- '/home/ops/data'" }, { chownCommand: "sudo chown -h 999 -- '/etc'" }, { mode: '0777' }, { path: '/etc' }]) {
      expect(() => parseStackPreview({ ...base, foldersCreated: [{ ...folder, ...bad }] }, 'media')).toThrow();
    }
  });

  it('nimmt Warnung und Autorenangaben nur gemeinsam an (fail-closed)', () => {
    expect(parseStackPreview({ ...base, warnings: ['draft_foreign_author'], ...author }, 'media').draftSavedBy).toBe('other');
    expect(() => parseStackPreview({ ...base, warnings: ['draft_foreign_author'] }, 'media')).toThrow();
    expect(() => parseStackPreview({ ...base, ...author }, 'media')).toThrow();
    expect(() => parseStackUpdatePreview({ ...base, warnings: ['draft_foreign_author'], ...author, updates: [] }, 'media')).toThrow();
  });
});
