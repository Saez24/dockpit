import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import de from '../../../../../i18n/de.json';
import { JOB, composeList, composeProject } from '../../../../core/api/compose.fixtures';
import { AuthService } from '../../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../../core/i18n/locale-messages';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { ComposeStackList } from './list';

describe('ComposeStackList: Stoppen und Starten', () => {
  let fixture: ComponentFixture<ComposeStackList>;
  let http: HttpTestingController;
  let el: HTMLElement;

  async function settle() {
    for (let i = 0; i < 4; i++) {
      TestBed.tick();
      await new Promise((r) => setTimeout(r, 0));
    }
    fixture.detectChanges();
  }

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(), provideHttpClientTesting(), provideRouter([]),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: AuthService, useValue: { canElevate: signal(true), elevated: signal(false) } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    http = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(ComposeStackList);
    el = fixture.nativeElement;
    await settle();
    http.expectOne('/api/docker/compose').flush(composeList({
      projects: [composeProject('media'), composeProject('web', { state: 'stopped' })],
    }));
    await settle();
  });

  afterEach(() => fixture.destroy());

  const button = (stack: string) => el.querySelector<HTMLButtonElement>(`[data-stack="${stack}"] button`)!;

  it('genau eine Aktion je Zeile; ein Klick öffnet die Stack-Seite mit dem Job', async () => {
    const navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
    expect(button('media').dataset['action']).toBe('stop');
    expect(button('web').dataset['action']).toBe('start');
    button('media').click();
    await settle();
    http.expectOne({ method: 'POST', url: '/api/docker/compose/media/stop' }).flush({ jobId: JOB });
    await settle();
    expect(navigate).toHaveBeenCalledWith(['/stacks', 'media'], { state: { composeJob: JOB } });
  });

  it('abgelehntes Starten zeigt die Befunde in der Zeile', async () => {
    button('web').click();
    await settle();
    http.expectOne('/api/docker/compose/web/start').flush(
      { error: 'compose_invalid', findings: [{ code: 'path_protected', path: '/root' }] },
      { status: 422, statusText: 'x' });
    await settle();
    expect(el.querySelector('[data-stack="web"] [data-findings]')?.textContent).toContain('/root');
  });

  it.each([['popstate', ''], ['imperative', 'Registrierung']])('State bei %s', async (trigger, expected) => {
    vi.spyOn(TestBed.inject(Router), 'currentNavigation').mockReturnValue(
      { trigger, extras: { state: { composeUnregistered: 'web' } } } as never);
    const other = TestBed.createComponent(ComposeStackList);
    other.detectChanges();
    const text = (other.nativeElement as HTMLElement).textContent ?? '';
    expect(text.includes((de as Record<string, string>)['compose.unregister.done'].replace('{name}', 'web'))).toBe(expected !== '');
    TestBed.tick();
    http.match('/api/docker/compose');
    other.destroy();
  });
});
