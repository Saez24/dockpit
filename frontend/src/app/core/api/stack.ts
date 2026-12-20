/**
 * Stacks (docs/API.md „Stacks“, docs/specs/stack-apply.md §8–§15): Typen und Prüfung der Antworten.
 * Jede Antwort wird vor der Anzeige geprüft (Muster `isPullStatus`); eine falsche Form ergibt einen
 * Fehler statt halb gerenderter Daten. Felder, die die Oberfläche nicht auswertet, bleiben unberührt.
 */

/** Stack-Name (Compose-Projektnamensregel, ≤ 32 Zeichen), ohne `-dockpit-bak-` (ST-12). */
export const STACK_NAME = /^[a-z0-9][a-z0-9_-]{0,31}$/;
/** Dienstname wie `stackspec` (`backend/internal/stackspec/parse.go`, Befund `service_name_invalid`). */
export const SERVICE_NAME = /^[a-z0-9][a-z0-9_-]{0,27}$/;
/** Job-ID wie in dockpitd. */
export const STACK_JOB_ID = /^[A-Za-z0-9_-]{22}$/;
/** Höchstgröße des YAML in UTF-8-Bytes (256 KiB). */
export const STACK_YAML_MAX_BYTES = 256 * 1024;

const BACKUP_MARK = '-dockpit-bak-';
const CODE = /^[a-z][a-z0-9_]{0,63}$/;
const REVISION = /^[A-Za-z0-9_-]{43}$/;
const NONCE = /^[A-Za-z0-9_-]{22}$/;
/** Containername nach Docker-Regel; Projektion in dockpitd ist strenger. */
const CONTAINER_NAME = /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/;
const MAX_TEXT = 1024;
const MAX_STACKS = 64;
const MAX_SERVICES = 16;
const MAX_FINDINGS = 1024;
const MAX_CALLS = 512;

/** Ob `name` ein zulässiger Stack-Name ist (Client-Prüfung vor jeder Anfrage). */
export function isStackName(name: unknown): name is string {
  return typeof name === 'string' && STACK_NAME.test(name) && !name.includes(BACKUP_MARK);
}

export type StackState = 'ok' | 'broken';
export type StackOutcome = 'applied' | 'rolled_back' | 'rollback_failed' | 'interrupted' | 'removed' | 'remove_partial';
export type StackServiceState = 'running' | 'exited' | 'created' | 'paused' | 'restarting' | 'removing' | 'dead' | 'missing';
export type StackHealth = 'healthy' | 'unhealthy' | 'starting' | 'none';
export type StackSync = 'in_sync' | 'drift' | 'unknown';

export const STACK_SERVICE_STATES: readonly StackServiceState[] =
  ['running', 'exited', 'created', 'paused', 'restarting', 'removing', 'dead', 'missing'];
const OUTCOMES: readonly string[] = ['applied', 'rolled_back', 'rollback_failed', 'interrupted', 'removed', 'remove_partial'];
const HEALTH: readonly string[] = ['healthy', 'unhealthy', 'starting', 'none'];
const SYNC: readonly string[] = ['in_sync', 'drift', 'unknown'];

export interface StackServiceStatus {
  service: string;
  containerName: string;
  /** Leer, wenn nur eine lokale Image-ID bekannt ist. */
  image: string;
  state: StackServiceState;
  health: StackHealth;
  sync: StackSync;
}

/** Listeneintrag (E7: nur Namen, Zustände, Anzahlen, Image-Referenzen). */
export interface StackSummary {
  name: string;
  state: StackState;
  deployed: boolean;
  imported?: boolean;
  draftDiffersFromDeployed: boolean;
  /** `''` = noch kein Ergebnis. */
  lastOutcome: StackOutcome | '';
  applying: boolean;
  services: StackServiceStatus[];
  orphanedServices: number;
}

export interface StackList {
  stacks: StackSummary[];
  unmanagedProjects: string[];
  /** Fehlt, wenn Docker erreichbar war. */
  dockerUnavailable?: boolean;
}

