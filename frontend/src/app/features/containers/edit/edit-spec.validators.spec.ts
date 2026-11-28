import type { EditSpec, Port } from '../../../core/api/edit-spec';
import { GiB, MiB, fullSpec, nullSpec } from './edit-spec.fixtures';
import { newLabelRow, toFormModel } from './edit-spec.mapper';
import {
  EDIT_LIMITS,
  type EditValidateContext,
  formatAddr,
  hasErrors,
  issueTarget,
  parseAddr,
  removedLabelMessage,
  validateEditModel,
  validateEditSpec,
  violationMessage,
} from './edit-spec.validators';

/** Gültiger Ausgangs-Spec: fullSpec ohne den npipe-Mount. */
function validSpec(): EditSpec {
  const s = fullSpec();
  s.mounts = s.mounts!.filter((m) => m.type !== 'npipe');
  return s;
}

/** `code@path` aller Fehler nach einer Änderung am gültigen Spec. */
function check(mutate: (s: EditSpec) => void, ctx?: EditValidateContext, base: () => EditSpec = validSpec): string[] {
  const s = base();
  const originalLabels = base().labels;
  mutate(s);
  return validateEditSpec(s, { originalLabels, ...ctx }).map((i) => `${i.code}@${i.path}`);
}

const ok = (mutate: (s: EditSpec) => void, ctx?: EditValidateContext) => expect(check(mutate, ctx)).toEqual([]);
const bad = (mutate: (s: EditSpec) => void, expected: string, ctx?: EditValidateContext) =>
  expect(check(mutate, ctx)).toContain(expected);

/** Prüft gegen die Labels des gültigen Ausgangs-Specs als Original. */
const vs = (spec: EditSpec) => validateEditSpec(spec, { originalLabels: validSpec().labels });

const repeat = (n: number, ch = 'a') => ch.repeat(n);

describe('edit-spec.validators baseline', () => {
  it('accepts the valid fixtures', () => {
    expect(vs(validSpec())).toEqual([]);
    expect(vs(nullSpec())).toEqual([]);
  });

  it('every issue carries an i18n key, never a raw code', () => {
    const s = fullSpec();
    s.name = '';
    s.env!.push({ name: 'TZ', value: 'x' });
    for (const i of vs(s)) expect(i.messageKey).toMatch(/^(form|edit\.validation|errors)\./);
  });
});

describe('edit-spec.validators basics', () => {
  it('name: required, reName 2–63, backup suffix (spec.go:424)', () => {
    bad((s) => (s.name = ''), 'required@name');
    bad((s) => (s.name = 'a'), 'invalid_value@name');
    ok((s) => (s.name = 'ab'));
    ok((s) => (s.name = 'a' + repeat(62)));
    bad((s) => (s.name = 'a' + repeat(63)), 'invalid_value@name');
    bad((s) => (s.name = '-web'), 'invalid_value@name');
    const backup = vs({ ...validSpec(), name: 'web-dockpit-bak-0123abcd' });
    expect(backup[0].messageKey).toBe('edit.validation.name.backup');
    // Wie der Server (K-1): an beliebiger Stelle, ohne Groß-/Kleinschreibung.
    for (const name of ['a-dockpit-bak-b', 'web-DOCKPIT-BAK-x', 'x-Dockpit-Bak-']) {
      expect(vs({ ...validSpec(), name })[0]?.messageKey, name).toBe('edit.validation.name.backup');
    }
    ok((s) => (s.name = 'dockpit-bak'));
  });

  it('image: reference grammar and 255-byte limit', () => {
    ok((s) => (s.image = 'registry.local:5000/team/app:1.0@sha256:' + repeat(64, 'f')));
    ok((s) => (s.image = 'sha256:' + repeat(64, 'a')));
    bad((s) => (s.image = 'Nginx'), 'invalid_value@image');
    bad((s) => (s.image = ''), 'required@image');
    ok((s) => (s.image = repeat(255)));
    bad((s) => (s.image = repeat(256)), 'invalid_value@image');
  });

  it('command/entrypoint: per-arg 4 KiB, 64 KiB total, 256 entries, no control chars', () => {
    ok((s) => (s.command = [repeat(4096)]));
    bad((s) => (s.command = ['x', repeat(4097)]), 'too_long@command[1]');
    bad((s) => (s.entrypoint = ['a\u0001']), 'invalid_value@entrypoint[0]');
    ok((s) => (s.command = ['a\tb']));
    bad((s) => (s.command = Array.from({ length: 17 }, () => repeat(4000))), 'too_long@command');
    ok((s) => (s.command = Array.from({ length: 256 }, () => 'x')));
    bad((s) => (s.command = Array.from({ length: 257 }, () => 'x')), 'too_many@command');
  });

  it('workingDir must be clean and absolute; user matches reUser', () => {
    ok((s) => (s.workingDir = '/'));
    for (const p of ['app', '/app/', '/a//b', '/a/./b', '/a/../b', '/a\tb']) {
      bad((s) => (s.workingDir = p), 'invalid_value@workingDir');
    }
    bad((s) => (s.workingDir = '/' + repeat(1024)), 'invalid_value@workingDir');
    ok((s) => (s.user = 'www-data'));
    ok((s) => (s.user = '1000:1000'));
    bad((s) => (s.user = 'a:b:c'), 'invalid_value@user');
  });

  it('hostname: format first, then forbidden with host network (spec.go:367-373)', () => {
    bad((s) => (s.hostname = '-bad'), 'invalid_value@hostname');
    const host = (s: EditSpec) => {
      s.network = { mode: 'host', networks: [] };
      s.ports = null;
      s.publishAllPorts = false;
    };
    const issues = vs((() => { const s = validSpec(); host(s); return s; })());
    expect(issues).toEqual([
      expect.objectContaining({ path: 'hostname', code: 'invalid_value', severity: 'error', messageKey: 'edit.validation.hostname.hostNetwork' }),
    ]);
    ok((s) => { host(s); s.hostname = null; });
  });

  it('ports with host network are a hint, not an error', () => {
    const s = validSpec();
    s.network = { mode: 'host', networks: [] };
    s.hostname = null;
    const issues = vs(s);
    expect(issues).toEqual([
      expect.objectContaining({ path: 'ports', code: 'host_network', severity: 'hint', messageKey: 'edit.validation.port.hostNetwork' }),
    ]);
    expect(hasErrors(issues)).toBe(false);
  });

  it('stop signal and timeout 0–300', () => {
    bad((s) => (s.stopSignal = 'TERM'), 'invalid_value@stopSignal');
    ok((s) => (s.stopSignal = 'SIGRTMIN+3'));
    ok((s) => (s.stopTimeoutSeconds = 300));
    bad((s) => (s.stopTimeoutSeconds = 301), 'invalid_value@stopTimeoutSeconds');
    bad((s) => (s.stopTimeoutSeconds = -1), 'invalid_value@stopTimeoutSeconds');
    const model = toFormModel(validSpec());
    model.stopTimeoutSeconds.value = null;
    expect(validateEditModel(model, validSpec()).map((i) => i.code)).toEqual(['required']);
  });
});

