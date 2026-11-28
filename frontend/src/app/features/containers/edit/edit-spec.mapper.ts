/**
 * EditSpec ↔ Formularmodell (View-Model) für den Bearbeiten-Dialog.
 *
 * Grundsätze:
 * - Einheiten (MiB/GiB, CPUs, Sekunden, Oktal) existieren nur im Modell; die
 *   Umrechnung passiert ausschließlich in `toFormModel` / `toSpec`.
 * - `toSpec(toFormModel(spec), spec)` ist tief gleich `spec` — inklusive
 *   `null` („Wert aus dem Image“) gegenüber `[]` (explizit leer).
 * - Felder, die das Formular nicht darstellt, kommen per Spread aus dem
 *   Original (Wurzel, verschachtelte Objekte und Listenzeilen über `orig`).
 * - `rowId` und `orig` sind reine GUI-Hilfen und landen nie im Spec.
 * - Env-Werte werden unverändert durchgereicht (Maskierung nur in der Anzeige).
 * - Ungültige Eingaben (leere Pflichtzahl, kaputte Oktalzahl) werden zu `NaN`;
 *   `edit-spec.validators.ts` meldet sie, bevor etwas gesendet wird.
 */
import type {
  Device,
  EditSpec,
  EnvVar,
  ExtraHost,
  Healthcheck,
  Mount,
  NetworkAttachment,
  Port,
  Ulimit,
} from '../../../core/api/edit-spec';

// ---------------------------------------------------------------- Zeilen-IDs

let rowSeq = 0;

/** Stabile, nur in der GUI genutzte Zeilen-ID (track-Ausdruck, Fehlerzuordnung). */
export function newRowId(): string {
  rowSeq += 1;
  return `r${rowSeq.toString(36)}`;
}

// ---------------------------------------------------------------- Modelltypen

/** Tristate-Feld: `fromImage` = Checkbox „Wert aus dem Image“ (Spec `null`). */
export interface NullableValue<T> {
  fromImage: boolean;
  /** Zuletzt getippter Wert, bleibt beim Umschalten erhalten. */
  value: T;
}

export interface NullableList<R> {
  fromImage: boolean;
  rows: R[];
}

export interface ValueRow {
  rowId: string;
  value: string;
}

export type ArgRow = ValueRow;

export interface EnvRow {
  rowId: string;
  orig: EnvVar | null;
  name: string;
  value: string;
}

export interface LabelRow {
  rowId: string;
  key: string;
  value: string;
}

export interface PortRow {
  rowId: string;
  orig: Port | null;
  /** Pflicht; `null` = leeres Feld. */
  containerPort: number | null;
  protocol: string;
  hostIp: string;
  /** `null` = zufälliger Host-Port (Spec 0). */
  hostPort: number | null;
}

export interface NetworkRow {
  rowId: string;
  orig: NetworkAttachment | null;
  name: string;
  aliases: ValueRow[];
  ipv4Address: string;
  ipv6Address: string;
  macAddress: string;
}

export type ByteUnit = 'B' | 'KiB' | 'MiB' | 'GiB';

/** Byte-Wert für die Anzeige. `value: null` = 0 („kein Limit“). */
export interface ByteSize {
  value: number | null;
  unit: ByteUnit;
}

export interface MountRow {
  rowId: string;
  orig: Mount | null;
  type: string;
  /** Quelle bei bind (und bei nicht darstellbaren Typen). */
  bindSource: string;
  /** Quelle bei volume. Beide bleiben beim Typwechsel im Speicher. */
  volumeName: string;
  target: string;
  readOnly: boolean;
  tmpfsSize: ByteSize;
  /** Oktal, z. B. "1777"; leer = 0 (Docker-Standard). */
  tmpfsMode: string;
}

export interface DeviceRow {
  rowId: string;
  orig: Device | null;
  path: string;
  permissions: string;
}

export interface ExtraHostRow {
  rowId: string;
  orig: ExtraHost | null;
  host: string;
  ip: string;
}

export interface UlimitRow {
  rowId: string;
  orig: Ulimit | null;
  name: string;
  soft: number | null;
  hard: number | null;
}

