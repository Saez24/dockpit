import type { EditSpec } from '../../../core/api/edit-spec';
import {
  applyReadOnlyDefaults,
  bytesToSize,
  fromNano,
  modeToOctal,
  newEnvRow,
  newMountRow,
  newNetworkRow,
  octalToMode,
  sizeToBytes,
  toFormModel,
  toNano,
  toSpec,
} from './edit-spec.mapper';
import { GiB, MiB, fullSpec, nullSpec } from './edit-spec.fixtures';

const roundTrip = (spec: EditSpec) => toSpec(toFormModel(spec), spec);

describe('edit-spec.mapper round-trip', () => {
  it('keeps a spec of nulls (Wert aus dem Image) unchanged', () => {
    const spec = nullSpec();
    expect(roundTrip(spec)).toStrictEqual(spec);
  });

  it('keeps a spec with values, [] and odd units unchanged', () => {
    const spec = fullSpec();
    expect(roundTrip(spec)).toStrictEqual(spec);
  });

  it('distinguishes null from [] for every nullable list', () => {
    const lists = [
      'command', 'entrypoint', 'env', 'ports', 'mounts', 'devices', 'capAdd', 'capDrop',
      'securityOpt', 'extraHosts', 'dns', 'dnsSearch', 'dnsOptions', 'ulimits', 'groupAdd',
    ] as const;
    for (const key of lists) {
      const empty = { ...nullSpec(), [key]: [] };
      expect(roundTrip(empty)[key], key).toStrictEqual([]);
      expect(roundTrip(nullSpec())[key], key).toBeNull();
    }
    const labels = { ...nullSpec(), labels: {} };
    expect(roundTrip(labels).labels).toStrictEqual({});
    const nets = { ...nullSpec(), network: { mode: 'bridge', networks: [] } };
    expect(roundTrip(nets).network.networks).toStrictEqual([]);
  });

  it('keeps null scalars and nullable objects null', () => {
    const out = roundTrip(nullSpec());
    for (const key of ['workingDir', 'user', 'hostname', 'stopSignal', 'stopTimeoutSeconds', 'healthcheck'] as const) {
      expect(out[key], key).toBeNull();
    }
  });

  it('keeps empty strings distinct from null', () => {
    const spec = { ...nullSpec(), workingDir: '', user: '', hostname: '', stopSignal: '' };
    expect(roundTrip(spec)).toStrictEqual(spec);
  });

  it('preserves unknown fields at the root, in nested objects and in rows', () => {
    const spec = fullSpec() as EditSpec & Record<string, unknown>;
    spec['futureField'] = { a: 1 };
    (spec.resources as unknown as Record<string, unknown>)['cpuQuota'] = 5;
    (spec.network as unknown as Record<string, unknown>)['extra'] = true;
    (spec.env![0] as unknown as Record<string, unknown>)['secret'] = false;
    (spec.mounts![0] as unknown as Record<string, unknown>)['propagation'] = 'rprivate';
    (spec.healthcheck as unknown as Record<string, unknown>)['startTimeoutNs'] = 7;
    expect(roundTrip(spec)).toStrictEqual(spec);
  });

  it('keeps unusual healthcheck tests exactly', () => {
    for (const test of [null, [], ['NONE'], ['NONE', 'x'], ['CMD-SHELL', 'a', 'b'], ['CMD'], ['FOO', 'bar']]) {
      const spec = { ...nullSpec(), healthcheck: { test, intervalNs: 0, timeoutNs: 0, startPeriodNs: 0, startIntervalNs: 0, retries: 0 } };
      expect(roundTrip(spec).healthcheck?.test, JSON.stringify(test)).toStrictEqual(test);
    }
  });

  it('keeps both securityOpt spellings and swap/pids specials', () => {
    for (const securityOpt of [['no-new-privileges'], ['no-new-privileges:true'], []]) {
      const spec = { ...nullSpec(), securityOpt };
      expect(roundTrip(spec).securityOpt).toStrictEqual(securityOpt);
    }
    const spec = nullSpec();
    spec.resources = { ...spec.resources, memoryBytes: 1 * GiB, memorySwapBytes: 3 * GiB, pidsLimit: 4194304 };
    expect(roundTrip(spec)).toStrictEqual(spec);
  });

  it('never writes rowId or orig into the spec', () => {
    const json = JSON.stringify(roundTrip(fullSpec()));
    expect(json).not.toContain('rowId');
    expect(json).not.toContain('"orig"');
  });

  it('passes env values through untouched', () => {
    const model = toFormModel(fullSpec());
    expect(model.env.map((e) => e.value)).toEqual(['Europe/Berlin', 'a\nb', '']);
  });

  it('gives every row a unique rowId', () => {
    const model = toFormModel(fullSpec());
    const ids = [
      ...model.env, ...model.labels, ...model.ports, ...model.mounts, ...model.network.networks,
      ...model.command.rows, ...model.capAdd, ...model.healthcheck.args,
    ].map((r) => r.rowId);
    expect(new Set(ids).size).toBe(ids.length);
  });
});

