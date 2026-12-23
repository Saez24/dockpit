/**
 * Update-Check (docs/specs/container-update.md §7, backend/internal/updatecheck/types.go):
 * Typen, Antwortprüfung und Zählung. Falsche Form → `StackResponseError`.
 */
import { StackResponseError } from './stack';

export const UPDATE_STATUSES = [
  'current', 'update_available', 'pinned', 'local', 'not_allowed', 'unsupported_ref', 'unmanaged_compose', 'unknown', 'error',
] as const;
export type UpdateStatus = (typeof UPDATE_STATUSES)[number];

export interface ContainerUpdate {
  id: string;
  name: string;
  stack: string;
  service: string;
  /** Container eines registrierten Compose-Stacks: nie über die alten Stack-Update-Routen. */
  compose?: boolean;
  /** Kanonische Referenz; `''`, wenn `Config.Image` keine Referenz ist. */
  ref: string;
  /** `false` bei Swarm und fremden Compose-Projekten: Dockpit aktualisiert sie nie. */
  managed: boolean;
  status: UpdateStatus;
  code: string;
  hints: string[];
  remoteDigest: string;
  checkedAt?: string;
}

export interface UpdateList {
  enabled: boolean;
  /** `''`, `registries_not_set` oder `unavailable`. */
  reason: string;
  running: boolean;
  lastRunAt?: string;
  nextRunAt?: string;
  containers: ContainerUpdate[];
}

const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);

function isEntry(v: unknown): v is ContainerUpdate {
  return isRecord(v)
    && ['id', 'name', 'stack', 'service', 'ref', 'status', 'code', 'remoteDigest'].every((k) => typeof v[k] === 'string')
    && (UPDATE_STATUSES as readonly string[]).includes(v['status'] as string)
    && Array.isArray(v['hints'])
    && typeof v['managed'] === 'boolean'
    && (v['compose'] === undefined || typeof v['compose'] === 'boolean');
}

export function parseUpdateList(v: unknown): UpdateList {
  if (!isRecord(v) || typeof v['enabled'] !== 'boolean' || typeof v['reason'] !== 'string' || typeof v['running'] !== 'boolean'
    || !Array.isArray(v['containers']) || !v['containers'].every(isEntry)) {
    throw new StackResponseError();
  }
  return v as unknown as UpdateList;
}

/** Von Dockpit aktualisierbare Einträge mit verfügbarem Update; bei ausgeschaltetem Check keine. */
export function availableUpdates(list: UpdateList | undefined): ContainerUpdate[] {
  return list?.enabled ? list.containers.filter((c) => c.managed && c.status === 'update_available') : [];
}