export interface ResourcesModel {
  memory: ByteSize;
  memoryReservation: ByteSize;
  /** Spec `memorySwapBytes = -1`. */
  swapUnlimited: boolean;
  memorySwap: ByteSize;
  /** CPUs als Dezimalzahl (Spec `nanoCpus / 1e9`), `null` = 0. */
  cpus: number | null;
  cpuShares: number | null;
  cpusetCpus: string;
  /** `null` = 0; -1 bleibt -1. */
  pidsLimit: number | null;
}

/** Healthcheck-Testart; '' = `test: null` (Test des Images, Rest überschrieben). */
export type HealthKind = '' | 'NONE' | 'CMD' | 'CMD-SHELL' | (string & {});

export interface HealthcheckModel {
  fromImage: boolean;
  kind: HealthKind;
  /** Argumente nach `CMD` (bzw. nach einer unbekannten Testart). */
  args: ArgRow[];
  /** Befehl bei `CMD-SHELL`. */
  shell: string;
  /** Sekunden, `null` = 0 (Docker-Standard). */
  interval: number | null;
  timeout: number | null;
  startPeriod: number | null;
  startInterval: number | null;
  retries: number | null;
  orig: Healthcheck | null;
}

export interface EditFormModel {
  name: string;
  image: string;
  command: NullableList<ArgRow>;
  entrypoint: NullableList<ArgRow>;
  workingDir: NullableValue<string>;
  user: NullableValue<string>;
  hostname: NullableValue<string>;
  env: EnvRow[];
  labels: LabelRow[];
  ports: PortRow[];
  publishAllPorts: boolean;
  network: { mode: string; networks: NetworkRow[] };
  mounts: MountRow[];
  devices: DeviceRow[];
  /** `maximumRetryCount: null` = 0. */
  restartPolicy: { name: string; maximumRetryCount: number | null };
  resources: ResourcesModel;
  /** `maxFile: null` = 0. */
  logging: { driver: string; maxSize: string; maxFile: number | null };
  healthcheck: HealthcheckModel;
  stopSignal: NullableValue<string>;
  /** Pflicht, wenn nicht `fromImage`. */
  stopTimeoutSeconds: NullableValue<number | null>;
  init: boolean;
  readOnlyRootfs: boolean;
  tty: boolean;
  openStdin: boolean;
  capAdd: ValueRow[];
  capDrop: ValueRow[];
  /** Schalter für `securityOpt` (einziger erlaubter Wert). */
  noNewPrivileges: boolean;
  extraHosts: ExtraHostRow[];
  dns: ValueRow[];
  dnsSearch: ValueRow[];
  dnsOptions: ValueRow[];
  shmSize: ByteSize;
  ulimits: UlimitRow[];
  groupAdd: ValueRow[];
}

// ---------------------------------------------------------------- Einheiten

export const BYTE_FACTOR: Readonly<Record<ByteUnit, number>> = {
  B: 1,
  KiB: 1024,
  MiB: 1024 ** 2,
  GiB: 1024 ** 3,
};

/** Bevorzugte Einheiten (Auswahl in der UI); B/KiB nur bei krummen Werten. */
const UNIT_ORDER: readonly ByteUnit[] = ['GiB', 'MiB', 'KiB', 'B'];

/** Bytes → größte ganzzahlige Einheit. 0 → leer (MiB). Verlustfrei. */
export function bytesToSize(bytes: number): ByteSize {
  if (bytes === 0) return { value: null, unit: 'MiB' };
  const unit = UNIT_ORDER.find((u) => bytes % BYTE_FACTOR[u] === 0) ?? 'B';
  return { value: bytes / BYTE_FACTOR[unit], unit };
}

/** Anzeige → Bytes (auf ganze Bytes gerundet). Leer → 0, ungültig → NaN. */
export function sizeToBytes(size: ByteSize): number {
  if (size.value === null) return 0;
  if (!Number.isFinite(size.value)) return Number.NaN;
  return Math.round(size.value * BYTE_FACTOR[size.unit]);
}

const NS = 1e9;

/** Nanosekunden bzw. NanoCPUs → Dezimalzahl. 0 → `null`. */
export function fromNano(n: number): number | null {
  return n === 0 ? null : n / NS;
}

