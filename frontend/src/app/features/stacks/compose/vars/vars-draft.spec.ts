import { VarsDraft } from './vars-draft';

describe('VarsDraft', () => {
  const draft = () => {
    const d = new VarsDraft();
    d.load(['A', 'B'], 'rev');
    return d;
  };

  it('sendet nur getippte Werte und vorgemerkte Löschungen', () => {
    const d = draft();
    expect(d.dirty()).toBe(false);
    d.setValue('A', 'neu');
    d.toggleDelete('B');
    d.add();
    d.updateAdded(d.added()[0].id, { name: 'C', value: '' });
    expect(d.request()).toEqual({ set: { A: 'neu', C: '' }, delete: ['B'], baseVarsRevision: 'rev' });
    d.toggleDelete('B');
    expect(d.toDelete()).toEqual([]);
  });

  it('prüft neue Namen auf Form, Reservierung und Doppel', () => {
    const d = draft();
    d.add();
    const row = () => d.added()[0];
    for (const [name, issue] of [['1x', 'name'], ['PATH', 'reserved'], ['A', 'duplicate'], ['NEW', '']] as const) {
      d.updateAdded(row().id, { name });
      expect(d.nameIssue(row()), name).toBe(issue);
    }
    d.updateAdded(row().id, { value: 'x\\' });
    expect(d.valid()).toBe(false);
  });

  it('zeigt fehlende Pflichtvariablen aus der Prüfung als Zeilen', () => {
    const d = draft();
    d.fromCheck([{ name: 'DB', required: true, hasDefault: false, set: false }], ['TOKEN']);
    expect(d.rows().filter((r) => r.missing).map((r) => r.name)).toEqual(['DB', 'TOKEN']);
  });
});
