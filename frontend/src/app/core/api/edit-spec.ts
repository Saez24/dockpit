/**
 * Container-Edit-Typen. Spiegeln `backend/internal/dockeredit` exakt
 * (`spec.go`, `service.go`, `diff.go`, `normalize.go`, `violation.go`,
 * `executor.go`); Routen siehe docs/API.md, Abschnitt Container bearbeiten.
 *
 * EditSpec-Semantik (spec.go): `null` bei Slice, Map oder Pointer heißt
 * „Wert des Images übernehmen“, ein leeres Array ist ein explizit leerer Wert.
 * Go-`int`/`int64`/`uint32` werden zu `number` (alle Grenzen < 2^53).
 */

export interface EditSpec {
  name: string;
  image: string;
  command: string[] | null;
  entrypoint: string[] | null;
  workingDir: string | null;
  user: string | null;
  hostname: string | null;
  env: EnvVar[] | null;
  labels: Record<string, string> | null;
  ports: Port[] | null;
  publishAllPorts: boolean;
  network: Network;
  mounts: Mount[] | null;
  devices: Device[] | null;
  restartPolicy: RestartPolicy;
  resources: Resources;
  logging: Logging;
  healthcheck: Healthcheck | null;
  stopSignal: string | null;
  stopTimeoutSeconds: number | null;
  init: boolean;
  readOnlyRootfs: boolean;
  tty: boolean;
  openStdin: boolean;
  capAdd: string[] | null;
  capDrop: string[] | null;
  securityOpt: string[] | null;
  extraHosts: ExtraHost[] | null;
  dns: string[] | null;
  dnsSearch: string[] | null;
  dnsOptions: string[] | null;
  shmSizeBytes: number;
  ulimits: Ulimit[] | null;
  groupAdd: string[] | null;
}

export interface EnvVar { name: string; value: string }

export interface Port {
  containerPort: number;
  protocol: string;
  hostIp: string;
  hostPort: number;
}

export interface Network {
  mode: string;
  networks: NetworkAttachment[] | null;
}

export interface NetworkAttachment {
  name: string;
  aliases: string[] | null;
  ipv4Address: string;
  ipv6Address: string;
  macAddress: string;
}

export interface Mount {
  type: string;
  source: string;
  target: string;
  readOnly: boolean;
  tmpfsSizeBytes: number;
  tmpfsMode: number;
}

export interface Device { path: string; permissions: string }

export interface RestartPolicy { name: string; maximumRetryCount: number }

export interface Resources {
  memoryBytes: number;
  memoryReservationBytes: number;
  memorySwapBytes: number;
  nanoCpus: number;
  cpuShares: number;
  cpusetCpus: string;
  pidsLimit: number;
}

export interface Logging { driver: string; maxSize: string; maxFile: number }

export interface Healthcheck {
  test: string[] | null;
  intervalNs: number;
  timeoutNs: number;
  startPeriodNs: number;
  startIntervalNs: number;
  retries: number;
}

export interface ExtraHost { host: string; ip: string }

export interface Ulimit { name: string; soft: number; hard: number }

/** violation.go — `path` und `project` sind `omitempty`. */
export interface EditViolation { code: string; path?: string; project?: string }

/** normalize.go */
export interface AnonymousVolume { name: string; target: string }
/** `sensitive` wie bei `EditChange`: Maskierung nur aus diesem Feld ableiten. */
export interface EditAdjustment { path: string; old: string; new: string; sensitive: boolean }

/** diff.go */
export interface EditChange { path: string; old: string; new: string; sensitive: boolean }

/** GET /api/docker/containers/{id}/edit — service.go InspectResult. */
export interface EditInspection {
  id: string;
  name: string;
  revision: string;
  state: string;
  editable: boolean;
  /** Backend liefert immer ein Array (nil → []). */
  violations: EditViolation[];
  imageId: string;
  spec: EditSpec | null;
  /** Kann `null` sein: keine Normalisierungs- und Geräte-Anpassungen. */
  adjustments: EditAdjustment[] | null;
  impact: {
    anonymousVolumes: AnonymousVolume[];
    writableLayerBytes: number | null;
  };
}

/** Optionen des Preview-Bodys ohne `spec` (wird als Rohtext angehängt). */
export interface EditPreviewOptions {
  revision: string;
  keepBackup: boolean;
  waitSeconds: number;
}

/** POST …/edit/preview — Body-Form (service.go PreviewRequest). */
export interface EditPreviewRequest extends EditPreviewOptions { spec: EditSpec }

/**
 * Bei create (container-create.md §4.1) fehlen `downtime`, `writableLayer*`,
 * `anonymousVolumes*` und `backupName`; dafür gibt es `imageVolumesCreated`.
 */
export interface EditPreviewImpact {
  downtime?: boolean;
  willStart: boolean;
  writableLayerBytes?: number | null;
  writableLayerLost?: boolean;
  anonymousVolumesKept?: AnonymousVolume[] | null;
  anonymousVolumesDetached?: AnonymousVolume[] | null;
  namedVolumesCreated: string[] | null;
  backupName?: string;
  /** Nur create: Ziele aus `VOLUME` des Images, für die Docker anonyme Volumes anlegt. */
  imageVolumesCreated?: string[] | null;
}

/** POST …/edit/preview — service.go PreviewResult. */
export interface EditPreview {
  confirmNonce: string;
  /** RFC 3339. */
  expiresAt: string;
  confirmName: string;
  changes: EditChange[];
  adjustments: EditAdjustment[];
  impact: EditPreviewImpact;
  warnings: string[];
  calls: string[];
  /** Docker-Create-Body (json.RawMessage), nur zur Anzeige. */
  createBody: unknown;
}

/** POST …/edit/apply */
export interface EditApplyRequest { confirmNonce: string; confirmName: string }

/** POST /api/docker/containers/create/preview — Optionen ohne `spec` (Rohtext). */
export interface CreatePreviewOptions {
  /** Standard des Servers: `true`. */
  start: boolean;
  waitSeconds: number;
}

/**
 * POST /api/docker/containers/create/apply. `duplicateOf` (64 hex) nur beim Duplizieren;
 * dockpitd protokolliert es, der Helper sieht es nie (container-create.md §6.2).
 */
export interface CreateApplyRequest extends EditApplyRequest { duplicateOf?: string }

/** Job-Art im Status (container-create.md §5.4). */
export type EditJobKind = 'edit' | 'create' | 'update';

/** Letzter Zustand eines entfernten neuen Containers (create, Laufzeitfehler). */
export type EditJobLastState = 'created' | 'exited' | 'restarting' | 'unhealthy';
export interface EditApplyResponse { jobId: string }

/** journal.go Outcome*. */
export type EditOutcome = 'applied' | 'rolled_back' | 'rollback_failed';

export interface EditJobStep { step: string; ok: boolean; at: string }

/** GET /api/docker/edit-jobs/{jobId} — executor.go JobStatus. */
export interface EditJobStatus {
  jobId: string;
  containerId: string;
  name: string;
  phase: string;
  outcome: EditOutcome | null;
  newId: string | null;
  steps: EditJobStep[];
  message: string;
  /** Fehlt bei älteren Servern: dann wie `edit`. Bei create ist `containerId` leer, `name` der Zielname. */
  kind?: EditJobKind | null;
  /** Nur create nach einem Laufzeitfehler; fehlt bzw. `null` = unbekannt. */
  exitCode?: number | null;
  lastState?: EditJobLastState | null;
  /** Nur update: `tag_restore_failed`, `tag_moved_externally`. */
  hints?: string[];
}