/** `GET /api/docker/stacks/{name}`: Entwurf und Metadaten. `draft` fehlt ggf. bei `broken`. */
export interface StackDetail {
  name: string;
  draft?: { yaml: string; revision: string; savedAt: string; savedBy: string };
  deployed: { revision: string; deployedAt: string; deployedBy: string; profiles?: string[]; projectDirectory?: string } | null;
  /** Ordner, an dem relative Pfade aufgelöst werden (stack-env-folders.md §4). */
  projectDirectory?: string;
  imported?: boolean;
  availableProfiles?: string[];
  draftDiffersFromDeployed: boolean;
  state: StackState;
  lastOutcome: StackOutcome | '';
}

/** Befund (ST-27): nie Werte, nur Code, Pfad und Position (`0` = ohne Position). */
export interface StackFinding {
  code: string;
  path: string;
  line: number;
  column: number;
  service?: string;
  relatedLine?: number;
}

export interface StackSaveResult {
  revision: string;
  findings: StackFinding[];
  availableProfiles?: string[];
}

export interface StackPrepareRequest {
  yaml: string;
  projectDirectory: string;
  envFiles: Record<string, string>;
}

export interface StackPreparedCompose {
  yaml: string;
  findings: StackFinding[];
  availableProfiles: string[];
}

export type StackEnvSource = 'project' | 'ui' | 'policy';
const ENV_SOURCES: readonly string[] = ['project', 'ui', 'policy'];
/** Grenze der Liste gelesener Env-Dateien (docs/API.md „Stacks“, SF-20). */
const MAX_ENV_FILES = 512;
const MAX_FOLDERS = 64;
/** Der ganze Befehl, nicht nur Anfang und Ende: Zeichen wie beim Helper (`reChownID`, `reChownPath`). */
const CHOWN_COMMAND = /^sudo chown -h [1-9][0-9]*(?::[1-9][0-9]*)? -- '(\/home\/[A-Za-z0-9._/-]+)'$/;

/** Beim Import vom Host gelesene Env-Datei; `name` ist relativ, nie ein Inhalt. */
export interface StackEnvFile {
  service: string;
  name: string;
  source: StackEnvSource;
}

export interface StackImportResult extends StackSaveResult {
  envFiles: StackEnvFile[];
  envFilesTruncated: boolean;
}

export interface MissingImage {
  service: string;
  ref: string;
}

export interface StackValidateResult {
  valid: boolean;
  findings: StackFinding[];
  missingImages: MissingImage[];
}

export interface StackPreviewRequest {
  revision: string;
  waitSeconds: number;
  keepBackup: boolean;
  profiles?: string[];
}

export interface StackConfirm {
  confirmNonce: string;
  confirmName: string;
}

export type StackAction = 'create' | 'unchanged' | 'start' | 'replace';
const ACTIONS: readonly string[] = ['create', 'unchanged', 'start', 'replace'];

/** Änderung wie Edit-Spec §3.2; fehlt `sensitive`, gilt der Wert als sensibel (fail-closed). */
export interface StackChange {
  path: string;
  old?: unknown;
  new?: unknown;
  sensitive?: boolean;
  /** Nur bei zurückgehaltenen Env-Werten (EF-6a): `old` und `new` sind dann leer. */
  kind?: 'added' | 'changed' | 'removed';
}

/** Vom Host gelesene Env-Datei eines Dienstes: absoluter Pfad, nie ein Inhalt (EF-7a). */
export interface StackPreviewEnvFile {
  service: string;
  image: string;
  path: string;
  source: 'ui' | 'policy';
}

/** Am Projektordner aufgelöste relative Bind-Quelle. */
export interface StackPreviewBind {
  service: string;
  target: string;
  path: string;
}

/** Fehlender Bind-Ordner, den die Bereitstellung als handelnder Admin anlegt (stack-env-folders.md §5). */
export interface StackPreviewFolder {
  path: string;
  owner: string;
  mode: string;
  services: string[];
  /** Nur wenn ein Dienst mit anderer UID läuft; Dockpit führt ihn nie aus. */
  chownCommand?: string;
  /** Host-Konto bzw. -Gruppe hinter den IDs des Befehls (EF-13). */
  chownAccount?: string;
  chownGroup?: string;
}

/** Warnung EF-7a: Sie verlangt eine eigene Bestätigung. */
export const DRAFT_FOREIGN_AUTHOR = 'draft_foreign_author';

