/**
 * Stacks mit Docker Compose: Typen, Antwortprüfung und Regeln (docs/API.md „Stacks mit Docker
 * Compose“, backend/internal/compose). Codes (Befunde, Warnungen, Gründe) bleiben Zeichenketten:
 * unbekannte bekommen in der Oberfläche einen allgemeinen Text.
 */
import { Infer, arr, bool, nullable, num, obj, oneOf, optional, str } from './compose-schema';

export { ComposeResponseError } from './compose-schema';

export const COMPOSE_FILES = ['compose.yaml', 'compose.yml', 'docker-compose.yaml', 'docker-compose.yml'] as const;
export type ComposeFile = (typeof COMPOSE_FILES)[number];
export const COMPOSE_YAML_MAX_BYTES = 256 * 1024;
export const COMPOSE_WAIT_DEFAULT = 60;
export const COMPOSE_WAIT_MIN = 10;
export const COMPOSE_WAIT_MAX = 600;
export const JOB_LINES_MAX = 500;

const NAME = /^[a-z0-9][a-z0-9_-]{0,31}$/;
const BACKUP_NAME = /-dockpit-bak-[0-9a-f]{8}/;
export const JOB_ID = /^[A-Za-z0-9_-]{22}$/;
export const isComposeName = (v: unknown): v is string => typeof v === 'string' && NAME.test(v) && !BACKUP_NAME.test(v);

/** Dienstname im Modell (backend/internal/compose `ValidService`); höchstens {@link MAX_UPDATE_SERVICES} je Prüfung. */
const SERVICE_NAME = /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/;
export const MAX_UPDATE_SERVICES = 64;
export const isServiceName = (v: unknown): v is string => typeof v === 'string' && SERVICE_NAME.test(v);

const VAR_NAME = /^[A-Za-z_][A-Za-z0-9_]{0,127}$/;
const RESERVED = new Set(['PATH', 'HOME', 'LANG', 'DOCKER_HOST', 'DOCKER_CONFIG']);
export type VarNameIssue = '' | 'name' | 'reserved';
export function varNameIssue(name: string): VarNameIssue {
  if (!VAR_NAME.test(name)) return 'name';
  const upper = name.toUpperCase();
  return upper.startsWith('COMPOSE_') || RESERVED.has(upper) ? 'reserved' : '';
}
/** Wertregel aus API.md: ohne NUL/CR/LF, höchstens 4 KiB, nicht auf `\` endend, ohne `\'`. */
export function isVarValue(value: string): boolean {
  return !/[\0\r\n]/.test(value) && !value.endsWith('\\') && !value.includes("\\'")
    && new TextEncoder().encode(value).length <= 4096;
}

export const PROJECT_STATES = ['not_deployed', 'running', 'partial', 'stopped', 'unknown'] as const;
export type ProjectState = (typeof PROJECT_STATES)[number];
export const OUTCOMES = ['', 'applied', 'failed', 'cancelled', 'interrupted', 'removed', 'remove_partial'] as const;
export type Outcome = (typeof OUTCOMES)[number];
export const SERVICE_STATES = [
  'running', 'completed', 'disabled', 'starting', 'unhealthy', 'restarting', 'exited', 'created', 'paused', 'dead',
  'missing', 'unknown',
] as const;
export const JOB_KINDS = ['deploy', 'stop', 'start', 'remove'] as const;
export const JOB_PHASES = ['folders', 'up', 'verify', 'stopping', 'starting', 'removing', 'done'] as const;
const strings = arr(str);

const project = obj({
  name: str, registered: bool, adoptable: bool, dir: str, file: str, owner: str,
  state: oneOf(PROJECT_STATES), containers: obj({ total: num, running: num }), foreignContainers: num,
  fileState: str, lastOutcome: oneOf(OUTCOMES),
});
export type ComposeProject = Infer<typeof project>;

const list = obj({
  availability: obj({ ok: bool, reason: str, version: str, minVersion: str }),
  dockerUnavailable: bool, home: str, projects: arr(project),
});
export type ComposeList = Infer<typeof list>;
export const parseComposeList: (v: unknown) => ComposeList = list;

const detail = obj({
  name: str, dir: str, file: str, owner: str, yaml: str, revision: str, changedOutside: bool, fileState: str,
  writable: bool, readonlyReason: str, acl: bool, profiles: strings, variables: strings, varsRevision: str,
  lastOutcome: oneOf(OUTCOMES), lastJobId: str,
  deployed: nullable(obj({ at: str, by: str, revision: str, varsRevision: str, profiles: strings })),
});
export type ComposeDetail = Infer<typeof detail>;
export const parseComposeDetail: (v: unknown) => ComposeDetail = detail;

export const parseRevision = obj({ revision: str });
export const parseVarsResult = obj({ varsRevision: str, variables: strings });
export const parseReveal = obj({ value: str });
export const parseImport = obj({ imported: strings, skipped: arr(obj({ line: num, reason: str })), varsRevision: str });
export type ImportResult = Infer<typeof parseImport>;
export const parseJobStarted = obj({ jobId: str });

