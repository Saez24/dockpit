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

export interface UpdatePreview extends EditPreview { update: UpdateInfo }

export interface UpdatePreviewRequest {
  remoteDigest: string;
  waitSeconds: number;
  keepBackup: boolean;
}