export interface StackPreviewService {
  service: string;
  containerName: string;
  action: StackAction;
  oldId?: string;
  image: string;
  imageId?: string;
  changes?: StackChange[];
  adjustments?: StackChange[];
  networks?: { name: string; project: boolean; aliases: string[] }[];
  impact?: {
    downtime: boolean;
    writableLayerBytes: number | null;
    writableLayerLost: boolean;
    anonymousVolumesKept?: unknown[];
    anonymousVolumesDetached?: unknown[];
  };
  warnings?: string[];
}

/** Vorschau (stack-apply.md §10.2); lebt nur im Vorschau-Dialog (E5, D5-6). */
export interface StackPreview {
  confirmNonce: string;
  expiresAt: string;
  confirmName: string;
  stack: string;
  revision: string;
  order: string[];
  services: StackPreviewService[];
  keepBackup: boolean;
  profiles?: string[];
  inactiveServices?: string[];
  estimatedSeconds: number;
  budgetSeconds: number;
  /** `external`: fehlendes externes Netzwerk, gehört keinem Stack. */
  networksCreated: { name: string; subnets: string[]; external?: boolean }[];
  volumesCreated: string[];
  orphanedServices: { service: string; containerId: string; name: string }[];
  warnings: string[];
  calls: string[];
  projectDirectory?: string;
  envFiles?: StackPreviewEnvFile[];
  relativeBinds?: StackPreviewBind[];
  foldersCreated?: StackPreviewFolder[];
  /** Nur zusammen mit der Warnung `draft_foreign_author`. */
  draftSavedBy?: string;
  draftSavedAt?: string;
}

export interface StackDiscardPreview {
  name: string;
  revision: string;
  size: number;
  savedAt: string;
  savedBy: string;
  confirmNonce: string;
  expiresAt: string;
  /** Verbleibende Volumes; Verwerfen löscht sie nie (stack-remove.md §8). */
  volumes?: string[];
  warnings?: string[];
}

export type StackJobPhase = 'prepared' | 'networks' | 'volumes' | 'retag' | 'services' | 'committing' | 'committed' | 'rolling_back'
  | 'stopping' | 'removing';
const JOB_PHASES: readonly string[] =
  ['prepared', 'networks', 'volumes', 'retag', 'services', 'committing', 'committed', 'rolling_back', 'stopping', 'removing'];
const OBJECT_KINDS: readonly string[] = ['container', 'network', 'volume'];
const OBJECT_RESULTS: readonly string[] = ['', 'removed', 'already_gone', 'kept', 'failed'];

// E8: dockpitd allows only fixed helper messages. Interpret this exact legacy variant as a flag.
const ROLLBACK_DATA_MESSAGE = 'Stack wurde nicht bereitgestellt, alle Dienste wurden zurückgesetzt.'
  + ' Neue Dienstversionen können Daten in Volumes bereits migriert haben. Prüfe die betroffenen Dienste.';
const UPDATE_ROLLBACK_DATA_MESSAGE = ROLLBACK_DATA_MESSAGE.replace('nicht bereitgestellt', 'nicht aktualisiert');

export interface StackJobObject {
  kind: 'container' | 'network' | 'volume';
  name: string;
  result: '' | 'removed' | 'already_gone' | 'kept' | 'failed';
}

export interface StackJobStatus {
  jobId: string;
  kind: string;
  stack: string;
  phase: StackJobPhase;
  outcome: StackOutcome | null;
  currentService: string;
  services: { service: string; action: StackAction; phase: string }[];
  code: string;
  step: string;
  notes: string[];
  /** Nur Stack-Update: `tag_restore_failed`, `tag_moved_externally`. */
  hints?: string[];
  dataMayBeMigrated?: boolean;
  /** Nur `kind: 'stack_remove'`: Ergebnis je Objekt (`''` = offen). */
  objects?: StackJobObject[];
  exitCode?: number;
  lastState?: string;
}

// ── Prüfungen ────────────────────────────────────────────────────────────────

type Obj = Record<string, unknown>;
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v);
const isText = (v: unknown, max = MAX_TEXT): v is string => typeof v === 'string' && v.length <= max;
const isCount = (v: unknown): v is number => typeof v === 'number' && Number.isSafeInteger(v) && v >= 0;
const isCode = (v: unknown): v is string => typeof v === 'string' && CODE.test(v);
const isCodeOrEmpty = (v: unknown): boolean => v === '' || v === undefined || isCode(v);
const listOf = <T>(v: unknown, max: number, item: (x: unknown) => x is T): v is T[] =>
  Array.isArray(v) && v.length <= max && v.every(item);
