/**
 * Client-seitige Komfortprüfung für den Bearbeiten-Dialog. Spiegelt
 * `backend/internal/dockeredit/spec.go` (`Validate`) mit denselben Codes und
 * demselben `path`-Format, damit Client- und Server-Fehler gleich zugeordnet
 * werden. Maßgeblich bleibt der Server.
 *
 * Nicht gespiegelt (Host-Richtlinie bzw. Host-Zustand, nur der Server weiß
 * es): `network_host_not_allowed`, `label_privileged`, `cap_not_allowed`,
 * Gerätefreigabe über die Form hinaus, `nanoCpus` gegen die CPU-Zahl (nur mit
 * `numCpu`), Bind-Wurzeln, Image vorhanden, Port belegt.
 */
import type { EditSpec, EditViolation, Mount } from '../../../core/api/edit-spec';
import {
  type EditFormModel,
  type ValueRow,
  toFormModel,
  toSpec,
} from './edit-spec.mapper';

export type IssueSeverity = 'error' | 'hint';

/** Client-Codes zusätzlich zu den Server-Codes aus `violation.go`. */
export const CODE_REQUIRED = 'required';
/** Hinweis (Server-Warnung `host_network`, `service.go`): Ports bei Host-Netzwerk. */
export const CODE_HOST_NETWORK = 'host_network';

export interface EditIssue {
  /** Gleiches Format wie `Violation.path` des Servers. */
  path: string;
  /** Server-Code (`invalid_value`, `duplicate`, …) oder `required`/`host_network`. */
  code: string;
  severity: IssueSeverity;
  /** i18n-Key (Copy-Spec), nie roher Code. */
  messageKey: string;
  params?: Record<string, string | number>;
  /** Nur Client: Zeile im Modell (auch wenn der Server-Pfad nur die Liste nennt). */
  rowId?: string;
  /** Nur Client: feineres Feld (Modellpfad relativ zur Zeile bzw. zum Abschnitt). */
  field?: string;
  /** Nur Client: Modellpfad der Liste, wenn der Server-Pfad keine Liste nennt (z. B. `healthcheck.args`). */
  list?: string;
}

export interface EditValidateContext {
  /**
   * Labels des bestehenden Containers. Reservierte Schlüssel dürfen bleiben,
   * wenn sie unverändert sind (spec.go `labels`). Standard: `original.labels`.
   */
  originalLabels?: Record<string, string> | null;
  /** Anzahl CPUs des Hosts; 0/undefiniert = keine Obergrenze (wie `NumCPU`). */
  numCpu?: number;
}

// ---------------------------------------------------------------- Grenzen (spec.go:155-185)

export const EDIT_LIMITS = {
  nameList: 256,
  argLen: 4 << 10,
  argsTotal: 64 << 10,
  pathLen: 1024,
  env: 256,
  envValue: 32 << 10,
  envTotal: 128 << 10,
  labels: 256,
  labelValue: 4 << 10,
  ports: 128,
  networks: 8,
  aliases: 16,
  mounts: 64,
  devices: 16,
  healthArgs: 64,
  healthTotal: 8 << 10,
  capDrop: 41,
  capAdd: 41,
  extraHosts: 64,
  dns: 8,
  groupAdd: 16,
  ulimits: 2,
  imageRef: 255,
  tmpfsSize: 16 * 1024 ** 3,
  minMemory: 6 * 1024 ** 2,
  maxMemory: 1024 ** 4,
  maxShm: 16 * 1024 ** 3,
  minShm: 1024 ** 2,
  maxPids: 4194304,
  stopTimeout: 300,
  restartRetries: 100,
  healthRetries: 100,
  cpuShares: [2, 262144],
  logMaxFile: 100,
} as const;

const SECOND = 1e9;
const HOUR = 3600 * SECOND;

// ---------------------------------------------------------------- Regexe (spec.go:188-206, imageref.go, policy.go)

const RE = {
  name: /^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,62}$/,
  // Server (K-1, S-2): an beliebiger Stelle, ohne Groß-/Kleinschreibung.
  backupName: /-dockpit-bak-/i,
  user: /^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,31}(:[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,31})?$/,
  hostLabel: /^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$/,
  envName: /^[A-Za-z_][A-Za-z0-9_.-]{0,254}$/,
  labelKey: /^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,254}$/,
  networkName: /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/,
  mac: /^([0-9a-f]{2}:){5}[0-9a-f]{2}$/,
  cpuset: /^[0-9]{1,4}(-[0-9]{1,4})?(,[0-9]{1,4}(-[0-9]{1,4})?){0,63}$/,
  maxSize: /^[1-9][0-9]{0,4}[kmg]$/,
  stopSignal: /^SIG[A-Z0-9+-]{2,10}$/,
  cap: /^(ALL|[A-Z_]{2,32})$/,
  dnsOption: /^(ndots:[0-9]{1,2}|timeout:[0-9]{1,2}|attempts:[0-9]|rotate|edns0|use-vc)$/,
  volumeName: /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$/,
  groupName: /^[a-z_][a-z0-9_-]{0,31}$/,
  numeric: /^[0-9]{1,10}$/,
  imageId: /^sha256:[a-f0-9]{64}$/,
  imageRef: new RegExp(
    '^(?:(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?(?:\\.[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?)*(?::[0-9]{1,5})?)/)?' +
      '[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*' +
      '(?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?(?:@sha256:[a-f0-9]{64})?$',
  ),
  renderNode: /^\/dev\/dri\/renderD[0-9]{1,4}$/,
  cardNode: /^\/dev\/dri\/card[0-9]{1,4}$/,
};

/** policy.go `AllowableCaps`: alles andere ist hart gesperrt (`cap_forbidden`). */
export const ALLOWABLE_CAPS: ReadonlySet<string> = new Set([
  'NET_ADMIN', 'NET_RAW', 'NET_BIND_SERVICE', 'CHOWN', 'SETUID', 'SETGID',
  'DAC_OVERRIDE', 'FOWNER', 'KILL', 'SYS_NICE', 'SYS_RESOURCE',
]);

const RESERVED_LABEL_PREFIXES = ['com.docker.', 'io.dockpit.'];

/** policy.go `deviceShape`: die einzigen jemals freigebbaren Gerätepfade. */
export function deviceShape(p: string): boolean {
  return p === '/dev/dri' || p === '/dev/net/tun' || RE.renderNode.test(p) || RE.cardNode.test(p);
}

// ---------------------------------------------------------------- Text- und Pfadhilfen

const encoder = new TextEncoder();

/** Länge in UTF-8-Bytes (Go `len`). */
export function byteLen(s: string): number {
  return encoder.encode(s).length;
}

/** spec.go `text`: gültiges UTF-8 ohne Steuerzeichen außer Tab (und \n). */
export function textOk(s: string, allowNL: boolean): boolean {
  for (const ch of s) {
    const cp = ch.codePointAt(0)!;
    if (cp >= 0xd800 && cp <= 0xdfff) return false; // einzelnes Surrogat = kein UTF-8
    if (ch === '\t' || (allowNL && ch === '\n')) continue;
    if (cp < 0x20 || (cp >= 0x7f && cp <= 0x9f) || cp === 0xfffd) return false;
  }
  return true;
}

/** spec.go `cleanAbs`: absolut, `path.Clean`-sauber, ≤ 1024 Bytes, ohne Steuerzeichen/Tab. */
export function cleanAbs(p: string): boolean {
  if (p.length === 0 || byteLen(p) > EDIT_LIMITS.pathLen || !p.startsWith('/')) return false;
  if (!textOk(p, false) || p.includes('\t')) return false;
  if (p === '/') return true;
  if (p.endsWith('/')) return false;
  return p.slice(1).split('/').every((seg) => seg !== '' && seg !== '.' && seg !== '..');
}

function bindSourceForm(src: string): boolean {
  return cleanAbs(src) && !src.includes('..') && !/[:,]/.test(src);
}

export function validImageRef(ref: string): boolean {
  if (ref.length === 0 || byteLen(ref) > EDIT_LIMITS.imageRef) return false;
  return RE.imageId.test(ref) || RE.imageRef.test(ref);
}

function validDomain(s: string): boolean {
  if (s.length === 0 || byteLen(s) > 253) return false;
  return s.split('.').every((l) => RE.hostLabel.test(l));
}

