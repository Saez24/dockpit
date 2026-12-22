/**
 * Zeilenarithmetik für das YAML-Textfeld (stack-ui.md §1.3, §5): **kein** YAML-Parser im Client,
 * nur Positionen, Zeilenbereiche, Einrücken und eine einfache Textsuche für `?service=`.
 * Zeilen und Spalten zählen ab 1 (wie die Befunde des Servers), Spalten in UTF-16-Einheiten.
 */

export interface Position {
  line: number;
  column: number;
}

/** Zeile und Spalte zum Offset (`selectionStart`). */
export function positionAt(text: string, offset: number): Position {
  const end = Math.max(0, Math.min(offset, text.length));
  let line = 1;
  let lineStart = 0;
  for (let i = text.indexOf('\n'); i !== -1 && i < end; i = text.indexOf('\n', i + 1)) {
    line++;
    lineStart = i + 1;
  }
  return { line, column: end - lineStart + 1 };
}

/** Offset des Zeilenanfangs; Zeilen jenseits des Texts landen am Textende. */
export function lineStartOf(text: string, line: number): number {
  let offset = 0;
  for (let l = 1; l < line; l++) {
    const next = text.indexOf('\n', offset);
    if (next === -1) return text.length;
    offset = next + 1;
  }
  return offset;
}

/** Bereich einer Zeile ohne Zeilenumbruch (auch ohne `\r` vor `\n`). */
export function lineRange(text: string, line: number): { start: number; end: number } {
  const start = lineStartOf(text, line);
  let end = text.indexOf('\n', start);
  if (end === -1) end = text.length;
  if (end > start && text[end - 1] === '\r') end--;
  return { start, end };
}

/** Ersetzung `[start, end)` durch `text` und die Auswahl danach. */
export interface TextEdit {
  start: number;
  end: number;
  text: string;
  selectionStart: number;
  selectionEnd: number;
}

const INDENT = '  ';

/**
 * Tab bzw. Umschalt+Tab (stack-ui.md §5.3). Ohne mehrzeilige Auswahl fügt Tab zwei Leerzeichen
 * an der Einfügemarke ein (eine Auswahl in einer Zeile wird ersetzt). Mehrzeilig rückt Tab jede
 * nicht leere Zeile um zwei Leerzeichen ein. Umschalt+Tab entfernt bis zu zwei führende Leerzeichen
 * jeder betroffenen Zeile (bzw. der aktuellen). `null`, wenn sich nichts ändert.
 */
export function indentEdit(text: string, selStart: number, selEnd: number, outdent: boolean): TextEdit | null {
  const from = Math.min(selStart, selEnd);
  let to = Math.max(selStart, selEnd);
  // Auswahl über einen Zeilenumbruch: Zeilen einrücken. Endet sie am Anfang einer Zeile, gehört diese nicht dazu.
  const multiLine = text.slice(from, to).includes('\n');
  if (to > from && text[to - 1] === '\n') to--;

  if (!outdent && !multiLine) {
    const caret = from + INDENT.length;
    return { start: from, end: Math.max(selStart, selEnd), text: INDENT, selectionStart: caret, selectionEnd: caret };
  }

  const blockStart = text.lastIndexOf('\n', from - 1) + 1;
  let blockEnd = text.indexOf('\n', to);
  if (blockEnd === -1) blockEnd = text.length;
  const lines = text.slice(blockStart, blockEnd).split('\n');
  let removedBeforeCaret = 0;
  let delta = 0;
  const changed = lines.map((line, i) => {
    if (!outdent) {
      if (line.trim() === '') return line;
      if (i === 0) removedBeforeCaret = -INDENT.length;
      delta += INDENT.length;
      return INDENT + line;
    }
    const n = line.startsWith(INDENT) ? 2 : line.startsWith(' ') ? 1 : 0;
    if (i === 0) removedBeforeCaret = Math.min(n, from - blockStart);
    delta -= n;
    return line.slice(n);
  });
  const replacement = changed.join('\n');
  if (replacement === lines.join('\n')) return null;
  const selectionStart = from === blockStart ? blockStart : Math.max(blockStart, from - removedBeforeCaret);
  const selectionEnd = multiLine ? blockStart + replacement.length : Math.max(selectionStart, Math.max(selStart, selEnd) + delta);
  return { start: blockStart, end: blockEnd, text: replacement, selectionStart, selectionEnd };
}

/** Schlüssel in Spalte 1 (`name:` bzw. `name: …`), ohne Kommentar- und Leerzeilen. */
const TOP_LEVEL_KEY = /^[^\s#][^:]*:(\s|$)/;
const SERVICES = /^services:\s*(#.*)?$/;

/**
 * Erste Zeile des Diensts `service` unter `services:` (stack-ui.md §5.7), `0` ohne Treffer.
 * 1. erste Zeile `services:` in Spalte 1 (optional mit Kommentar),
 * 2. danach die erste eingerückte Zeile `<dienst>:`, `"<dienst>":` oder `'<dienst>':`,
 *    bevor wieder ein Schlüssel in Spalte 1 steht.
 * `service` muss vorher gegen die Dienstnamenregel geprüft sein (keine Regex-Sonderzeichen).
 */
export function findServiceLine(text: string, service: string): number {
  const lines = text.split('\n').map((l) => l.replace(/\r$/, ''));
  const start = lines.findIndex((l) => SERVICES.test(l));
  if (start === -1) return 0;
  const entry = new RegExp(`^[ \\t]+(${service}|"${service}"|'${service}'):(\\s|$)`);
  for (let i = start + 1; i < lines.length; i++) {
    const line = lines[i];
    if (TOP_LEVEL_KEY.test(line)) return 0;
    if (entry.test(line)) return i + 1;
  }
  return 0;
}

/**
 * Gerüst für `/stacks/new` (stack-ui.md §4): Kommentar aus i18n (`stacks.new.scaffoldComment`), dann
 * `services:` → `app:` → `image:`. Strukturell gültig (kein `yaml_invalid`, F-3); das leere Image ist
 * ein gewollter Befund ab Stufe 4 und blockiert das Speichern nicht.
 */
export function scaffoldYaml(comment: string): string {
  const safe = comment.split(/\r?\n/).map((l) => `# ${l.replace(/^#\s?/, '')}`.trimEnd()).join('\n');
  return `${safe}\nservices:\n  app:\n    image: ""\n`;
}