const isOutcomeOrEmpty = (v: unknown): boolean => v === '' || v === undefined || v === null || OUTCOMES.includes(v as string);

function isServiceStatus(v: unknown): v is StackServiceStatus {
  return isObj(v) && typeof v['service'] === 'string' && SERVICE_NAME.test(v['service'])
    && typeof v['containerName'] === 'string' && (v['containerName'] === '' || CONTAINER_NAME.test(v['containerName']))
    && isText(v['image'], 512)
    && STACK_SERVICE_STATES.includes(v['state'] as StackServiceState)
    && HEALTH.includes(v['health'] as string) && SYNC.includes(v['sync'] as string);
}

function isSummary(v: unknown): v is StackSummary {
  return isObj(v) && isStackName(v['name'])
    && (v['state'] === 'ok' || v['state'] === 'broken')
    && typeof v['deployed'] === 'boolean' && typeof v['draftDiffersFromDeployed'] === 'boolean'
    && (v['imported'] === undefined || typeof v['imported'] === 'boolean')
    && isOutcomeOrEmpty(v['lastOutcome']) && typeof v['applying'] === 'boolean'
    && listOf(v['services'], MAX_SERVICES, isServiceStatus) && isCount(v['orphanedServices']);
}

/** `GET /api/docker/stacks`; wirft bei falscher Form. `lastOutcome` wird auf `''` vereinheitlicht. */
export function parseStackList(v: unknown): StackList {
  if (!isObj(v) || !listOf(v['stacks'], MAX_STACKS, isSummary)
    || !listOf(v['unmanagedProjects'], MAX_STACKS, (p): p is string => typeof p === 'string' && /^[a-z0-9][a-z0-9_-]{0,62}$/.test(p))
    || (v['dockerUnavailable'] !== undefined && typeof v['dockerUnavailable'] !== 'boolean')) {
    throw new StackResponseError();
  }
  return {
    stacks: v['stacks'].map((s) => ({ ...s, lastOutcome: s.lastOutcome || '' })),
    unmanagedProjects: v['unmanagedProjects'],
    ...(v['dockerUnavailable'] ? { dockerUnavailable: true } : {}),
  };
}

/** `GET …/{name}/status`: ein Listeneintrag. */
export function parseStackSummary(v: unknown): StackSummary {
  if (!isSummary(v)) throw new StackResponseError();
  return { ...v, lastOutcome: v.lastOutcome || '' };
}

const isProfile = (v: unknown): v is string => typeof v === 'string' && /^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,63}$/.test(v);
const isProfileList = (v: unknown): v is string[] => listOf(v, 16, isProfile) && new Set(v).size === v.length;
const isOptionalProfiles = (v: unknown): boolean => v === undefined || isProfileList(v);

const isTime = (v: unknown): v is string => isText(v, 64);
const isDirectory = (v: unknown): boolean => v === undefined || isText(v, 512);
const isService = (v: unknown): boolean => typeof v === 'string' && SERVICE_NAME.test(v);

