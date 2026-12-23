/**
 * Update eines Dockpit-Stacks (docs/specs/container-update.md §9, backend/internal/dockeredit/stack_update.go).
 * Die Vorschau ist die der Bereitstellung plus `updates[]` und je ersetztem Dienst `imageChanges`.
 */
import { ImageChanges, LayerChanges } from './container-update';
import { DRAFT_FOREIGN_AUTHOR, parseStackPreview, StackPreview, StackPreviewService, StackResponseError } from './stack';
import { UpdateList } from './updates';

/** Höchstens so viele Referenzen je Anfrage. */
export const MAX_STACK_UPDATE_REFS = 16;

export interface StackUpdateRef { ref: string; remoteDigest: string }

/** Eine Referenz des Stacks mit verfügbarem Update und den Diensten, die sie nutzen. */
export interface StackUpdateTarget extends StackUpdateRef { services: string[] }

export interface StackUpdatePreviewRequest {
  updates: StackUpdateRef[];
  waitSeconds: number;
  keepBackup: boolean;
}

export interface StackUpdateInfo {
  ref: string;
  tagImageId: string;
  newImageId: string;
  remoteDigest: string;
  sharedTag: { containers: string[]; stacks: string[] };
}

export interface StackUpdateService extends StackPreviewService {
  impact?: StackPreviewService['impact'] & { changes?: LayerChanges };
  imageChanges?: ImageChanges;
}

export interface StackUpdatePreview extends StackPreview {
  services: StackUpdateService[];
  updates: StackUpdateInfo[];
}

/** Referenzen des Stacks mit `update_available`, je Referenz einmal. */
export function stackUpdateTargets(list: UpdateList | undefined, stack: string): StackUpdateTarget[] {
  const byRef = new Map<string, StackUpdateTarget>();
  for (const c of list?.enabled ? list.containers : []) {
    if (c.compose || c.stack !== stack || c.status !== 'update_available' || !c.ref || !c.remoteDigest) continue;
    const target = byRef.get(c.ref) ?? { ref: c.ref, remoteDigest: c.remoteDigest, services: [] };
    if (c.service) target.services.push(c.service);
    byRef.set(c.ref, target);
  }
  return [...byRef.values()].slice(0, MAX_STACK_UPDATE_REFS);
}

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);
const isTexts = (v: unknown): v is string[] => Array.isArray(v) && v.length <= 256 && v.every((s) => typeof s === 'string');

/** Jedes Feld von `imageChanges` ist ein Objekt aus Texten bzw. Textlisten. */
function isImageChanges(v: unknown): boolean {
  return isObj(v) && Object.values(v).every((change) => isObj(change)
    && Object.values(change).every((x) => x === null || typeof x === 'string' || isTexts(x)));
}

/** Fehlt die Liste, ist nichts zu prüfen; sonst höchstens 50 Pfade, Anzahl und `complete`. */
function isLayerChanges(v: unknown): boolean {
  return v === undefined || (isObj(v) && typeof v['complete'] === 'boolean' && Number.isSafeInteger(v['total'])
    && isTexts(v['paths']) && v['paths'].length <= 50);
}

function isInfo(v: unknown): v is StackUpdateInfo {
  return isObj(v) && ['ref', 'tagImageId', 'newImageId', 'remoteDigest'].every((k) => typeof v[k] === 'string')
    && isObj(v['sharedTag']) && isTexts(v['sharedTag']['containers']) && isTexts(v['sharedTag']['stacks']);
}

export function parseStackUpdatePreview(v: unknown, name: string): StackUpdatePreview {
  const preview = parseStackPreview(v, name);
  const updates = (v as Record<string, unknown>)['updates'];
  const services = preview.services as StackUpdateService[];
  // Die Fremdautor-Warnung gibt es nur beim Bereitstellen; hier fehlte die Bestätigung dafür.
  if (preview.warnings.includes(DRAFT_FOREIGN_AUTHOR) || !Array.isArray(updates) || updates.length > MAX_STACK_UPDATE_REFS || !updates.every(isInfo)
    || !services.every((s) => (s.imageChanges === undefined || isImageChanges(s.imageChanges)) && isLayerChanges(s.impact?.changes))) {
    throw new StackResponseError();
  }
  return { ...preview, services, updates };
}
