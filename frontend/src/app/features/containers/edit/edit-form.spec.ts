import { provideZonelessChangeDetection, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import type { EditSpec } from '../../../core/api/edit-spec';
import {
  countRowChanges, EditFormContext, focusId, hasLineBreak, isLabelLocked, isPrivilegedLabelKey, isReservedLabelKey, stripRowIds,
} from './edit-form';
import { fullSpec } from './edit-spec.fixtures';
import { newEnvRow, newLabelRow, newMountRow } from './edit-spec.mapper';

/** Gültiger Ausgangs-Spec: fullSpec ohne den nicht erlaubten npipe-Mount. */
function validSpec(): EditSpec {
  const s = fullSpec();
  s.mounts = s.mounts!.filter((m) => m.type !== 'npipe');
  return s;
}

describe('EditFormContext', () => {
  const pending = signal(false);

  function create(spec: EditSpec = validSpec(), readOnly = false): EditFormContext {
    return TestBed.runInInjectionContext(() => new EditFormContext(spec, { pending, readOnly }));
  }

  beforeEach(() => {
    pending.set(false);
    TestBed.configureTestingModule({ providers: [provideZonelessChangeDetection()] });
  });

  it('unverändertes Modell ergibt den Spec der Inspektion, keine Änderungen, keine Fehler', () => {
    const ctx = create();
    expect(ctx.spec()).toStrictEqual(validSpec());
    expect(Object.values(ctx.changes()).every((n) => n === 0)).toBe(true);
    expect(ctx.errors()).toEqual([]);
    expect(ctx.hasClientErrors()).toBe(false);
  });

  it('Original ist eine eingefrorene Kopie: Änderungen am Eingabe-Spec wirken nicht', () => {
    const input = validSpec();
    const ctx = create(input);
    input.name = 'changed';
    expect(ctx.original.name).toBe('jellyfin');
    expect(Object.isFrozen(ctx.original)).toBe(true);
    expect(Object.isFrozen(ctx.original.env![0])).toBe(true);
  });

  it('zählt Änderungen je Abschnitt (neu, geändert, entfernt)', () => {
    const ctx = create();
    ctx.model.update((m) => ({
      ...m,
      name: 'jf2',
      env: [{ ...m.env[0], value: 'UTC' }, ...m.env.slice(1), { ...newEnvRow(), name: 'NEW' }],
      ports: m.ports.slice(1),
      labels: [...m.labels, { ...newLabelRow(), key: 'x' }],
    }));
    expect(ctx.changes()).toMatchObject({ basics: 1, env: 2, ports: 1, labels: 1, mounts: 0, advanced: 0 });
  });

  describe('neue Mounts unter /home/ standardmäßig nur lesend (Spec container-edit.md §5.2 Regel 9)', () => {
    const lastMount = (ctx: EditFormContext) => ctx.model().mounts.at(-1)!;
    const setSource = (ctx: EditFormContext, bindSource: string) => {
      ctx.model.update((m) => ({ ...m, mounts: m.mounts.map((r, i) => (i === m.mounts.length - 1 ? { ...r, bindSource } : r)) }));
      TestBed.tick();
    };

    it('neue Zeile mit /home/anna/x → readOnly true; /srv/x → false', () => {
      const ctx = create();
      ctx.model.update((m) => ({ ...m, mounts: [...m.mounts, newMountRow()] }));
      setSource(ctx, '/home/anna/x');
      expect(lastMount(ctx).readOnly).toBe(true);
      expect(ctx.spec().mounts!.at(-1)!.readOnly).toBe(true);
      setSource(ctx, '/srv/x');
      expect(lastMount(ctx).readOnly).toBe(false);
    });

    it('nach manuellem Umschalten bleibt die Nutzerwahl', () => {
      const ctx = create();
      ctx.model.update((m) => ({ ...m, mounts: [...m.mounts, newMountRow()] }));
      setSource(ctx, '/home/anna/x');
      const id = lastMount(ctx).rowId;
      ctx.chooseReadOnly(id);
      ctx.model.update((m) => ({ ...m, mounts: m.mounts.map((r) => (r.rowId === id ? { ...r, readOnly: false } : r)) }));
      setSource(ctx, '/home/anna/y');
      expect(lastMount(ctx).readOnly).toBe(false);
    });

    it('bestehender Mount aus der Inspektion bleibt unverändert', () => {
      const spec = validSpec();
      spec.mounts![0] = { ...spec.mounts![0], source: '/home/anna/media', readOnly: false };
      const ctx = create(spec);
      TestBed.tick();
      expect(ctx.model().mounts[0].readOnly).toBe(false);
      expect(ctx.spec()).toStrictEqual(spec);
    });
  });

  it('zählt Änderungen in „Erweitert“ je Spec-Feld, Ressourcen einzeln', () => {
    const ctx = create();
    ctx.model.update((m) => ({
      ...m,
      init: false,
      resources: { ...m.resources, cpuShares: 1024, pidsLimit: 100 },
    }));
    expect(ctx.changes().advanced).toBe(3);
    expect([...ctx.advancedChanged()].sort()).toEqual(['init', 'resources.cpuShares', 'resources.pidsLimit']);
  });

  it('reset setzt nur den gewählten Abschnitt zurück', () => {
    const ctx = create();
    ctx.model.update((m) => ({ ...m, name: 'jf2', env: [], init: false, workingDir: { ...m.workingDir, value: '/x' } }));
    ctx.reset('env');
    expect(ctx.changes().env).toBe(0);
    expect(ctx.model().name).toBe('jf2');
    ctx.reset('advanced');
    expect(ctx.changes().advanced).toBe(0);
    expect(ctx.model().name).toBe('jf2');
    ctx.reset('basics');
    expect(ctx.spec()).toStrictEqual(validSpec());
  });

  it('reset liefert eine Kopie: spätere Eingaben ändern das Original-Modell nicht', () => {
    const ctx = create();
    ctx.reset('env');
    ctx.model().env[0].value = 'mutated';
    expect(ctx.initial.env[0].value).toBe('Europe/Berlin');
  });

  it('submit: Client-Fehler blockieren, Feld trägt den Fehler als Signal-Forms-Error', () => {
    const ctx = create();
    ctx.toggleReveal(ctx.model().env[0].rowId);
    expect(ctx.submit()).toBe(false);
    expect(ctx.submitted()).toBe(true);
    expect(ctx.revealed().size).toBe(0);

    ctx.model.update((m) => ({ ...m, name: '' }));
    expect(ctx.form.name().errors().map((e) => e.message)).toEqual(['form.required']);
    expect(ctx.submit()).toBe(true);
    expect(ctx.form.name().touched()).toBe(true);
  });

  it('doppelter Variablenname: Fehler an der zweiten Zeile, nicht an der ersten', () => {
    const ctx = create();
    ctx.model.update((m) => ({ ...m, env: [...m.env, { ...newEnvRow(), name: 'TZ', value: 'UTC' }] }));
    expect(ctx.form.env[3].name().errors().map((e) => e.message)).toEqual(['edit.validation.env.duplicate']);
    expect(ctx.form.env[0].name().errors()).toEqual([]);
  });

  it('Server-Verletzung an Zeile und Feld, verschwindet bei Änderung des Ziels', () => {
    const ctx = create();
    ctx.setServerViolations([{ code: 'invalid_value', path: 'env.TZ' }, { code: 'privileged' }]);
    expect(ctx.form.env[0].value().errors().map((e) => e.message)).toEqual(['edit.validation.text.invalid']);
    expect(ctx.errors().map((i) => i.code)).toEqual(['invalid_value', 'privileged']);

    ctx.model.update((m) => ({ ...m, env: [{ ...m.env[0], value: 'UTC' }, ...m.env.slice(1)] }));
    expect(ctx.form.env[0].value().errors()).toEqual([]);
    // Nicht zuordenbare Verletzung bleibt bis zum nächsten Vorschau-Versuch.
    expect(ctx.errors().map((i) => i.code)).toEqual(['privileged']);

    ctx.clearServerViolations();
    expect(ctx.errors()).toEqual([]);
  });

  it('Server-Verletzung in „Erweitert“ zählt für advancedErrors', () => {
    const ctx = create();
    ctx.setServerViolations([{ code: 'invalid_value', path: 'stopSignal' }]);
    expect(ctx.advancedErrors()).toBe(1);
    expect(ctx.form.stopSignal.value().errors().length).toBe(1);
  });

  it('Hostname im Host-Netzwerk: Fehler auch am Netzwerkmodus, Hostname gesperrt', () => {
    const ctx = create();
    ctx.model.update((m) => ({ ...m, network: { mode: 'host', networks: [] } }));
    expect(ctx.form.network.mode().errors().map((e) => e.message)).toContain('edit.validation.hostname.hostNetwork');
    expect(ctx.form.hostname.value().readonly()).toBe(true);
    // Ports im Host-Netzwerk sind nur ein Hinweis.
    expect(ctx.hints().map((h) => h.messageKey)).toContain('edit.validation.port.hostNetwork');
  });

  it('replaceSpec: neues Modell und Basis, Server-Fehler weg, Original bleibt', () => {
    const ctx = create();
    ctx.setServerViolations([{ code: 'privileged' }]);
    const next = { ...validSpec(), image: 'nginx:3', stopSignal: 'SIGINT' };
    ctx.replaceSpec(next);
    expect(ctx.spec()).toStrictEqual(next);
    expect(ctx.errors()).toEqual([]);
    expect(ctx.original.image).toBe('ghcr.io/linuxserver/jellyfin:10.9');
    expect(ctx.changes()).toMatchObject({ basics: 1, advanced: 1 });
  });

  it('pending sperrt das Formular, readOnly macht es schreibgeschützt', () => {
    const ctx = create();
    expect(ctx.form.name().disabled()).toBe(false);
    pending.set(true);
    expect(ctx.form.name().disabled()).toBe(true);
    expect(ctx.form.env[0].value().disabled()).toBe(true);

    pending.set(false);
    const ro = create(validSpec(), true);
    expect(ro.form.name().readonly()).toBe(true);
    expect(ro.form.env[0].value().readonly()).toBe(true);
  });

  it('reservierte Labels und mehrzeilige Variablen sind schreibgeschützt', () => {
    const ctx = create();
    const labels = ctx.model().labels;
    const reserved = labels.findIndex((l) => l.key === 'com.docker.compose.x');
    expect(labels.filter((l) => ctx.labelLocked(l)).map((l) => l.rowId)).toEqual([labels[reserved].rowId]);
    expect(ctx.form.labels[reserved].value().readonly()).toBe(true);
    expect(ctx.form.labels[0].value().readonly()).toBe(false);

    const multi = ctx.model().env.findIndex((e) => e.name === 'MULTI');
    expect(ctx.form.env[multi].value().readonly()).toBe(true);
    expect(ctx.form.env[multi].name().readonly()).toBe(false);
    expect(ctx.form.env[0].value().readonly()).toBe(false);
  });

  describe('Modus „Anlegen“ (container-create.md)', () => {
    function createMode(spec: EditSpec = validSpec()): EditFormContext {
      return TestBed.runInInjectionContext(() => new EditFormContext(spec, { pending, readOnly: false, create: true }));
    }

    it('reservierte Labels sind weder gesperrt noch ausgenommen: Client-Fehler am Schlüssel', () => {
      const edit = create();
      const ctx = createMode();
      expect(ctx.create).toBe(true);
      expect(ctx.labelBaseline).toBeNull();
      expect(edit.labelBaseline).toEqual(validSpec().labels);
      const labels = ctx.model().labels;
      const reserved = labels.findIndex((l) => l.key === 'com.docker.compose.x');
      expect(labels.some((l) => ctx.labelLocked(l))).toBe(false);
      expect(ctx.form.labels[reserved].value().readonly()).toBe(false);
      expect(ctx.form.labels[reserved].key().errors().map((e) => e.message)).toEqual(['edit.validation.label.reserved']);
      // Bearbeiten: dasselbe Bestandslabel ist ausgenommen.
      expect(edit.errors().filter((i) => i.code === 'label_reserved')).toEqual([]);
    });

    it.each([
      ['name_in_use', 'edit.validation.name.inUse'],
      ['name_reserved', 'edit.validation.name.backup'],
    ])('Server-Befund %s landet am Feld „Name“ (Grunddaten)', (code, key) => {
      const ctx = createMode();
      ctx.setServerViolations([{ code, path: 'name' }]);
      expect(ctx.form.name().errors().map((e) => e.message)).toEqual([key]);
      const [issue] = ctx.errors().filter((i) => i.source === 'server');
      expect(issue.target).toEqual({ section: 'basics', field: 'name' });
      expect(focusId(issue.target)).toBe('ef-name');
      ctx.model.update((m) => ({ ...m, name: 'anders' }));
      expect(ctx.form.name().errors()).toEqual([]);
    });

    it('image_missing (synthetisch) landet am Feld „Image“', () => {
      const ctx = createMode();
      ctx.setServerViolations([{ code: 'image_missing', path: 'image' }]);
      expect(ctx.form.image().errors().map((e) => e.message)).toEqual(['edit.validation.image.missing']);
    });

    it('Policy-Befunde an Zeilen: Port und Mount', () => {
      const ctx = createMode();
      const port = ctx.model().ports[0];
      const mount = ctx.model().mounts[0];
      ctx.setServerViolations([
        { code: 'port_in_use', path: `ports[${port.containerPort}/${port.protocol}]` },
        { code: 'bind_denied', path: `mounts[${mount.target}]` },
      ]);
      const targets = ctx.errors().filter((i) => i.source === 'server').map((i) => ({ section: i.target.section, rowIds: i.target.rowIds }));
      expect(targets).toEqual([
        { section: 'ports', rowIds: [port.rowId] },
        { section: 'mounts', rowIds: [mount.rowId] },
      ]);
    });
  });

  it('Sperren folgen dem Inhalt und überstehen replaceSpec (JSON → Formular, neue Zeilen-Ids)', () => {
    const ctx = create();
    const before = ctx.model().labels.find((l) => l.key === 'com.docker.compose.x')!.rowId;
    ctx.replaceSpec({ ...validSpec(), image: 'nginx:3' });
    const labels = ctx.model().labels;
    const reserved = labels.findIndex((l) => l.key === 'com.docker.compose.x');
    expect(labels[reserved].rowId).not.toBe(before);
    expect(ctx.labelLocked(labels[reserved])).toBe(true);
    expect(ctx.form.labels[reserved].key().readonly()).toBe(true);
    expect(ctx.form.labels[reserved].value().readonly()).toBe(true);

    const multi = ctx.model().env.findIndex((e) => e.name === 'MULTI');
    expect(ctx.form.env[multi].value().readonly()).toBe(true);
  });

  it('neue reservierte Labels und eingetippte Duplikate bleiben bearbeitbar', () => {
    const ctx = create();
    ctx.model.update((m) => ({
      ...m,
      labels: [...m.labels, { ...newLabelRow(), key: 'io.dockpit.new' }, { ...newLabelRow(), key: 'com.docker.compose.x' }],
    }));
    const n = ctx.model().labels.length;
    expect(ctx.form.labels[n - 2].key().readonly()).toBe(false);
    expect(ctx.form.labels[n - 1].key().readonly()).toBe(false);
    expect(ctx.labelLocked(ctx.model().labels[n - 1])).toBe(false);
  });

  describe('Server-Befund zu entferntem bzw. umbenanntem Bestandslabel', () => {
    /** validSpec plus privilegiertes Bestandslabel. */
    function withTraefik(): EditSpec {
      const s = validSpec();
      s.labels = { ...s.labels, 'traefik.enable': 'false' };
      return s;
    }

    it.each([
      ['label_privileged', 'edit.validation.label.privilegedRemoved'],
      ['label_reserved', 'edit.validation.label.reservedRemoved'],
    ])('entfernt + %s → Abschnittsfehler an der Liste mit Schlüssel', (code, key) => {
      const ctx = create(withTraefik());
      ctx.model.update((m) => ({ ...m, labels: m.labels.filter((l) => l.key !== 'traefik.enable') }));
      ctx.setServerViolations([{ code, path: 'labels.traefik.enable' }]);
      const [issue] = ctx.errors();
      expect(issue).toMatchObject({ source: 'server', code, messageKey: key, params: { key: 'traefik.enable' } });
      expect(issue.target).toEqual({ section: 'labels', list: 'labels', removed: 'traefik.enable' });
      expect(focusId(issue.target)).toBe('el-labels');
      expect(ctx.form.labels().errors().map((e) => e.message)).toEqual([key]);
      // Keine Zeile trägt den Fehler.
      for (const row of ctx.form.labels) expect(row.key().errors()).toEqual([]);

      ctx.reset('labels');
      expect(ctx.errors()).toEqual([]);
      expect(ctx.form.labels().errors()).toEqual([]);
    });

    it('verschwindet bei jeder Label-Änderung, auch an einer anderen Zeile', () => {
      const ctx = create(withTraefik());
      ctx.model.update((m) => ({ ...m, labels: m.labels.filter((l) => l.key !== 'traefik.enable') }));
      ctx.setServerViolations([{ code: 'label_privileged', path: 'labels.traefik.enable' }]);
      expect(ctx.errors().length).toBe(1);
      ctx.model.update((m) => ({ ...m, labels: [...m.labels, { ...newLabelRow(), key: 'x.y', value: '1' }] }));
      expect(ctx.errors()).toEqual([]);
    });

    it('umbenannt: alter Schlüssel → Abschnittsfehler, neuer Schlüssel → Zeilenfehler am Schlüsselfeld', () => {
      const ctx = create(withTraefik());
      ctx.model.update((m) => ({
        ...m, labels: m.labels.map((l) => (l.key === 'traefik.enable' ? { ...l, key: 'traefik.enabled' } : l)),
      }));
      ctx.setServerViolations([
        { code: 'label_privileged', path: 'labels.traefik.enable' },
        { code: 'label_privileged', path: 'labels.traefik.enabled' },
      ]);
      const [removed, renamed] = ctx.errors();
      expect(removed.target).toEqual({ section: 'labels', list: 'labels', removed: 'traefik.enable' });
      expect(removed.messageKey).toBe('edit.validation.label.privilegedRemoved');
      const idx = ctx.model().labels.findIndex((l) => l.key === 'traefik.enabled');
      expect(renamed.target).toMatchObject({ section: 'labels', rowKey: 'traefik.enabled', rowIds: [ctx.model().labels[idx].rowId], field: 'key' });
      expect(renamed.messageKey).toBe('edit.validation.label.privileged');
      expect(ctx.form.labels[idx].key().errors().map((e) => e.message)).toEqual(['edit.validation.label.privileged']);

      ctx.reset('labels');
      expect(ctx.errors()).toEqual([]);
    });

    it('vorhandene Zeile (geänderter Wert) → weiterhin Zeilenfehler, kein Abschnittsfehler', () => {
      const ctx = create(withTraefik());
      ctx.model.update((m) => ({ ...m, labels: m.labels.map((l) => (l.key === 'traefik.enable' ? { ...l, value: 'true' } : l)) }));
      ctx.setServerViolations([{ code: 'label_privileged', path: 'labels.traefik.enable' }]);
      const [issue] = ctx.errors();
      expect(issue.target.removed).toBeUndefined();
      expect(issue.messageKey).toBe('edit.validation.label.privileged');
      const idx = ctx.model().labels.findIndex((l) => l.key === 'traefik.enable');
      expect(ctx.form.labels[idx].key().errors().map((e) => e.message)).toEqual(['edit.validation.label.privileged']);
      expect(ctx.form.labels().errors()).toEqual([]);
    });
  });

  it('hasPrivilegedLabels folgt dem Original, nicht dem Modell', () => {
    expect(create().hasPrivilegedLabels).toBe(false);
    const s = validSpec();
    s.labels = { ...s.labels, 'DIUN.enable': 'true' };
    const ctx = create(s);
    expect(ctx.hasPrivilegedLabels).toBe(true);
    ctx.model.update((m) => ({ ...m, labels: [] }));
    expect(ctx.hasPrivilegedLabels).toBe(true);
    expect(create({ ...validSpec(), labels: null }).hasPrivilegedLabels).toBe(false);
  });

  it('toggleReveal schaltet je Zeile um', () => {
    const ctx = create();
    const id = ctx.model().env[0].rowId;
    ctx.toggleReveal(id);
    expect(ctx.revealed().has(id)).toBe(true);
    ctx.toggleReveal(id);
    expect(ctx.revealed().has(id)).toBe(false);
  });
});

describe('edit-form helpers', () => {
  it('isReservedLabelKey prüft die Präfixe ohne Groß-/Kleinschreibung', () => {
    expect(isReservedLabelKey('COM.DOCKER.compose.project')).toBe(true);
    expect(isReservedLabelKey('Io.Dockpit.x')).toBe(true);
    expect(isReservedLabelKey('com.dockerx')).toBe(false);
  });

  it.each([
    'traefik.enable', 'caddy', 'caddy_0', 'caddy.reverse_proxy', 'caddyx', 'ofelia.job-exec.x',
    'com.centurylinklabs.watchtower.enable', 'diun.enable', 'docker-volume-backup.stop-during-backup',
  ])('isPrivilegedLabelKey(%s) → true (Präfixe wie PrivilegedLabelPrefixes in spec.go)', (key) => {
    expect(isPrivilegedLabelKey(key)).toBe(true);
  });

  it.each(['TRAEFIK.enable', 'Caddy', 'CADDY', 'Ofelia.job-exec.x', 'COM.CentURYLinkLabs.Watchtower.enable', 'Diun.x', 'Docker-Volume-Backup.x'])(
    'isPrivilegedLabelKey(%s) → true ohne Groß-/Kleinschreibung', (key) => {
      expect(isPrivilegedLabelKey(key)).toBe(true);
    },
  );

  it.each([
    'traefik', 'traefikx', 'traefikx.enable', 'ofelia', 'ofeliax.job', 'diun', 'diun_x',
    'com.centurylinklabs.watchtower', 'com.centurylinklabs.watchtowerx', 'docker-volume-backup', 'docker-volume-backupx',
    'x.traefik.enable', ' traefik.enable', 'cadd', 'app.caddy', 'my-caddy', '',
  ])('isPrivilegedLabelKey(%j) → false', (key) => {
    expect(isPrivilegedLabelKey(key)).toBe(false);
  });

  it('isLabelLocked: nur Original-Schlüssel mit reserviertem Präfix, erste Zeile', () => {
    const orig = { 'com.docker.a': '1', plain: 'x' };
    const rows = [{ rowId: 'r1', key: 'com.docker.a', value: '1' }, { rowId: 'r2', key: 'plain', value: 'x' }, { rowId: 'r3', key: 'com.docker.a', value: '1' }];
    expect(isLabelLocked(rows[0], rows, orig)).toBe(true);
    expect(isLabelLocked(rows[1], rows, orig)).toBe(false);
    expect(isLabelLocked(rows[2], rows, orig)).toBe(false);
    expect(isLabelLocked({ rowId: 'n', key: 'com.docker.b', value: '' }, rows, orig)).toBe(false);
    // Wert weicht vom Original ab (z. B. im JSON geändert) → nicht gesperrt, Validator/Server blockieren
    expect(isLabelLocked({ ...rows[0], value: '2' }, rows, orig)).toBe(false);
    expect(isLabelLocked(rows[0], rows, null)).toBe(false);
  });

  it('hasLineBreak erkennt \\r und \\n', () => {
    expect(hasLineBreak('a\nb')).toBe(true);
    expect(hasLineBreak('a\rb')).toBe(true);
    expect(hasLineBreak('ab')).toBe(false);
  });

  it('stripRowIds entfernt rowId und orig auf jeder Ebene', () => {
    expect(stripRowIds({ rowId: 'a', orig: { x: 1 }, rows: [{ rowId: 'b', value: 'v' }], n: null }))
      .toEqual({ rows: [{ value: 'v' }], n: null });
  });

  it('countRowChanges zählt neu, geändert und entfernt über den Schlüssel', () => {
    const key = (r: { k: string }) => r.k;
    const before = [{ k: 'a', v: 1 }, { k: 'b', v: 2 }, { k: 'c', v: 3 }];
    expect(countRowChanges(before, before.map((r) => ({ ...r, rowId: 'x' })), key)).toBe(0);
    expect(countRowChanges(before, [{ k: 'a', v: 9 }, { k: 'c', v: 3 }, { k: 'd', v: 4 }], key)).toBe(3);
  });

  it('focusId: Zeile → erstes bzw. genanntes Feld, Feld → ef-, Liste → el-, sonst null', () => {
    expect(focusId({ section: 'env', list: 'env', rowIds: ['r1', 'r2'] })).toBe('r1-name');
    expect(focusId({ section: 'mounts', list: 'mounts', rowIds: ['r'], field: 'bindSource' })).toBe('r-bindSource');
    expect(focusId({ section: 'basics', field: 'restartPolicy.maximumRetryCount' })).toBe('ef-restartPolicy-maximumRetryCount');
    expect(focusId({ section: 'advanced', list: 'network.networks' } as never)).toBe('el-network-networks');
    expect(focusId({ section: null })).toBeNull();
  });
});
