/**
 * Anlegen und Duplizieren (docs/specs/container-create.md §7): reine, deterministische
 * Funktionen ohne Angular-Abhängigkeit. Die Sicherheit liegt im Helper (leere Baseline);
 * hier geht es nur um einen sinnvollen Entwurf und um Komfort.
 */
import type { EditSpec, EditViolation } from '../../../core/api/edit-spec';

/** Reserviert für Sicherungscontainer, an beliebiger Stelle, ohne Groß-/Kleinschreibung (K-1). */
export const BACKUP_MARKER = /-dockpit-bak-/i;

/** Docker-Namensform wie `spec.go` (`reName`): höchstens 63 Zeichen. */
const NAME = /^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,62}$/;
const MAX_NAME = 63;

/** Labels, die der Mapper beim Duplizieren entfernt (Präfix, ohne Groß-/Kleinschreibung). */
const DROPPED_LABEL_PREFIXES = ['com.docker.compose.', 'io.dockpit.'];

/** Anonymes Volume der Vorlage: Quelle ist eine 64-stellige Hex-ID. */
const ANONYMOUS_VOLUME = /^[a-f0-9]{64}$/;

/**
 * Leerer Entwurf für „Container anlegen“: Listen und Tristate-Felder auf „Wert aus dem Image“
 * (`null`), Bridge-Netzwerk, Neustart „Außer bei manuellem Stopp“, Logs als json-file.
 */
export function emptyCreateSpec(): EditSpec {
  return {
    name: '',
    image: '',
    command: null,
    entrypoint: null,
    workingDir: null,
    user: null,
    hostname: null,
    env: null,
    labels: null,
    ports: null,
    publishAllPorts: false,
    network: { mode: 'bridge', networks: null },
    mounts: null,
    devices: null,
    restartPolicy: { name: 'unless-stopped', maximumRetryCount: 0 },
    resources: {
      memoryBytes: 0, memoryReservationBytes: 0, memorySwapBytes: 0, nanoCpus: 0, cpuShares: 0, cpusetCpus: '', pidsLimit: 0,
    },
    logging: { driver: 'json-file', maxSize: '', maxFile: 0 },
    healthcheck: null,
    stopSignal: null,
    stopTimeoutSeconds: null,
    init: false,
    readOnlyRootfs: false,
    tty: false,
    openStdin: false,
    capAdd: null,
    capDrop: null,
    securityOpt: null,
    extraHosts: null,
    dns: null,
    dnsSearch: null,
    dnsOptions: null,
    shmSizeBytes: 0,
    ulimits: null,
    groupAdd: null,
  };
}

function droppedLabel(key: string): boolean {
  const k = key.toLowerCase();
  return DROPPED_LABEL_PREFIXES.some((p) => k.startsWith(p));
}

/**
 * Create-Entwurf aus dem Spec der Vorlage (§7 Punkt 3). Leert Name, Hostname, feste IPs und
 * MAC je Netzwerk sowie Host-Ports (zufälliger Port, Host-IP bleibt); entfernt Compose- und
 * Dockpit-Labels und anonyme Volumes. Alles andere bleibt; die Vorschau warnt bei geteilten
 * Volumes und Binds. Die Vorlage bleibt unverändert.
 */
export function toDuplicateSpec(template: EditSpec): EditSpec {
  const s = structuredClone(template);
  s.name = '';
  s.hostname = null;
  if (s.network.networks) {
    s.network.networks = s.network.networks.map((n) => ({ ...n, ipv4Address: '', ipv6Address: '', macAddress: '' }));
  }
  if (s.ports) s.ports = s.ports.map((p) => ({ ...p, hostPort: 0 }));
  if (s.labels) {
    s.labels = Object.fromEntries(Object.entries(s.labels).filter(([key]) => !droppedLabel(key)));
  }
  if (s.mounts) {
    s.mounts = s.mounts.filter((m) => !(m.type === 'volume' && ANONYMOUS_VOLUME.test(m.source)));
  }
  return s;
}

/**
 * Namensvorschlag für die Kopie: `<name>-2`, `-3` … (bzw. die nächste Zahl nach einer
 * vorhandenen Endung `-N`), nicht in `taken`, gültige Form, nie mit `-dockpit-bak-`.
 * `''`, wenn sich kein Vorschlag bilden lässt.
 */
export function suggestName(template: string, taken: Iterable<string> = []): string {
  const base = template.replace(/^\//, '');
  if (!base || BACKUP_MARKER.test(base)) return '';
  const used = new Set([...taken].map((n) => n.replace(/^\//, '')));
  const numbered = /^(.+)-(\d{1,6})$/.exec(base);
  const stem = numbered ? numbered[1] : base;
  let n = numbered ? Number(numbered[2]) + 1 : 2;
  for (let tries = 0; tries < 1000; tries++, n++) {
    const suffix = `-${n}`;
    const name = stem.slice(0, MAX_NAME - suffix.length) + suffix;
    if (NAME.test(name) && !BACKUP_MARKER.test(name) && !used.has(name)) return name;
  }
  return '';
}

/**
 * Gründe, eine Vorlage nicht zu duplizieren (§7 Punkt 2): alle Befunde der Inspektion außer
 * Zuständen (`state_*`) und einer laufenden Bearbeitung; also auch `compose_managed` und
 * `swarm_managed`.
 */
export function duplicateBlockers(violations: readonly EditViolation[] | null | undefined): EditViolation[] {
  return (violations ?? []).filter((v) => !v.code.startsWith('state_') && v.code !== 'edit_in_progress');
}
