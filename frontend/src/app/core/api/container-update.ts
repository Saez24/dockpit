/**
 * Update eines Einzelcontainers (docs/specs/container-update.md §7.1, backend/internal/dockeredit/update*.go).
 * Die Vorschau ist die der Bearbeitung plus `update`.
 */
import { EditPreview } from './edit-spec';

/** Wert bzw. Liste vor und nach dem Update. */
export interface ImageValueChange { old: string; new: string }
export interface ImageListChange { old: string[]; new: string[] }
export interface ImageSetChange { added: string[]; removed: string[] }
/** Nur Namen (Label-Schlüssel, Env-Namen), nie Werte. */
export interface ImageKeyChange { added: string[]; changed: string[]; removed: string[] }

/** §7.4; unveränderte Felder fehlen. */
export interface ImageChanges {
  user?: ImageValueChange;
  entrypoint?: ImageListChange;
  cmd?: ImageListChange;
  healthcheck?: ImageListChange;
  exposedPorts?: ImageSetChange;
  volumes?: ImageSetChange;
  labelKeys?: ImageKeyChange;
  envNames?: ImageKeyChange;
}

export interface UpdateInfo {
  ref: string;
  oldImageId: string;
  tagImageId: string;
  newImageId: string;
  remoteDigest: string;
  sharedTag: { containers: string[]; stacks: string[] };
  imageChanges: ImageChanges;
}

/**
 * Was beim Ersetzen aus der Container-Schicht verloren geht; kommt nur mit `writable_layer`.
 * `paths` höchstens 50; bei `complete: false` sagen `total` und `paths` nichts aus.
 */
export interface LayerChanges { paths: string[]; total: number; complete: boolean }

export interface UpdatePreview extends EditPreview {
  impact: EditPreview['impact'] & { changes?: LayerChanges };
  update: UpdateInfo;
}

/** `acknowledged`: jeder Warncode der Vorschau, sonst `409 ack_required` (Nonce verbraucht). */
export interface UpdateApplyRequest { confirmNonce: string; acknowledged: string[] }

export interface UpdatePreviewRequest {
  remoteDigest: string;
  waitSeconds: number;
  keepBackup: boolean;
}