function validUnicastMac(m: string): boolean {
  return RE.mac.test(m) && (parseInt(m.slice(0, 2), 16) & 1) === 0;
}

// ---------------------------------------------------------------- IP (Go net/netip.ParseAddr)

interface ParsedAddr {
  /** 4 bzw. 16 Bytes. */
  bytes: number[];
  is4: boolean;
  zone: string;
}

function parseIPv4(s: string): number[] | null {
  const parts = s.split('.');
  if (parts.length !== 4) return null;
  const out: number[] = [];
  for (const p of parts) {
    if (!/^(0|[1-9][0-9]{0,2})$/.test(p)) return null; // keine führenden Nullen
    const n = Number(p);
    if (n > 255) return null;
    out.push(n);
  }
  return out;
}

function parseGroups(part: string, allowV4: boolean): number[] | null {
  if (part === '') return [];
  const items = part.split(':');
  const out: number[] = [];
  for (let i = 0; i < items.length; i++) {
    const it = items[i];
    if (allowV4 && i === items.length - 1 && it.includes('.')) {
      const v4 = parseIPv4(it);
      if (!v4) return null;
      out.push((v4[0] << 8) | v4[1], (v4[2] << 8) | v4[3]);
      continue;
    }
    if (!/^[0-9a-fA-F]{1,4}$/.test(it)) return null;
    out.push(parseInt(it, 16));
  }
  return out;
}

function parseIPv6(input: string): ParsedAddr | null {
  let s = input;
  let zone = '';
  const pct = s.indexOf('%');
  if (pct >= 0) {
    zone = s.slice(pct + 1);
    s = s.slice(0, pct);
    if (zone === '') return null;
  }
  const dbl = s.indexOf('::');
  let groups: number[] | null;
  if (dbl < 0) {
    groups = parseGroups(s, true);
    if (!groups || groups.length !== 8) return null;
  } else {
    const head = parseGroups(s.slice(0, dbl), false);
    const tail = parseGroups(s.slice(dbl + 2), true);
    if (!head || !tail) return null;
    const fill = 8 - head.length - tail.length;
    if (fill < 1) return null; // „::“ muss mindestens eine Gruppe ersetzen
    groups = [...head, ...new Array<number>(fill).fill(0), ...tail];
  }
  return { bytes: groups.flatMap((g) => [g >> 8, g & 0xff]), is4: false, zone };
}

export function parseAddr(s: string): ParsedAddr | null {
  if (s.includes(':')) return parseIPv6(s);
  const v4 = parseIPv4(s);
  return v4 ? { bytes: v4, is4: true, zone: '' } : null;
}

function is4In6(a: ParsedAddr): boolean {
  return !a.is4 && a.bytes.slice(0, 10).every((b) => b === 0) && a.bytes[10] === 0xff && a.bytes[11] === 0xff;
}

/** Go `Addr.String()`. */
export function formatAddr(a: ParsedAddr): string {
  const zone = a.zone ? `%${a.zone}` : '';
  if (a.is4) return a.bytes.join('.');
  if (is4In6(a)) return `::ffff:${a.bytes.slice(12).join('.')}${zone}`;
  const g = Array.from({ length: 8 }, (_, i) => (a.bytes[2 * i] << 8) | a.bytes[2 * i + 1]);
  let zs = -1;
  let zl = 0;
  for (let i = 0; i < 8; i++) {
    let j = i;
    while (j < 8 && g[j] === 0) j++;
    if (j - i >= 2 && j - i > zl) {
      zs = i;
      zl = j - i;
    }
  }
  const hex = (xs: number[]) => xs.map((x) => x.toString(16)).join(':');
  const body = zs < 0 ? hex(g) : `${hex(g.slice(0, zs))}::${hex(g.slice(zs + zl))}`;
  return body + zone;
}

// ---------------------------------------------------------------- Validator

const isInt = (n: number) => Number.isInteger(n);

class Collector {
  readonly out: EditIssue[] = [];

  add(code: string, path: string, messageKey: string, extra: Partial<EditIssue> = {}): void {
    this.out.push({ path, code, severity: 'error', messageKey, ...extra });
  }

  hint(code: string, path: string, messageKey: string, extra: Partial<EditIssue> = {}): void {
    this.out.push({ path, code, severity: 'hint', messageKey, ...extra });
  }
}

const KEY = {
  invalid: 'form.invalid',
  required: 'form.required',
  tooMany: 'edit.validation.tooMany',
  tooLong: 'edit.validation.tooLong',
};

/**
 * Prüft das Formularmodell. `original` ist derselbe Spec wie bei `toSpec`.
 * Ergebnis in Server-Reihenfolge (spec.go `Validate`), Hinweise eingeschlossen.
 */
export function validateEditModel(
  model: EditFormModel,
  original: EditSpec,
  ctx: EditValidateContext = {},
): EditIssue[] {
  const s = toSpec(model, original);
  const c = new Collector();

  // name (spec.go:424)
  if (s.name === '') c.add(CODE_REQUIRED, 'name', KEY.required);
  else if (!RE.name.test(s.name)) c.add('invalid_value', 'name', 'edit.validation.name.format');
  else if (RE.backupName.test(s.name)) c.add('invalid_value', 'name', 'edit.validation.name.backup');

  // image (imageref.go)
  if (s.image === '') c.add(CODE_REQUIRED, 'image', KEY.required);
  else if (!validImageRef(s.image)) c.add('invalid_value', 'image', 'edit.validation.image.format');

  args(c, 'command', s.command, model.command.rows);
  args(c, 'entrypoint', s.entrypoint, model.entrypoint.rows);

  if (s.workingDir !== null && !cleanAbs(s.workingDir)) {
    c.add(s.workingDir === '' ? CODE_REQUIRED : 'invalid_value', 'workingDir',
      s.workingDir === '' ? KEY.required : 'edit.validation.path.absolute');
  }
  if (s.user !== null && !RE.user.test(s.user)) {
    c.add(s.user === '' ? CODE_REQUIRED : 'invalid_value', 'user',
      s.user === '' ? KEY.required : 'edit.validation.user.format');
  }
  // spec.go:367-373: Format zuerst, dann Host-Netzwerk.
  if (s.hostname !== null) {
    if (s.hostname === '') c.add(CODE_REQUIRED, 'hostname', KEY.required);
    else if (!RE.hostLabel.test(s.hostname)) c.add('invalid_value', 'hostname', 'edit.validation.hostname.format');
    else if (s.network.mode === 'host') c.add('invalid_value', 'hostname', 'edit.validation.hostname.hostNetwork');
  }

  env(c, s, model);
  labels(c, model, ctx.originalLabels === undefined ? original.labels : ctx.originalLabels);
  ports(c, s, model);
  network(c, s, model);
  mounts(c, s, model);
  devices(c, s, model);
  restart(c, s);
  resources(c, s, ctx.numCpu ?? 0);
  logging(c, s);
  healthcheck(c, s, model);

  if (s.stopSignal !== null && !RE.stopSignal.test(s.stopSignal)) {
    c.add(s.stopSignal === '' ? CODE_REQUIRED : 'invalid_value', 'stopSignal',
      s.stopSignal === '' ? KEY.required : 'edit.validation.stop.signal');
  }
  if (s.stopTimeoutSeconds !== null) {
    const t = s.stopTimeoutSeconds;
    if (Number.isNaN(t)) c.add(CODE_REQUIRED, 'stopTimeoutSeconds', KEY.required);
    else if (!isInt(t) || t < 0 || t > EDIT_LIMITS.stopTimeout) {
      c.add('invalid_value', 'stopTimeoutSeconds', 'edit.validation.stop.timeout');
    }
  }

  caps(c, 'capAdd', s.capAdd, model.capAdd, EDIT_LIMITS.capAdd, true);
  caps(c, 'capDrop', s.capDrop, model.capDrop, EDIT_LIMITS.capDrop, false);
  securityOpt(c, s.securityOpt);
  extraHosts(c, s, model);
  dns(c, s, model);

  if (!isInt(s.shmSizeBytes) || (s.shmSizeBytes !== 0 && (s.shmSizeBytes < EDIT_LIMITS.minShm || s.shmSizeBytes > EDIT_LIMITS.maxShm))) {
    c.add('invalid_value', 'shmSizeBytes', 'edit.validation.shm.range');
  }
  ulimits(c, s, model);
  groupAdd(c, s, model);

  // Hinweis, kein Fehler (Entscheidung 1 der Copy-Spec): Docker ignoriert Ports im Host-Netzwerk.
  if (s.network.mode === 'host' && ((s.ports?.length ?? 0) > 0 || s.publishAllPorts)) {
    c.hint(CODE_HOST_NETWORK, 'ports', 'edit.validation.port.hostNetwork');
  }
  return c.out;
}