describe('edit-spec.validators env and labels', () => {
  it('duplicate env name → env.<NAME> on the second row', () => {
    const s = validSpec();
    s.env!.push({ name: 'TZ', value: 'UTC' });
    const model = toFormModel(s);
    const dup = validateEditModel(model, s);
    expect(dup).toEqual([expect.objectContaining({ path: 'env.TZ', code: 'duplicate', rowId: model.env[3].rowId, field: 'name' })]);
  });

  it('invalid env name is reported on the list path with the row id', () => {
    const s = validSpec();
    s.env!.push({ name: '1X', value: '' });
    const model = toFormModel(s);
    expect(validateEditModel(model, s)).toEqual([
      expect.objectContaining({ path: 'env', code: 'invalid_value', rowId: model.env[3].rowId, messageKey: 'edit.validation.env.name' }),
    ]);
    bad((x) => x.env!.push({ name: '', value: '' }), 'required@env');
  });

  it('env value: 32 KiB per value (bytes), newline ok, control chars not', () => {
    ok((s) => (s.env = [{ name: 'A', value: repeat(32 * 1024) }]));
    bad((s) => (s.env = [{ name: 'A', value: repeat(32 * 1024 + 1) }]), 'too_long@env.A');
    bad((s) => (s.env = [{ name: 'A', value: 'ä'.repeat(16 * 1024 + 1) }]), 'too_long@env.A');
    ok((s) => (s.env = [{ name: 'A', value: 'line1\nline2\tx' }]));
    bad((s) => (s.env = [{ name: 'A', value: 'a\rb' }]), 'invalid_value@env.A');
    bad((s) => (s.env = [{ name: 'A', value: '�' }]), 'invalid_value@env.A');
  });

  it('env: 128 KiB total and 256 entries', () => {
    const big = (n: number) => Array.from({ length: n }, (_, i) => ({ name: `V${i}`, value: repeat(30 * 1024) }));
    bad((s) => (s.env = big(5)), 'too_long@env');
    ok((s) => (s.env = Array.from({ length: 256 }, (_, i) => ({ name: `V${i}`, value: '' }))));
    expect(check((s) => (s.env = Array.from({ length: 257 }, (_, i) => ({ name: `V${i}`, value: '' }))))).toEqual(['too_many@env']);
  });

  it('labels: key format, duplicate keys (client only), 4 KiB value', () => {
    bad((s) => (s.labels = { '-x': '' }), 'invalid_value@labels');
    ok((s) => (s.labels = { 'a.b/c-d_e': repeat(4096) }));
    bad((s) => (s.labels = { a: repeat(4097) }), 'too_long@labels.a');
    const s = validSpec();
    const model = toFormModel(s);
    model.labels.push({ ...newLabelRow(), key: 'app.name', value: 'x' });
    expect(validateEditModel(model, s).map((i) => `${i.code}@${i.path}`)).toEqual(['duplicate@labels.app.name']);
  });

  it('reserved prefixes: new or changed keys blocked, unchanged allowed (case-insensitive)', () => {
    ok(() => undefined); // fixture already has an unchanged com.docker.* label
    bad((s) => (s.labels = { ...s.labels, 'io.dockpit.x': '1' }), 'label_reserved@labels.io.dockpit.x');
    bad((s) => (s.labels = { ...s.labels, 'com.docker.compose.x': 'changed' }), 'label_reserved@labels.com.docker.compose.x');
    bad((s) => (s.labels = { 'COM.DOCKER.x': '1' }), 'label_reserved@labels.COM.DOCKER.x');
    expect(check(() => undefined, { originalLabels: null })).toEqual(['label_reserved@labels.com.docker.compose.x']);
  });
});

