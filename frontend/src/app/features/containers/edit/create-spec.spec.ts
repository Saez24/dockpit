import { duplicateBlockers, emptyCreateSpec, suggestName, toDuplicateSpec } from './create-spec';
import { fullSpec, nullSpec } from './edit-spec.fixtures';
import { toFormModel, toSpec } from './edit-spec.mapper';
import { validateEditModel } from './edit-spec.validators';

const ANON = 'a'.repeat(64);

function template() {
  const s = fullSpec();
  s.name = 'jellyfin';
  s.hostname = 'media';
  s.network = {
    mode: 'custom',
    networks: [
      { name: 'proxy', aliases: ['jf'], ipv4Address: '172.20.0.5', ipv6Address: 'fd00::5', macAddress: '02:42:ac:14:00:05' },
      { name: 'media', aliases: null, ipv4Address: '', ipv6Address: '', macAddress: '' },
    ],
  };
  s.ports = [
    { containerPort: 8096, protocol: 'tcp', hostIp: '127.0.0.1', hostPort: 8096 },
    { containerPort: 7359, protocol: 'udp', hostIp: '', hostPort: 0 },
  ];
  s.labels = {
    'com.docker.compose.project': 'media',
    'COM.DOCKER.COMPOSE.service': 'jf',
    'io.dockpit.edit.job': 'job',
    'Io.Dockpit.x': 'y',
    'com.docker.other': 'bleibt',
    'traefik.enable': 'true',
    'org.opencontainers.image.title': 'Jellyfin',
  };
  s.mounts = [
    { type: 'bind', source: '/srv/media', target: '/media', readOnly: true, tmpfsSizeBytes: 0, tmpfsMode: 0 },
    { type: 'volume', source: 'jf-config', target: '/config', readOnly: false, tmpfsSizeBytes: 0, tmpfsMode: 0 },
    { type: 'volume', source: ANON, target: '/cache', readOnly: false, tmpfsSizeBytes: 0, tmpfsMode: 0 },
    { type: 'volume', source: 'A'.repeat(64), target: '/upper', readOnly: false, tmpfsSizeBytes: 0, tmpfsMode: 0 },
  ];
  return s;
}

describe('emptyCreateSpec', () => {
  it('leerer Name und Image, sonst sinnvolle Standards ohne Client-Fehler außer den Pflichtfeldern', () => {
    const s = emptyCreateSpec();
    expect(s.name).toBe('');
    expect(s.image).toBe('');
    expect(s.network).toEqual({ mode: 'bridge', networks: null });
    expect(s.restartPolicy.name).toBe('unless-stopped');
    expect(s.env).toBeNull();
    expect(s.labels).toBeNull();
    const issues = validateEditModel(toFormModel(s), s, { originalLabels: null }).filter((i) => i.severity === 'error');
    expect(issues.map((i) => i.path)).toEqual(['name', 'image']);
    const filled = { ...s, name: 'neu', image: 'nginx:1.27' };
    expect(validateEditModel(toFormModel(filled), filled, { originalLabels: null })).toEqual([]);
  });

  it('Round-trip über das Formularmodell bleibt gleich', () => {
    const s = emptyCreateSpec();
    expect(toSpec(toFormModel(s), s)).toEqual(s);
  });

  it('liefert jedes Mal ein neues Objekt', () => {
    const a = emptyCreateSpec();
    a.network.mode = 'host';
    expect(emptyCreateSpec().network.mode).toBe('bridge');
  });
});