/** Dezimalzahl → Nanosekunden bzw. NanoCPUs. `null` → 0, ungültig → NaN. */
export function toNano(v: number | null): number {
  if (v === null) return 0;
  if (!Number.isFinite(v)) return Number.NaN;
  return Math.round(v * NS);
}

/** tmpfs-Modus → Oktaltext. 0 → ''. */
export function modeToOctal(mode: number): string {
  return mode === 0 ? '' : mode.toString(8);
}

/** Oktaltext → Zahl. '' → 0, kein Oktal → NaN. */
export function octalToMode(text: string): number {
  const t = text.trim();
  if (t === '') return 0;
  return /^[0-7]{1,11}$/.test(t) ? parseInt(t, 8) : Number.NaN;
}

const zeroToNull = (n: number): number | null => (n === 0 ? null : n);
const nullToZero = (n: number | null): number => n ?? 0;
const nullToNaN = (n: number | null): number => n ?? Number.NaN;

// ---------------------------------------------------------------- Hilfen

function valueRows(values: readonly string[] | null): ValueRow[] {
  return (values ?? []).map((value) => ({ rowId: newRowId(), value }));
}

/** Leere Liste wird zu `null`, wenn das Original `null` war. */
function list<T>(items: T[], original: unknown): T[] | null {
  return items.length === 0 && original === null ? null : items;
}

function values(rows: readonly ValueRow[]): string[] {
  return rows.map((r) => r.value);
}

function nullable<T>(value: T | null, empty: T): NullableValue<T> {
  return value === null ? { fromImage: true, value: empty } : { fromImage: false, value };
}

function fromNullable<T, S>(field: NullableValue<T>, map: (v: T) => S): S | null {
  return field.fromImage ? null : map(field.value);
}

const NO_NEW_PRIVILEGES = ['no-new-privileges', 'no-new-privileges:true'];

function hasNoNewPrivileges(opts: readonly string[] | null): boolean {
  return (opts ?? []).some((o) => NO_NEW_PRIVILEGES.includes(o));
}

// ---------------------------------------------------------------- Healthcheck

interface HealthTest {
  kind: HealthKind;
  args: string[];
  shell: string;
}

function splitTest(test: readonly string[] | null): HealthTest {
  if (test === null) return { kind: '', args: [], shell: '' };
  const kind = test[0] ?? '';
  return kind === 'CMD-SHELL'
    ? { kind, args: [], shell: test[1] ?? '' }
    : { kind, args: test.slice(1), shell: '' };
}

function joinTest(t: HealthTest): string[] | null {
  switch (t.kind) {
    case '':
      return null;
    case 'NONE':
      return ['NONE'];
    case 'CMD-SHELL':
      return ['CMD-SHELL', t.shell];
    default:
      return [t.kind, ...t.args];
  }
}

function sameTest(a: HealthTest, b: HealthTest): boolean {
  return a.kind === b.kind && a.shell === b.shell && a.args.length === b.args.length && a.args.every((x, i) => x === b.args[i]);
}

function healthToModel(h: Healthcheck | null): HealthcheckModel {
  if (h === null) {
    return {
      fromImage: true, kind: 'CMD', args: [], shell: '',
      interval: null, timeout: null, startPeriod: null, startInterval: null, retries: null, orig: null,
    };
  }
  const t = splitTest(h.test);
  return {
    fromImage: false,
    kind: t.kind,
    args: valueRows(t.args),
    shell: t.shell,
    interval: fromNano(h.intervalNs),
    timeout: fromNano(h.timeoutNs),
    startPeriod: fromNano(h.startPeriodNs),
    startInterval: fromNano(h.startIntervalNs),
    retries: zeroToNull(h.retries),
    orig: h,
  };
}