/**
 * Prüft einen Spec direkt (z. B. aus dem JSON-Modus). `originalLabels` ist hier
 * Pflicht (Labels der Inspektion), sonst gälte jedes Label als unverändert.
 */
export function validateEditSpec(
  spec: EditSpec,
  ctx: EditValidateContext & { originalLabels: Record<string, string> | null },
): EditIssue[] {
  return validateEditModel(toFormModel(spec), spec, ctx);
}

export function hasErrors(issues: readonly EditIssue[]): boolean {
  return issues.some((i) => i.severity === 'error');
}

// ---------------------------------------------------------------- Abschnitte

function tooMany(c: Collector, path: string, max: number, key = KEY.tooMany): void {
  c.add('too_many', path, key, { params: { max } });
}

/** spec.go `args` (Command/Entrypoint). */
function args(c: Collector, p: string, a: string[] | null, rows: ValueRow[]): void {
  if (a === null) return;
  if (a.length > EDIT_LIMITS.nameList) return tooMany(c, p, EDIT_LIMITS.nameList);
  let total = 0;
  a.forEach((s, i) => {
    total += byteLen(s);
    const extra = { rowId: rows[i]?.rowId, field: 'value' };
    if (byteLen(s) > EDIT_LIMITS.argLen) c.add('too_long', `${p}[${i}]`, 'edit.validation.arg.tooLong', extra);
    else if (!textOk(s, false)) c.add('invalid_value', `${p}[${i}]`, 'edit.validation.text.invalid', extra);
  });
  if (total > EDIT_LIMITS.argsTotal) c.add('too_long', p, 'edit.validation.args.total');
}

function env(c: Collector, s: EditSpec, model: EditFormModel): void {
  const list = s.env ?? [];
  if (list.length > EDIT_LIMITS.env) return tooMany(c, 'env', EDIT_LIMITS.env);
  const seen = new Set<string>();
  let total = 0;
  list.forEach((e, i) => {
    const rowId = model.env[i]?.rowId;
    const p = `env.${e.name}`;
    if (e.name === '') return c.add(CODE_REQUIRED, 'env', KEY.required, { rowId, field: 'name' });
    if (!RE.envName.test(e.name)) return c.add('invalid_value', 'env', 'edit.validation.env.name', { rowId, field: 'name' });
    if (seen.has(e.name)) {
      c.add('duplicate', p, 'edit.validation.env.duplicate', { rowId, field: 'name', params: { name: e.name } });
    }
    seen.add(e.name);
    total += byteLen(e.name) + 1 + byteLen(e.value);
    if (byteLen(e.value) > EDIT_LIMITS.envValue) c.add('too_long', p, 'edit.validation.env.valueTooLong', { rowId, field: 'value' });
    else if (!textOk(e.value, true)) c.add('invalid_value', p, 'edit.validation.text.invalid', { rowId, field: 'value' });
  });
  if (total > EDIT_LIMITS.envTotal) c.add('too_long', 'env', 'edit.validation.env.total');
}

/** Auf Modellzeilen, damit doppelte Schlüssel (im Spec-Objekt verschmolzen) auffallen. */
function labels(c: Collector, model: EditFormModel, old: Record<string, string> | null): void {
  const rows = model.labels;
  if (rows.length > EDIT_LIMITS.labels) return tooMany(c, 'labels', EDIT_LIMITS.labels);
  const seen = new Set<string>();
  for (const { rowId, key, value } of rows) {
    const p = `labels.${key}`;
    if (key === '') {
      c.add(CODE_REQUIRED, 'labels', KEY.required, { rowId, field: 'key' });
      continue;
    }
    if (!RE.labelKey.test(key)) {
      c.add('invalid_value', 'labels', 'edit.validation.label.key', { rowId, field: 'key' });
      continue;
    }
    if (seen.has(key)) c.add('duplicate', p, 'edit.validation.label.duplicate', { rowId, field: 'key' });
    seen.add(key);
    if (byteLen(value) > EDIT_LIMITS.labelValue) c.add('too_long', p, 'edit.validation.label.value', { rowId, field: 'value' });
    else if (!textOk(value, true)) c.add('invalid_value', p, 'edit.validation.text.invalid', { rowId, field: 'value' });
    const unchanged = old !== null && Object.hasOwn(old, key) && old[key] === value;
    if (unchanged) continue;
    if (RESERVED_LABEL_PREFIXES.some((rp) => key.toLowerCase().startsWith(rp))) {
      c.add('label_reserved', p, 'edit.validation.label.reserved', { rowId, field: 'key' });
    }
  }
}

function ports(c: Collector, s: EditSpec, model: EditFormModel): void {
  const list = s.ports ?? [];
  if (list.length > EDIT_LIMITS.ports) return tooMany(c, 'ports', EDIT_LIMITS.ports);
  const seen = new Set<string>();
  const hostSeen = new Set<string>();
  list.forEach((pt, i) => {
    const rowId = model.ports[i]?.rowId;
    const p = `ports[${pt.containerPort}/${pt.protocol}]`;
    if (Number.isNaN(pt.containerPort)) {
      return c.add(CODE_REQUIRED, 'ports', KEY.required, { rowId, field: 'containerPort' });
    }
    if (!isInt(pt.containerPort) || pt.containerPort < 1 || pt.containerPort > 65535) {
      return c.add('invalid_value', 'ports', 'edit.validation.port.containerRange', { rowId, field: 'containerPort' });
    }
    if (!['tcp', 'udp', 'sctp'].includes(pt.protocol)) {
      return c.add('invalid_value', 'ports', KEY.invalid, { rowId, field: 'protocol' });
    }
    if (!isInt(pt.hostPort) || pt.hostPort < 0 || pt.hostPort > 65535) {
      c.add('invalid_value', p, 'edit.validation.port.hostRange', { rowId, field: 'hostPort' });
    }
    if (pt.hostIp !== '') {
      const a = parseAddr(pt.hostIp);
      if (!a || a.zone !== '' || formatAddr(a) !== pt.hostIp) {
        c.add('invalid_value', p, 'edit.validation.port.hostIp', { rowId, field: 'hostIp' });
      }
    }
    const full = `${pt.containerPort}|${pt.protocol}|${pt.hostIp}|${pt.hostPort}`;
    if (seen.has(full)) c.add('duplicate', p, 'edit.validation.port.duplicate', { rowId });
    seen.add(full);
    // spec.go:587 — Host-Port + Protokoll, unabhängig von der Host-IP.
    if (isInt(pt.hostPort) && pt.hostPort > 0 && pt.hostPort <= 65535) {
      const k = `${pt.hostPort}/${pt.protocol}`;
      if (hostSeen.has(k)) c.add('duplicate', p, 'edit.validation.port.hostDuplicate', { rowId, field: 'hostPort' });
      hostSeen.add(k);
    }
  });
}

