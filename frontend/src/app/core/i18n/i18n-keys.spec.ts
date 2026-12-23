import de from '../../../i18n/de.json';
import { violationMessage } from '../../features/containers/edit/edit-spec.validators';

/**
 * Statischer Abgleich: Jeder im Code verwendete i18n-Schlüssel muss in de.json stehen,
 * und jeder in docs/API.md dokumentierte Fehlercode braucht einen `errors.<code>`-Text.
 * Läuft im Vitest-Node-Prozess mit `frontend/` als Arbeitsverzeichnis.
 */

/** Minimaler Ausschnitt von node:fs – das Projekt hat bewusst kein @types/node. */
interface FsLike {
  readFileSync(path: string, encoding: 'utf8'): string;
  readdirSync(path: string, options: { withFileTypes: true }): { name: string; isDirectory(): boolean }[];
}
const NODE_FS = 'node:fs'; // nicht-literaler Specifier: TS/esbuild lösen ihn nicht auf, Node schon
let fs: FsLike;
const cwd = (globalThis as unknown as { process: { cwd(): string } }).process.cwd();
const APP_DIR = `${cwd}/src/app`;
const API_DOC = `${cwd}/../docs/API.md`;
const STACK_SPEC = `${cwd}/../docs/specs/stack-apply.md`;
const GO_DIR = `${cwd}/../backend/internal`;

/** Codes, die in Stack-Befunden nie ankommen: nur Container-Normalisierung bzw. als HTTP-Fehler gemeldet. */
const NOT_A_STACK_FINDING = new Set([
  'compose_managed', 'swarm_managed', 'unsupported_field', 'privileged', 'masked_paths_modified',
  'network_mode_forbidden', 'namespace_forbidden', 'sysctls_forbidden', 'runtime_forbidden',
  'device_requests_forbidden', 'edit_in_progress', 'state_other', 'rate_limited',
]);

const KEY_PATTERNS = [
  /\b(?:locale|this)\.(?:t|format)\(\s*'([^']+)'/g, // locale.t('a.b'), this.locale.format('a.b', …)
  /\blocale\.t\([^'"\n]*?\?\s*'([^']+)'\s*:\s*'([^']+)'/g, // locale.t(busy() ? 'a' : 'b')
  /\b(?:labelKey|titleKey):\s*'([^']+)'/g, // Navigations- und Routendaten
  /\bmessage:\s*'([a-z]\w*\.[\w.]+)'/g, // Signal-Forms-Validatoren: required(p.x, { message: 'form.required' })
  /'(units\.[a-z][\w.]*)'/g, // Einheiten-Tabellen und ctx.format('units.…') in shared/format
];

function sourceFiles(dir: string): string[] {
  return fs.readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
    const path = `${dir}/${e.name}`;
    if (e.isDirectory()) return sourceFiles(path);
    return /\.(ts|html)$/.test(e.name) && !e.name.endsWith('.spec.ts') ? [path] : [];
  });
}

function usedKeys(): Map<string, string> {
  const found = new Map<string, string>();
  for (const file of sourceFiles(APP_DIR)) {
    const text = fs.readFileSync(file, 'utf8');
    for (const pattern of KEY_PATTERNS) {
      for (const match of text.matchAll(pattern)) {
        for (const key of match.slice(1)) if (key) found.set(key, file.slice(APP_DIR.length + 1));
      }
    }
  }
  return found;
}