function healthToSpec(m: HealthcheckModel): Healthcheck | null {
  if (m.fromImage) return null;
  const t: HealthTest = { kind: m.kind, args: values(m.args), shell: m.shell };
  // Unveränderte Testprojektion → Original exakt übernehmen (verlustfrei auch
  // für ungewöhnliche Formen wie ['NONE', 'x'] oder []).
  const origTest = m.orig?.test;
  const test = m.orig && origTest !== undefined && sameTest(t, splitTest(origTest))
    ? (origTest === null ? null : [...origTest])
    : joinTest(t);
  return {
    ...m.orig,
    test,
    intervalNs: toNano(m.interval),
    timeoutNs: toNano(m.timeout),
    startPeriodNs: toNano(m.startPeriod),
    startIntervalNs: toNano(m.startInterval),
    retries: nullToZero(m.retries),
  };
}

// ---------------------------------------------------------------- Mounts

function mountToModel(m: Mount): MountRow {
  return {
    rowId: newRowId(),
    orig: m,
    type: m.type,
    bindSource: m.type === 'volume' ? '' : m.source,
    volumeName: m.type === 'volume' ? m.source : '',
    target: m.target,
    readOnly: m.readOnly,
    tmpfsSize: bytesToSize(m.tmpfsSizeBytes),
    tmpfsMode: modeToOctal(m.tmpfsMode),
  };
}

/** Sendet nur die Felder des gewählten Typs (Design §4.3). */
export function mountToSpec(r: MountRow): Mount {
  const tmpfs = r.type === 'tmpfs';
  // Nicht-tmpfs: tmpfs-Felder aus dem Original desselben Typs (Round-trip), sonst 0.
  const keep = !tmpfs && r.orig?.type === r.type ? r.orig : null;
  return {
    ...r.orig,
    type: r.type,
    source: tmpfs ? '' : r.type === 'volume' ? r.volumeName : r.bindSource,
    target: r.target,
    readOnly: r.readOnly,
    tmpfsSizeBytes: tmpfs ? sizeToBytes(r.tmpfsSize) : (keep?.tmpfsSizeBytes ?? 0),
    tmpfsMode: tmpfs ? octalToMode(r.tmpfsMode) : (keep?.tmpfsMode ?? 0),
  };
}

// ---------------------------------------------------------------- Zeilenfabriken

export const newValueRow = (value = ''): ValueRow => ({ rowId: newRowId(), value });
export const newEnvRow = (): EnvRow => ({ rowId: newRowId(), orig: null, name: '', value: '' });
export const newLabelRow = (): LabelRow => ({ rowId: newRowId(), key: '', value: '' });
export const newPortRow = (): PortRow => ({
  rowId: newRowId(), orig: null, containerPort: null, protocol: 'tcp', hostIp: '', hostPort: null,
});
export const newNetworkRow = (): NetworkRow => ({
  rowId: newRowId(), orig: null, name: '', aliases: [], ipv4Address: '', ipv6Address: '', macAddress: '',
});
export const newMountRow = (): MountRow => ({
  rowId: newRowId(), orig: null, type: 'bind', bindSource: '', volumeName: '', target: '',
  readOnly: false, tmpfsSize: { value: null, unit: 'MiB' }, tmpfsMode: '',
});

/** Bind-Quelle unter `/home/` (exaktes Präfix: `/homeX` zählt nicht). */
export const isHomeBind = (r: MountRow): boolean => r.type === 'bind' && r.bindSource.startsWith('/home/');

/**
 * Spec container-edit.md §5.2 Regel 9: neue Bind-Mounts unter `/home/` sind standardmäßig nur
 * lesend. Gilt nur für neue Zeilen (`orig === null`), deren „Nur lesen“ der Nutzer noch nicht
 * selbst gesetzt hat (`chosen`); sie folgen dem Standard in beide Richtungen. Mounts aus der
 * Inspektion bleiben unberührt. `null` = nichts zu ändern.
 */
export function applyReadOnlyDefaults(rows: readonly MountRow[], chosen: ReadonlySet<string>): MountRow[] | null {
  let changed = false;
  const out = rows.map((r) => {
    if (r.orig !== null || chosen.has(r.rowId)) return r;
    const readOnly = isHomeBind(r);
    if (r.readOnly === readOnly) return r;
    changed = true;
    return { ...r, readOnly };
  });
  return changed ? out : null;
}
export const newDeviceRow = (): DeviceRow => ({ rowId: newRowId(), orig: null, path: '', permissions: 'rw' });
export const newExtraHostRow = (): ExtraHostRow => ({ rowId: newRowId(), orig: null, host: '', ip: '' });
export const newUlimitRow = (): UlimitRow => ({ rowId: newRowId(), orig: null, name: 'nofile', soft: null, hard: null });