function network(c: Collector, s: EditSpec, model: EditFormModel): void {
  const n = s.network;
  const nets = n.networks ?? [];
  switch (n.mode) {
    case 'bridge':
    case 'none':
    case 'host':
      if (nets.length !== 0) c.add('invalid_value', 'network.networks', 'edit.validation.network.onlyCustom');
      return;
    case 'custom':
      break;
    default:
      c.add('invalid_value', 'network.mode', KEY.invalid);
      return;
  }
  if (nets.length < 1) return tooMany(c, 'network.networks', EDIT_LIMITS.networks, 'edit.validation.network.required');
  if (nets.length > EDIT_LIMITS.networks) return tooMany(c, 'network.networks', EDIT_LIMITS.networks, 'edit.validation.network.max');
  const seen = new Set<string>();
  nets.forEach((a, i) => {
    const rowId = model.network.networks[i]?.rowId;
    const p = `network.networks[${a.name}]`;
    if (a.name === '') return c.add(CODE_REQUIRED, 'network.networks', KEY.required, { rowId, field: 'name' });
    if (!RE.networkName.test(a.name) || ['host', 'none', 'bridge', 'default'].includes(a.name)) {
      return c.add('invalid_value', 'network.networks', 'edit.validation.network.name', { rowId, field: 'name' });
    }
    if (seen.has(a.name)) c.add('duplicate', p, 'edit.validation.network.duplicate', { rowId, field: 'name' });
    seen.add(a.name);
    const aliases = a.aliases ?? [];
    if (aliases.length > EDIT_LIMITS.aliases) {
      c.add('too_many', `${p}.aliases`, 'edit.validation.alias.max', { rowId, field: 'aliases', params: { max: EDIT_LIMITS.aliases } });
    }
    for (const al of aliases) {
      if (!RE.hostLabel.test(al)) c.add('invalid_value', `${p}.aliases`, 'edit.validation.alias.format', { rowId, field: 'aliases' });
    }
    if (a.ipv4Address !== '') {
      const ip = parseAddr(a.ipv4Address);
      if (!ip || !ip.is4 || formatAddr(ip) !== a.ipv4Address) {
        c.add('invalid_value', `${p}.ipv4Address`, 'edit.validation.ipv4', { rowId, field: 'ipv4Address' });
      }
    }
    if (a.ipv6Address !== '') {
      const ip = parseAddr(a.ipv6Address);
      if (!ip || ip.is4 || is4In6(ip) || ip.zone !== '') {
        c.add('invalid_value', `${p}.ipv6Address`, 'edit.validation.ipv6', { rowId, field: 'ipv6Address' });
      }
    }
    if (a.macAddress !== '' && !validUnicastMac(a.macAddress)) {
      c.add('invalid_value', `${p}.macAddress`, 'edit.validation.mac', { rowId, field: 'macAddress' });
    }
  });
}

function mounts(c: Collector, s: EditSpec, model: EditFormModel): void {
  const list: Mount[] = s.mounts ?? [];
  if (list.length > EDIT_LIMITS.mounts) return tooMany(c, 'mounts', EDIT_LIMITS.mounts);
  const targets = new Set<string>();
  list.forEach((m, i) => {
    const rowId = model.mounts[i]?.rowId;
    const p = `mounts[${m.target}]`;
    if (m.target === '') return c.add(CODE_REQUIRED, 'mounts', KEY.required, { rowId, field: 'target' });
    if (!cleanAbs(m.target) || m.target === '/' || /[:,]/.test(m.target)) {
      return c.add('invalid_value', 'mounts', 'edit.validation.mount.target', { rowId, field: 'target' });
    }
    if (targets.has(m.target)) c.add('duplicate', p, 'edit.validation.mount.targetDuplicate', { rowId, field: 'target' });
    targets.add(m.target);
    switch (m.type) {
      case 'bind':
        if (m.source === '') c.add(CODE_REQUIRED, `${p}.source`, KEY.required, { rowId, field: 'bindSource' });
        else if (!bindSourceForm(m.source)) c.add('invalid_value', `${p}.source`, 'edit.validation.mount.bindSource', { rowId, field: 'bindSource' });
        break;
      case 'volume':
        if (m.source === '') c.add(CODE_REQUIRED, `${p}.source`, KEY.required, { rowId, field: 'volumeName' });
        else if (!RE.volumeName.test(m.source)) c.add('invalid_value', `${p}.source`, 'edit.validation.mount.volumeName', { rowId, field: 'volumeName' });
        break;
      case 'tmpfs': {
        // spec.go:694 meldet alles unter `mounts[<ziel>]`; `field` präzisiert.
        if (m.source !== '') c.add('invalid_value', p, KEY.invalid, { rowId });
        if (!isInt(m.tmpfsSizeBytes) || m.tmpfsSizeBytes < 0 || m.tmpfsSizeBytes > EDIT_LIMITS.tmpfsSize) {
          c.add('invalid_value', p, 'edit.validation.mount.tmpfsSize', { rowId, field: 'tmpfsSize' });
        }
        if (!isInt(m.tmpfsMode) || m.tmpfsMode < 0 || m.tmpfsMode > 0o1777) {
          c.add('invalid_value', p, 'edit.validation.mount.tmpfsMode', { rowId, field: 'tmpfsMode' });
        }
        return;
      }
      case 'npipe':
      case 'cluster':
      case 'image':
        return c.add('mount_type_forbidden', p, 'edit.validation.mount.type', { rowId, field: 'type' });
      default:
        return c.add('invalid_value', `${p}.type`, 'edit.validation.mount.type', { rowId, field: 'type' });
    }
    if (m.tmpfsSizeBytes !== 0 || m.tmpfsMode !== 0) c.add('invalid_value', p, KEY.invalid, { rowId });
  });
}

function devices(c: Collector, s: EditSpec, model: EditFormModel): void {
  const list = s.devices ?? [];
  if (list.length > EDIT_LIMITS.devices) return tooMany(c, 'devices', EDIT_LIMITS.devices);
  const seen = new Set<string>();
  list.forEach((d, i) => {
    const rowId = model.devices[i]?.rowId;
    const p = `devices[${d.path}]`;
    if (d.path === '') return c.add(CODE_REQUIRED, 'devices', KEY.required, { rowId, field: 'path' });
    if (!deviceShape(d.path)) {
      return c.add('device_not_allowed', 'devices', 'edit.validation.device.notAllowed', { rowId, field: 'path' });
    }
    if (seen.has(d.path)) c.add('duplicate', p, 'edit.validation.device.duplicate', { rowId, field: 'path' });
    seen.add(d.path);
    if (!['r', 'w', 'rw'].includes(d.permissions)) {
      c.add('device_not_allowed', `${p}.permissions`, KEY.invalid, { rowId, field: 'permissions' });
    }
  });
}

/** spec.go:736 — strenger als engine_write.go:23 (0–1000); Validate gilt für die Vorschau. */
function restart(c: Collector, s: EditSpec): void {
  const r = s.restartPolicy;
  const p = 'restartPolicy.maximumRetryCount';
  switch (r.name) {
    case 'no':
    case 'always':
    case 'unless-stopped':
      if (r.maximumRetryCount !== 0) c.add('invalid_value', p, 'edit.validation.restart.onlyOnFailure');
      return;
    case 'on-failure':
      if (!isInt(r.maximumRetryCount) || r.maximumRetryCount < 0 || r.maximumRetryCount > EDIT_LIMITS.restartRetries) {
        c.add('invalid_value', p, 'edit.validation.retries.range');
      }
      return;
    default:
      c.add('invalid_value', 'restartPolicy.name', KEY.invalid);
  }
}

function resources(c: Collector, s: EditSpec, numCpu: number): void {
  const r = s.resources;
  const L = EDIT_LIMITS;
  if (!isInt(r.memoryBytes) || (r.memoryBytes !== 0 && (r.memoryBytes < L.minMemory || r.memoryBytes > L.maxMemory))) {
    c.add('invalid_value', 'resources.memoryBytes', 'edit.validation.memory.range');
  }
  if (!isInt(r.memoryReservationBytes) || r.memoryReservationBytes < 0 || r.memoryReservationBytes > L.maxMemory) {
    c.add('invalid_value', 'resources.memoryReservationBytes', 'edit.validation.memory.range');
  } else if (r.memoryBytes > 0 && r.memoryReservationBytes > r.memoryBytes) {
    c.add('invalid_value', 'resources.memoryReservationBytes', 'edit.validation.memory.reservation');
  }
  const sw = r.memorySwapBytes;
  const swapOk = sw === -1 || sw === 0 || (isInt(sw) && r.memoryBytes > 0 && sw >= r.memoryBytes && sw <= 2 * L.maxMemory);
  if (!swapOk) c.add('invalid_value', 'resources.memorySwapBytes', 'edit.validation.memory.swap');
  if (!isInt(r.nanoCpus) || r.nanoCpus < 0 || (numCpu > 0 && r.nanoCpus > numCpu * SECOND)) {
    c.add('invalid_value', 'resources.nanoCpus', 'edit.validation.cpus.range');
  }
  if (!isInt(r.cpuShares) || (r.cpuShares !== 0 && (r.cpuShares < L.cpuShares[0] || r.cpuShares > L.cpuShares[1]))) {
    c.add('invalid_value', 'resources.cpuShares', 'edit.validation.cpuShares.range');
  }
  if (r.cpusetCpus !== '' && !RE.cpuset.test(r.cpusetCpus)) {
    c.add('invalid_value', 'resources.cpusetCpus', 'edit.validation.cpuset');
  }
  if (!isInt(r.pidsLimit) || r.pidsLimit < -1 || r.pidsLimit > L.maxPids) {
    c.add('invalid_value', 'resources.pidsLimit', 'edit.validation.pids.range');
  }
}