describe('edit-spec.validators ports and network', () => {
  it('uses the server path ports[<cp>/<proto>]', () => {
    bad((s) => (s.ports![0].hostPort = 65536), 'invalid_value@ports[8096/tcp]');
    ok((s) => (s.ports![0].hostPort = 65535));
    bad((s) => (s.ports![0].containerPort = 0), 'invalid_value@ports');
    bad((s) => (s.ports![0].containerPort = 65536), 'invalid_value@ports');
    bad((s) => (s.ports![0].protocol = 'icmp'), 'invalid_value@ports');
    bad((s) => (s.ports![0].containerPort = 1.5), 'invalid_value@ports');
  });

  it('host IP must be the canonical netip form without zone', () => {
    for (const ip of ['0.0.0.0', '::', '::1', '2001:db8::1', '::ffff:1.2.3.4', '2001:db8:0:1:1:1:1:1']) {
      ok((s) => (s.ports![0].hostIp = ip));
    }
    for (const ip of ['01.2.3.4', '256.1.1.1', '0:0::1', '2001:DB8::1', 'fe80::1%eth0', '::ffff:0102:0304', 'x', '1:2:3:4:5:6:7:8:9', '1::2::3', '1:2:3:4:5:6:7::8']) {
      bad((s) => (s.ports![0].hostIp = ip), 'invalid_value@ports[8096/tcp]');
    }
  });

  it('formats IPv6 like Go (longest zero run, first on tie)', () => {
    expect(formatAddr(parseAddr('1:0:0:2:0:0:0:3')!)).toBe('1:0:0:2::3');
    expect(formatAddr(parseAddr('1:0:0:2:0:0:3:4')!)).toBe('1::2:0:0:3:4');
    expect(formatAddr(parseAddr('1:0:2:3:4:5:6:7')!)).toBe('1:0:2:3:4:5:6:7');
    expect(formatAddr(parseAddr('::ffff:10.0.0.1%eth0')!)).toBe('::ffff:10.0.0.1%eth0');
  });

  it('duplicate host port per protocol regardless of host IP (spec.go:587)', () => {
    const add = (s: EditSpec, p: Partial<Port>) =>
      s.ports!.push({ containerPort: 9000, protocol: 'tcp', hostIp: '', hostPort: 8096, ...p });
    bad((s) => add(s, { hostIp: '127.0.0.1' }), 'duplicate@ports[9000/tcp]');
    ok((s) => add(s, { protocol: 'udp', containerPort: 9000 }));
    ok((s) => add(s, { hostPort: 0 }));
    expect(check((s) => s.ports!.push({ ...s.ports![1] }))).toEqual(['duplicate@ports[7359/udp]']);
  });

  it('network modes and custom networks', () => {
    bad((s) => (s.network = { mode: 'bridge', networks: [{ name: 'x', aliases: null, ipv4Address: '', ipv6Address: '', macAddress: '' }] }), 'invalid_value@network.networks');
    bad((s) => (s.network.mode = 'container:abc'), 'invalid_value@network.mode');
    expect(vs({ ...validSpec(), network: { mode: 'custom', networks: [] } })[0]).toEqual(
      expect.objectContaining({ code: 'too_many', path: 'network.networks', messageKey: 'edit.validation.network.required' }),
    );
    const net = (name: string) => ({ name, aliases: null, ipv4Address: '', ipv6Address: '', macAddress: '' });
    ok((s) => (s.network.networks = Array.from({ length: 8 }, (_, i) => net(`n${i}`))));
    bad((s) => (s.network.networks = Array.from({ length: 9 }, (_, i) => net(`n${i}`))), 'too_many@network.networks');
    bad((s) => s.network.networks!.push(net('default')), 'invalid_value@network.networks');
    bad((s) => s.network.networks!.push(net('proxy')), 'duplicate@network.networks[proxy]');
  });

  it('network attachment fields use network.networks[<name>].<field>', () => {
    bad((s) => (s.network.networks![0].aliases = ['ok', '-bad']), 'invalid_value@network.networks[proxy].aliases');
    bad((s) => (s.network.networks![0].aliases = Array.from({ length: 17 }, (_, i) => `a${i}`)), 'too_many@network.networks[proxy].aliases');
    bad((s) => (s.network.networks![0].ipv4Address = '172.20.0.010'), 'invalid_value@network.networks[proxy].ipv4Address');
    bad((s) => (s.network.networks![0].ipv4Address = 'fd00::1'), 'invalid_value@network.networks[proxy].ipv4Address');
    ok((s) => (s.network.networks![1].ipv6Address = 'FD00:0::10'));
    bad((s) => (s.network.networks![1].ipv6Address = '::ffff:1.2.3.4'), 'invalid_value@network.networks[media].ipv6Address');
    bad((s) => (s.network.networks![1].ipv6Address = '10.0.0.1'), 'invalid_value@network.networks[media].ipv6Address');
    bad((s) => (s.network.networks![0].macAddress = '01:42:ac:11:00:02'), 'invalid_value@network.networks[proxy].macAddress');
    bad((s) => (s.network.networks![0].macAddress = '02:42:AC:11:00:02'), 'invalid_value@network.networks[proxy].macAddress');
  });
});

