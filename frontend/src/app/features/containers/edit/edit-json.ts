/**
 * Grobe Formprüfung des JSON-Expertenmodus (Spec §8): Objekt, nur bekannte
 * `EditSpec`-Schlüssel, alle Schlüssel vorhanden, Typen je Feld. Erst danach
 * darf der Text zurück ins Formular. Werte prüft `validateEditSpec`, maßgeblich
 * bleibt der Server (strikte Dekodierung, doppelte Schlüssel).
 */
import type { EditSpec } from '../../../core/api/edit-spec';

type Shape =
  | 'string'
  | 'number'
  | 'boolean'
  | { nullable: Shape }
  | { array: Shape }
  | { object: Readonly<Record<string, Shape>> }
  | { record: 'string' };

const str: Shape = 'string';
const num: Shape = 'number';
const bool: Shape = 'boolean';
const nullable = (s: Shape): Shape => ({ nullable: s });
const arr = (s: Shape): Shape => ({ array: s });
const obj = (o: Record<string, Shape>): Shape => ({ object: o });
const strings = nullable(arr(str));

/** Spiegelt `EditSpec` (`core/api/edit-spec.ts`, Backend `spec.go`). */
const SPEC_SHAPE = {
  name: str,
  image: str,
  command: strings,
  entrypoint: strings,
  workingDir: nullable(str),
  user: nullable(str),
  hostname: nullable(str),
  env: nullable(arr(obj({ name: str, value: str }))),
  labels: nullable({ record: 'string' }),
  ports: nullable(arr(obj({ containerPort: num, protocol: str, hostIp: str, hostPort: num }))),
  publishAllPorts: bool,
  network: obj({
    mode: str,
    networks: nullable(arr(obj({ name: str, aliases: strings, ipv4Address: str, ipv6Address: str, macAddress: str }))),
  }),
  mounts: nullable(arr(obj({ type: str, source: str, target: str, readOnly: bool, tmpfsSizeBytes: num, tmpfsMode: num }))),
  devices: nullable(arr(obj({ path: str, permissions: str }))),
  restartPolicy: obj({ name: str, maximumRetryCount: num }),
  resources: obj({
    memoryBytes: num, memoryReservationBytes: num, memorySwapBytes: num, nanoCpus: num,
    cpuShares: num, cpusetCpus: str, pidsLimit: num,
  }),
  logging: obj({ driver: str, maxSize: str, maxFile: num }),
  healthcheck: nullable(obj({
    test: strings, intervalNs: num, timeoutNs: num, startPeriodNs: num, startIntervalNs: num, retries: num,
  })),
  stopSignal: nullable(str),
  stopTimeoutSeconds: nullable(num),
  init: bool,
  readOnlyRootfs: bool,
  tty: bool,
  openStdin: bool,
  capAdd: strings,
  capDrop: strings,
  securityOpt: strings,
  extraHosts: nullable(arr(obj({ host: str, ip: str }))),
  dns: strings,
  dnsSearch: strings,
  dnsOptions: strings,
  shmSizeBytes: num,
  ulimits: nullable(arr(obj({ name: str, soft: num, hard: num }))),
  groupAdd: strings,
} as const satisfies Record<keyof EditSpec, Shape>;

export type SpecJsonResult =
  | { ok: true; spec: EditSpec }
  | { ok: false; reason: 'parse' }
  /** Pfade unbekannter Schlüssel, z. B. `imag`, `resources.foo`. */
  | { ok: false; reason: 'unknown'; keys: string[] }
  /** Pfade fehlender Schlüssel bzw. falscher Typen, z. B. `tty`, `ports[0].hostPort`. */
  | { ok: false; reason: 'type'; keys: string[] };

const isObject = (v: unknown): v is Record<string, unknown> => v !== null && typeof v === 'object' && !Array.isArray(v);

function walk(value: unknown, shape: Shape, path: string, unknown: string[], wrong: string[]): void {
  if (typeof shape === 'string') {
    // NaN/Infinity gibt es in JSON nicht; ganze Zahlen prüft validateEditSpec.
    if (typeof value !== shape) wrong.push(path);
    return;
  }
  if ('nullable' in shape) {
    if (value !== null) walk(value, shape.nullable, path, unknown, wrong);
    return;
  }
  if ('array' in shape) {
    if (!Array.isArray(value)) return void wrong.push(path);
    value.forEach((item, i) => walk(item, shape.array, `${path}[${i}]`, unknown, wrong));
    return;
  }
  if ('record' in shape) {
    if (!isObject(value)) return void wrong.push(path);
    for (const [k, v] of Object.entries(value)) if (typeof v !== 'string') wrong.push(`${path}.${k}`);
    return;
  }
  if (!isObject(value)) return void wrong.push(path);
  const at = (k: string) => (path ? `${path}.${k}` : k);
  for (const k of Object.keys(value)) if (!Object.hasOwn(shape.object, k)) unknown.push(at(k));
  for (const [k, s] of Object.entries(shape.object)) {
    if (!Object.hasOwn(value, k)) wrong.push(at(k));
    else walk(value[k], s, at(k), unknown, wrong);
  }
}

/** JSON-Text → `EditSpec`, sofern Form und Typen passen. Unbekannte Schlüssel gehen vor Typfehlern. */
export function parseSpecJson(text: string): SpecJsonResult {
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    return { ok: false, reason: 'parse' };
  }
  // Kein Objekt (Array, Zahl, null): keine Schlüssel zu nennen, gilt als ungültiges JSON.
  if (!isObject(value)) return { ok: false, reason: 'parse' };
  const unknown: string[] = [];
  const wrong: string[] = [];
  walk(value, obj(SPEC_SHAPE), '', unknown, wrong);
  if (unknown.length) return { ok: false, reason: 'unknown', keys: unknown };
  if (wrong.length) return { ok: false, reason: 'type', keys: wrong };
  return { ok: true, spec: value as unknown as EditSpec };
}