function logging(c: Collector, s: EditSpec): void {
  const l = s.logging;
  switch (l.driver) {
    case 'json-file':
    case 'local':
      if (l.maxSize !== '' && !RE.maxSize.test(l.maxSize)) c.add('invalid_value', 'logging.maxSize', 'edit.validation.logging.maxSize');
      if (!isInt(l.maxFile) || (l.maxFile !== 0 && (l.maxFile < 1 || l.maxFile > EDIT_LIMITS.logMaxFile))) {
        c.add('invalid_value', 'logging.maxFile', 'edit.validation.logging.maxFile');
      }
      return;
    case 'none':
      if (l.maxSize !== '' || l.maxFile !== 0) c.add('invalid_value', 'logging', 'edit.validation.logging.none');
      return;
    default:
      c.add('invalid_value', 'logging.driver', KEY.invalid);
  }
}

const durationOk = (ns: number) => ns === 0 || (isInt(ns) && ns >= SECOND && ns <= HOUR);

function healthcheck(c: Collector, s: EditSpec, model: EditFormModel): void {
  const h = s.healthcheck;
  if (h === null) return;
  const t = h.test ?? [];
  const shape =
    (t.length === 1 && t[0] === 'NONE') ||
    (t.length >= 2 && t[0] === 'CMD') ||
    (t.length === 2 && t[0] === 'CMD-SHELL');
  // Komfort: leerer Shell-Befehl bzw. CMD ohne Argument → „Bitte ausfüllen“.
  const empty = (t[0] === 'CMD-SHELL' && t.length === 2 && t[1].trim() === '') || (t[0] === 'CMD' && t.length === 1);
  if (empty) c.add(CODE_REQUIRED, 'healthcheck.test', 'edit.validation.healthcheck.test', { field: model.healthcheck.kind === 'CMD-SHELL' ? 'healthcheck.shell' : 'healthcheck.args' });
  else if (!shape) c.add('invalid_value', 'healthcheck.test', 'edit.validation.healthcheck.test', { field: 'healthcheck.kind' });
  let total = 0;
  for (const a of t) total += byteLen(a);
  // Ungültiger Text: bei CMD an der Argumentzeile (Fehlerbezug §9.3), sonst am Test insgesamt.
  const argRows = t[0] === 'CMD' && model.healthcheck.kind === 'CMD' ? model.healthcheck.args : null;
  let rowFlagged = false;
  t.forEach((a, i) => {
    const rowId = i > 0 ? argRows?.[i - 1]?.rowId : undefined;
    if (rowId === undefined || textOk(a, false)) return;
    c.add('invalid_value', 'healthcheck.test', 'edit.validation.text.invalid', { list: 'healthcheck.args', rowId, field: 'value' });
    rowFlagged = true;
  });
  if (!rowFlagged && t.some((a) => !textOk(a, false))) c.add('invalid_value', 'healthcheck.test', KEY.invalid);
  if (t.length > EDIT_LIMITS.healthArgs || total > EDIT_LIMITS.healthTotal) c.add('too_long', 'healthcheck.test', KEY.tooLong);
  const dur = [['intervalNs', h.intervalNs], ['timeoutNs', h.timeoutNs], ['startPeriodNs', h.startPeriodNs]] as const;
  for (const [f, v] of dur) {
    if (!durationOk(v)) c.add('invalid_value', `healthcheck.${f}`, 'edit.validation.healthcheck.duration');
  }
  if (!isInt(h.startIntervalNs) || (h.startIntervalNs !== 0 && h.startIntervalNs < SECOND)) {
    c.add('invalid_value', 'healthcheck.startIntervalNs', 'edit.validation.healthcheck.startInterval');
  }
  if (!isInt(h.retries) || h.retries < 0 || h.retries > EDIT_LIMITS.healthRetries) {
    c.add('invalid_value', 'healthcheck.retries', 'edit.validation.retries.range');
  }
}

/** spec.go `NormalizeCap`. */
export const normalizeCap = (cap: string) => (cap.startsWith('CAP_') ? cap.slice(4) : cap);

function caps(c: Collector, p: 'capAdd' | 'capDrop', list: string[] | null, rows: ValueRow[], max: number, add: boolean): void {
  const items = list ?? [];
  if (items.length > max) return tooMany(c, p, max);
  const seen = new Set<string>();
  items.forEach((raw, i) => {
    const rowId = rows[i]?.rowId;
    const n = normalizeCap(raw);
    if (raw === '') return c.add(CODE_REQUIRED, p, KEY.required, { rowId, field: 'value' });
    if (!RE.cap.test(n)) return c.add('invalid_value', p, 'edit.validation.capability.format', { rowId, field: 'value' });
    if (seen.has(n)) c.add('duplicate', `${p}[${n}]`, 'edit.validation.capability.duplicate', { rowId, field: 'value' });
    seen.add(n);
    if (add && !ALLOWABLE_CAPS.has(n)) c.add('cap_forbidden', `${p}[${n}]`, 'edit.validation.capability.forbidden', { rowId, field: 'value' });
  });
}

function securityOpt(c: Collector, opts: string[] | null): void {
  const items = opts ?? [];
  if (items.length > 1 || items.some((o) => o !== 'no-new-privileges' && o !== 'no-new-privileges:true')) {
    c.add('security_opt_forbidden', 'securityOpt', 'edit.validation.securityOpt');
  }
}

function extraHosts(c: Collector, s: EditSpec, model: EditFormModel): void {
  const list = s.extraHosts ?? [];
  if (list.length > EDIT_LIMITS.extraHosts) return tooMany(c, 'extraHosts', EDIT_LIMITS.extraHosts);
  list.forEach((h, i) => {
    const rowId = model.extraHosts[i]?.rowId;
    if (!validDomain(h.host)) {
      return c.add(h.host === '' ? CODE_REQUIRED : 'invalid_value', 'extraHosts',
        h.host === '' ? KEY.required : 'edit.validation.host.name', { rowId, field: 'host' });
    }
    if (h.ip === 'host-gateway') return;
    const a = parseAddr(h.ip);
    if (!a || a.zone !== '') {
      c.add(h.ip === '' ? CODE_REQUIRED : 'invalid_value', `extraHosts[${h.host}]`,
        h.ip === '' ? KEY.required : 'edit.validation.host.ip', { rowId, field: 'ip' });
    }
  });
}

function dns(c: Collector, s: EditSpec, model: EditFormModel): void {
  const check = (p: 'dns' | 'dnsSearch' | 'dnsOptions', items: string[] | null, ok: (v: string) => boolean, key: string) => {
    const list = items ?? [];
    if (list.length > EDIT_LIMITS.dns) return tooMany(c, p, EDIT_LIMITS.dns);
    list.forEach((v, i) => {
      const rowId = model[p][i]?.rowId;
      if (v === '') c.add(CODE_REQUIRED, p, KEY.required, { rowId, field: 'value' });
      else if (!ok(v)) c.add('invalid_value', p, key, { rowId, field: 'value' });
    });
  };
  check('dns', s.dns, (v) => {
    const a = parseAddr(v);
    return a !== null && a.zone === '';
  }, 'edit.validation.dns.ip');
  check('dnsSearch', s.dnsSearch, validDomain, 'edit.validation.dns.domain');
  check('dnsOptions', s.dnsOptions, (v) => RE.dnsOption.test(v), 'edit.validation.dns.option');
}

const ULIMIT_MAX: Readonly<Record<string, number>> = { nofile: 1048576, nproc: 65535 };