describe('edit-spec.validators mounts and devices', () => {
  it('target rules and duplicates (mounts[<target>])', () => {
    bad((s) => (s.mounts![0].target = '/'), 'invalid_value@mounts');
    bad((s) => (s.mounts![0].target = '/a:b'), 'invalid_value@mounts');
    bad((s) => (s.mounts![0].target = ''), 'required@mounts');
    bad((s) => (s.mounts![0].target = '/config'), 'duplicate@mounts[/config]');
  });

  it('bind source form and volume name (mounts[<target>].source)', () => {
    bad((s) => (s.mounts![0].source = '/mnt/a..b'), 'invalid_value@mounts[/media].source');
    bad((s) => (s.mounts![0].source = '/mnt/a,b'), 'invalid_value@mounts[/media].source');
    bad((s) => (s.mounts![0].source = 'relative'), 'invalid_value@mounts[/media].source');
    bad((s) => (s.mounts![1].source = '-vol'), 'invalid_value@mounts[/config].source');
  });

  it('tmpfs size ≤ 16 GiB and mode ≤ 1777', () => {
    ok((s) => (s.mounts![2].tmpfsSizeBytes = 16 * GiB));
    bad((s) => (s.mounts![2].tmpfsSizeBytes = 16 * GiB + 1), 'invalid_value@mounts[/transcode]');
    bad((s) => (s.mounts![2].tmpfsMode = 0o2000), 'invalid_value@mounts[/transcode]');
    const s = validSpec();
    const model = toFormModel(s);
    model.mounts[2].tmpfsMode = '17a';
    expect(validateEditModel(model, s)).toEqual([
      expect.objectContaining({ path: 'mounts[/transcode]', field: 'tmpfsMode', messageKey: 'edit.validation.mount.tmpfsMode' }),
    ]);
  });

  it('forbidden and unknown mount types; tmpfs fields on bind', () => {
    expect(check(() => undefined, undefined, fullSpec)).toEqual(['mount_type_forbidden@mounts[/pipe]']);
    bad((s) => (s.mounts![0].type = 'weird'), 'invalid_value@mounts[/media].type');
    bad((s) => (s.mounts![0].tmpfsMode = 1), 'invalid_value@mounts[/media]');
  });

  it('device shape (policy.go deviceShape), permissions, duplicates, max 16', () => {
    for (const p of ['/dev/dri', '/dev/dri/renderD128', '/dev/dri/card0', '/dev/dri/card9999', '/dev/net/tun']) {
      ok((s) => (s.devices = [{ path: p, permissions: 'r' }]));
    }
    for (const p of ['/dev/sda', '/dev/dri/renderD12345', '/dev/dri/by-path/x', '/dev/dri/']) {
      bad((s) => (s.devices = [{ path: p, permissions: 'rw' }]), 'device_not_allowed@devices');
    }
    bad((s) => (s.devices![0].permissions = 'rwm'), 'device_not_allowed@devices[/dev/dri/renderD128].permissions');
    bad((s) => s.devices!.push({ ...s.devices![0] }), 'duplicate@devices[/dev/dri/renderD128]');
    expect(check((s) => (s.devices = Array.from({ length: 17 }, (_, i) => ({ path: `/dev/dri/card${i}`, permissions: 'r' })))))
      .toEqual(['too_many@devices']);
  });
});