/** `GET …/{name}`: prüft u. a. die YAML-Größe (≤ 256 KiB UTF-8). */
export function parseStackDetail(v: unknown, name: string): StackDetail {
  if (!isObj(v) || v['name'] !== name || (v['state'] !== 'ok' && v['state'] !== 'broken')
    || typeof v['draftDiffersFromDeployed'] !== 'boolean' || !isOutcomeOrEmpty(v['lastOutcome'])
    || (v['imported'] !== undefined && typeof v['imported'] !== 'boolean') || !isOptionalProfiles(v['availableProfiles']) || !isDirectory(v['projectDirectory'])) {
    throw new StackResponseError();
  }
  const draft = v['draft'];
  if (draft !== undefined && draft !== null && !(isObj(draft) && typeof draft['yaml'] === 'string'
    && utf8Length(draft['yaml']) <= STACK_YAML_MAX_BYTES && REVISION.test(String(draft['revision']))
    && isTime(draft['savedAt']) && isText(draft['savedBy'], 64))) {
    throw new StackResponseError();
  }
  const deployed = v['deployed'];
  if (deployed !== null && deployed !== undefined && !(isObj(deployed) && REVISION.test(String(deployed['revision']))
    && isTime(deployed['deployedAt']) && isText(deployed['deployedBy'], 64) && isOptionalProfiles(deployed['profiles'])
    && isDirectory(deployed['projectDirectory']))) {
    throw new StackResponseError();
  }
  return {
    name,
    ...(isObj(draft) ? {
      draft: {
        yaml: draft['yaml'] as string, revision: draft['revision'] as string,
        savedAt: draft['savedAt'] as string, savedBy: draft['savedBy'] as string,
      },
    } : {}),
    deployed: isObj(deployed) ? {
      revision: deployed['revision'] as string, deployedAt: deployed['deployedAt'] as string,
      deployedBy: deployed['deployedBy'] as string,
      ...(isProfileList(deployed['profiles']) ? { profiles: deployed['profiles'] } : {}),
      ...(deployed['projectDirectory'] ? { projectDirectory: deployed['projectDirectory'] as string } : {}),
    } : null,
    ...(v['imported'] === true ? { imported: true } : {}),
    ...(isProfileList(v['availableProfiles']) ? { availableProfiles: v['availableProfiles'] } : {}),
    ...(v['projectDirectory'] ? { projectDirectory: v['projectDirectory'] as string } : {}),
    draftDiffersFromDeployed: v['draftDiffersFromDeployed'],
    state: v['state'],
    lastOutcome: (v['lastOutcome'] || '') as StackOutcome | '',
  };
}

/** Ob ein Wert ein gültiger Befund ist (Code nach Muster, Pfad ≤ 256 ohne Steuerzeichen, Zahlen ≥ 0). */
export function isStackFinding(v: unknown): v is StackFinding {
  return isObj(v) && isCode(v['code'])
    && typeof v['path'] === 'string' && v['path'].length <= 256 && !/[\u0000-\u001f\u007f-\u009f]/.test(v['path'])
    && isCount(v['line']) && isCount(v['column'])
    && (v['service'] === undefined || (typeof v['service'] === 'string' && SERVICE_NAME.test(v['service'])))
    && (v['relatedLine'] === undefined || isCount(v['relatedLine']));
}

/** Übernimmt nur bekannte Felder eines geprüften Befunds (kein Durchreichen fremder Felder). */
function pickFinding(f: StackFinding): StackFinding {
  return {
    code: f.code, path: f.path, line: f.line, column: f.column,
    ...(f.service ? { service: f.service } : {}),
    ...(f.relatedLine ? { relatedLine: f.relatedLine } : {}),
  };
}

/** Befundliste; `null` bei falscher Form. */
export function parseFindings(v: unknown): StackFinding[] | null {
  return listOf(v, MAX_FINDINGS, isStackFinding) ? v.map(pickFinding) : null;
}

export function parseSaveResult(v: unknown): StackSaveResult {
  const findings = isObj(v) ? parseFindings(v['findings'] ?? []) : null;
  if (!isObj(v) || !REVISION.test(String(v['revision'])) || !findings || !isOptionalProfiles(v['availableProfiles'])) {
    throw new StackResponseError();
  }
  return {
    revision: v['revision'] as string, findings,
    ...(isProfileList(v['availableProfiles']) ? { availableProfiles: v['availableProfiles'] } : {}),
  };
}

function isEnvFile(v: unknown): v is StackEnvFile {
  return isObj(v) && typeof v['service'] === 'string' && SERVICE_NAME.test(v['service'])
    && isText(v['name'], 4096) && v['name'] !== '' && ENV_SOURCES.includes(v['source'] as string);
}

/**
 * Antwort des Imports. Der Stack ist dann schon gespeichert: Eine fehlende oder unerwartete Dateiliste
 * ist deshalb kein Fehler, gilt aber wie ein verworfener Eintrag als unvollständig und nie als
 * „nichts gelesen“.
 */
export function parseImportResult(v: unknown): StackImportResult {
  const result = parseSaveResult(v);
  const body = v as Obj;
  const isList = Array.isArray(body['envFiles']);
  const list: unknown[] = isList ? body['envFiles'] as unknown[] : [];
  const envFiles = list.filter(isEnvFile).slice(0, MAX_ENV_FILES)
    .map(({ service, name, source }) => ({ service, name, source }));
  return { ...result, envFiles, envFilesTruncated: !isList || body['envFilesTruncated'] === true || envFiles.length < list.length };
}