// ---------------------------------------------------------------- Abbildungen

export function toFormModel(spec: EditSpec): EditFormModel {
  const r = spec.resources;
  return {
    name: spec.name,
    image: spec.image,
    command: { fromImage: spec.command === null, rows: valueRows(spec.command) },
    entrypoint: { fromImage: spec.entrypoint === null, rows: valueRows(spec.entrypoint) },
    workingDir: nullable(spec.workingDir, ''),
    user: nullable(spec.user, ''),
    hostname: nullable(spec.hostname, ''),
    env: (spec.env ?? []).map((e) => ({ rowId: newRowId(), orig: e, name: e.name, value: e.value })),
    labels: Object.entries(spec.labels ?? {}).map(([key, value]) => ({ rowId: newRowId(), key, value })),
    ports: (spec.ports ?? []).map((p) => ({
      rowId: newRowId(), orig: p, containerPort: p.containerPort, protocol: p.protocol,
      hostIp: p.hostIp, hostPort: zeroToNull(p.hostPort),
    })),
    publishAllPorts: spec.publishAllPorts,
    network: {
      mode: spec.network.mode,
      networks: (spec.network.networks ?? []).map((n) => ({
        rowId: newRowId(), orig: n, name: n.name, aliases: valueRows(n.aliases),
        ipv4Address: n.ipv4Address, ipv6Address: n.ipv6Address, macAddress: n.macAddress,
      })),
    },
    mounts: (spec.mounts ?? []).map(mountToModel),
    devices: (spec.devices ?? []).map((d) => ({ rowId: newRowId(), orig: d, path: d.path, permissions: d.permissions })),
    restartPolicy: {
      name: spec.restartPolicy.name,
      maximumRetryCount: zeroToNull(spec.restartPolicy.maximumRetryCount),
    },
    resources: {
      memory: bytesToSize(r.memoryBytes),
      memoryReservation: bytesToSize(r.memoryReservationBytes),
      swapUnlimited: r.memorySwapBytes === -1,
      memorySwap: r.memorySwapBytes === -1 ? bytesToSize(0) : bytesToSize(r.memorySwapBytes),
      cpus: fromNano(r.nanoCpus),
      cpuShares: zeroToNull(r.cpuShares),
      cpusetCpus: r.cpusetCpus,
      pidsLimit: zeroToNull(r.pidsLimit),
    },
    logging: {
      driver: spec.logging.driver,
      maxSize: spec.logging.maxSize,
      maxFile: zeroToNull(spec.logging.maxFile),
    },
    healthcheck: healthToModel(spec.healthcheck),
    stopSignal: nullable(spec.stopSignal, ''),
    stopTimeoutSeconds: nullable<number | null>(spec.stopTimeoutSeconds, null),
    init: spec.init,
    readOnlyRootfs: spec.readOnlyRootfs,
    tty: spec.tty,
    openStdin: spec.openStdin,
    capAdd: valueRows(spec.capAdd),
    capDrop: valueRows(spec.capDrop),
    noNewPrivileges: hasNoNewPrivileges(spec.securityOpt),
    extraHosts: (spec.extraHosts ?? []).map((h) => ({ rowId: newRowId(), orig: h, host: h.host, ip: h.ip })),
    dns: valueRows(spec.dns),
    dnsSearch: valueRows(spec.dnsSearch),
    dnsOptions: valueRows(spec.dnsOptions),
    shmSize: bytesToSize(spec.shmSizeBytes),
    ulimits: (spec.ulimits ?? []).map((u) => ({ rowId: newRowId(), orig: u, name: u.name, soft: u.soft, hard: u.hard })),
    groupAdd: valueRows(spec.groupAdd),
  };
}

function securityOptToSpec(on: boolean, original: string[] | null): string[] | null {
  // Unveränderter Schalter → Original exakt (auch 'no-new-privileges:true').
  if (on === hasNoNewPrivileges(original)) return original === null ? null : [...original];
  return on ? ['no-new-privileges'] : list([], original);
}