const finding = obj({
  code: str, service: optional(str), key: optional(str), line: optional(num), name: optional(str),
  path: optional(str), command: optional(str),
});
export type Finding = Infer<typeof finding>;
export const parseFindings = arr(finding);

const warning = obj({
  code: str, level: str, service: optional(str), key: optional(str), line: optional(num), value: str, new: bool,
  /** Nur bei `writable_layer`; Pfade bestimmt der Container. */
  changes: optional(obj({ paths: arr(str), total: num, complete: bool })),
});
export type Warning = Infer<typeof warning>;

const resource = obj({ key: str, name: str, external: bool, exists: bool, driver: str });
const mount = obj({ type: str, source: str, target: str });
const side = obj({ image: str, mounts: arr(mount), networks: strings, ports: strings });
const takeover = obj({
  originDirs: strings, remaining: strings, emptyVolumes: strings, foreignVolumes: strings,
  services: arr(obj({
    service: str, replaced: arr(obj({ id: str, name: str })), newName: str, old: side, new: side,
  })),
});
export type Takeover = Infer<typeof takeover>;

/** Was ein Dienst-Update betrifft; nur, wenn die Anfrage `services` nannte. */
const selection = obj({ selected: strings, added: strings, stopped: strings });
export type Selection = Infer<typeof selection>;

const check = obj({
  source: str, revision: str, varsRevision: str, modelHash: str, profiles: strings, availableProfiles: strings,
  pull: str, waitSeconds: num,
  variables: arr(obj({ name: str, required: bool, hasDefault: bool, set: bool })),
  findings: arr(finding), warnings: arr(warning), needsAck: strings,
  plan: obj({
    services: arr(obj({ name: str, image: str, previousImage: optional(str) })),
    networks: arr(resource), volumes: arr(resource), folders: strings, orphans: strings, forceRecreate: bool,
  }),
  inputs: arr(obj({ path: str, missing: bool, writableByOthers: bool })),
  binds: arr(obj({ service: str, source: str, target: str, readOnly: bool, exists: bool })),
  takeover: nullable(takeover),
  selection: nullable(selection),
  draft: nullable(obj({ owner: str, reasons: strings, containers: strings })),
  parentInterfaces: strings, confirmNonce: str, expiresAt: str,
  /** Nur Anzeige: Registry-Namen und Gründe. Leere Listen heißen nicht „keine Anmeldung nötig“. */
  registryLogins: obj({ used: strings, skipped: arr(obj({ registry: str, reason: str })), storeUnreadable: bool }),
});
export type CheckResult = Infer<typeof check>;
export type RegistryLogins = CheckResult['registryLogins'];
export const parseCheck: (v: unknown) => CheckResult = check;

const job = obj({
  jobId: str, stack: str, kind: oneOf(JOB_KINDS), phase: oneOf(JOB_PHASES), outcome: oneOf(OUTCOMES), reason: str,
  objects: arr(obj({ kind: str, name: str, result: str })), notes: strings, forceRecreate: bool,
  services: arr(obj({
    name: str, state: oneOf(SERVICE_STATES), ok: bool, expected: num, containers: num, exitCode: num, restarts: num,
  })),
  createdFolders: strings, lines: strings, from: num, next: num, startedAt: str, finishedAt: nullable(str),
});
export type ComposeJob = Infer<typeof job>;
export const parseJob: (v: unknown) => ComposeJob = job;

const removeItem = obj({ name: str, remove: bool, reason: str });
const removePreview = obj({
  name: str, deleteVolumes: bool,
  containers: arr(obj({ service: str, name: str, class: str, state: str, stopTimeout: num })),
  networks: arr(removeItem), volumes: arr(removeItem), warnings: strings, uncheckedStacks: strings, calls: strings,
  keepsState: bool, confirmNonce: str, expiresAt: str,
});
export type ComposeRemovePreview = Infer<typeof removePreview>;
export const parseRemovePreview: (v: unknown) => ComposeRemovePreview = removePreview;

export interface RemoveRequest {
  confirmNonce: string;
  confirmName: string;
}
export interface RegisterRequest {
  dir: string;
  file: ComposeFile;
  yaml?: string;
}
export interface VarsRequest {
  set: Record<string, string>;
  delete: string[];
  baseVarsRevision: string;
}
export interface CheckRequest {
  source: 'file' | 'deployed';
  revision?: string;
  profiles?: string[];
  pull: 'missing' | 'always';
  waitSeconds: number;
  /** Nur diese Dienste aktualisieren (nur `deployed` mit `always`); fehlt das Feld, gilt der ganze Stack. */
  services?: string[];
}
export interface DeployRequest {
  confirmNonce: string;
  acknowledged: string[];
  confirmName?: string;
}
export interface NetworkRequest {
  network: string;
  driver: 'bridge' | 'macvlan';
  parent?: string;
  subnet?: string;
  gateway?: string;
  ipRange?: string;
  confirmNonce: string;
}