function ulimits(c: Collector, s: EditSpec, model: EditFormModel): void {
  const list = s.ulimits ?? [];
  if (list.length > EDIT_LIMITS.ulimits) return tooMany(c, 'ulimits', EDIT_LIMITS.ulimits);
  const seen = new Set<string>();
  list.forEach((u, i) => {
    const rowId = model.ulimits[i]?.rowId;
    const p = `ulimits[${u.name}]`;
    const limit = Object.hasOwn(ULIMIT_MAX, u.name) ? ULIMIT_MAX[u.name] : undefined;
    if (limit === undefined) return c.add('invalid_value', 'ulimits', 'edit.validation.ulimit.name', { rowId, field: 'name' });
    if (seen.has(u.name)) c.add('duplicate', p, 'edit.validation.ulimit.duplicate', { rowId, field: 'name' });
    seen.add(u.name);
    if (Number.isNaN(u.soft) || Number.isNaN(u.hard)) {
      return c.add(CODE_REQUIRED, p, KEY.required, { rowId, field: Number.isNaN(u.soft) ? 'soft' : 'hard' });
    }
    if (!isInt(u.soft) || !isInt(u.hard) || u.soft < 0 || u.hard < 0) c.add('invalid_value', p, 'edit.validation.ulimit.value', { rowId });
    else if (u.hard > limit) c.add('invalid_value', p, 'edit.validation.ulimit.max', { rowId, field: 'hard', params: { max: limit, name: u.name } });
    else if (u.soft > u.hard) c.add('invalid_value', p, 'edit.validation.ulimit.soft', { rowId, field: 'soft' });
  });
}

function groupAdd(c: Collector, s: EditSpec, model: EditFormModel): void {
  const list = s.groupAdd ?? [];
  if (list.length > EDIT_LIMITS.groupAdd) return tooMany(c, 'groupAdd', EDIT_LIMITS.groupAdd);
  const seen = new Set<string>();
  list.forEach((g, i) => {
    const rowId = model.groupAdd[i]?.rowId;
    if (g === '') return c.add(CODE_REQUIRED, 'groupAdd', KEY.required, { rowId, field: 'value' });
    if (!RE.groupName.test(g) && !RE.numeric.test(g)) {
      return c.add('invalid_value', 'groupAdd', 'edit.validation.groupAdd', { rowId, field: 'value' });
    }
    if (seen.has(g)) c.add('duplicate', 'groupAdd', 'edit.validation.groupAdd.duplicate', { rowId, field: 'value' });
    seen.add(g);
  });
}

// ---------------------------------------------------------------- Zuordnung path → UI-Ziel

export type EditSection = 'basics' | 'network' | 'mounts' | 'ports' | 'env' | 'labels' | 'devices' | 'advanced';
export type AdvancedGroup = 'command' | 'process' | 'resources' | 'healthcheck' | 'logging' | 'security' | 'dns' | 'ulimits';

export interface IssueTarget {
  /** `null` = nicht zuordenbar, nur Fehlerübersicht (z. B. `HostConfig.Privileged`). */
  section: EditSection | null;
  group?: AdvancedGroup;
  /** Modellpfad der Liste, z. B. `env`, `ports`, `network.networks`, `command.rows`. */
  list?: string;
  /** Zeilenschlüssel im Server-Format (Name, `8080/tcp`, Ziel, Pfad, Index …). */
  rowKey?: string;
  /** Passende Zeilen im Modell (bei `duplicate` alle mit dem Schlüssel). */
  rowIds?: string[];
  /** Modellfeld: relativ zur Zeile bei Listen, sonst Modellpfad (z. B. `resources.memory`). */
  field?: string;
  /**
   * Server-Befund zu einem Bestandslabel, dessen Zeile im Modell fehlt (entfernt
   * oder umbenannt). Ziel ist dann die Labels-Liste; der Schlüssel steht in `removed`.
   */
  removed?: string;
}

type FieldTarget = { section: EditSection; group?: AdvancedGroup; field?: string; list?: string };

const FIELD_TARGETS: Readonly<Record<string, FieldTarget>> = {
  name: { section: 'basics', field: 'name' },
  image: { section: 'basics', field: 'image' },
  'restartPolicy.name': { section: 'basics', field: 'restartPolicy.name' },
  'restartPolicy.maximumRetryCount': { section: 'basics', field: 'restartPolicy.maximumRetryCount' },
  'network.mode': { section: 'network', field: 'network.mode' },
  'network.networks': { section: 'network', list: 'network.networks' },
  ports: { section: 'ports', list: 'ports' },
  publishAllPorts: { section: 'ports', field: 'publishAllPorts' },
  mounts: { section: 'mounts', list: 'mounts' },
  env: { section: 'env', list: 'env' },
  labels: { section: 'labels', list: 'labels' },
  devices: { section: 'devices', list: 'devices' },
  command: { section: 'advanced', group: 'command', list: 'command.rows' },
  entrypoint: { section: 'advanced', group: 'command', list: 'entrypoint.rows' },
  workingDir: { section: 'advanced', group: 'command', field: 'workingDir' },
  user: { section: 'advanced', group: 'command', field: 'user' },
  hostname: { section: 'advanced', group: 'process', field: 'hostname' },
  init: { section: 'advanced', group: 'process', field: 'init' },
  tty: { section: 'advanced', group: 'process', field: 'tty' },
  openStdin: { section: 'advanced', group: 'process', field: 'openStdin' },
  stopSignal: { section: 'advanced', group: 'process', field: 'stopSignal' },
  stopTimeoutSeconds: { section: 'advanced', group: 'process', field: 'stopTimeoutSeconds' },
  'resources.memoryBytes': { section: 'advanced', group: 'resources', field: 'resources.memory' },
  'resources.memoryReservationBytes': { section: 'advanced', group: 'resources', field: 'resources.memoryReservation' },
  'resources.memorySwapBytes': { section: 'advanced', group: 'resources', field: 'resources.memorySwap' },
  'resources.nanoCpus': { section: 'advanced', group: 'resources', field: 'resources.cpus' },
  'resources.cpuShares': { section: 'advanced', group: 'resources', field: 'resources.cpuShares' },
  'resources.cpusetCpus': { section: 'advanced', group: 'resources', field: 'resources.cpusetCpus' },
  'resources.pidsLimit': { section: 'advanced', group: 'resources', field: 'resources.pidsLimit' },
  shmSizeBytes: { section: 'advanced', group: 'resources', field: 'shmSize' },
  healthcheck: { section: 'advanced', group: 'healthcheck', field: 'healthcheck' },
  'healthcheck.test': { section: 'advanced', group: 'healthcheck', field: 'healthcheck.kind' },
  'healthcheck.intervalNs': { section: 'advanced', group: 'healthcheck', field: 'healthcheck.interval' },
  'healthcheck.timeoutNs': { section: 'advanced', group: 'healthcheck', field: 'healthcheck.timeout' },
  'healthcheck.startPeriodNs': { section: 'advanced', group: 'healthcheck', field: 'healthcheck.startPeriod' },
  'healthcheck.startIntervalNs': { section: 'advanced', group: 'healthcheck', field: 'healthcheck.startInterval' },
  'healthcheck.retries': { section: 'advanced', group: 'healthcheck', field: 'healthcheck.retries' },
  logging: { section: 'advanced', group: 'logging', field: 'logging.driver' },
  'logging.driver': { section: 'advanced', group: 'logging', field: 'logging.driver' },
  'logging.maxSize': { section: 'advanced', group: 'logging', field: 'logging.maxSize' },
  'logging.maxFile': { section: 'advanced', group: 'logging', field: 'logging.maxFile' },
  readOnlyRootfs: { section: 'advanced', group: 'security', field: 'readOnlyRootfs' },
  securityOpt: { section: 'advanced', group: 'security', field: 'noNewPrivileges' },
  capAdd: { section: 'advanced', group: 'security', list: 'capAdd' },
  capDrop: { section: 'advanced', group: 'security', list: 'capDrop' },
  groupAdd: { section: 'advanced', group: 'security', list: 'groupAdd' },
  dns: { section: 'advanced', group: 'dns', list: 'dns' },
  dnsSearch: { section: 'advanced', group: 'dns', list: 'dnsSearch' },
  dnsOptions: { section: 'advanced', group: 'dns', list: 'dnsOptions' },
  extraHosts: { section: 'advanced', group: 'dns', list: 'extraHosts' },
  ulimits: { section: 'advanced', group: 'ulimits', list: 'ulimits' },
};