describe('edit-spec.validators restart, resources, logging, healthcheck', () => {
  it('restart retries 0–100 only for on-failure (spec.go:736, stricter than engine_write.go:23)', () => {
    ok((s) => (s.restartPolicy.maximumRetryCount = 100));
    bad((s) => (s.restartPolicy.maximumRetryCount = 101), 'invalid_value@restartPolicy.maximumRetryCount');
    bad((s) => (s.restartPolicy = { name: 'always', maximumRetryCount: 1 }), 'invalid_value@restartPolicy.maximumRetryCount');
    const always = validSpec();
    always.restartPolicy = { name: 'always', maximumRetryCount: 1 };
    expect(vs(always).find((i) => i.path === 'restartPolicy.maximumRetryCount')?.messageKey).toBe('edit.validation.restart.onlyOnFailure');
    ok((s) => (s.restartPolicy = { name: 'unless-stopped', maximumRetryCount: 0 }));
    bad((s) => (s.restartPolicy.name = 'sometimes'), 'invalid_value@restartPolicy.name');
  });

  it('memory 6 MiB – 1 TiB, reservation ≤ limit, swap ≥ limit or -1', () => {
    ok((s) => { s.resources.memoryBytes = 6 * MiB; s.resources.memoryReservationBytes = 0; });
    bad((s) => { s.resources.memoryBytes = 6 * MiB - 1; s.resources.memoryReservationBytes = 0; }, 'invalid_value@resources.memoryBytes');
    ok((s) => { s.resources.memoryBytes = 1024 * GiB; });
    bad((s) => (s.resources.memoryBytes = 1024 * GiB + 1), 'invalid_value@resources.memoryBytes');
    ok((s) => (s.resources.memoryReservationBytes = 2 * GiB));
    const res = vs({ ...validSpec(), resources: { ...validSpec().resources, memoryReservationBytes: 2 * GiB + 1 } });
    expect(res).toEqual([expect.objectContaining({ path: 'resources.memoryReservationBytes', messageKey: 'edit.validation.memory.reservation' })]);
    ok((s) => { s.resources.memoryBytes = 0; s.resources.memorySwapBytes = 0; s.resources.memoryReservationBytes = 4 * GiB; });
    ok((s) => (s.resources.memorySwapBytes = 2 * GiB));
    bad((s) => (s.resources.memorySwapBytes = 2 * GiB - 1), 'invalid_value@resources.memorySwapBytes');
    bad((s) => { s.resources.memoryBytes = 0; s.resources.memoryReservationBytes = 0; s.resources.memorySwapBytes = GiB; }, 'invalid_value@resources.memorySwapBytes');
  });

  it('CPUs bounded by numCpu only when known; shares, cpuset, pids', () => {
    ok((s) => (s.resources.nanoCpus = 4e9), { numCpu: 4 });
    bad((s) => (s.resources.nanoCpus = 4e9 + 1), 'invalid_value@resources.nanoCpus', { numCpu: 4 });
    ok((s) => (s.resources.nanoCpus = 64e9));
    bad((s) => (s.resources.cpuShares = 1), 'invalid_value@resources.cpuShares');
    ok((s) => (s.resources.cpuShares = 262144));
    bad((s) => (s.resources.cpuShares = 262145), 'invalid_value@resources.cpuShares');
    bad((s) => (s.resources.cpusetCpus = '0-3,'), 'invalid_value@resources.cpusetCpus');
    bad((s) => (s.resources.pidsLimit = -2), 'invalid_value@resources.pidsLimit');
    ok((s) => (s.resources.pidsLimit = EDIT_LIMITS.maxPids));
    bad((s) => (s.resources.pidsLimit = EDIT_LIMITS.maxPids + 1), 'invalid_value@resources.pidsLimit');
  });

  it('logging options', () => {
    ok((s) => (s.logging.maxSize = '99999g'));
    bad((s) => (s.logging.maxSize = '100000g'), 'invalid_value@logging.maxSize');
    bad((s) => (s.logging.maxSize = '0m'), 'invalid_value@logging.maxSize');
    ok((s) => (s.logging.maxFile = 100));
    bad((s) => (s.logging.maxFile = 101), 'invalid_value@logging.maxFile');
    bad((s) => (s.logging = { driver: 'none', maxSize: '10m', maxFile: 0 }), 'invalid_value@logging');
    ok((s) => (s.logging = { driver: 'none', maxSize: '', maxFile: 0 }));
    bad((s) => (s.logging.driver = 'syslog'), 'invalid_value@logging.driver');
  });

  it('healthcheck test shapes, durations 1 s – 1 h, retries 0–100', () => {
    const hc = (s: EditSpec) => s.healthcheck!;
    ok((s) => (hc(s).test = ['NONE']));
    ok((s) => (hc(s).test = ['CMD-SHELL', 'true']));
    bad((s) => (hc(s).test = ['CMD-SHELL', 'a', 'b']), 'invalid_value@healthcheck.test');
    bad((s) => (hc(s).test = null), 'invalid_value@healthcheck.test');
    bad((s) => (hc(s).test = ['CMD']), 'required@healthcheck.test');
    bad((s) => (hc(s).test = ['CMD-SHELL', ' ']), 'required@healthcheck.test');
    bad((s) => (hc(s).test = ['CMD', repeat(8 * 1024)]), 'too_long@healthcheck.test');
    ok((s) => (hc(s).intervalNs = 3600e9));
    bad((s) => (hc(s).intervalNs = 3600e9 + 1), 'invalid_value@healthcheck.intervalNs');
    bad((s) => (hc(s).timeoutNs = 0.5e9), 'invalid_value@healthcheck.timeoutNs');
    bad((s) => (hc(s).startIntervalNs = 0.5e9), 'invalid_value@healthcheck.startIntervalNs');
    ok((s) => (hc(s).startIntervalNs = 7200e9));
    bad((s) => (hc(s).retries = 101), 'invalid_value@healthcheck.retries');
  });
});

