import { Topology, groupThreads, isOffline } from './topology';

const topo = (...t: [cpu: number, core: number, pkg?: number, coreType?: Topology[number]['coreType']][]): Topology =>
  t.map(([cpu, core, pkg = 0, coreType]) => ({ cpu, core, package: pkg, coreType }));

describe('groupThreads', () => {
  it('SMT: 2 Threads je Kern, Geschwister liegen weit auseinander (Linux-Nummerierung)', () => {
    const g = groupThreads(topo([0, 0, 0, 'performance'], [1, 1, 0, 'performance'],
      [2, 0, 0, 'performance'], [3, 1, 0, 'performance']), 4);
    expect(g.map((x) => x.cpus)).toEqual([[0, 2], [1, 3]]);
    expect(g.map((x) => x.coreType)).toEqual(['performance', 'performance']);
  });

  it('sortiert nach logischer CPU; gleiche Kern-ID in zwei Sockeln bleibt getrennt', () => {
    const g = groupThreads(topo([0, 0, 1, 'performance'], [1, 0, 0, 'performance'], [2, 0, 1, 'performance']), 3);
    expect(g.map((x) => [x.pkg, x.cpus])).toEqual([[1, [0, 2]], [0, [1]]]);
  });

  it('Gruppen mit fehlendem oder widersprüchlichem Kerntyp bleiben einzelne logische CPUs', () => {
    const g = groupThreads(topo([0, 0, 0, 'performance'], [1, 0], [2, 1, 0, 'efficiency'], [3, 1, 0, 'efficiency']), 4);
    expect(g.map((x) => x.cpus)).toEqual([[0], [1], [2], [3]]);
    expect(g.map((x) => x.coreType)).toEqual(['performance', undefined, 'efficiency', 'efficiency']);
  });

  it('ohne Topologie (VM, static lädt noch): ein Kasten je Thread', () => {
    expect(groupThreads(null, 3).map((x) => x.cpus)).toEqual([[0], [1], [2]]);
    expect(groupThreads([], 2).map((x) => x.pkg)).toEqual([-1, -1]);
    expect(groupThreads({} as ReturnType<typeof topo>, 2).map((x) => x.cpus)).toEqual([[0], [1]]);
  });

  it('fehlende oder mehrfach gemeldete CPUs mit unbekannter Topologie anzeigen', () => {
    const bad = [
      { cpu: 0, core: 0, package: 0 }, { cpu: 0, core: 1, package: 0 }, // doppelt
      { cpu: 9, core: 0, package: 0 }, // außerhalb des Frames
      { cpu: 1, core: -1, package: 0 }, { cpu: 1.5, core: 0, package: 0 },
      null as unknown as { cpu: number; core: number; package: number },
    ];
    expect(groupThreads(bad, 2)).toEqual([{ pkg: -1, cpus: [0] }, { pkg: -1, cpus: [1] }]);
  });

  it('0 oder ungültige Thread-Anzahl → leer', () => {
    expect(groupThreads(topo([0, 0]), 0)).toEqual([]);
    expect(groupThreads(topo([0, 0]), NaN)).toEqual([]);
  });
});

describe('isOffline', () => {
  it('offline = -1 oder fehlend', () => {
    expect(isOffline(-1)).toBe(true);
    expect(isOffline(undefined)).toBe(true);
    expect(isOffline(0)).toBe(false);
  });
});
