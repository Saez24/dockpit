import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { provideZonelessChangeDetection } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Title } from '@angular/platform-browser';
import { provideRouter } from '@angular/router';
import de from '../../../../i18n/de.json';
import { LIST, MEDIA, TEST_STACK } from '../../../core/api/stack.fixtures';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { StackList, STACKS_REFRESH_MS } from './stack-list';

const t = de as Record<string, string>;
const fmt = (key: string, params: Record<string, string | number>) =>
  Object.entries(params).reduce((text, [k, v]) => text.replaceAll(`{${k}}`, String(v)), t[key]);

describe('StackList', () => {
  let fixture: ComponentFixture<StackList>;
  let ctrl: HttpTestingController;
  let el: HTMLElement;
  const URL = '/api/docker/stacks';

  async function settle() {
    for (let i = 0; i < 3; i++) {
      TestBed.tick();
      await new Promise((r) => setTimeout(r, 0));
    }
    fixture.detectChanges();
  }

  const alertRegion = () => el.querySelector('[role="alert"]')!;
  const statusRegion = () => el.querySelector('[role="status"]')!;
  const stack = (name: string) => el.querySelector<HTMLElement>(`article[data-stack="${name}"]`)!;

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [
        provideZonelessChangeDetection(),
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
    ctrl = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(StackList);
    el = fixture.nativeElement;
    await settle();
  });

  afterEach(() => {
    vi.useRealTimers();
    fixture.destroy();
    ctrl.verify();
  });

  it('Laden: Status bis zur ersten Antwort, dann Liste und Titel', async () => {
    expect(statusRegion().textContent).toContain(t['stacks.list.loading']);
    expect(alertRegion().textContent?.trim()).toBe('');
    ctrl.expectOne(URL).flush(LIST);
    await settle();
    expect(statusRegion().textContent?.trim()).toBe('');
    expect(el.querySelectorAll('article')).toHaveLength(2);
    expect(TestBed.inject(Title).getTitle()).toBe(fmt('stacks.docTitle', { title: t['stacks.title'] }));
  });

  it('Stack mit Diensten: Link, Hinweise, Status, Drift, verwaiste Dienste', async () => {
    ctrl.expectOne(URL).flush(LIST);
    await settle();
    const media = stack('media');
    expect(media.querySelector('h3 a')?.getAttribute('href')).toBe('/stacks/media');
    expect(media.querySelector('[data-note="draft"]')?.textContent).toContain(t['stacks.list.draftChanged']);
    expect(media.querySelector('[data-mark="not-deployed"]')).toBeNull();
    const rows = media.querySelectorAll('li.service');
    expect(rows).toHaveLength(2);
    expect(rows[0].textContent).toContain('media-app-1');
    expect(rows[0].textContent).toContain('ghcr.io/x/app:2.1');
    expect(rows[0].textContent).toContain(t['stacks.state.running']);
    expect(rows[0].querySelector('[role="img"]')?.getAttribute('aria-label')).toBe(t['stacks.health.healthy']);
    expect(rows[0].querySelector('[data-sync="drift"]')?.textContent).toContain(t['stacks.sync.drift']);
    expect(rows[1].textContent).toContain(t['stacks.state.exited']);
    expect(rows[1].querySelector('[data-sync]')).toBeNull();
    expect(media.querySelector('[data-note="orphaned"]')?.textContent).toContain(fmt('stacks.list.orphaned.other', { n: 2 }));
    // applied ist der Normalfall: kein Ergebnis-Hinweis.
    expect(media.querySelector('[data-note="outcome"]')).toBeNull();
  });

  it('nie bereitgestellt: Marke, keine Dienstzeilen', async () => {
    ctrl.expectOne(URL).flush(LIST);
    await settle();
    const test = stack('test');
    expect(test.querySelector('[data-mark="not-deployed"]')?.textContent).toContain(t['stacks.list.notDeployed']);
    expect(test.querySelector('li.service')).toBeNull();
  });

  it.each([
    ['rolled_back', 'warn'],
    ['interrupted', 'warn'],
    ['rollback_failed', 'err'],
  ] as const)('letztes Ergebnis %s: Hinweis in %s', async (outcome, cls) => {
    ctrl.expectOne(URL).flush({ ...LIST, stacks: [{ ...MEDIA, lastOutcome: outcome }] });
    await settle();
    const note = stack('media').querySelector('[data-note="outcome"]')!;
    expect(note.textContent).toContain(fmt('stacks.list.lastOutcome', { outcome: t[`stacks.outcome.${outcome}`] }));
    expect(note.classList.contains(cls)).toBe(true);
  });

  it('Ablage fehlerhaft und laufende Bereitstellung als Marken', async () => {
    ctrl.expectOne(URL).flush({ ...LIST, stacks: [{ ...TEST_STACK, state: 'broken', applying: true }] });
    await settle();
    const marks = stack('test').querySelector('.marks')!.textContent!;
    expect(marks).toContain(t['stacks.state.broken']);
    expect(marks).toContain(t['stacks.job.title']);
  });

  it('Nicht von Dockpit verwaltet: Namen als Text, keine Links', async () => {
    ctrl.expectOne(URL).flush(LIST);
    await settle();
    const section = el.querySelector('[data-unmanaged]')!;
    expect(section.querySelector('h3')?.textContent).toContain(t['stacks.unmanaged.title']);
    expect([...section.querySelectorAll('li')].map((li) => li.textContent)).toEqual(['nextcloud', 'immich']);
    expect(section.querySelector('a')).toBeNull();
    expect(section.textContent).toContain(t['stacks.unmanaged.importLater']);
  });

  it('leer: Einladung mit Button, fremde Projekte trotzdem', async () => {
    ctrl.expectOne(URL).flush({ stacks: [], unmanagedProjects: ['nextcloud'] });
    await settle();
    expect(el.querySelector('[data-empty]')?.textContent).toContain(t['stacks.list.emptyTitle']);
    expect(el.querySelector('[data-action="create-empty"]')?.getAttribute('href')).toBe('/stacks/new');
    expect(el.querySelector('[data-unmanaged]')).not.toBeNull();
    expect(el.querySelector('article')).toBeNull();
  });

  it('Docker nicht erreichbar: Hinweis, keine Dienstzeilen, Marken bleiben', async () => {
    ctrl.expectOne(URL).flush({ ...LIST, stacks: [{ ...MEDIA, services: [] }, TEST_STACK], dockerUnavailable: true });
    await settle();
    expect(el.querySelector('[data-docker-unavailable]')?.textContent).toContain(t['stacks.list.dockerUnavailable']);
    expect(el.querySelector('li.service')).toBeNull();
    expect(stack('test').querySelector('[data-mark="not-deployed"]')).not.toBeNull();
  });

  it('stack_unavailable: Meldung, „Stack anlegen“ gesperrt aber fokussierbar', async () => {
    ctrl.expectOne(URL).flush({ error: 'stack_unavailable' }, { status: 503, statusText: 'Unavailable' });
    await settle();
    expect(alertRegion().textContent).toContain(t['errors.stack_unavailable']);
    const create = el.querySelector<HTMLButtonElement>('button[data-action="create"]')!;
    expect(create.getAttribute('aria-disabled')).toBe('true');
    expect(create.getAttribute('aria-describedby')).toBe('stack-create-hint');
    expect(el.querySelector('a[data-action="create"]')).toBeNull();
  });

  it('Refresh-Fehler: letzte Liste bleibt stehen, Erneut versuchen lädt neu', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
    fixture.destroy();
    fixture = TestBed.createComponent(StackList);
    el = fixture.nativeElement;
    await settle();
    // Anfrage der ersten (zerstörten) Instanz ist abgebrochen; die neue beantworten.
    ctrl.match(URL).filter((r) => !r.cancelled).forEach((r) => r.flush(LIST));
    await settle();
    vi.advanceTimersByTime(STACKS_REFRESH_MS);
    await settle();
    ctrl.expectOne(URL).flush({ error: 'docker_error' }, { status: 502, statusText: 'Bad Gateway' });
    await settle();
    expect(el.querySelectorAll('article')).toHaveLength(2);
    expect(alertRegion().textContent).toContain(t['stacks.list.error']);
    alertRegion().querySelector('button')!.click();
    await settle();
    ctrl.expectOne(URL).flush(LIST);
    await settle();
    expect(alertRegion().textContent?.trim()).toBe('');
  });

  it('falsche Antwortform: Fehler statt halb gerenderter Daten', async () => {
    ctrl.expectOne(URL).flush({ stacks: [{ name: '<img>' }], unmanagedProjects: [] });
    await settle();
    expect(alertRegion().textContent).toContain(t['errors.unknown']);
    expect(el.querySelector('article')).toBeNull();
  });
});