export function parsePreparedCompose(v: unknown): StackPreparedCompose {
  const findings = isObj(v) ? parseFindings(v['findings'] ?? []) : null;
  if (!isObj(v) || typeof v['yaml'] !== 'string' || !v['yaml'] || utf8Length(v['yaml']) > STACK_YAML_MAX_BYTES
    || !findings || !isOptionalProfiles(v['availableProfiles'])) throw new StackResponseError();
  return { yaml: v['yaml'], findings, availableProfiles: isProfileList(v['availableProfiles']) ? v['availableProfiles'] : [] };
}

function isMissingImage(v: unknown): v is MissingImage {
  return isObj(v) && typeof v['service'] === 'string' && SERVICE_NAME.test(v['service']) && isText(v['ref'], 512);
}

/** `missingImages[]` einer Antwort bzw. eines Fehlerkörpers; `null` bei falscher Form. */
export function parseMissingImages(v: unknown): MissingImage[] | null {
  return listOf(v, MAX_SERVICES, isMissingImage) ? v.map((m) => ({ service: m.service, ref: m.ref })) : null;
}

export function parseValidateResult(v: unknown): StackValidateResult {
  if (!isObj(v) || typeof v['valid'] !== 'boolean') throw new StackResponseError();
  const findings = parseFindings(v['findings'] ?? []);
  const missingImages = parseMissingImages(v['missingImages'] ?? []);
  if (!findings || !missingImages) throw new StackResponseError();
  return { valid: v['valid'], findings, missingImages };
}

function isChange(v: unknown): v is StackChange {
  return isObj(v) && isText(v['path'], 512) && (v['sensitive'] === undefined || typeof v['sensitive'] === 'boolean')
    && (v['kind'] === undefined || v['kind'] === 'added' || v['kind'] === 'changed' || v['kind'] === 'removed');
}

function isPreviewEnvFile(v: unknown): v is StackPreviewEnvFile {
  return isObj(v) && isService(v['service']) && isText(v['image'], 512) && isText(v['path'], 4096)
    && (v['source'] === 'ui' || v['source'] === 'policy');
}

function isPreviewBind(v: unknown): v is StackPreviewBind {
  return isObj(v) && isService(v['service']) && isText(v['target'], 4096) && isText(v['path'], 4096);
}

const isOptionalName = (v: unknown): boolean => v === undefined || isText(v, 64);

/** Ein Befehl zum Kopieren wird nur in genau der Form `sudo chown -h … -- '<path>'` angezeigt. */
function isPreviewFolder(v: unknown): v is StackPreviewFolder {
  if (!isObj(v) || !isText(v['path'], 4096) || !v['path'].startsWith('/home/') || !isText(v['owner'], 64) || v['mode'] !== '0700'
    || !listOf(v['services'], MAX_SERVICES, (s): s is string => isService(s))) return false;
  const command = v['chownCommand'];
  return (command === undefined || (isText(command, 4096) && CHOWN_COMMAND.exec(command)?.[1] === v['path']))
    && isOptionalName(v['chownAccount']) && isOptionalName(v['chownGroup']);
}

/** Warnung und Autorenangaben nur gemeinsam; sonst ließe sich die Bestätigung nicht verlangen. */
function isForeignAuthorConsistent(v: Obj): boolean {
  const foreign = Array.isArray(v['warnings']) && v['warnings'].includes(DRAFT_FOREIGN_AUTHOR);
  if (!foreign) return v['draftSavedBy'] === undefined && v['draftSavedAt'] === undefined;
  return isText(v['draftSavedBy'], 64) && v['draftSavedBy'] !== '' && isTime(v['draftSavedAt'])
    && Number.isFinite(Date.parse(v['draftSavedAt']));
}

