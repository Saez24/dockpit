import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ApplicationRef, provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { MATERIAL_ANIMATIONS } from '@angular/material/core';
import { provideRouter } from '@angular/router';
import de from '../../../../i18n/de.json';
import { REMOVE_WARNINGS, RemovePreview } from '../../../core/api/container-remove';
import { composeList } from '../../../core/api/compose.fixtures';
import { AuthService } from '../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { REMOVE_NONCE_TTL_SECONDS, REMOVE_WARNING_KEYS, nonceSeconds } from './remove-dialog';
import { RemoveLauncher, RemoveOutcome } from './remove-launcher';

const ID = 'a'.repeat(64);
const PREVIEW_URL = `/api/docker/containers/${ID}/remove/preview`;
const REMOVE_URL = `/api/docker/containers/${ID}/remove`;
const dict: Record<string, string> = de;

function removePreview(over: Partial<RemovePreview> = {}, impact: Partial<RemovePreview['impact']> = {}): RemovePreview {
  return {
    confirmNonce: 'nonce-1',
    expiresAt: new Date(Date.now() + 120_000).toISOString(),
    confirmName: 'jellyfin',
    id: ID,
    name: 'jellyfin',
    image: 'jellyfin/jellyfin:10.10',
    imageId: `sha256:${'b'.repeat(64)}`,
    state: 'exited',
    exitCode: 0,
    createdAt: '2026-10-01T08:00:00Z',
    finishedAt: '2026-11-28T09:58:12Z',
    dockpitManaged: false,
    backup: null,
    orphanedBackup: '',
    impact: {
      writableLayerBytes: 1843200,
      bindMounts: [{ source: '/srv/media', target: '/media', readOnly: true }],
      namedVolumes: [{ name: 'jellyfin-config', target: '/config' }],
      anonymousVolumes: [{ name: 'c'.repeat(64), target: '/cache' }],
      networks: [{ name: 'media', id: 'd'.repeat(64) }],
      dependents: [],
      ...impact,
    },
    warnings: ['writable_layer_lost', 'anonymous_volumes_orphaned'],
    calls: [`DELETE /v1.44/containers/${ID}?force=false&v=false`],
    ...over,
  };
}