describe('edit-spec.mapper edits', () => {
  it('maps labels rows to a record in row order', () => {
    const spec = fullSpec();
    const model = toFormModel(spec);
    model.labels = [model.labels[2], model.labels[0]];
    expect(toSpec(model, spec).labels).toStrictEqual({ 'a/b': '', 'app.name': 'jellyfin' });
  });

  it('turns an emptied list into [] when the original had entries', () => {
    const spec = fullSpec();
    const model = toFormModel(spec);
    model.env = [];
    model.network.networks[0].aliases = [];
    const out = toSpec(model, spec);
    expect(out.env).toStrictEqual([]);
    expect(out.network.networks![0].aliases).toStrictEqual([]);
  });

  it('turns rows added to a null list into an array; new networks get null aliases', () => {
    const spec = nullSpec();
    const model = toFormModel(spec);
    model.env.push({ ...newEnvRow(), name: 'A', value: '1' });
    model.network.mode = 'custom';
    model.network.networks.push({ ...newNetworkRow(), name: 'proxy' });
    const out = toSpec(model, spec);
    expect(out.env).toStrictEqual([{ name: 'A', value: '1' }]);
    expect(out.network.networks).toStrictEqual([
      { name: 'proxy', aliases: null, ipv4Address: '', ipv6Address: '', macAddress: '' },
    ]);
  });

  it('nullable fields: fromImage yields null, last typed value survives', () => {
    const spec = fullSpec();
    const model = toFormModel(spec);
    model.workingDir.fromImage = true;
    model.command.fromImage = true;
    model.healthcheck.fromImage = true;
    model.stopTimeoutSeconds.fromImage = true;
    const out = toSpec(model, spec);
    expect([out.workingDir, out.command, out.healthcheck, out.stopTimeoutSeconds]).toEqual([null, null, null, null]);
    expect(model.workingDir.value).toBe('/app');
  });

  it('sends only the fields of the chosen mount type', () => {
    const spec = fullSpec();
    const model = toFormModel(spec);
    const tmpfs = model.mounts[2];
    tmpfs.type = 'bind';
    tmpfs.bindSource = '/mnt/cache';
    const bind = model.mounts[0];
    bind.type = 'volume';
    bind.volumeName = 'media';
    const out = toSpec(model, spec).mounts!;
    expect(out[2]).toStrictEqual({ type: 'bind', source: '/mnt/cache', target: '/transcode', readOnly: false, tmpfsSizeBytes: 0, tmpfsMode: 0 });
    expect(out[0].source).toBe('media');
    // Zurück auf bind: die bind-Eingabe ist noch im Speicher.
    bind.type = 'bind';
    expect(toSpec(model, spec).mounts![0].source).toBe('/mnt/user/media');
  });

  it('new tmpfs row converts size and octal mode', () => {
    const spec = nullSpec();
    const model = toFormModel(spec);
    model.mounts.push({ ...newMountRow(), type: 'tmpfs', target: '/tmp', tmpfsSize: { value: 1, unit: 'GiB' }, tmpfsMode: '1777' });
    expect(toSpec(model, spec).mounts).toStrictEqual([
      { type: 'tmpfs', source: '', target: '/tmp', readOnly: false, tmpfsSizeBytes: GiB, tmpfsMode: 0o1777 },
    ]);
  });

  it('builds healthcheck tests from the model when changed', () => {
    const spec = fullSpec();
    const model = toFormModel(spec);
    model.healthcheck.kind = 'CMD-SHELL';
    model.healthcheck.shell = 'curl -f localhost || exit 1';
    expect(toSpec(model, spec).healthcheck?.test).toStrictEqual(['CMD-SHELL', 'curl -f localhost || exit 1']);
    model.healthcheck.kind = 'NONE';
    expect(toSpec(model, spec).healthcheck?.test).toStrictEqual(['NONE']);
    model.healthcheck.kind = '';
    expect(toSpec(model, spec).healthcheck?.test).toBeNull();
  });

  it('enabling a healthcheck from the image starts with defaults', () => {
    const spec = nullSpec();
    const model = toFormModel(spec);
    model.healthcheck.fromImage = false;
    model.healthcheck.args = [{ rowId: 'x', value: 'true' }];
    model.healthcheck.interval = 10;
    expect(toSpec(model, spec).healthcheck).toStrictEqual({
      test: ['CMD', 'true'], intervalNs: 10e9, timeoutNs: 0, startPeriodNs: 0, startIntervalNs: 0, retries: 0,
    });
  });

  it('securityOpt switch writes the canonical value', () => {
    const spec = nullSpec();
    const model = toFormModel(spec);
    model.noNewPrivileges = true;
    expect(toSpec(model, spec).securityOpt).toStrictEqual(['no-new-privileges']);
    const on = { ...nullSpec(), securityOpt: ['no-new-privileges:true'] };
    const off = toFormModel(on);
    off.noNewPrivileges = false;
    expect(toSpec(off, on).securityOpt).toStrictEqual([]);
  });

  it('swap unlimited ↔ -1, empty sizes ↔ 0, empty host port ↔ 0', () => {
    const spec = fullSpec();
    const model = toFormModel(spec);
    expect(model.resources.swapUnlimited).toBe(true);
    expect(model.ports[1].hostPort).toBeNull();
    model.resources.swapUnlimited = false;
    model.resources.memorySwap = { value: 4, unit: 'GiB' };
    model.resources.memory = { value: null, unit: 'MiB' };
    const out = toSpec(model, spec);
    expect(out.resources.memorySwapBytes).toBe(4 * GiB);
    expect(out.resources.memoryBytes).toBe(0);
    expect(out.ports![1].hostPort).toBe(0);
  });

  it('marks empty required numbers and broken octal as NaN for the validator', () => {
    const spec = fullSpec();
    const model = toFormModel(spec);
    model.ports[0].containerPort = null;
    model.ulimits[0].soft = null;
    model.stopTimeoutSeconds.value = null;
    model.mounts[2].tmpfsMode = '9';
    const out = toSpec(model, spec);
    expect(out.ports![0].containerPort).toBeNaN();
    expect(out.ulimits![0].soft).toBeNaN();
    expect(out.stopTimeoutSeconds).toBeNaN();
    expect(out.mounts![2].tmpfsMode).toBeNaN();
  });
});