/**
 * Formularmodell → EditSpec. `original` ist der Spec, aus dem das Modell
 * erzeugt wurde (Inspektion bzw. geparstes JSON); er liefert nicht
 * dargestellte Felder und die `null`-Semantik leerer Listen.
 */
export function toSpec(model: EditFormModel, original: EditSpec): EditSpec {
  const m = model;
  const r = m.resources;
  return {
    ...original,
    name: m.name,
    image: m.image,
    command: m.command.fromImage ? null : values(m.command.rows),
    entrypoint: m.entrypoint.fromImage ? null : values(m.entrypoint.rows),
    workingDir: fromNullable(m.workingDir, (v) => v),
    user: fromNullable(m.user, (v) => v),
    hostname: fromNullable(m.hostname, (v) => v),
    env: list(m.env.map((e) => ({ ...e.orig, name: e.name, value: e.value })), original.env),
    labels: m.labels.length === 0 && original.labels === null
      ? null
      : Object.fromEntries(m.labels.map((l) => [l.key, l.value])),
    ports: list(
      m.ports.map((p) => ({
        ...p.orig,
        containerPort: nullToNaN(p.containerPort),
        protocol: p.protocol,
        hostIp: p.hostIp,
        hostPort: nullToZero(p.hostPort),
      })),
      original.ports,
    ),
    publishAllPorts: m.publishAllPorts,
    network: {
      ...original.network,
      mode: m.network.mode,
      networks: list(
        m.network.networks.map((n) => ({
          ...n.orig,
          name: n.name,
          aliases: list(values(n.aliases), n.orig ? n.orig.aliases : null),
          ipv4Address: n.ipv4Address,
          ipv6Address: n.ipv6Address,
          macAddress: n.macAddress,
        })),
        original.network.networks,
      ),
    },
    mounts: list(m.mounts.map(mountToSpec), original.mounts),
    devices: list(m.devices.map((d) => ({ ...d.orig, path: d.path, permissions: d.permissions })), original.devices),
    restartPolicy: {
      ...original.restartPolicy,
      name: m.restartPolicy.name,
      maximumRetryCount: nullToZero(m.restartPolicy.maximumRetryCount),
    },
    resources: {
      ...original.resources,
      memoryBytes: sizeToBytes(r.memory),
      memoryReservationBytes: sizeToBytes(r.memoryReservation),
      memorySwapBytes: r.swapUnlimited ? -1 : sizeToBytes(r.memorySwap),
      nanoCpus: toNano(r.cpus),
      cpuShares: nullToZero(r.cpuShares),
      cpusetCpus: r.cpusetCpus,
      pidsLimit: nullToZero(r.pidsLimit),
    },
    logging: {
      ...original.logging,
      driver: m.logging.driver,
      maxSize: m.logging.maxSize,
      maxFile: nullToZero(m.logging.maxFile),
    },
    healthcheck: healthToSpec(m.healthcheck),
    stopSignal: fromNullable(m.stopSignal, (v) => v),
    stopTimeoutSeconds: fromNullable(m.stopTimeoutSeconds, nullToNaN),
    init: m.init,
    readOnlyRootfs: m.readOnlyRootfs,
    tty: m.tty,
    openStdin: m.openStdin,
    capAdd: list(values(m.capAdd), original.capAdd),
    capDrop: list(values(m.capDrop), original.capDrop),
    securityOpt: securityOptToSpec(m.noNewPrivileges, original.securityOpt),
    extraHosts: list(m.extraHosts.map((h) => ({ ...h.orig, host: h.host, ip: h.ip })), original.extraHosts),
    dns: list(values(m.dns), original.dns),
    dnsSearch: list(values(m.dnsSearch), original.dnsSearch),
    dnsOptions: list(values(m.dnsOptions), original.dnsOptions),
    shmSizeBytes: sizeToBytes(m.shmSize),
    ulimits: list(
      m.ulimits.map((u) => ({ ...u.orig, name: u.name, soft: nullToNaN(u.soft), hard: nullToNaN(u.hard) })),
      original.ulimits,
    ),
    groupAdd: list(values(m.groupAdd), original.groupAdd),
  };
}