describe('toDuplicateSpec', () => {
  it('leert Name und Hostname', () => {
    const s = toDuplicateSpec(template());
    expect(s.name).toBe('');
    expect(s.hostname).toBeNull();
  });

  it('leert feste IPs und MAC je Netzwerk, behält Name und Aliase', () => {
    expect(toDuplicateSpec(template()).network).toEqual({
      mode: 'custom',
      networks: [
        { name: 'proxy', aliases: ['jf'], ipv4Address: '', ipv6Address: '', macAddress: '' },
        { name: 'media', aliases: null, ipv4Address: '', ipv6Address: '', macAddress: '' },
      ],
    });
  });

  it('Host-Ports werden zufällig (0), Host-IP und Container-Port bleiben', () => {
    expect(toDuplicateSpec(template()).ports).toEqual([
      { containerPort: 8096, protocol: 'tcp', hostIp: '127.0.0.1', hostPort: 0 },
      { containerPort: 7359, protocol: 'udp', hostIp: '', hostPort: 0 },
    ]);
  });

  it('entfernt com.docker.compose.* und io.dockpit.* ohne Rücksicht auf Groß-/Kleinschreibung, sonst bleibt alles', () => {
    expect(toDuplicateSpec(template()).labels).toEqual({
      'com.docker.other': 'bleibt',
      'traefik.enable': 'true',
      'org.opencontainers.image.title': 'Jellyfin',
    });
  });

  it('übrige com.docker.*-Labels meldet der Client vorab als reserviert', () => {
    const s = toDuplicateSpec(template());
    s.name = 'jellyfin-2';
    const issues = validateEditModel(toFormModel(s), s, { originalLabels: null });
    expect(issues.filter((i) => i.code === 'label_reserved').map((i) => i.path)).toEqual(['labels.com.docker.other']);
  });

  it('entfernt anonyme Volumes (64 hex, klein), behält Binds, benannte Volumes und andere Quellen', () => {
    expect(toDuplicateSpec(template()).mounts!.map((m) => m.target)).toEqual(['/media', '/config', '/upper']);
  });

  it('null bleibt null (Wert aus dem Image), Image, Env und Caps bleiben', () => {
    const t = nullSpec();
    const s = toDuplicateSpec(t);
    expect(s.labels).toBeNull();
    expect(s.ports).toBeNull();
    expect(s.mounts).toBeNull();
    expect(s.network.networks).toBeNull();
    const full = template();
    const d = toDuplicateSpec(full);
    expect(d.image).toBe(full.image);
    expect(d.env).toEqual(full.env);
    expect(d.capAdd).toEqual(full.capAdd);
    expect(d.devices).toEqual(full.devices);
  });

  it('ändert die Vorlage nicht', () => {
    const t = template();
    const before = structuredClone(t);
    toDuplicateSpec(t);
    expect(t).toEqual(before);
  });
});

describe('suggestName', () => {
  it('<name>-2, dann die nächste freie Zahl', () => {
    expect(suggestName('jellyfin')).toBe('jellyfin-2');
    expect(suggestName('jellyfin', ['jellyfin', 'jellyfin-2', '/jellyfin-3'])).toBe('jellyfin-4');
  });

  it('vorhandene Endung -N wird hochgezählt', () => {
    expect(suggestName('web-2')).toBe('web-3');
    expect(suggestName('/web-9', ['web-10'])).toBe('web-11');
  });

  it('bleibt bei höchstens 63 Zeichen', () => {
    const name = suggestName('a'.repeat(63));
    expect(name).toBe(`${'a'.repeat(61)}-2`);
    expect(name.length).toBe(63);
  });

  it('nie mit -dockpit-bak-; leer ohne Vorlage', () => {
    expect(suggestName('web-dockpit-bak-0123abcd')).toBe('');
    expect(suggestName('web-DOCKPIT-BAK-x')).toBe('');
    expect(suggestName('')).toBe('');
  });
});

describe('duplicateBlockers', () => {
  it('Zustände und laufende Bearbeitung blockieren nicht, Compose, Swarm und Policy schon', () => {
    expect(duplicateBlockers([{ code: 'state_paused' }, { code: 'edit_in_progress' }])).toEqual([]);
    expect(duplicateBlockers([
      { code: 'state_restarting' },
      { code: 'compose_managed', project: 'media' },
      { code: 'swarm_managed' },
      { code: 'privileged', path: 'HostConfig.Privileged' },
    ]).map((v) => v.code)).toEqual(['compose_managed', 'swarm_managed', 'privileged']);
    expect(duplicateBlockers(null)).toEqual([]);
  });
});