function isPreviewService(v: unknown): v is StackPreviewService {
  if (!isObj(v)) return false;
  const impact = v['impact'];
  return typeof v['service'] === 'string' && SERVICE_NAME.test(v['service'])
    && typeof v['containerName'] === 'string' && CONTAINER_NAME.test(v['containerName'])
    && ACTIONS.includes(v['action'] as string) && isText(v['image'], 512)
    && (v['oldId'] === undefined || (typeof v['oldId'] === 'string' && /^[a-f0-9]{64}$/.test(v['oldId'])))
    && (v['changes'] === undefined || listOf(v['changes'], 4096, isChange))
    && (v['adjustments'] === undefined || listOf(v['adjustments'], 4096, isChange))
    && (v['networks'] === undefined || listOf(v['networks'], 8, (n): n is { name: string; project: boolean; aliases: string[] } =>
      isObj(n) && isText(n['name'], 128) && typeof n['project'] === 'boolean' && listOf(n['aliases'], 64, (a): a is string => isText(a, 128))))
    && (impact === undefined || (isObj(impact) && typeof impact['downtime'] === 'boolean'
      && typeof impact['writableLayerLost'] === 'boolean'
      && (impact['writableLayerBytes'] === null || isCount(impact['writableLayerBytes']))))
    && (v['warnings'] === undefined || listOf(v['warnings'], 64, isCode));
}

/** `POST …/preview` (stack-apply.md §10.2). */
export function parseStackPreview(v: unknown, name: string): StackPreview {
  const ok = isObj(v) && typeof v['confirmNonce'] === 'string' && NONCE.test(v['confirmNonce'])
    && isTime(v['expiresAt']) && v['confirmName'] === name && v['stack'] === name
    && REVISION.test(String(v['revision']))
    && listOf(v['order'], MAX_SERVICES, (s): s is string => typeof s === 'string' && SERVICE_NAME.test(s))
    && listOf(v['inactiveServices'] ?? [], MAX_SERVICES, (s): s is string => typeof s === 'string' && SERVICE_NAME.test(s))
    && listOf(v['services'], MAX_SERVICES, isPreviewService)
    && isOptionalProfiles(v['profiles']) && typeof v['keepBackup'] === 'boolean' && isCount(v['estimatedSeconds']) && isCount(v['budgetSeconds'])
    && listOf(v['networksCreated'] ?? [], 8, (n): n is { name: string; subnets: string[] } =>
      isObj(n) && isText(n['name'], 128) && listOf(n['subnets'] ?? [], 8, (s): s is string => isText(s, 64)))
    && listOf(v['volumesCreated'] ?? [], 32, (s): s is string => isText(s, 128))
    && listOf(v['orphanedServices'] ?? [], 64, (o): o is { service: string; containerId: string; name: string } =>
      isObj(o) && isText(o['service'], 64) && isText(o['name'], 128))
    && listOf(v['warnings'] ?? [], 64, isCode)
    && listOf(v['calls'] ?? [], MAX_CALLS, (c): c is string => isText(c, 4096))
    && isDirectory(v['projectDirectory'])
    && listOf(v['envFiles'] ?? [], MAX_ENV_FILES, isPreviewEnvFile)
    && listOf(v['relativeBinds'] ?? [], MAX_ENV_FILES, isPreviewBind)
    && listOf(v['foldersCreated'] ?? [], MAX_FOLDERS, isPreviewFolder)
    && isForeignAuthorConsistent(v);
  if (!ok) throw new StackResponseError();
  const p = v as unknown as Partial<StackPreview> & StackPreview;
  const planned = [...p.order, ...(p.inactiveServices ?? [])];
  if (planned.length > MAX_SERVICES || new Set(planned).size !== planned.length) throw new StackResponseError();
  return {
    ...p,
    networksCreated: p.networksCreated ?? [],
    volumesCreated: p.volumesCreated ?? [],
    orphanedServices: p.orphanedServices ?? [],
    warnings: p.warnings ?? [],
    calls: p.calls ?? [],
  };
}

export function parseDiscardPreview(v: unknown, name: string): StackDiscardPreview {
  if (!isObj(v) || v['name'] !== name || !REVISION.test(String(v['revision'])) || !isCount(v['size'])
    || !isTime(v['savedAt']) || !isText(v['savedBy'], 64)
    || typeof v['confirmNonce'] !== 'string' || !NONCE.test(v['confirmNonce']) || !isTime(v['expiresAt'])
    || !listOf(v['volumes'] ?? [], 32, (s): s is string => isText(s, 255))
    || !listOf(v['warnings'] ?? [], 8, isCode)) {
    throw new StackResponseError();
  }
  return v as unknown as StackDiscardPreview;
}