describe('edit-spec.mapper units', () => {
  it('bytes pick the largest whole unit', () => {
    expect(bytesToSize(0)).toEqual({ value: null, unit: 'MiB' });
    expect(bytesToSize(GiB)).toEqual({ value: 1, unit: 'GiB' });
    expect(bytesToSize(GiB + MiB)).toEqual({ value: 1025, unit: 'MiB' });
    expect(bytesToSize(6 * MiB)).toEqual({ value: 6, unit: 'MiB' });
    expect(bytesToSize(1024 ** 4)).toEqual({ value: 1024, unit: 'GiB' });
    expect(bytesToSize(MiB - 1024)).toEqual({ value: 1023, unit: 'KiB' });
    expect(bytesToSize(MiB + 1)).toEqual({ value: MiB + 1, unit: 'B' });
    expect(bytesToSize(-2 * MiB)).toEqual({ value: -2, unit: 'MiB' });
  });

  it('size → bytes rounds to whole bytes, empty → 0, garbage → NaN', () => {
    expect(sizeToBytes({ value: null, unit: 'GiB' })).toBe(0);
    expect(sizeToBytes({ value: 1.5, unit: 'GiB' })).toBe(1.5 * GiB);
    expect(sizeToBytes({ value: 0.1, unit: 'MiB' })).toBe(104858);
    expect(sizeToBytes({ value: Number.NaN, unit: 'MiB' })).toBeNaN();
    expect(sizeToBytes({ value: 16 * 1024, unit: 'MiB' })).toBe(16 * GiB);
  });

  it('every byte value survives bytes → size → bytes', () => {
    for (const b of [1, 1023, 1024, MiB, 6 * MiB, MiB + 1, 16 * GiB, 1024 ** 4, 2 * 1024 ** 4, 123456789]) {
      expect(sizeToBytes(bytesToSize(b)), String(b)).toBe(b);
    }
  });

  it('nano ↔ decimal (CPUs, seconds) is exact at the boundaries', () => {
    expect(fromNano(0)).toBeNull();
    expect(toNano(null)).toBe(0);
    expect(fromNano(1_500_000_000)).toBe(1.5);
    expect(toNano(0.01)).toBe(10_000_000);
    expect(toNano(Number.POSITIVE_INFINITY)).toBeNaN();
    for (const n of [1, 999_999_999, 1e9, 1e9 + 1, 3600e9, 123_456_789_012, 64e9]) {
      expect(toNano(fromNano(n)), String(n)).toBe(n);
    }
  });

  it('octal mode ↔ number', () => {
    expect(modeToOctal(0)).toBe('');
    expect(modeToOctal(0o1777)).toBe('1777');
    expect(modeToOctal(0o755)).toBe('755');
    expect(octalToMode('')).toBe(0);
    expect(octalToMode(' 1777 ')).toBe(0o1777);
    expect(octalToMode('0755')).toBe(0o755);
    expect(octalToMode('8')).toBeNaN();
    expect(octalToMode('rwx')).toBeNaN();
    expect(octalToMode(modeToOctal(0o7777 + 1))).toBe(0o10000);
  });
});

