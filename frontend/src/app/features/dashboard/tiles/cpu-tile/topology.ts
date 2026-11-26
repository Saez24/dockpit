import { StaticInfo } from '../../../../core/api/types';

export type Topology = StaticInfo['topology'];

/** Ein physischer Kern mit seinen Threads (logischen CPUs). */
export interface CoreGroup {
  /** Laufender Gruppenindex 0…n-1 (Kern-IDs des Kernels sind oft lückenhaft und je Sockel doppelt). */
  readonly index: number;
  /** Gehäuse und Kern laut `topology`; `-1`, wenn der Thread dort fehlt. */
  readonly pkg: number;
  readonly core: number;
  /** CPU-Nummern (= Index in `frame.cpu.threads`), aufsteigend. */
  readonly cpus: readonly number[];
}

const isId = (v: unknown): v is number => typeof v === 'number' && Number.isInteger(v) && v >= 0;

/**
 * Gruppiert die Threads `0…threadCount-1` nach physischem Kern (`static.topology`, docs/API.md).
 * Reine Funktion – das Dashboard ruft sie nur, wenn sich Topologie oder Thread-Anzahl ändern.
 * - Reihenfolge: Gehäuse, dann Kern-ID; Threads je Kern aufsteigend.
 * - Ungültige/doppelte Einträge und CPU-Nummern außerhalb des Frames werden ignoriert.
 * - Threads ohne Topologie-Eintrag (leere Topologie, VM) bilden je einen eigenen Kasten am Ende.
 */
export function groupThreads(topology: Topology | null | undefined, threadCount: number): CoreGroup[] {
  const n = isId(threadCount) ? threadCount : 0;
  const byCore = new Map<string, { pkg: number; core: number; cpus: number[] }>();
  const seen = new Set<number>();
  const entries: Topology = Array.isArray(topology) ? topology : [];
  for (const t of entries) {
    if (!t || !isId(t.cpu) || !isId(t.core) || !isId(t.package) || t.cpu >= n || seen.has(t.cpu)) continue;
    seen.add(t.cpu);
    const key = `${t.package}:${t.core}`;
    let g = byCore.get(key);
    if (!g) byCore.set(key, (g = { pkg: t.package, core: t.core, cpus: [] }));
    g.cpus.push(t.cpu);
  }
  const known = [...byCore.values()].sort((a, b) => a.pkg - b.pkg || a.core - b.core);
  const groups: { pkg: number; core: number; cpus: number[] }[] = known.map((g) => ({ ...g, cpus: g.cpus.sort((a, b) => a - b) }));
  for (let cpu = 0; cpu < n; cpu++) {
    if (!seen.has(cpu)) groups.push({ pkg: -1, core: -1, cpus: [cpu] });
  }
  return groups.map((g, index) => ({ index, pkg: g.pkg, core: g.core, cpus: g.cpus }));
}

/** Mittelwert der Online-Threads eines Kerns in %; alle offline (`-1`) oder ohne Wert → `null`. */
export function coreLoad(threads: readonly number[], cpus: readonly number[]): number | null {
  let sum = 0;
  let count = 0;
  for (const c of cpus) {
    const v = threads[c];
    if (typeof v === 'number' && Number.isFinite(v) && v >= 0) { sum += v; count++; }
  }
  return count > 0 ? sum / count : null;
}

/** `-1` (offline) oder fehlender Wert. */
export function isOffline(v: number | undefined): boolean {
  return typeof v !== 'number' || !Number.isFinite(v) || v < 0;
}
