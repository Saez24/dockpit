import { coreLoad, groupThreads, isOffline } from './topology';

const topo = (...t: [cpu: number, core: number, pkg?: number][]) => t.map(([cpu, core, pkg = 0]) => ({ cpu, core, package: pkg }));

describe('groupThreads', () => {
  it('SMT: 2 Threads je Kern, Geschwister liegen weit auseinander (Linux-Nummerierung)', () => {
    const g = groupThreads(topo([0, 0], [1, 1], [2, 0], [3, 1]), 4);
    expect(g.map((x) => x.cpus)).toEqual([[0, 2], [1, 3]]);
    expect(g.map((x) => x.index)).toEqual([0, 1]);
  });

  it('sortiert nach Gehäuse, dann Kern; gleiche Kern-ID in zwei Gehäusen bleibt getrennt', () => {
    const g = groupThreads(topo([0, 0, 1], [1, 0, 0], [2, 4, 0]), 3);
    expect(g.map((x) => [x.pkg, x.core, x.cpus])).toEqual([[0, 0, [1]], [0, 4, [2]], [1, 0, [0]]]);
    expect(g.map((x) => x.index)).toEqual([0, 1, 2]);
  });

  it('ohne Topologie (VM, static lädt noch): ein Kasten je Thread', () => {
    expect(groupThreads(null, 3).map((x) => x.cpus)).toEqual([[0], [1], [2]]);
    expect(groupThreads([], 2).map((x) => [x.pkg, x.core])).toEqual([[-1, -1], [-1, -1]]);
    expect(groupThreads({} as ReturnType<typeof topo>, 2).map((x) => x.cpus)).toEqual([[0], [1]]);
  });

  it('fehlende Threads hinten anhängen, ungültige/doppelte/zu große Einträge ignorieren', () => {
    const bad = [
      { cpu: 0, core: 0, package: 0 }, { cpu: 0, core: 1, package: 0 }, // doppelt
      { cpu: 9, core: 0, package: 0 }, // außerhalb des Frames
      { cpu: 1, core: -1, package: 0 }, { cpu: 1.5, core: 0, package: 0 },
      null as unknown as { cpu: number; core: number; package: number },
    ];
    expect(groupThreads(bad, 2).map((x) => x.cpus)).toEqual([[0], [1]]);
  });

  it('0 oder ungültige Thread-Anzahl → leer', () => {
    expect(groupThreads(topo([0, 0]), 0)).toEqual([]);
    expect(groupThreads(topo([0, 0]), NaN)).toEqual([]);
  });
});

describe('coreLoad / isOffline', () => {
  it('Mittel nur über Online-Threads, alle offline → null', () => {
    expect(coreLoad([10, 30, -1], [0, 1])).toBe(20);
    expect(coreLoad([10, 30, -1], [0, 2])).toBe(10);
    expect(coreLoad([-1, -1], [0, 1])).toBeNull();
    expect(coreLoad([], [0])).toBeNull();
  });

  it('offline = -1 oder fehlend', () => {
    expect(isOffline(-1)).toBe(true);
    expect(isOffline(undefined)).toBe(true);
    expect(isOffline(0)).toBe(false);
  });
});
