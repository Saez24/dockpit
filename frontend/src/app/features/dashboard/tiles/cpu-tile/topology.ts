import { StaticInfo } from '../../../../core/api/types';

export type Topology = StaticInfo['topology'];
type Thread = Topology[number];

/** Eine logische CPU oder die Geschwister eines belegten Performance-Kerns. */
export interface CoreGroup {
  /** Sockel laut Topologie; `-1` bei fehlendem oder ungültigem Eintrag. */
  readonly pkg: number;
  /** CPU-Nummern (= Index in `frame.cpu.threads`), aufsteigend. */
  readonly cpus: readonly number[];
  readonly coreType?: Thread['coreType'];
}

const isId = (v: unknown): v is number => typeof v === 'number' && Number.isInteger(v) && v >= 0;

/**
 * Nur übereinstimmend als Performance-Kern gemeldete Geschwister desselben Sockels und Kerns
 * zusammenfassen. VMs können Kern-IDs ohne belastbare Angaben über HT liefern.
 */
export function groupThreads(topology: Topology | null | undefined, threadCount: number): CoreGroup[] {
  const n = isId(threadCount) ? threadCount : 0;
  const byCpu = new Map<number, Thread | null>();
  const entries: Topology = Array.isArray(topology) ? topology : [];
  for (const t of entries) {
    if (!t || !isId(t.cpu) || !isId(t.core) || !isId(t.package) || t.cpu >= n) continue;
    byCpu.set(t.cpu, byCpu.has(t.cpu) ? null : t);
  }

  const groups: CoreGroup[] = [];
  const byCore = new Map<string, Thread[]>();
  for (let cpu = 0; cpu < n; cpu++) {
    const thread = byCpu.get(cpu);
    if (!thread) {
      groups.push({ pkg: -1, cpus: [cpu] });
      continue;
    }
    const key = `${thread.package}:${thread.core}`;
    const siblings = byCore.get(key);
    if (siblings) siblings.push(thread);
    else byCore.set(key, [thread]);
  }

  for (const siblings of byCore.values()) {
    if (siblings.every((thread) => thread.coreType === 'performance')) {
      groups.push({ pkg: siblings[0].package, cpus: siblings.map((thread) => thread.cpu), coreType: 'performance' });
      continue;
    }
    for (const thread of siblings) {
      const coreType = thread.coreType === 'performance' || thread.coreType === 'efficiency' ? thread.coreType : undefined;
      groups.push({ pkg: thread.package, cpus: [thread.cpu], coreType });
    }
  }

  return groups.sort((a, b) => a.cpus[0] - b.cpus[0]);
}

/** `-1` (offline) oder fehlender Wert. */
export function isOffline(v: number | undefined): boolean {
  return typeof v !== 'number' || !Number.isFinite(v) || v < 0;
}
