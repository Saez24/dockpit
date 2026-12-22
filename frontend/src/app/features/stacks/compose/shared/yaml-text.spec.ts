import de from '../../../../../i18n/de.json';
import { STACK_YAML_MAX_BYTES, utf8Length } from '../../../../core/api/stack';
import { stackNameIssue } from '../../stack-editor/stack-name';
import { findServiceLine, indentEdit, lineRange, positionAt, scaffoldYaml, TextEdit } from './yaml-text';

/** Wendet eine Ersetzung an und markiert die Auswahl mit [ ]. */
function apply(text: string, edit: TextEdit | null): string {
  if (!edit) return '(unverändert)';
  const out = text.slice(0, edit.start) + edit.text + text.slice(edit.end);
  return out.slice(0, edit.selectionStart) + '[' + out.slice(edit.selectionStart, edit.selectionEnd) + ']' + out.slice(edit.selectionEnd);
}

describe('yaml-text: Positionen', () => {
  const text = 'a: 1\nbb:\n  c: 2\n';

  it.each([
    [0, 1, 1], [3, 1, 4], [4, 1, 5], [5, 2, 1], [8, 2, 4], [12, 3, 4], [text.length, 4, 1], [999, 4, 1],
  ])('Offset %i → Zeile %i, Spalte %i', (offset, line, column) => {
    expect(positionAt(text, offset)).toEqual({ line, column });
  });

  it('Zeilenbereich ohne Umbruch, auch bei CRLF und über das Ende hinaus', () => {
    expect(lineRange(text, 2)).toEqual({ start: 5, end: 8 });
    expect(lineRange('a\r\nbc\r\n', 1)).toEqual({ start: 0, end: 1 });
    expect(lineRange('a\r\nbc\r\n', 2)).toEqual({ start: 3, end: 5 });
    expect(lineRange(text, 99)).toEqual({ start: text.length, end: text.length });
  });
});

describe('yaml-text: Tab und Umschalt+Tab', () => {
  it('Tab an der Einfügemarke: zwei Leerzeichen', () => {
    expect(apply('ab', indentEdit('ab', 1, 1, false))).toBe('a  []b');
  });

  it('Tab mit Auswahl in einer Zeile ersetzt die Auswahl', () => {
    expect(apply('abcd', indentEdit('abcd', 1, 3, false))).toBe('a  []d');
  });

  it('Tab über mehrere Zeilen rückt jede nicht leere Zeile ein', () => {
    const text = 'a:\n\nb:\nc:';
    expect(apply(text, indentEdit(text, 0, 6, false))).toBe('[  a:\n\n  b:]\nc:');
  });

  it('Auswahl bis zum Anfang der nächsten Zeile zählt diese nicht mit', () => {
    const text = 'a:\nb:\n';
    expect(apply(text, indentEdit(text, 0, 3, false))).toBe('[  a:]\nb:\n');
  });

  it('Umschalt+Tab entfernt bis zu zwei führende Leerzeichen der aktuellen Zeile', () => {
    expect(apply('x\n    y', indentEdit('x\n    y', 7, 7, true))).toBe('x\n  y[]');
    expect(apply(' y', indentEdit(' y', 2, 2, true))).toBe('y[]');
    expect(indentEdit('y', 1, 1, true)).toBeNull();
  });

  it('Umschalt+Tab über mehrere Zeilen', () => {
    const text = '  a:\n    b:\nc:';
    expect(apply(text, indentEdit(text, 2, 9, true))).toBe('[a:\n  b:]\nc:');
  });
});

