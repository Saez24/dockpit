import { ComposeResponseError, isComposeName, isVarValue, parseCheck, parseComposeList, varNameIssue } from './compose';
import { composeCheck, composeList } from './compose.fixtures';

describe('compose: Regeln und Antwortprüfung', () => {
  it('Stack-Namen: Muster und reservierte Sicherungsnamen', () => {
    expect(isComposeName('web_1-a')).toBe(true);
    for (const bad of ['', 'Web', '-a', 'a'.repeat(33), 'x-dockpit-bak-0123abcd', '../a']) expect(isComposeName(bad), bad).toBe(false);
  });

  it('Variablen: Namen, reservierte Namen und Werte', () => {
    expect(varNameIssue('DB_PASSWORD')).toBe('');
    expect(varNameIssue('1X')).toBe('name');
    expect(varNameIssue('compose_file')).toBe('reserved');
    expect(varNameIssue('Path')).toBe('reserved');
    expect(isVarValue("a b'c")).toBe(true);
    for (const bad of ['a\nb', 'a\\', "a\\'b", 'x'.repeat(4097)]) expect(isVarValue(bad)).toBe(false);
  });

  it('nimmt gültige Antworten an, leere Go-Slices auch als null, und verwirft falsche Formen', () => {
    expect(parseComposeList(composeList()).projects).toHaveLength(1);
    expect(parseCheck({ ...composeCheck(), findings: null, takeover: undefined }).findings).toEqual([]);
    expect(() => parseComposeList({ ...composeList(), projects: [{ name: 'x' }] })).toThrow(ComposeResponseError);
    expect(() => parseCheck({ ...composeCheck(), needsAck: 'warnings' })).toThrow(ComposeResponseError);
    expect(() => parseComposeList(null)).toThrow(ComposeResponseError);
  });
});