const BRACKET = /^(ports|mounts|devices|capAdd|capDrop|extraHosts|ulimits|command|entrypoint|network\.networks)\[(.*)\](?:\.(source|type|permissions|aliases|ipv4Address|ipv6Address|macAddress))?$/s;

/** Server-Befunde zu entfernten Bestandslabels: eigener Text mit Schlüssel und Aufforderung zum Wiederherstellen. */
const REMOVED_LABEL_KEYS: Readonly<Record<string, string>> = {
  label_reserved: 'edit.validation.label.reservedRemoved',
  label_privileged: 'edit.validation.label.privilegedRemoved',
};

/** Text für einen Befund an einem entfernten Bestandslabel (`IssueTarget.removed`), sonst `null`. */
export function removedLabelMessage(
  v: EditViolation,
  target: IssueTarget,
): { key: string; params: Record<string, string> } | null {
  if (target.removed === undefined || !Object.hasOwn(REMOVED_LABEL_KEYS, v.code)) return null;
  return { key: REMOVED_LABEL_KEYS[v.code], params: { key: target.removed } };
}

/** Codes, die bei Schlüssel-Zeilen das Schlüsselfeld statt des Werts betreffen. */
const KEY_CODES = new Set(['duplicate', 'label_reserved', 'label_privileged']);

function rowsMatching(model: EditFormModel | undefined, list: string, key: string): string[] | undefined {
  if (!model) return undefined;
  const ids = (rows: { rowId: string }[], hit: (r: never) => boolean) => rows.filter((r) => hit(r as never)).map((r) => r.rowId);
  switch (list) {
    case 'env':
      return ids(model.env, (r: { name: string }) => r.name === key);
    case 'labels':
      return ids(model.labels, (r: { key: string }) => r.key === key);
    case 'ports':
      return ids(model.ports, (r: { containerPort: number | null; protocol: string }) => `${r.containerPort}/${r.protocol}` === key);
    case 'mounts':
      return ids(model.mounts, (r: { target: string }) => r.target === key);
    case 'devices':
      return ids(model.devices, (r: { path: string }) => r.path === key);
    case 'network.networks':
      return ids(model.network.networks, (r: { name: string }) => r.name === key);
    case 'capAdd':
    case 'capDrop':
      return ids(model[list], (r: { value: string }) => normalizeCap(r.value) === key);
    case 'extraHosts':
      return ids(model.extraHosts, (r: { host: string }) => r.host === key);
    case 'ulimits':
      return ids(model.ulimits, (r: { name: string }) => r.name === key);
    case 'command.rows':
    case 'entrypoint.rows': {
      const rows = list === 'command.rows' ? model.command.rows : model.entrypoint.rows;
      const row = /^[0-9]+$/.test(key) ? rows[Number(key)] : undefined;
      return row ? [row.rowId] : [];
    }
    default:
      return undefined;
  }
}

function subField(model: EditFormModel | undefined, rowIds: string[] | undefined, suffix: string | undefined): string | undefined {
  if (suffix !== 'source') return suffix;
  const row = model?.mounts.find((m) => rowIds?.includes(m.rowId));
  return row?.type === 'volume' ? 'volumeName' : 'bindSource';
}

/**
 * Ordnet einen Server- oder Client-Pfad einem Ziel im Formular zu. Mit
 * `model` werden Zeilenschlüssel zu `rowIds` aufgelöst. Ein Client-Issue mit
 * `rowId`/`field` behält diese (genauer als der Pfad).
 */
export function issueTarget(
  issue: { path?: string; code?: string; rowId?: string; field?: string; list?: string },
  model?: EditFormModel,
): IssueTarget {
  const path = issue.path ?? '';
  const withIssue = (t: IssueTarget): IssueTarget => ({
    ...t,
    ...(issue.list ? { list: issue.list } : {}),
    ...(issue.rowId ? { rowIds: [issue.rowId] } : {}),
    ...(issue.field ? { field: issue.field } : {}),
  });

  for (const root of ['env', 'labels'] as const) {
    if (path.startsWith(`${root}.`)) {
      const rowKey = path.slice(root.length + 1);
      const keyField = root === 'env' ? 'name' : 'key';
      const rowIds = rowsMatching(model, root, rowKey);
      // Entferntes Bestandslabel: keine Zeile mehr, Fehler an der Liste (Abschnitt + Übersicht).
      if (root === 'labels' && !issue.rowId && rowIds?.length === 0 && Object.hasOwn(REMOVED_LABEL_KEYS, issue.code ?? '')) {
        return { section: 'labels', list: 'labels', removed: rowKey };
      }
      return withIssue({
        section: root,
        list: root,
        rowKey,
        rowIds,
        field: KEY_CODES.has(issue.code ?? '') ? keyField : 'value',
      });
    }
  }

  const b = BRACKET.exec(path);
  if (b) {
    const [, root, rowKey, suffix] = b;
    const base = FIELD_TARGETS[root];
    const list = base.list ?? root;
    const rowIds = rowsMatching(model, list, rowKey);
    const field = subField(model, issue.rowId ? [issue.rowId] : rowIds, suffix);
    return withIssue({ section: base.section, group: base.group, list, rowKey, rowIds, ...(field ? { field } : {}) });
  }

  const t = Object.hasOwn(FIELD_TARGETS, path) ? FIELD_TARGETS[path] : undefined;
  if (t) return withIssue({ ...t });
  return { section: null };
}

// ---------------------------------------------------------------- Server-Verletzung → i18n

const LIST_MAX: Readonly<Record<string, number>> = {
  command: EDIT_LIMITS.nameList, entrypoint: EDIT_LIMITS.nameList, env: EDIT_LIMITS.env,
  labels: EDIT_LIMITS.labels, ports: EDIT_LIMITS.ports, 'network.networks': EDIT_LIMITS.networks,
  mounts: EDIT_LIMITS.mounts, devices: EDIT_LIMITS.devices, capAdd: EDIT_LIMITS.capAdd,
  capDrop: EDIT_LIMITS.capDrop, extraHosts: EDIT_LIMITS.extraHosts, dns: EDIT_LIMITS.dns,
  dnsSearch: EDIT_LIMITS.dns, dnsOptions: EDIT_LIMITS.dns, ulimits: EDIT_LIMITS.ulimits,
  groupAdd: EDIT_LIMITS.groupAdd,
};

