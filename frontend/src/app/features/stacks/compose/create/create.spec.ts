import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { ActivatedRoute, Router, convertToParamMap, provideRouter } from '@angular/router';
import de from '../../../../../i18n/de.json';
import { composeList } from '../../../../core/api/compose.fixtures';
import { AuthService } from '../../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../../core/i18n/locale-messages';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { ComposeStackCreate } from './create';

describe('ComposeStackCreate', () => {
  let fixture: ComponentFixture<ComposeStackCreate>;
  let http: HttpTestingController;
  let el: HTMLElement;
  let navigate: ReturnType<typeof vi.spyOn>;

  async function settle() {
    for (let i = 0; i < 4; i++) {
      TestBed.tick();
      await new Promise((r) => setTimeout(r, 0));
    }
    fixture.detectChanges();
  }
  async function type(selector: string, value: string) {
    const input = el.querySelector<HTMLInputElement>(selector)!;
    input.value = value;
    input.dispatchEvent(new Event('input'));
    await settle();
  }

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(), provideHttpClientTesting(), provideRouter([]),
        { provide: LOCALE_LOADER, useValue: async () => de },
        { provide: AuthService, useValue: { user: signal('alex'), elevated: signal(true) } },
        { provide: ActivatedRoute, useValue: { snapshot: { queryParamMap: convertToParamMap({}) } } },
      ],
    });
    await TestBed.inject(LocaleService).init();
    http = TestBed.inject(HttpTestingController);
    navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
    fixture = TestBed.createComponent(ComposeStackCreate);
    el = fixture.nativeElement;
    await settle();
    http.expectOne('/api/docker/compose').flush(composeList());
    await settle();
  });

  afterEach(() => fixture.destroy());

  it('schlägt den Ordner vor, registriert und übergibt an die Stack-Seite ohne YAML im State', async () => {
    await type('#compose-name', 'web');
    expect(el.querySelector<HTMLInputElement>('#compose-dir')!.value).toBe('/home/alex/compose/web');
    await type('textarea', 'services: {}');
    el.querySelector<HTMLButtonElement>('[data-action="deploy"]')!.click();
    const register = await vi.waitFor(() => http.expectOne('/api/docker/compose/web'));
    expect(register.request.body).toEqual({ dir: '/home/alex/compose/web', file: 'compose.yaml', yaml: 'services: {}' });
    register.flush({ revision: 'r1' });
    await settle();
    expect(navigate).toHaveBeenCalledWith(['/stacks', 'web'],
      { replaceUrl: true, state: { compose: { deploy: true, pull: 'missing', wait: 60 } } });
  });

  it('compose_file_exists: bietet „Vorhandene Datei übernehmen“ an', async () => {
    await type('#compose-name', 'web');
    await type('textarea', 'services: {}');
    el.querySelector<HTMLButtonElement>('[data-action="save-only"]')!.click();
    (await vi.waitFor(() => http.expectOne('/api/docker/compose/web')))
      .flush({ error: 'compose_file_exists' }, { status: 409, statusText: 'Conflict' });
    await settle();
    el.querySelector<HTMLButtonElement>('[data-action="adopt"]')!.click();
    await settle();
    expect(el.querySelector('textarea')).toBeNull();
    el.querySelector<HTMLButtonElement>('[data-action="adopt-submit"]')!.click();
    const register = await vi.waitFor(() => http.expectOne('/api/docker/compose/web'));
    expect(register.request.body).toEqual({ dir: '/home/alex/compose/web', file: 'compose.yaml' });
  });
});
