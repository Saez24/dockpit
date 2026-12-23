/**
 * „Alle aktualisieren“ (updates-registry-settings.md §7, §8, backend/internal/updateall/types.go):
 * Typen, Antwortprüfung und Zählung. Falsche Form → `StackResponseError`.
 */
import { Warning } from './compose';
import { ImageChanges, isLayerChanges, LayerChanges } from './container-update';
import { StackResponseError } from './stack';
import { availableUpdates, UpdateList } from './updates';

export const UPDATE_ALL_PHASES = ['preparing', 'ready', 'applying', 'done'] as const;
export type UpdateAllPhase = (typeof UPDATE_ALL_PHASES)[number];
export const RUN_OUTCOMES = ['', 'completed', 'failed', 'cancelled', 'interrupted'] as const;
export const UNIT_OUTCOMES = ['', 'updated', 'rolled_back', 'failed', 'skipped', 'not_run'] as const;
export type UnitOutcome = (typeof UNIT_OUTCOMES)[number];
export const UNIT_STEPS = ['', 'pull', 'check', 'update'] as const;
export type UnitKind = 'stack' | 'container';

export interface UpdateUnit {
  id: string;
  kind: UnitKind;
  name: string;
  services: string[];
  stoppedServices: string[];
  /** Vorauswahl des Helpers. */
  selected: boolean;
  /** Codes, die `apply` für diese Einheit bestätigen muss. */
  acknowledge: string[];
  ref?: string;
  changes?: LayerChanges;
  imageChanges?: ImageChanges;
  sharedTag?: { containers: string[]; stacks: string[] };
  warnings: Warning[];
  step: (typeof UNIT_STEPS)[number];
  outcome: UnitOutcome;
  reason: string;
  jobId: string;
}

export interface SkippedEntry {
  kind: UnitKind;
  name: string;
  stack?: string;
  service?: string;
  reason: string;
}

export interface UpdateAllStatus {
  jobId: string;
  phase: UpdateAllPhase;
  outcome: (typeof RUN_OUTCOMES)[number];
  reason: string;
  startedBy: string;
  startedAt: string;
  finishedAt: string | null;
  /** Nur für die Person, die vorbereitet hat, mit demselben Verwaltungszugriff. */
  confirmNonce?: string;
  expiresAt?: string;
  units: UpdateUnit[];
  skipped: SkippedEntry[];
}

export interface UpdateAllApply {
  confirmNonce: string;
  units: string[];
  acknowledged: { unit: string; codes: string[] }[];
}

const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);
const strings = (v: unknown): boolean => Array.isArray(v) && v.every((s) => typeof s === 'string');
const oneOf = (list: readonly string[], v: unknown): boolean => typeof v === 'string' && list.includes(v);
const isKind = (v: unknown) => v === 'stack' || v === 'container';

function isUnit(v: unknown): boolean {
  return isRecord(v)
    && ['id', 'name', 'reason', 'jobId'].every((k) => typeof v[k] === 'string')
    && isKind(v['kind'])
    && strings(v['services']) && strings(v['stoppedServices']) && strings(v['acknowledge'])
    && typeof v['selected'] === 'boolean'
    && oneOf(UNIT_STEPS, v['step']) && oneOf(UNIT_OUTCOMES, v['outcome'])
    && isLayerChanges(v['changes'])
    && (v['imageChanges'] === undefined || isRecord(v['imageChanges']))
    && (v['sharedTag'] === undefined
      || isRecord(v['sharedTag']) && strings(v['sharedTag']['containers']) && strings(v['sharedTag']['stacks']))
    && Array.isArray(v['warnings']) && v['warnings'].every((w) => isRecord(w)
      && ['code', 'level', 'service', 'key', 'value'].every((k) => typeof w[k] === 'string') && isLayerChanges(w['changes']));
}

export function parseUpdateAllStatus(v: unknown): UpdateAllStatus {
  if (!isRecord(v)
    || !['jobId', 'reason', 'startedBy', 'startedAt'].every((k) => typeof v[k] === 'string')
    || !oneOf(UPDATE_ALL_PHASES, v['phase']) || !oneOf(RUN_OUTCOMES, v['outcome'])
    || !['confirmNonce', 'expiresAt'].every((k) => v[k] === undefined || typeof v[k] === 'string')
    || !Array.isArray(v['units']) || !v['units'].every(isUnit)
    || !Array.isArray(v['skipped']) || !v['skipped'].every((s) => isRecord(s) && isKind(s['kind'])
      && typeof s['name'] === 'string' && typeof s['reason'] === 'string')) {
    throw new StackResponseError();
  }
  return v as unknown as UpdateAllStatus;
}

/**
 * Zahl im Knopf, so wie die Liste gruppiert: ein Compose-Stack = 1, jeder Einzelcontainer = 1.
 * Alte Dockpit-Stacks zählen nicht. Gestoppte Container nennt der Update-Status nicht; sie zählen
 * hier mit und stehen in der Liste unter „Übersprungen“.
 */
export function updateUnitCount(list: UpdateList | undefined): number {
  const stacks = new Set<string>();
  let singles = 0;
  for (const c of availableUpdates(list)) {
    if (c.compose) stacks.add(c.stack);
    else if (!c.stack) singles++;
  }
  return stacks.size + singles;
}
