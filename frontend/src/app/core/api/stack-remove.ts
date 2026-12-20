/**
 * Stack entfernen (docs/API.md „Stack entfernen“, docs/specs/stack-remove.md §4): Typen und Prüfung der
 * Vorschau. Wie in `stack.ts` wird jede Antwort vor der Anzeige geprüft; unbekannte Aufzählungswerte
 * ergeben einen Fehler statt halb gerenderter Daten.
 */
import { isStackName, SERVICE_NAME, StackResponseError } from './stack';

export const REMOVE_CLASSES = ['backup', 'dockpit', 'adopted', 'recreated', 'unrelated'] as const;
export const REMOVE_STATES = ['created', 'running', 'paused', 'restarting', 'removing', 'exited', 'dead', 'other'] as const;
export const REMOVE_REASONS = ['keep', 'external', 'in_use', 'not_owned', 'definition_unreadable'] as const;
export const REMOVE_WARNINGS = [
  'volumes_data_loss', 'container_data_lost', 'references_unchecked', 'recreated_containers', 'unrelated_containers',
  'network_namespace_dependents', 'draft_differs_deployed', 'anonymous_volumes_orphaned', 'imported_volumes_block_name',
] as const;

export type StackRemoveClass = (typeof REMOVE_CLASSES)[number];
export type StackRemoveState = (typeof REMOVE_STATES)[number];
export type StackRemoveReason = (typeof REMOVE_REASONS)[number];
export type StackRemoveWarning = (typeof REMOVE_WARNINGS)[number];

export interface StackRemoveContainer {
  /** Kann leer sein (ungültiges Dienstlabel). */
  service: string;
  /** Nur bei `unrelated` ggf. leer. */
  name: string;
  class: StackRemoveClass;
  state: StackRemoveState;
  stopTimeout: number;
  /** Nur bei `recreated`. */
  image?: string;
  workingDir?: string;
}

export interface StackRemoveResource {
  name: string;
  remove: boolean;
  /** `''` genau dann, wenn entfernt wird. */
  reason: StackRemoveReason | '';
}

/** Vorschau; lebt nur im Dialog. */
export interface StackRemovePreview {
  name: string;
  deleteVolumes: boolean;
  containers: StackRemoveContainer[];
  networks: StackRemoveResource[];
  volumes: StackRemoveResource[];
  warnings: StackRemoveWarning[];
  uncheckedStacks: string[];
  calls: string[];
  estimatedSeconds: number;
  confirmNonce: string;
  expiresAt: string;
}

const NONCE = /^[A-Za-z0-9_-]{22}$/;
const NAME = /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$/;

type Obj = Record<string, unknown>;
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v);
const isText = (v: unknown, max: number): v is string => typeof v === 'string' && v.length <= max;
const list = (v: unknown, max: number, item: (x: unknown) => boolean): v is unknown[] =>
  Array.isArray(v) && v.length <= max && v.every(item);
const oneOf = (values: readonly string[], v: unknown): boolean => typeof v === 'string' && values.includes(v);
const isName = (v: unknown): boolean => typeof v === 'string' && NAME.test(v);

function isContainer(v: unknown): boolean {
  return isObj(v)
    && (v['service'] === '' || (typeof v['service'] === 'string' && SERVICE_NAME.test(v['service'])))
    && (isName(v['name']) || (v['name'] === '' && v['class'] === 'unrelated'))
    && oneOf(REMOVE_CLASSES, v['class']) && oneOf(REMOVE_STATES, v['state'])
    && Number.isSafeInteger(v['stopTimeout']) && (v['stopTimeout'] as number) >= 0
    && (v['image'] === undefined || isText(v['image'], 512))
    && (v['workingDir'] === undefined || isText(v['workingDir'], 4096));
}

function isResource(v: unknown): boolean {
  return isObj(v) && isName(v['name']) && typeof v['remove'] === 'boolean'
    && (v['remove'] ? v['reason'] === '' : oneOf(REMOVE_REASONS, v['reason']));
}

/** `POST …/{name}/remove/preview`; Name und Volume-Wahl müssen zur Anfrage passen. */
export function parseStackRemovePreview(v: unknown, name: string, deleteVolumes: boolean): StackRemovePreview {
  const ok = isObj(v) && v['name'] === name && v['deleteVolumes'] === deleteVolumes
    && list(v['containers'], 48, isContainer)
    && list(v['networks'], 8, isResource)
    && list(v['volumes'], 32, isResource)
    && list(v['warnings'], REMOVE_WARNINGS.length, (w) => oneOf(REMOVE_WARNINGS, w))
    && list(v['uncheckedStacks'] ?? [], 64, isStackName)
    && list(v['calls'], 512, (c) => isText(c, 4096))
    && Number.isSafeInteger(v['estimatedSeconds']) && (v['estimatedSeconds'] as number) >= 0
    && typeof v['confirmNonce'] === 'string' && NONCE.test(v['confirmNonce']) && isText(v['expiresAt'], 64);
  if (!ok) throw new StackResponseError();
  const p = v as unknown as StackRemovePreview;
  return { ...p, uncheckedStacks: p.uncheckedStacks ?? [] };
}
