/**
 * Image laden (docs/specs/image-pull.md §7/§8): Typen und Prüfung der Server-Antworten.
 * Statusobjekte aus dem SSE-Strom werden vor der Anzeige geprüft; ungültige werden verworfen.
 */

/** Gründe für `enabled: false` (`unavailable` = Helper bzw. Docker nicht erreichbar). */
export type PullDisabledReason = 'registries_not_set' | 'registries_empty' | 'unavailable';

export interface PullConfig {
  enabled: boolean;
  registries: string[];
  reason?: PullDisabledReason;
}

/** Antwort auf `POST …/pull` (202 neu, 200 laufender Pull desselben Nutzers). */
export interface PullStarted {
  jobId: string;
  ref: string;
  pinnedByDigest: boolean;
}

export type PullPhase = 'starting' | 'downloading' | 'extracting' | 'verifying' | 'done';
export type PullOutcome = 'pulled' | 'failed' | 'cancelled';

export interface PullStatus {
  jobId: string;
  kind: string;
  ref: string;
  pinnedByDigest: boolean;
  phase: PullPhase;
  outcome: PullOutcome | null;
  /** Bei `failed`/`cancelled` ein Code aus §6.4/§7, sonst `''`. */
  code: string;
  bytes: { current: number; total: number };
  layers: { total: number; done: number; cached: number };
  imageId: string | null;
}

/** Job-ID wie in dockpitd (`editJobID`). */
export const PULL_JOB_ID = /^[A-Za-z0-9_-]{22}$/;
const PHASES: readonly string[] = ['starting', 'downloading', 'extracting', 'verifying', 'done'];
const OUTCOMES: readonly string[] = ['pulled', 'failed', 'cancelled'];
const CODE = /^[a-z_]{0,64}$/;
const REASONS: readonly string[] = ['registries_not_set', 'registries_empty', 'unavailable'];
/** Längengrenzen gegen kaputte Antworten (Referenz ≤ 255 Byte laut Spec §4.1). */
const MAX_TEXT = 512;
const MAX_REGISTRIES = 16;

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);
const isCount = (v: unknown): v is number => typeof v === 'number' && Number.isSafeInteger(v) && v >= 0;
const isText = (v: unknown): v is string => typeof v === 'string' && v.length <= MAX_TEXT;

export function isPullConfig(v: unknown): v is PullConfig {
  return isObj(v) && typeof v['enabled'] === 'boolean'
    && Array.isArray(v['registries']) && v['registries'].length <= MAX_REGISTRIES && v['registries'].every(isText)
    && (v['reason'] === undefined || REASONS.includes(v['reason'] as string));
}

export function isPullStarted(v: unknown): v is PullStarted {
  return isObj(v) && typeof v['jobId'] === 'string' && PULL_JOB_ID.test(v['jobId'])
    && isText(v['ref']) && typeof v['pinnedByDigest'] === 'boolean';
}

/** Prüft jedes Feld, das die Oberfläche auswertet; Zusatzfelder (`message`, Zeiten) werden ignoriert. */
export function isPullStatus(v: unknown): v is PullStatus {
  if (!isObj(v)) return false;
  const { bytes, layers } = v;
  return typeof v['jobId'] === 'string' && PULL_JOB_ID.test(v['jobId'])
    && isText(v['kind']) && isText(v['ref']) && typeof v['pinnedByDigest'] === 'boolean'
    && PHASES.includes(v['phase'] as string)
    && (v['outcome'] === null || OUTCOMES.includes(v['outcome'] as string))
    && typeof v['code'] === 'string' && CODE.test(v['code'])
    && isObj(bytes) && isCount(bytes['current']) && isCount(bytes['total'])
    && isObj(layers) && isCount(layers['total']) && isCount(layers['done']) && isCount(layers['cached'])
    && (v['imageId'] === null || v['imageId'] === undefined || isText(v['imageId']));
}

/** Statusobjekt aus SSE-Text; `null` bei kaputtem JSON oder falscher Form. */
export function parsePullStatus(data: unknown): PullStatus | null {
  if (typeof data !== 'string' || data.length > 16 * 1024) return null;
  try {
    const value: unknown = JSON.parse(data);
    return isPullStatus(value) ? { ...value, imageId: value.imageId ?? null } : null;
  } catch {
    return null;
  }
}