describe('yaml-text: Sprung zu ?service=', () => {
  const text = [
    'name: media',                // 1
    '# services: hier nicht',     // 2
    'services:  # Dienste',       // 3
    '  db:',                      // 4
    '    image: postgres',        // 5
    '    environment:',           // 6
    '      app: x',               // 7 – kein Dienst, tiefer eingerückt aber nach db
    '  "app":',                   // 8
    '    image: a',               // 9
    "  'web':",                   // 10
    'volumes:',                   // 11
    '  late:',                    // 12
  ].join('\n');

  it.each([['db', 4], ['web', 10], ['late', 0], ['missing', 0]])('%s → Zeile %i', (service, line) => {
    expect(findServiceLine(text, service)).toBe(line);
  });

  it('erste eingerückte Zeile mit dem Namen gewinnt (ohne Parser)', () => {
    expect(findServiceLine(text, 'app')).toBe(7);
  });

  it('ohne services: kein Treffer', () => {
    expect(findServiceLine('x:\n  app:\n', 'app')).toBe(0);
  });
});

/**
 * F-3: Das Gerüst darf kein `422 yaml_invalid` ergeben (stackspec Stufen 1–3: Größe, Kodierung,
 * Steuer- und unsichtbare Zeichen, Vorab-Verschachtelung, Syntax, genau ein Dokument). Geprüft gegen
 * die Regeln aus stack-apply.md §5; am echten Parser bestätigt (nur `invalid_value` für das leere
 * Image, Stufe 4, nicht strukturell).
 */
describe('Gerüst (F-3)', () => {
  const yaml = scaffoldYaml((de as Record<string, string>)['stacks.new.scaffoldComment']);

  it('hat Kommentar, services → app → image und endet mit Zeilenumbruch', () => {
    expect(yaml).toBe('# Dienste hier eintragen.\nservices:\n  app:\n    image: ""\n');
  });

  it('erfüllt die strukturellen Regeln (Stufen 1–3)', () => {
    expect(utf8Length(yaml)).toBeGreaterThan(0);
    expect(utf8Length(yaml)).toBeLessThanOrEqual(STACK_YAML_MAX_BYTES);
    // Steuerzeichen außer \n, C1, Zeilen-/Absatztrenner, Nullbreite, Richtungszeichen, BOM (ST-25).
    expect(yaml).not.toMatch(/[\u0000-\u0009\u000b-\u001f\u007f-\u009f\u2028\u2029\u200b-\u200f\u202a-\u202e\u2060-\u2064\u2066-\u2069\ufeff]/);
    expect(yaml).not.toMatch(/\t/); // Tabs zur Einrückung sind YAML-Syntaxfehler
    expect(yaml).not.toMatch(/^(---|\.\.\.)\s*$/m); // genau ein Dokument
    expect(yaml).not.toMatch(/[[\]{}&*!|>]/); // keine Flow-Verschachtelung, Anker, Aliase, Tags, Blockskalare
    for (const line of yaml.split('\n')) {
      expect(line.length).toBeLessThanOrEqual(8 * 1024);
      expect(line).toMatch(/^(#.*|( {2})*[a-z]+:( "")?|)$/);
    }
  });

  it('mehrzeiliger oder bösartiger Kommentartext bleibt Kommentar', () => {
    expect(scaffoldYaml('a\nservices: {}\n# b')).toBe('# a\n# services: {}\n# b\nservices:\n  app:\n    image: ""\n');
  });
});

describe('Stack-Name für die Neuanlage', () => {
  const known = { stacks: new Set(['media']), foreign: new Set(['nextcloud']) };

  it.each([
    ['', 'form.required'],
    ['Media', 'stacks.validation.name.format'],
    ['a'.repeat(33), 'stacks.validation.name.format'],
    ['-x', 'stacks.validation.name.format'],
    ['x-dockpit-bak-1', 'stacks.validation.name.backup'],
    ['new', 'stacks.validation.name.reserved'],
    ['media', 'errors.stack_exists'],
    ['nextcloud', 'errors.stack_name_foreign'],
  ])('%j → %s', (name, message) => {
    expect(stackNameIssue(name, known)?.message).toBe(message);
    expect(Object.hasOwn(de, message)).toBe(true);
  });

  it('gültige Namen; ohne geladene Liste keine Vorprüfung', () => {
    expect(stackNameIssue('media2', known)).toBeNull();
    expect(stackNameIssue('media', null)).toBeNull();
    expect(stackNameIssue('new', null)?.kind).toBe('reserved');
  });
});