export function parseApplyStarted(v: unknown): { jobId: string } {
  if (!isObj(v) || typeof v['jobId'] !== 'string' || !STACK_JOB_ID.test(v['jobId'])) throw new StackResponseError();
  return { jobId: v['jobId'] };
}

/** `GET /api/docker/stack-jobs/{jobId}` (stack-apply.md §11.6). `message` wird nicht übernommen. */
export function parseStackJobStatus(v: unknown, jobId: string): StackJobStatus {
  const ok = isObj(v) && v['jobId'] === jobId && isText(v['kind'], 32) && isStackName(v['stack'])
    && JOB_PHASES.includes(v['phase'] as string)
    && (v['outcome'] === null || v['outcome'] === undefined || OUTCOMES.includes(v['outcome'] as string))
    && (v['currentService'] === undefined || v['currentService'] === '' || (typeof v['currentService'] === 'string' && SERVICE_NAME.test(v['currentService'])))
    && listOf(v['services'] ?? [], MAX_SERVICES, (s): s is StackJobStatus['services'][number] =>
      isObj(s) && typeof s['service'] === 'string' && SERVICE_NAME.test(s['service'])
      && ACTIONS.includes(s['action'] as string) && isCode(s['phase']))
    && isCodeOrEmpty(v['code']) && isCodeOrEmpty(v['step'])
    && listOf(v['notes'] ?? [], 16, isCode)
    && listOf(v['hints'] ?? [], 8, isCode)
    && listOf(v['objects'] ?? [], 88, (o): o is StackJobObject => isObj(o) && OBJECT_KINDS.includes(o['kind'] as string)
      && isText(o['name'], 255) && OBJECT_RESULTS.includes(o['result'] as string))
    && (v['exitCode'] === undefined || Number.isSafeInteger(v['exitCode']))
    && (v['lastState'] === undefined || isCodeOrEmpty(v['lastState']));
  if (!ok) throw new StackResponseError();
  return {
    jobId,
    kind: v['kind'] as string,
    stack: v['stack'] as string,
    phase: v['phase'] as StackJobPhase,
    outcome: (v['outcome'] ?? null) as StackOutcome | null,
    currentService: (v['currentService'] ?? '') as string,
    services: ((v['services'] ?? []) as StackJobStatus['services']).map((s) => ({ service: s.service, action: s.action, phase: s.phase })),
    code: (v['code'] ?? '') as string,
    step: (v['step'] ?? '') as string,
    notes: (v['notes'] ?? []) as string[],
    ...(Array.isArray(v['hints']) && v['hints'].length ? { hints: v['hints'] as string[] } : {}),
    ...(Array.isArray(v['objects']) && v['objects'].length
      ? { objects: (v['objects'] as StackJobObject[]).map((o) => ({ kind: o.kind, name: o.name, result: o.result })) } : {}),
    ...(v['outcome'] === 'rolled_back' && (v['message'] === ROLLBACK_DATA_MESSAGE || v['message'] === UPDATE_ROLLBACK_DATA_MESSAGE) ? { dataMayBeMigrated: true } : {}),
    ...(v['exitCode'] !== undefined ? { exitCode: v['exitCode'] as number } : {}),
    ...(v['lastState'] ? { lastState: v['lastState'] as string } : {}),
  };
}

/** Länge in UTF-8-Bytes, ohne Kopie (`TextEncoder` würde 256 KiB je Aufruf allokieren). */
export function utf8Length(text: string): number {
  let bytes = 0;
  for (let i = 0; i < text.length; i++) {
    const c = text.charCodeAt(i);
    if (c < 0x80) bytes += 1;
    else if (c < 0x800) bytes += 2;
    else if (c >= 0xd800 && c <= 0xdbff && i + 1 < text.length) {
      const next = text.charCodeAt(i + 1);
      if (next >= 0xdc00 && next <= 0xdfff) {
        bytes += 4;
        i++;
      } else bytes += 3;
    } else bytes += 3;
  }
  return bytes;
}

/** Antwort mit falscher Form; die Oberfläche zeigt dafür `errors.unknown`. */
export class StackResponseError extends Error {
  constructor() {
    super('invalid stack response');
    this.name = 'StackResponseError';
  }
}

/** Ungültiger Name bzw. Job-ID: keine Anfrage gesendet. */
export class StackInputError extends Error {
  constructor() {
    super('invalid stack name');
    this.name = 'StackInputError';
  }
}