describe('edit-spec.validators security, dns, ulimits, groups, shm', () => {
  it('capAdd: hard-banned caps, CAP_ prefix, duplicates after normalising', () => {
    bad((s) => s.capAdd!.push('SYS_ADMIN'), 'cap_forbidden@capAdd[SYS_ADMIN]');
    bad((s) => s.capAdd!.push('ALL'), 'cap_forbidden@capAdd[ALL]');
    bad((s) => s.capAdd!.push('CAP_NET_ADMIN'), 'duplicate@capAdd[NET_ADMIN]');
    bad((s) => s.capAdd!.push('net_raw'), 'invalid_value@capAdd');
    ok((s) => (s.capDrop = ['ALL', 'SYS_ADMIN']));
    bad((s) => (s.capDrop = ['CHOWN', 'CAP_CHOWN']), 'duplicate@capDrop[CHOWN]');
    bad((s) => (s.capAdd = Array.from({ length: 42 }, () => 'KILL')), 'too_many@capAdd');
  });

  it('securityOpt allows only no-new-privileges (kept from the original spec)', () => {
    bad((s) => (s.securityOpt = ['seccomp=unconfined']), 'security_opt_forbidden@securityOpt');
    bad((s) => (s.securityOpt = ['no-new-privileges', 'no-new-privileges:true']), 'security_opt_forbidden@securityOpt');
  });

  it('extra hosts, DNS lists (max 8)', () => {
    bad((s) => (s.extraHosts![0].ip = '1.2.3'), 'invalid_value@extraHosts[nas.local]');
    ok((s) => (s.extraHosts![0].ip = '::1'));
    bad((s) => (s.extraHosts![0].host = 'bad_host'), 'invalid_value@extraHosts');
    bad((s) => (s.dns = ['fe80::1%eth0']), 'invalid_value@dns');
    ok((s) => (s.dns = Array.from({ length: 8 }, (_, i) => `10.0.0.${i}`)));
    bad((s) => (s.dns = Array.from({ length: 9 }, (_, i) => `10.0.0.${i}`)), 'too_many@dns');
    bad((s) => (s.dnsSearch = ['-lan']), 'invalid_value@dnsSearch');
    bad((s) => (s.dnsOptions = ['ndots:100']), 'invalid_value@dnsOptions');
  });

  it('shm 1 MiB – 16 GiB', () => {
    ok((s) => (s.shmSizeBytes = MiB));
    bad((s) => (s.shmSizeBytes = MiB - 1), 'invalid_value@shmSizeBytes');
    ok((s) => (s.shmSizeBytes = 16 * GiB));
    bad((s) => (s.shmSizeBytes = 16 * GiB + 1), 'invalid_value@shmSizeBytes');
  });

  it('ulimits nofile ≤ 1048576, nproc ≤ 65535, soft ≤ hard, max 2', () => {
    ok((s) => (s.ulimits = [{ name: 'nofile', soft: 1048576, hard: 1048576 }, { name: 'nproc', soft: 0, hard: 65535 }]));
    bad((s) => (s.ulimits = [{ name: 'nproc', soft: 1, hard: 65536 }]), 'invalid_value@ulimits[nproc]');
    bad((s) => (s.ulimits = [{ name: 'nofile', soft: 2, hard: 1 }]), 'invalid_value@ulimits[nofile]');
    bad((s) => (s.ulimits = [{ name: 'core', soft: 0, hard: 0 }]), 'invalid_value@ulimits');
    bad((s) => s.ulimits!.push({ name: 'nofile', soft: 0, hard: 0 }), 'duplicate@ulimits[nofile]');
    expect(check((s) => (s.ulimits = [1, 2, 3].map(() => ({ name: 'nofile', soft: 0, hard: 0 }))))).toEqual(['too_many@ulimits']);
  });

  it('groupAdd: name or numeric id, no duplicates', () => {
    bad((s) => s.groupAdd!.push('Video'), 'invalid_value@groupAdd');
    bad((s) => s.groupAdd!.push('video'), 'duplicate@groupAdd');
    ok((s) => s.groupAdd!.push('1234567890'));
    bad((s) => s.groupAdd!.push('12345678901'), 'invalid_value@groupAdd');
  });
});