describe('edit-spec.mapper applyReadOnlyDefaults (Spec container-edit.md §5.2 Regel 9)', () => {
  const bind = (bindSource: string, type = 'bind') => ({ ...newMountRow(), type, bindSource });

  it('neue Bind-Zeile unter /home/ wird nur lesend', () => {
    expect(applyReadOnlyDefaults([bind('/home/anna/x')], new Set())![0].readOnly).toBe(true);
  });

  it('außerhalb von /home/ (auch /homeX, /srv) bleibt sie schreibbar: nichts zu ändern', () => {
    expect(applyReadOnlyDefaults([bind('/srv/x'), bind('/homeX/y'), bind('/home'), bind('/home/a', 'volume')], new Set())).toBeNull();
  });

  it('folgt dem Standard zurück, solange der Nutzer nicht gewählt hat', () => {
    const row = { ...bind('/srv/x'), readOnly: true };
    expect(applyReadOnlyDefaults([row], new Set())![0].readOnly).toBe(false);
  });

  it('Nutzerwahl und Mounts aus der Inspektion bleiben unverändert', () => {
    const chosen = bind('/home/anna/x');
    const existing = toFormModel(fullSpec()).mounts.map((m) => ({ ...m, bindSource: '/home/anna/y' }));
    expect(applyReadOnlyDefaults([chosen, ...existing], new Set([chosen.rowId]))).toBeNull();
  });
});