/** invalid_value nach (Wurzel-)Pfad; Präfixvergleich vom Längsten her. */
const INVALID_KEYS: ReadonlyArray<readonly [RegExp, string]> = [
  [/^name$/, 'edit.validation.name.format'],
  [/^image$/, 'edit.validation.image.format'],
  [/^user$/, 'edit.validation.user.format'],
  [/^hostname$/, 'edit.validation.hostname.format'],
  [/^workingDir$/, 'edit.validation.path.absolute'],
  [/^env$/, 'edit.validation.env.name'],
  [/^labels$/, 'edit.validation.label.key'],
  [/^ports$/, 'edit.validation.port.containerRange'],
  [/^ports\[/, 'edit.validation.port.value'],
  [/^(env\.|labels\.|command\[|entrypoint\[)/, 'edit.validation.text.invalid'],
  [/^network\.networks$/, 'edit.validation.network.name'],
  [/^network\.networks\[.*\]\.aliases$/s, 'edit.validation.alias.format'],
  [/^network\.networks\[.*\]\.ipv4Address$/s, 'edit.validation.ipv4'],
  [/^network\.networks\[.*\]\.ipv6Address$/s, 'edit.validation.ipv6'],
  [/^network\.networks\[.*\]\.macAddress$/s, 'edit.validation.mac'],
  [/^mounts$/, 'edit.validation.mount.target'],
  [/^mounts\[.*\]\.source$/s, 'edit.validation.mount.source'],
  [/^mounts\[.*\]\.type$/s, 'edit.validation.mount.type'],
  [/^restartPolicy\.maximumRetryCount$/, 'edit.validation.retries.range'],
  [/^resources\.memoryBytes$/, 'edit.validation.memory.range'],
  [/^resources\.memoryReservationBytes$/, 'edit.validation.memory.reservation'],
  [/^resources\.memorySwapBytes$/, 'edit.validation.memory.swap'],
  [/^resources\.nanoCpus$/, 'edit.validation.cpus.range'],
  [/^resources\.cpuShares$/, 'edit.validation.cpuShares.range'],
  [/^resources\.cpusetCpus$/, 'edit.validation.cpuset'],
  [/^resources\.pidsLimit$/, 'edit.validation.pids.range'],
  [/^logging$/, 'edit.validation.logging.none'],
  [/^logging\.maxSize$/, 'edit.validation.logging.maxSize'],
  [/^logging\.maxFile$/, 'edit.validation.logging.maxFile'],
  [/^healthcheck\.test$/, 'edit.validation.healthcheck.test'],
  [/^healthcheck\.(intervalNs|timeoutNs|startPeriodNs)$/, 'edit.validation.healthcheck.duration'],
  [/^healthcheck\.startIntervalNs$/, 'edit.validation.healthcheck.startInterval'],
  [/^healthcheck\.retries$/, 'edit.validation.retries.range'],
  [/^stopSignal$/, 'edit.validation.stop.signal'],
  [/^stopTimeoutSeconds$/, 'edit.validation.stop.timeout'],
  [/^(capAdd|capDrop)$/, 'edit.validation.capability.format'],
  [/^extraHosts$/, 'edit.validation.host.name'],
  [/^extraHosts\[/, 'edit.validation.host.ip'],
  [/^dns$/, 'edit.validation.dns.ip'],
  [/^dnsSearch$/, 'edit.validation.dns.domain'],
  [/^dnsOptions$/, 'edit.validation.dns.option'],
  [/^shmSizeBytes$/, 'edit.validation.shm.range'],
  [/^ulimits$/, 'edit.validation.ulimit.name'],
  [/^ulimits\[/, 'edit.validation.ulimit.value'],
  [/^groupAdd$/, 'edit.validation.groupAdd'],
];

const DUPLICATE_KEYS: ReadonlyArray<readonly [RegExp, string]> = [
  [/^env\./, 'edit.validation.env.duplicate'],
  [/^labels\./, 'edit.validation.label.duplicate'],
  [/^ports\[/, 'edit.validation.port.duplicate'],
  [/^mounts\[/, 'edit.validation.mount.targetDuplicate'],
  [/^devices\[/, 'edit.validation.device.duplicate'],
  [/^network\.networks\[/, 'edit.validation.network.duplicate'],
  [/^cap(Add|Drop)\[/, 'edit.validation.capability.duplicate'],
  [/^ulimits\[/, 'edit.validation.ulimit.duplicate'],
  [/^groupAdd$/, 'edit.validation.groupAdd.duplicate'],
];

const CODE_KEYS: Readonly<Record<string, string>> = {
  label_reserved: 'edit.validation.label.reserved',
  label_privileged: 'edit.validation.label.privileged',
  cap_forbidden: 'edit.validation.capability.forbidden',
  cap_not_allowed: 'edit.validation.capability.notAllowed',
  device_not_allowed: 'edit.validation.device.notAllowed',
  mount_type_forbidden: 'edit.validation.mount.type',
  security_opt_forbidden: 'edit.validation.securityOpt',
  network_host_not_allowed: 'edit.validation.hostNetwork',
  network_mode_forbidden: 'edit.validation.network.modeForbidden',
  network_unsupported: 'edit.validation.network.unsupported',
  // network.go CheckNetworkAttachment; Pfad network.networks[<Name>].ipv4Address/.ipv6Address.
  ip_outside_subnet: 'edit.validation.network.ipOutsideSubnet',
  // Feste Adresse in einem Netzwerk ohne festgelegtes Subnetz der Adressfamilie.
  ip_requires_subnet: 'edit.validation.network.noSubnet',
  ip_conflict: 'edit.validation.network.ipConflict',
  name_in_use: 'edit.validation.name.inUse',
  name_reserved: 'edit.validation.name.backup',
  // Synthetisch: `422 image_missing` (ohne Befund) wird beim Anlegen am Feld „Image“ gezeigt.
  image_missing: 'edit.validation.image.missing',
  namespace_forbidden: 'edit.validation.namespace',
  privileged: 'edit.validation.privileged',
  sysctls_forbidden: 'edit.validation.sysctls',
  runtime_forbidden: 'edit.validation.runtime',
  device_requests_forbidden: 'edit.validation.deviceRequests',
  device_type: 'edit.validation.device.type',
  masked_paths_modified: 'edit.validation.maskedPaths',
  bind_propagation_forbidden: 'edit.validation.mount.propagation',
  volume_driver_unsupported: 'edit.validation.volume.driver',
  unsupported_field: 'edit.validation.unsupportedField',
  swarm_managed: 'errors.swarm_managed',
  no_changes: 'errors.no_changes',
  bind_source_missing: 'edit.validation.mount.bind.missing',
  bind_source_type: 'edit.validation.mount.bind.type',
  bind_symlink: 'edit.validation.mount.bind.symlink',
  bind_untrusted_path: 'edit.validation.mount.bind.untrustedPath',
  bind_not_under_root: 'edit.validation.mount.bind.notUnderRoot',
  bind_denied: 'edit.validation.mount.bind.denied',
  bind_denied_submount: 'edit.validation.mount.bind.deniedSubmount',
  bind_identity_mismatch: 'edit.validation.mount.bind.identityMismatch',
  bind_home_too_broad: 'edit.validation.mount.bind.homeTooBroad',
  bind_home_owner: 'edit.validation.mount.bind.homeOwner',
  bind_home_foreign: 'edit.validation.mount.bind.homeForeign',
  bind_home_dotfile: 'edit.validation.mount.bind.homeDotfile',
  port_in_use: 'errors.port_in_use',
  compose_managed: 'errors.compose_managed',
  edit_unsupported: 'errors.edit_unsupported',
  edit_in_progress: 'errors.edit_in_progress',
  [CODE_REQUIRED]: KEY.required,
  [CODE_HOST_NETWORK]: 'edit.validation.port.hostNetwork',
};

const STATE_CODES: ReadonlySet<string> = new Set(['paused', 'restarting', 'removing', 'dead']);

const firstMatch = (table: ReadonlyArray<readonly [RegExp, string]>, path: string) =>
  table.find(([re]) => re.test(path))?.[1];

/**
 * i18n-Key und Parameter für eine Server-Verletzung (Codes nie roh anzeigen).
 * Unbekannte Kombinationen fallen auf `form.invalid` zurück.
 */
export function violationMessage(v: EditViolation): { key: string; params?: Record<string, string | number> } {
  const path = v.path ?? '';
  switch (v.code) {
    case 'invalid_value':
      return { key: firstMatch(INVALID_KEYS, path) ?? KEY.invalid };
    case 'too_many': {
      const root = path.replace(/\[.*$/s, '');
      if (path.endsWith('.aliases')) return { key: 'edit.validation.alias.max', params: { max: EDIT_LIMITS.aliases } };
      const max = LIST_MAX[root];
      return max === undefined ? { key: KEY.tooMany } : { key: KEY.tooMany, params: { max } };
    }
    case 'too_long':
      if (path.startsWith('env.')) return { key: 'edit.validation.env.valueTooLong' };
      if (path === 'env') return { key: 'edit.validation.env.total' };
      if (path.startsWith('labels.')) return { key: 'edit.validation.label.value' };
      if (/^(command|entrypoint)\[/.test(path)) return { key: 'edit.validation.arg.tooLong' };
      if (path === 'command' || path === 'entrypoint') return { key: 'edit.validation.args.total' };
      return { key: KEY.tooLong };
    case 'duplicate': {
      const key = firstMatch(DUPLICATE_KEYS, path) ?? KEY.invalid;
      return key === 'edit.validation.env.duplicate' ? { key, params: { name: path.slice(4) } } : { key };
    }
    default:
      if (Object.hasOwn(CODE_KEYS, v.code)) return { key: CODE_KEYS[v.code] };
      // normalize.go: state_<paused|restarting|removing|dead>; künftige Zustände → generisch.
      if (v.code.startsWith('state_')) {
        const state = v.code.slice(6);
        return { key: STATE_CODES.has(state) ? `edit.validation.state.${state}` : 'edit.validation.state.generic' };
      }
      return { key: KEY.invalid };
  }
}