describe('issueTarget (server and client paths → section/row/field)', () => {
  const s = validSpec();
  s.env!.push({ name: 'TZ', value: 'UTC' });
  const model = toFormModel(s);

  it('maps keyed rows and resolves all matching row ids', () => {
    expect(issueTarget({ path: 'env.TZ', code: 'duplicate' }, model)).toEqual({
      section: 'env', list: 'env', rowKey: 'TZ', rowIds: [model.env[0].rowId, model.env[3].rowId], field: 'name',
    });
    expect(issueTarget({ path: 'labels.com.docker.compose.x', code: 'invalid_value' }, model)).toEqual(
      expect.objectContaining({ section: 'labels', rowKey: 'com.docker.compose.x', field: 'value', rowIds: [model.labels[1].rowId] }),
    );
    expect(issueTarget({ path: 'ports[7359/udp]' }, model)).toEqual(
      expect.objectContaining({ section: 'ports', rowKey: '7359/udp', rowIds: [model.ports[1].rowId] }),
    );
  });

  it('maps bracket paths with sub-fields', () => {
    expect(issueTarget({ path: 'mounts[/config].source' }, model)).toEqual(
      expect.objectContaining({ section: 'mounts', rowKey: '/config', field: 'volumeName', rowIds: [model.mounts[1].rowId] }),
    );
    expect(issueTarget({ path: 'mounts[/media].source' }, model).field).toBe('bindSource');
    expect(issueTarget({ path: 'network.networks[proxy].ipv4Address' }, model)).toEqual(
      expect.objectContaining({ section: 'network', list: 'network.networks', rowKey: 'proxy', field: 'ipv4Address' }),
    );
    // network.go: ip_outside_subnet / ip_conflict landen am Adressfeld der Netzwerkzeile.
    expect(issueTarget({ code: 'ip_outside_subnet', path: 'network.networks[media].ipv6Address' }, model)).toEqual(
      expect.objectContaining({ section: 'network', rowIds: [model.network.networks[1].rowId], field: 'ipv6Address' }),
    );
    // Neuer Prüfcode: Name in Klammern, nicht Index – löst auf die Zeile mit diesem Namen auf.
    expect(issueTarget({ code: 'ip_requires_subnet', path: 'network.networks[media].ipv4Address' }, model)).toEqual(
      expect.objectContaining({ section: 'network', rowIds: [model.network.networks[1].rowId], field: 'ipv4Address' }),
    );
    expect(issueTarget({ path: 'devices[/dev/dri/renderD128].permissions' }, model).field).toBe('permissions');
    expect(issueTarget({ path: 'capAdd[CHOWN]' }, model)).toEqual(
      expect.objectContaining({ section: 'advanced', group: 'security', rowIds: [model.capAdd[1].rowId] }),
    );
    expect(issueTarget({ path: 'command[1]' }, model).rowIds).toEqual([model.command.rows[1].rowId]);
  });

  it('maps scalar fields to their model path and section', () => {
    expect(issueTarget({ path: 'resources.nanoCpus' })).toEqual({ section: 'advanced', group: 'resources', field: 'resources.cpus' });
    expect(issueTarget({ path: 'restartPolicy.maximumRetryCount' })).toEqual({ section: 'basics', field: 'restartPolicy.maximumRetryCount' });
    expect(issueTarget({ path: 'securityOpt' }).field).toBe('noNewPrivileges');
    expect(issueTarget({ path: 'ports' })).toEqual({ section: 'ports', list: 'ports' });
  });

  it('client issues keep their rowId and field', () => {
    const issue = validateEditModel(model, s).find((i) => i.code === 'duplicate')!;
    expect(issueTarget(issue, model)).toEqual(expect.objectContaining({ rowIds: [model.env[3].rowId], field: 'name' }));
    const tmpfs = issueTarget({ path: 'mounts[/transcode]', rowId: 'r', field: 'tmpfsMode' }, model);
    expect(tmpfs).toEqual(expect.objectContaining({ rowIds: ['r'], field: 'tmpfsMode' }));
  });

  it('unmappable paths go to the overview only', () => {
    expect(issueTarget({ path: 'HostConfig.Privileged' })).toEqual({ section: null });
    expect(issueTarget({})).toEqual({ section: null });
  });
});

describe('issueTarget/removedLabelMessage: Befund zu fehlender Label-Zeile', () => {
  const model = toFormModel(validSpec());

  it.each(['label_reserved', 'label_privileged'])('%s ohne passende Zeile → Liste labels mit removed', (code) => {
    const target = issueTarget({ code, path: 'labels.traefik.enable' }, model);
    expect(target).toEqual({ section: 'labels', list: 'labels', removed: 'traefik.enable' });
  });

  it('Schlüssel mit Punkten und Schrägstrich bleiben vollständig erhalten', () => {
    expect(issueTarget({ code: 'label_reserved', path: 'labels.com.docker.compose.project' }, model).removed)
      .toBe('com.docker.compose.project');
  });

  it('Zuordnung exakt (Docker-Label-Schlüssel sind case-sensitiv): andere Schreibweise = fehlende Zeile', () => {
    expect(issueTarget({ code: 'label_reserved', path: 'labels.COM.DOCKER.compose.x' }, model).removed).toBe('COM.DOCKER.compose.x');
  });

  it('vorhandene Zeile → weiterhin Zeilenziel am Schlüsselfeld', () => {
    const t = issueTarget({ code: 'label_reserved', path: 'labels.com.docker.compose.x' }, model);
    expect(t.removed).toBeUndefined();
    expect(t).toEqual(expect.objectContaining({ list: 'labels', rowKey: 'com.docker.compose.x', rowIds: [model.labels[1].rowId], field: 'key' }));
  });

  it('andere Codes ohne Zeile und Befunde ohne Modell bleiben beim alten Ziel', () => {
    expect(issueTarget({ code: 'invalid_value', path: 'labels.gone' }, model).removed).toBeUndefined();
    expect(issueTarget({ code: 'label_privileged', path: 'labels.traefik.enable' }).removed).toBeUndefined();
    expect(issueTarget({ code: 'label_privileged', path: 'env.traefik.enable' }, model).removed).toBeUndefined();
    // Client-Issue mit rowId gewinnt immer.
    expect(issueTarget({ code: 'label_reserved', path: 'labels.gone', rowId: 'r' }, model).removed).toBeUndefined();
  });

  it('removedLabelMessage: eigener Schlüssel mit {key}, sonst null', () => {
    const target = { section: 'labels' as const, list: 'labels', removed: 'traefik.enable' };
    expect(removedLabelMessage({ code: 'label_privileged' }, target))
      .toEqual({ key: 'edit.validation.label.privilegedRemoved', params: { key: 'traefik.enable' } });
    expect(removedLabelMessage({ code: 'label_reserved' }, target))
      .toEqual({ key: 'edit.validation.label.reservedRemoved', params: { key: 'traefik.enable' } });
    expect(removedLabelMessage({ code: 'invalid_value' }, target)).toBeNull();
    expect(removedLabelMessage({ code: 'toString' }, target)).toBeNull();
    expect(removedLabelMessage({ code: 'label_privileged' }, { section: 'labels', list: 'labels' })).toBeNull();
  });
});

