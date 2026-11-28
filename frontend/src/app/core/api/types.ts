/** API-Typen der Echtzeit-Übersicht – Feldnamen exakt wie docs/API.md. */

export interface Frame {
  t: number;
  dt: number;
  /** Laufzeit seit Systemstart in Sekunden. */
  uptime: number;
  cpu: {
    total: number; user: number; system: number; iowait: number; steal: number;
    /** Last je Thread in %, Index = CPU-Nummer, `-1` = offline. */
    threads: number[];
    freqMHz?: number[];
    load: [number, number, number];
  };
  mem: { totalKB: number; usedKB: number; availKB: number; cachedKB: number; swapTotalKB: number; swapUsedKB: number };
  net: {
    rxBps: number; txBps: number;
    ifaces: { name: string; rxBps: number; txBps: number; physical: boolean; speedMbps?: number }[];
  };
  power: {
    available: boolean; note?: string; totalW?: number; totalSource?: string;
    sources?: { id: string; name: string; kind: 'rapl' | 'hwmon' | 'battery'; watts: number; nested?: boolean; state?: string }[];
  };
  /** `acpiC`: ACPI-Thermalzone ohne Label – nur Ersatz, wenn kein Mainboard-Sensor (`boardC`) da ist. */
  temperatures?: { cpuC?: number; boardC?: number; acpiC?: number };
}

export interface StaticInfo {
  hostname: string; osPrettyName: string; kernel: string;
  cpuModel: string; threads: number; cores: number; packages: number; memTotalKB: number;
  topology: { cpu: number; core: number; package: number; coreType?: 'performance' | 'efficiency' }[];
  boardVendor?: string; boardName?: string; boardVersion?: string;
  biosVendor?: string; biosVersion?: string; biosDate?: string;
}

export interface DiskInfo {
  mount: string; device: string; fsType: string;
  totalBytes: number; usedBytes: number; availBytes: number;
  /** Bei `timeout`/`error` sind alle Größen 0. */
  state: 'ok' | 'timeout' | 'error';
}

export interface DriveInfo {
  device: string;
  model?: string;
  capacityBytes: number;
  usedBytes?: number;
  filesystemBytes?: number;
  smart?: 'passed' | 'failed' | 'unknown';
  temperatureC?: number;
}

export interface DockerSummary { running: number; paused: number; stopped: number; unhealthy: number; total: number }

/** IPAM-Eintrag eines Docker-Netzwerks (`GET /api/docker/networks`); `gateway` optional. */
export interface DockerNetworkIpam {
  subnet: string;
  gateway?: string;
}

/** Docker-Netzwerk aus `GET /api/docker/networks` (docs/API.md). */
export interface DockerNetwork {
  id: string;
  name: string;
  driver: string;
  scope: string;
  internal: boolean;
  attachable: boolean;
  /** Immer ein Array, je Adressfamilie höchstens ein Eintrag üblich. */
  ipam: DockerNetworkIpam[];
  /** `false` für bridge/host/none/default und nicht zulässige Treiber/Scopes: nicht anbieten. */
  editable: boolean;
  /** `editable` und mindestens ein Subnetz: feste Adressen möglich. */
  fixedIpPossible: boolean;
}