describe('RemoveDialog', () => {
  let ctrl: HttpTestingController;
  let elevate: ReturnType<typeof vi.fn>;
  let result: Promise<RemoveOutcome>;

  const stable = () => TestBed.inject(ApplicationRef).whenStable();
  const dialog = () => document.querySelector<HTMLElement>('mat-dialog-container');
  const input = () => dialog()!.querySelector<HTMLInputElement>('#rm-name')!;
  const submitButton = () => dialog()!.querySelector<HTMLButtonElement>('button[data-action=remove]')!;
  const reloadButton = () => dialog()!.querySelector<HTMLButtonElement>('button[data-action=reload]');
  const alertText = () => dialog()!.querySelector('[role=alert]')!.textContent ?? '';
  const type = async (value: string) => {
    input().value = value;
    input().dispatchEvent(new Event('input'));
    await stable();
  };
  const submit = async () => {
    submitButton().click();
    await stable();
  };
  const fail = (url: string, status: number, body: object, headers: Record<string, string> = {}) =>
    ctrl.expectOne({ method: 'POST', url }).flush(body, { status, statusText: 'x', headers });

  function open(canStop = true) {
    result = TestBed.inject(RemoveLauncher).open({ id: ID, name: 'jellyfin', canStop });
  }

  async function openWith(preview: RemovePreview, canStop = true) {
    open(canStop);
    await vi.waitFor(() => ctrl.expectOne({ method: 'POST', url: PREVIEW_URL }).flush(preview));
    await vi.waitFor(() => expect(dialog()).not.toBeNull());
    await stable();
  }

  beforeEach(async () => {
    elevate = vi.fn(async () => true);
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: AuthService, useValue: { requestElevation: elevate } },
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: MATERIAL_ANIMATIONS, useValue: { animationsDisabled: true } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    ctrl = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    vi.useRealTimers();
    ctrl.verify();
    document.querySelectorAll('.cdk-overlay-container').forEach((e) => e.remove());
  });

  it('nonceSeconds: Restzeit aus expiresAt, bei Uhrabweichung TTL mit Reserve', () => {
    const now = Date.parse('2026-11-28T10:00:00Z');
    expect(nonceSeconds('2026-11-28T10:01:30Z', now)).toBe(90);
    expect(nonceSeconds('2026-11-28T09:59:00Z', now)).toBe(REMOVE_NONCE_TTL_SECONDS - 5);
    expect(nonceSeconds('2026-11-28T11:00:00Z', now)).toBe(REMOVE_NONCE_TTL_SECONDS - 5);
    expect(nonceSeconds('kaputt', now)).toBe(REMOVE_NONCE_TTL_SECONDS - 5);
  });

  it('jede Warnung und jeder Fehlertext hat einen Katalogeintrag', () => {
    for (const w of REMOVE_WARNINGS) expect(dict[REMOVE_WARNING_KEYS[w]], w).toBeTruthy();
    for (const k of ['backup_becomes_orphan_unnamed', 'is_backup_unnamed']) expect(dict[`remove.warning.${k}`], k).toBeTruthy();
    for (const s of ['exited', 'created', 'dead']) expect(dict[`remove.state.${s}`], s).toBeTruthy();
  });

  it('ohne Erhöhung: keine Vorschau, Ergebnis cancelled', async () => {
    elevate.mockResolvedValue(false);
    open();
    await expect(result).resolves.toEqual({ kind: 'cancelled' });
    ctrl.expectNone(PREVIEW_URL);
  });

  it('zeigt Kopf, Bleibt-erhalten, Geht-verloren, Befehlsvorschau; a11y-Attribute und Fokus', async () => {
    await openWith(removePreview());
    const c = dialog()!;
    expect(c.getAttribute('role')).toBe('alertdialog');
    expect(c.getAttribute('aria-describedby')).toBe('rm-summary rm-warnings');
    const warnings = c.querySelector('section#rm-warnings')!;
    expect(warnings.getAttribute('aria-labelledby')).toBe('rm-warnings-title');
    expect(c.querySelector('#rm-warnings-title')!.textContent!.trim()).toBe(de['remove.warningsLabel']);
    expect(c.querySelector('#rm-summary')!.textContent).toContain(de['remove.keepNote']);
    expect(c.querySelector('h2')!.textContent).toContain('jellyfin entfernen?');
    const facts = c.querySelector('[data-facts]')!.textContent!;
    expect(facts).toContain(de['remove.state.exited']);
    expect(facts).toContain('Exit-Code 0');
    const kept = c.querySelector('[data-kept]')!.textContent!;
    expect(kept).toContain('jellyfin-config → /config');
    expect(kept).toContain(`${'c'.repeat(64)} → /cache`);
    expect(kept).toContain(de['remove.orphaned']);
    expect(kept).toContain('/srv/media → /media');
    expect(kept).toContain(de['remove.readOnly']);
    expect(kept).toContain('media');
    expect(c.querySelector('[data-lost]')!.textContent).toContain(de['remove.lostConfig']);
    expect(c.querySelector('[data-lost]')!.textContent).toMatch(/1[.,]8\sMi?B/);
    const call = c.querySelector('[data-call]')!;
    expect(call.textContent).toBe(`DELETE /v1.44/containers/${ID}?force=false&v=false`);
    expect(call.closest('details')!.open).toBe(false);
    expect(c.querySelector('[data-truncated]')).toBeNull();
    expect(c.querySelector('[data-expiry]')!.textContent).toMatch(/[12]:\d\d\./);
    // D-10: Image nur unter „Bleibt erhalten“, nicht im Faktenblock.
    expect(c.querySelector('[data-kept]')!.textContent!.match(/jellyfin\/jellyfin:10\.10/g)!.length).toBe(1);
    expect(c.querySelector('[data-facts]')!.textContent).not.toContain('jellyfin/jellyfin');
    expect(c.querySelector('.confirm-name')!.textContent).toBe('jellyfin');
    // D-3: Fokus auf dem Titel; das Namensfeld folgt per Tab.
    expect(document.activeElement).toBe(c.querySelector('h2'));
  });

  it('Warnungen: feste Texte mit Größe, Namen und Sicherungen als Platzhalter', async () => {
    await openWith(removePreview({
      warnings: [...REMOVE_WARNINGS],
      orphanedBackup: 'jellyfin-dockpit-backup-1',
      backup: { originalName: 'jellyfin', keepUntil: '2026-12-05T10:00:00Z' },
    }, { dependents: ['sidecar', 'vpn'] }));
    const items = [...dialog()!.querySelectorAll('[data-warnings] li')].map((li) => li.textContent!.trim());
    expect(items.length).toBe(REMOVE_WARNINGS.length);
    expect(items[0]).toContain('Dockpit-Sicherung von „jellyfin“');
    expect(items[0]).toMatch(/05\.12\.2026/);
    expect(items[1]).toContain('„jellyfin-dockpit-backup-1“');
    expect(items[2]).toMatch(/1[.,]8\sMi?B/);
    expect(items[2].startsWith(de['remove.warning.writable_layer_lost'].split('{size}')[0])).toBe(true);
    expect(items).toContain(de['remove.warning.anonymous_volumes_orphaned']);
    expect(items.some((t) => t.includes('docker volume prune'))).toBe(true);
    expect(items).toContain(de['remove.warning.network_dependents'].replace('{names}', 'sidecar, vpn'));
    expect(items).toContain(de['remove.warning.restart_policy_set']);
  });

  it('unbekannte Warnungscodes werden nicht angezeigt; ohne Sicherungsnamen allgemeiner Text', async () => {
    await openWith(removePreview({ warnings: ['<b>x</b>', 'backup_becomes_orphan', 'is_backup'], orphanedBackup: '', backup: null }));
    const items = [...dialog()!.querySelectorAll('[data-warnings] li')].map((li) => li.textContent!.trim());
    expect(items).toEqual([de['remove.warning.is_backup_unnamed'], de['remove.warning.backup_becomes_orphan_unnamed']]);
  });

  it('gekürzte Listen zeigen den Hinweis „gekürzt“', async () => {
    const binds = Array.from({ length: 256 }, (_, i) => ({ source: `/s/${i}`, target: `/t/${i}`, readOnly: false }));
    await openWith(removePreview({ warnings: ['network_dependents'] }, {
      bindMounts: binds, bindMountsTruncated: true, networksTruncated: true,
      networks: Array.from({ length: 256 }, (_, i) => ({ name: `n${i}`, id: 'd'.repeat(64) })),
      dependents: Array.from({ length: 32 }, (_, i) => `dep${i}`), dependentsTruncated: true,
    }));
    const hints = [...dialog()!.querySelectorAll('[data-truncated]')].map((e) => e.textContent!.trim());
    expect(hints).toEqual([de['remove.truncated'].replace('{n}', '256'), de['remove.truncated'].replace('{n}', '256')]);
    expect(dialog()!.querySelector('[data-warnings]')!.textContent).toContain(de['remove.truncated'].replace('{n}', '32'));
  });

  it('Pfade und Namen nur als Text', async () => {
    await openWith(removePreview({}, { bindMounts: [{ source: '/srv/<img src=x onerror=alert(1)>', target: '/m', readOnly: false }] }));
    expect(dialog()!.querySelector('img')).toBeNull();
    expect(dialog()!.querySelector('[data-kept]')!.textContent).toContain('<img src=x onerror=alert(1)>');
  });

  it('Entfernen erst bei byte-genauem Namen; sendet Nonce und Namen, 204 → removed', async () => {
    await openWith(removePreview());
    expect(submitButton().disabled).toBe(true);
    for (const wrong of ['jellyfi', 'Jellyfin', 'jellyfin ', ' jellyfin']) {
      await type(wrong);
      expect(submitButton().disabled, wrong).toBe(true);
    }
    await type('jellyfin');
    expect(submitButton().disabled).toBe(false);
    await submit();
    const req = ctrl.expectOne({ method: 'POST', url: REMOVE_URL });
    expect(req.request.body).toEqual({ confirmNonce: 'nonce-1', confirmName: 'jellyfin' });
    expect(submitButton().disabled).toBe(true);
    req.flush(null, { status: 204, statusText: 'No Content' });
    await expect(result).resolves.toEqual({ kind: 'removed', name: 'jellyfin' });
  });

  for (const code of ['denied', 'conflict'] as const) {
    it(`${code}: lädt die Vorschau automatisch neu, Name neu eintippen`, async () => {
      await openWith(removePreview());
      await type('jellyfin');
      await submit();
      fail(REMOVE_URL, code === 'denied' ? 403 : 409, { error: code });
      await vi.waitFor(() => ctrl.expectOne({ method: 'POST', url: PREVIEW_URL }).flush(removePreview({ confirmNonce: 'nonce-2' })));
      await stable();
      await vi.waitFor(() => expect(alertText()).toContain(de['remove.reloaded']));
      expect(alertText()).toContain(de[`remove.error.${code}`]);
      expect(input().value).toBe('');
      expect(submitButton().disabled).toBe(true);
      await type('jellyfin');
      await submit();
      const req = ctrl.expectOne({ method: 'POST', url: REMOVE_URL });
      expect(req.request.body.confirmNonce).toBe('nonce-2');
      req.flush(null, { status: 204, statusText: 'No Content' });
      await expect(result).resolves.toEqual({ kind: 'removed', name: 'jellyfin' });
    });
  }

  it('busy: Hinweis, erneuter Versuch erst nach Retry-After, Name bleibt', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
    await openWith(removePreview());
    await type('jellyfin');
    await submit();
    fail(REMOVE_URL, 409, { error: 'busy' }, { 'Retry-After': '2' });
    await vi.waitFor(async () => { await stable(); expect(alertText()).toContain(de['remove.error.busy']); });
    expect(submitButton().disabled).toBe(true);
    expect(reloadButton()!.disabled).toBe(true);
    expect(reloadButton()!.textContent).toContain('2 s');
    vi.advanceTimersByTime(2500);
    await stable();
    expect(reloadButton()!.disabled).toBe(false);
    reloadButton()!.click();
    await stable();
    ctrl.expectOne({ method: 'POST', url: PREVIEW_URL }).flush(removePreview({ confirmNonce: 'nonce-3' }));
    await stable();
    await vi.waitFor(() => expect(submitButton().disabled).toBe(false));
    expect(input().value).toBe('jellyfin');
    expect(alertText().trim()).toBe('');
    dialog()!.querySelector<HTMLButtonElement>('button[type=button]')!.click();
    await expect(result).resolves.toEqual({ kind: 'cancelled' });
  });

  it('Nonce-Ablauf: Button gesperrt, „Vorschau neu laden“ angeboten', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
    await openWith(removePreview({ expiresAt: new Date(Date.now() + 3000).toISOString() }));
    await type('jellyfin');
    expect(submitButton().disabled).toBe(false);
    expect(reloadButton()).toBeNull();
    vi.advanceTimersByTime(3500);
    await stable();
    expect(submitButton().disabled).toBe(true);
    expect(alertText()).toContain(de['remove.expired']);
    reloadButton()!.click();
    await stable();
    ctrl.expectOne({ method: 'POST', url: PREVIEW_URL }).flush(removePreview({ confirmNonce: 'nonce-4' }));
    await stable();
    await vi.waitFor(() => expect(reloadButton()).toBeNull());
    // D-7: gleicher Name nach Ablauf → Eingabe bleibt, sofort bestätigbar.
    expect(input().value).toBe('jellyfin');
    expect(submitButton().disabled).toBe(false);
    dialog()!.querySelector<HTMLButtonElement>('button[type=button]')!.click();
    await result;
  });

  it('container_not_stopped: Hinweis und Aktion „Stoppen“ (eigener Klick)', async () => {
    await openWith(removePreview());
    await type('jellyfin');
    await submit();
    fail(REMOVE_URL, 409, { error: 'container_not_stopped', state: 'running' });
    await vi.waitFor(async () => { await stable(); expect(alertText()).toContain(de['remove.error.container_not_stopped']); });
    expect(submitButton().disabled).toBe(true);
    expect(reloadButton()).not.toBeNull();
    dialog()!.querySelector<HTMLButtonElement>('button[data-action=stop]')!.click();
    await expect(result).resolves.toEqual({ kind: 'stop' });
  });

  it('ohne canStop kein Stoppen-Knopf; paused hat eigenen Text', async () => {
    await openWith(removePreview(), false);
    await type('jellyfin');
    await submit();
    fail(REMOVE_URL, 409, { error: 'container_not_stopped', state: 'paused' });
    await vi.waitFor(async () => { await stable(); expect(alertText()).toContain(de['remove.error.not_stopped_paused']); });
    expect(dialog()!.querySelector('button[data-action=stop]')).toBeNull();
    dialog()!.querySelector<HTMLButtonElement>('button[type=button]')!.click();
    await result;
  });

  it('remove_timeout → uncertain (Liste neu laden)', async () => {
    await openWith(removePreview());
    await type('jellyfin');
    await submit();
    fail(REMOVE_URL, 504, { error: 'remove_timeout' });
    await expect(result).resolves.toEqual({ kind: 'uncertain', text: de['remove.error.remove_timeout'] });
  });

  it('not_found → gone', async () => {
    await openWith(removePreview());
    await type('jellyfin');
    await submit();
    fail(REMOVE_URL, 404, { error: 'not_found' });
    await expect(result).resolves.toEqual({ kind: 'gone', text: de['remove.error.not_found'] });
  });

  for (const [status, code] of [[409, 'edit_in_progress'], [503, 'remove_unavailable'], [422, 'remove_unsupported'], [502, 'docker_error']] as const) {
    it(`${code}: Meldung, Nonce verbraucht → neu laden nötig`, async () => {
      await openWith(removePreview());
      await type('jellyfin');
      await submit();
      fail(REMOVE_URL, status, { error: code, message: 'Servertext' });
      await vi.waitFor(async () => { await stable(); expect(alertText()).toContain(de[`remove.error.${code}`]); });
      expect(alertText()).not.toContain('Servertext');
      expect(submitButton().disabled).toBe(true);
      expect(reloadButton()!.disabled).toBe(false);
      dialog()!.querySelector<HTMLButtonElement>('button[type=button]')!.click();
      await result;
    });
  }

  it.each(['media', 'foreign'])('erste Vorschau remove_refused prüft Projekt %s gegen die Stack-Liste', async (project) => {
    open();
    await vi.waitFor(() => fail(PREVIEW_URL, 422, {
      error: 'remove_refused', violations: [{ code: 'compose_managed', project }],
    }));
    await vi.waitFor(() => ctrl.expectOne('/api/docker/compose').flush(composeList()));
    const text = de['remove.error.refused_project'].replace('{project}', project);
    await expect(result).resolves.toEqual(project === 'media'
      ? { kind: 'failed', text, stack: 'media' } : { kind: 'failed', text });
    expect(dialog()).toBeNull();
  });

  it('verlinkt einen bestätigten Stack nach einer Weigerung im offenen Dialog', async () => {
    await openWith(removePreview());
    await type('jellyfin');
    await submit();
    fail(REMOVE_URL, 422, { error: 'remove_refused', violations: [{ code: 'compose_managed', project: 'media' }] });
    await vi.waitFor(() => ctrl.expectOne('/api/docker/compose').flush(composeList()));
    await stable();
    expect(dialog()!.querySelector('a')?.getAttribute('href')).toBe('/stacks/media');
    dialog()!.querySelector<HTMLButtonElement>('button[type=button]')!.click();
    await result;
  });

  it('erste Vorschau not_found → gone', async () => {
    open();
    await vi.waitFor(() => fail(PREVIEW_URL, 404, { error: 'not_found' }));
    await expect(result).resolves.toEqual({ kind: 'gone', text: de['remove.error.not_found'] });
  });

  it('ohne Warnungen beschreibt nur die Zusammenfassung den Dialog', async () => {
    await openWith(removePreview({ warnings: [] }));
    expect(dialog()!.getAttribute('aria-describedby')).toBe('rm-summary');
    expect(dialog()!.querySelector('#rm-warnings')).toBeNull();
  });

  it('Countdown m:ss, ab 30 s in Warnfarbe; einmalige Ansage 20 s vor Ablauf', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
    await openWith(removePreview({ expiresAt: new Date(Date.now() + 65_500).toISOString() }));
    const expiry = () => dialog()!.querySelector('[data-expiry]')!;
    const soon = () => dialog()!.querySelector('[data-expires-soon]')!;
    expect(expiry().textContent).toContain('1:05');
    expect(expiry().classList).not.toContain('expiry-warn');
    expect(soon().getAttribute('aria-live')).toBe('polite');
    expect(soon().textContent!.trim()).toBe('');
    vi.advanceTimersByTime(36_000);
    await stable();
    expect(expiry().textContent).toContain('0:29');
    expect(expiry().classList).toContain('expiry-warn');
    expect(soon().textContent!.trim()).toBe('');
    vi.advanceTimersByTime(10_000);
    await stable();
    expect(soon().textContent!.trim()).toBe(de['remove.expiresSoon']);
    vi.advanceTimersByTime(5_000);
    await stable();
    expect(soon().textContent!.trim()).toBe(de['remove.expiresSoon']);
    dialog()!.querySelector<HTMLButtonElement>('button[type=button]')!.click();
    await result;
  });

  it('Nonce-Ablauf mit anderem Namen in der neuen Vorschau: Eingabe wird geleert', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
    await openWith(removePreview({ expiresAt: new Date(Date.now() + 2000).toISOString() }));
    await type('jellyfin');
    vi.advanceTimersByTime(2500);
    await stable();
    reloadButton()!.click();
    await stable();
    ctrl.expectOne({ method: 'POST', url: PREVIEW_URL }).flush(removePreview({ name: 'jf2', confirmName: 'jf2' }));
    await vi.waitFor(async () => { await stable(); expect(reloadButton()).toBeNull(); });
    expect(input().value).toBe('');
    dialog()!.querySelector<HTMLButtonElement>('button[type=button]')!.click();
    await result;
  });

  it('aria-busy während der Anfrage; nach Fehler Fokus zurück aufs Namensfeld', async () => {
    await openWith(removePreview());
    await type('jellyfin');
    const content = () => dialog()!.querySelector('mat-dialog-content')!;
    expect(content().getAttribute('aria-busy')).toBe('false');
    submitButton().focus();
    await submit();
    expect(content().getAttribute('aria-busy')).toBe('true');
    fail(REMOVE_URL, 409, { error: 'edit_in_progress' });
    await vi.waitFor(async () => { await stable(); expect(document.activeElement).toBe(input()); });
    expect(content().getAttribute('aria-busy')).toBe('false');
    dialog()!.querySelector<HTMLButtonElement>('button[type=button]')!.click();
    await result;
  });

  it('container_not_stopped: Fokus auf „Container stoppen“', async () => {
    await openWith(removePreview());
    await type('jellyfin');
    await submit();
    fail(REMOVE_URL, 409, { error: 'container_not_stopped', state: 'running' });
    await vi.waitFor(async () => {
      await stable();
      expect(document.activeElement).toBe(dialog()!.querySelector('button[data-action=stop]'));
    });
    dialog()!.querySelector<HTMLButtonElement>('button[data-action=stop]')!.click();
    await result;
  });
});