describe('i18n-Schlüssel', () => {
  beforeAll(async () => {
    fs = (await import(/* @vite-ignore */ NODE_FS)) as FsLike;
  });

  const dict: Readonly<Record<string, unknown>> = de;

  it('de.json ist flach und enthält nur Strings', () => {
    for (const [key, value] of Object.entries(dict)) {
      expect(typeof value, key).toBe('string');
    }
  });

  it('findet im Code verwendete Schlüssel', () => {
    const keys = usedKeys();
    expect(keys.size).toBeGreaterThan(50);
    // Stichproben für jedes Muster (direkt, Ternär, Routendaten)
    for (const k of ['containers.title', 'login.submitBusy', 'shell.elevation.tooltipEnd', 'nav.stacks', 'setup.passwordsMismatch', 'units.bytes.pb', 'units.rate.kb', 'units.duration.minutes', 'common.historyAria', 'tiles.net.rates']) {
      expect(keys.has(k), k).toBe(true);
    }
  });

  it('jeder im Code verwendete Schlüssel steht in de.json', () => {
    const missing = [...usedKeys()].filter(([key]) => !Object.hasOwn(dict, key)).map(([k, f]) => `${k} (${f})`);
    expect(missing).toEqual([]);
  });

  it('jeder in docs/API.md genannte Fehlercode hat einen errors.<code>-Text', () => {
    const doc = fs.readFileSync(API_DOC, 'utf8');
    const codes = new Set<string>();
    for (const m of doc.matchAll(/"error"\s*:\s*"([a-z_]+)"/g)) codes.add(m[1]);
    for (const m of doc.matchAll(/`\d{3} ([a-z_]+)`/g)) codes.add(m[1]);
    expect(codes.size).toBeGreaterThan(5);
    const missing = [...codes].filter((c) => !Object.hasOwn(dict, `errors.${c}`));
    expect(missing).toEqual([]);
  });

  it('jeder neue Befundcode aus stack-apply.md §14 hat einen stackFindings.<code>-Text', () => {
    const spec = fs.readFileSync(STACK_SPEC, 'utf8');
    const line = spec.split('\n').find((l) => l.startsWith('**Neue Befundcodes**'));
    expect(line).toBeDefined();
    // Nur der Katalog vor „Dazu kommen …“ (bestehende Codes aus violation.go haben edit.*-Texte).
    // Klammern enthalten nur Erläuterungen (`code`, `create` …), keine Befundcodes.
    const catalog = line!.split('Dazu kommen')[0].split(':').slice(1).join(':').replace(/\([^)]*\)/g, '');
    const codes = [...catalog.matchAll(/`([a-z][a-z0-9_]*)`/g)].map((m) => m[1]);
    expect(codes.length).toBeGreaterThan(50);
    expect(codes.filter((c) => !Object.hasOwn(dict, `stackFindings.${c}`))).toEqual([]);
  });

  it('jeder Befundcode aus den Go-Quellen hat einen stackFindings.<code>- oder Katalogtext', () => {
    const goFiles = (dir: string, name: RegExp) => fs.readdirSync(dir, { withFileTypes: true })
      .filter((e) => name.test(e.name) && !e.name.endsWith('_test.go'))
      .map((e) => fs.readFileSync(`${dir}/${e.name}`, 'utf8'));
    // `name_in_use` steht in service.go zwischen Fehlercodes, die keine Befunde sind.
    const codes = new Set<string>(['name_in_use']);
    for (const text of goFiles(`${GO_DIR}/dockeredit`, /^(violation|network|stack_networks|stack_plan)\.go$/)) {
      for (const m of text.matchAll(/^\s*Code\w+\s*=\s*"([a-z_]+)"/gm)) codes.add(m[1]);
    }
    const sources = [...goFiles(`${GO_DIR}/stackspec`, /\.go$/), ...goFiles(`${GO_DIR}/dockeredit`, /^stack.*\.go$/)];
    for (const text of sources) {
      for (const m of text.matchAll(/(?:\b(?:add|invalid)\(|\bCode:\s*)"([a-z_]+)"/g)) codes.add(m[1]);
    }
    for (const c of ['bind_untrusted_path', 'ip_conflict', 'network_unknown', 'volume_key_invalid']) {
      expect(codes.has(c), c).toBe(true);
    }
    // Katalogtext: Stack-Pfade (`services.<name>.…`) treffen keine pfadabhängige Zuordnung,
    // ein Text mit offenem Platzhalter oder `form.invalid` zählt nicht.
    const inCatalog = (code: string) => {
      const { key, params = {} } = violationMessage({ code, path: '' });
      const text = (dict as Record<string, string>)[key];
      return key !== 'form.invalid' && text !== undefined && [...text.matchAll(/\{(\w+)\}/g)].every((m) => m[1] in params);
    };
    expect([...codes].filter((c) => !NOT_A_STACK_FINDING.has(c) && !Object.hasOwn(dict, `stackFindings.${c}`) && !inCatalog(c)))
      .toEqual([]);
  });

  it('jeder reason-Code von „Alle aktualisieren“ hat einen updateAll.reason.<code>-Text', () => {
    const types = fs.readFileSync(`${GO_DIR}/updateall/types.go`, 'utf8');
    const codes = [...types.matchAll(/^\s*Reason\w+\s*=\s*"([a-z_]+)"/gm)].map((m) => m[1]);
    expect(codes.length).toBeGreaterThan(15);
    expect(codes.filter((c) => !Object.hasOwn(dict, `updateAll.reason.${c}`))).toEqual([]);
  });

  it('jeder neue Stack-Fehlercode aus stack-apply.md §14 hat einen errors.<code>-Text', () => {
    const spec = fs.readFileSync(STACK_SPEC, 'utf8');
    const codes = [...spec.matchAll(/`([a-z_]+)` \*\(neu[^)]*\)\*/g)].map((m) => m[1]);
    expect(codes.length).toBeGreaterThan(10);
    expect(codes.filter((c) => !Object.hasOwn(dict, `errors.${c}`))).toEqual([]);
  });
});
