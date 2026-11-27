/** Test-Fixtures für Mapper- und Validator-Specs (nur in Specs importiert). */
import type { EditSpec } from '../../../core/api/edit-spec';

export const MiB = 1024 ** 2;
export const GiB = 1024 ** 3;

/** Spec mit „Wert aus dem Image“ überall, wo es geht. */
export function nullSpec(): EditSpec {
  return {
    name: 'web',
    image: 'nginx:1.27',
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
    restartPolicy: { name: 'no', maximumRetryCount: 0 },
    resources: {
      memoryBytes: 0, memoryReservationBytes: 0, memorySwapBytes: 0, nanoCpus: 0,
      cpuShares: 0, cpusetCpus: '', pidsLimit: 0,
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

/** Spec mit expliziten Werten, leeren Listen und krummen Einheiten. */
export function fullSpec(): EditSpec {
  return {
    name: 'jellyfin',
    image: 'ghcr.io/linuxserver/jellyfin:10.9',
    command: ['--verbose', ''],
    entrypoint: [],
    workingDir: '/app',
    user: '1000:1000',
    hostname: 'media',
    env: [
      { name: 'TZ', value: 'Europe/Berlin' },
      { name: 'MULTI', value: 'a\nb' },
      { name: 'EMPTY', value: '' },
    ],
    labels: { 'app.name': 'jellyfin', 'com.docker.compose.x': 'y', 'a/b': '' },
    ports: [
      { containerPort: 8096, protocol: 'tcp', hostIp: '', hostPort: 8096 },
      { containerPort: 7359, protocol: 'udp', hostIp: '127.0.0.1', hostPort: 0 },
    ],
    publishAllPorts: true,
    network: {
      mode: 'custom',
      networks: [
        { name: 'proxy', aliases: ['jf'], ipv4Address: '172.20.0.10', ipv6Address: '', macAddress: '02:42:ac:11:00:02' },
        { name: 'media', aliases: null, ipv4Address: '', ipv6Address: 'fd00::10', macAddress: '' },
        { name: 'backup', aliases: [], ipv4Address: '', ipv6Address: '', macAddress: '' },
      ],
    },
    mounts: [
      { type: 'bind', source: '/mnt/user/media', target: '/media', readOnly: true, tmpfsSizeBytes: 0, tmpfsMode: 0 },
      { type: 'volume', source: 'jf-config', target: '/config', readOnly: false, tmpfsSizeBytes: 0, tmpfsMode: 0 },
      { type: 'tmpfs', source: '', target: '/transcode', readOnly: false, tmpfsSizeBytes: 512 * MiB, tmpfsMode: 0o1777 },
      { type: 'tmpfs', source: '', target: '/odd', readOnly: false, tmpfsSizeBytes: 1000, tmpfsMode: 0o755 },
      { type: 'npipe', source: '\\\\.\\pipe\\x', target: '/pipe', readOnly: false, tmpfsSizeBytes: 0, tmpfsMode: 0 },
    ],
    devices: [{ path: '/dev/dri/renderD128', permissions: 'rw' }],
    restartPolicy: { name: 'on-failure', maximumRetryCount: 5 },
    resources: {
      memoryBytes: 2 * GiB,
      memoryReservationBytes: 768 * MiB,
      memorySwapBytes: -1,
      nanoCpus: 1_500_000_000,
      cpuShares: 512,
      cpusetCpus: '0-3,5',
      pidsLimit: -1,
    },
    logging: { driver: 'local', maxSize: '10m', maxFile: 3 },
    healthcheck: {
      test: ['CMD', 'curl', '-f', 'http://localhost:8096/health'],
      intervalNs: 30e9, timeoutNs: 5e9, startPeriodNs: 0, startIntervalNs: 1_500_000_000, retries: 3,
    },
    stopSignal: 'SIGTERM',
    stopTimeoutSeconds: 0,
    init: true,
    readOnlyRootfs: true,
    tty: true,
    openStdin: true,
    capAdd: ['NET_ADMIN', 'CAP_CHOWN'],
    capDrop: ['ALL'],
    securityOpt: ['no-new-privileges:true'],
    extraHosts: [{ host: 'nas.local', ip: 'host-gateway' }],
    dns: [],
    dnsSearch: ['lan'],
    dnsOptions: ['ndots:2'],
    shmSizeBytes: 64 * MiB,
    ulimits: [{ name: 'nofile', soft: 0, hard: 65536 }],
    groupAdd: ['video', '44'],
  };
}