describe('violationMessage (server code → i18n key)', () => {
  it.each([
    [{ code: 'invalid_value', path: 'name' }, 'edit.validation.name.format'],
    [{ code: 'invalid_value', path: 'network.networks[x].macAddress' }, 'edit.validation.mac'],
    [{ code: 'invalid_value', path: 'mounts[/a].source' }, 'edit.validation.mount.source'],
    [{ code: 'invalid_value', path: 'ports[80/tcp]' }, 'edit.validation.port.value'],
    [{ code: 'invalid_value', path: 'env.TZ' }, 'edit.validation.text.invalid'],
    [{ code: 'invalid_value', path: 'command[0]' }, 'edit.validation.text.invalid'],
    [{ code: 'invalid_value', path: 'logging' }, 'edit.validation.logging.none'],
    [{ code: 'invalid_value', path: 'ulimits' }, 'edit.validation.ulimit.name'],
    [{ code: 'invalid_value', path: 'ulimits[nofile]' }, 'edit.validation.ulimit.value'],
    [{ code: 'duplicate', path: 'ulimits[nofile]' }, 'edit.validation.ulimit.duplicate'],
    [{ code: 'duplicate', path: 'groupAdd' }, 'edit.validation.groupAdd.duplicate'],
    [{ code: 'invalid_value', path: 'capDrop' }, 'edit.validation.capability.format'],
    [{ code: 'invalid_value', path: 'HostConfig.Foo' }, 'form.invalid'],
    [{ code: 'too_long', path: 'env.TZ' }, 'edit.validation.env.valueTooLong'],
    [{ code: 'too_long', path: 'command[2]' }, 'edit.validation.arg.tooLong'],
    [{ code: 'duplicate', path: 'mounts[/a]' }, 'edit.validation.mount.targetDuplicate'],
    [{ code: 'label_reserved', path: 'labels.io.dockpit.x' }, 'edit.validation.label.reserved'],
    [{ code: 'label_privileged', path: 'labels.traefik.enable' }, 'edit.validation.label.privileged'],
    [{ code: 'cap_not_allowed', path: 'capAdd[NET_ADMIN]' }, 'edit.validation.capability.notAllowed'],
    [{ code: 'network_host_not_allowed', path: 'network.mode' }, 'edit.validation.hostNetwork'],
    [{ code: 'bind_denied', path: 'mounts[/a]' }, 'edit.validation.mount.bind.denied'],
    [{ code: 'bind_home_dotfile', path: 'mounts[/a]' }, 'edit.validation.mount.bind.homeDotfile'],
    [{ code: 'name_in_use', path: 'name' }, 'edit.validation.name.inUse'],
    [{ code: 'name_reserved', path: 'name' }, 'edit.validation.name.backup'],
    [{ code: 'image_missing', path: 'image' }, 'edit.validation.image.missing'],
    [{ code: 'network_unsupported', path: 'network.networks[x]' }, 'edit.validation.network.unsupported'],
    [{ code: 'mount_type_forbidden', path: 'mounts[/a]' }, 'edit.validation.mount.type'],
    [{ code: 'security_opt_forbidden', path: 'securityOpt' }, 'edit.validation.securityOpt'],
    [{ code: 'swarm_managed' }, 'errors.swarm_managed'],
    [{ code: 'state_paused' }, 'edit.validation.state.paused'],
    [{ code: 'state_dead' }, 'edit.validation.state.dead'],
    [{ code: 'state_frozen' }, 'edit.validation.state.generic'],
    [{ code: 'ip_conflict', path: 'network.networks[x].ipv4Address' }, 'edit.validation.network.ipConflict'],
    [{ code: 'ip_outside_subnet', path: 'network.networks[x].ipv6Address' }, 'edit.validation.network.ipOutsideSubnet'],
    [{ code: 'ip_requires_subnet', path: 'network.networks[x].ipv4Address' }, 'edit.validation.network.noSubnet'],
  ])('%o → %s', (v, key) => {
    expect(violationMessage(v).key).toBe(key);
  });

  it('adds parameters', () => {
    expect(violationMessage({ code: 'too_many', path: 'env' })).toEqual({ key: 'edit.validation.tooMany', params: { max: 256 } });
    expect(violationMessage({ code: 'too_many', path: 'network.networks[a].aliases' }).params).toEqual({ max: 16 });
    expect(violationMessage({ code: 'duplicate', path: 'env.TZ' })).toEqual({ key: 'edit.validation.env.duplicate', params: { name: 'TZ' } });
  });
});
