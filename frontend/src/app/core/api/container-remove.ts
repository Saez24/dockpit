/**
 * Einzelcontainer entfernen (docs/specs/container-remove.md §4.1, §9, §10).
 * Antwortform von `POST /api/docker/containers/{id}/remove/preview`; `dockpitd` prüft und
 * projiziert sie (RM-10), die Oberfläche bindet alle Werte nur als Text.
 */

/** Zustände, in denen Docker den Container ohne `force` entfernt (Spec §1). */
export const REMOVABLE_STATES: readonly string[] = ['exited', 'created', 'dead'];

/** Feste Warnungsmenge (Spec §4.1) in der Anzeigereihenfolge des Backends. */
export const REMOVE_WARNINGS = [
  'is_backup', 'backup_becomes_orphan', 'writable_layer_lost', 'writable_layer_unknown',
  'anonymous_volumes_orphaned', 'network_dependents', 'dependents_unknown', 'restart_policy_set',
] as const;
export type RemoveWarning = (typeof REMOVE_WARNINGS)[number];

export interface RemoveBind {
  source: string;
  target: string;
  readOnly: boolean;
}

export interface RemoveVolume {
  name: string;
  target: string;
}

export interface RemoveNetwork {
  name: string;
  id: string;
}

/** Was bleibt und was verloren geht. Listen sind nie `null`; `…Truncated` fehlt, wenn `false` (RC-6). */
export interface RemoveImpact {
  /** `SizeRw`; `null`, wenn nicht ermittelbar (Warnung `writable_layer_unknown`). */
  writableLayerBytes: number | null;
  bindMounts: RemoveBind[];
  bindMountsTruncated?: boolean;
  namedVolumes: RemoveVolume[];
  namedVolumesTruncated?: boolean;
  anonymousVolumes: RemoveVolume[];
  anonymousVolumesTruncated?: boolean;
  networks: RemoveNetwork[];
  networksTruncated?: boolean;
  dependents: string[];
  dependentsTruncated?: boolean;
}

/** Gesetzt, wenn der Container selbst eine Dockpit-Sicherung ist (Warnung `is_backup`). */
export interface RemoveBackup {
  originalName: string;
  keepUntil: string;
}

export interface RemovePreview {
  confirmNonce: string;
  /** RFC 3339; die Nonce gilt 2 min (Spec §6.2). */
  expiresAt: string;
  confirmName: string;
  id: string;
  name: string;
  image: string;
  imageId: string;
  state: string;
  /** Nur bei `exited`. */
  exitCode?: number;
  createdAt?: string;
  finishedAt?: string;
  dockpitManaged: boolean;
  backup: RemoveBackup | null;
  /** Name der Sicherung, deren `newId` dieser Container ist (Warnung `backup_becomes_orphan`). */
  orphanedBackup?: string;
  impact: RemoveImpact;
  warnings: string[];
  /** Genau ein Eintrag: `DELETE /v1.44/containers/<id>?force=false&v=false`. */
  calls: string[];
}

/** Body von `POST …/remove` (Antwort `204` ohne Body). */
export interface RemoveRequest {
  confirmNonce: string;
  confirmName: string;
}

/** Befund einer `422 remove_refused`-Antwort; `project` nur nach der Compose-Regel (RM-4). */
export interface RemoveViolation {
  code: 'compose_managed' | 'swarm_managed';
  project?: string;
}
