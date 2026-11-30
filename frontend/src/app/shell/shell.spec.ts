import { Component, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import de from '../../i18n/de.json';
import { AuthService } from '../core/auth/auth.service';
import { LOCALE_LOADER } from '../core/i18n/locale-messages';
import { LocaleService } from '../core/i18n/locale.service';
import { DashboardLayout } from '../core/layout/dashboard-layout';
import { Shell } from './shell';

@Component({ template: '' })
class TestPage {}

describe('Shell', () => {
  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [
        provideRouter([
          { path: 'dashboard', component: TestPage },
          { path: 'containers', component: TestPage },
          { path: 'stacks', component: TestPage },
        ]),
        { provide: AuthService, useValue: { user: signal('anna'), canElevate: signal(false), elevated: signal(false) } },
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
  });

  it('markiert die aktive Seite in der Hauptnavigation des Kopfs', async () => {
    const fixture = TestBed.createComponent(Shell);
    const router = TestBed.inject(Router);
    const root = fixture.nativeElement as HTMLElement;
    fixture.detectChanges();

    for (const route of ['/dashboard', '/containers', '/stacks']) {
      await router.navigateByUrl(route);
      await fixture.whenStable();
      fixture.detectChanges();

      const active = root.querySelectorAll('header nav a[aria-current="page"]');
      expect(active).toHaveLength(1);
      expect(active[0].getAttribute('href')).toBe(route);
      expect(active[0].classList.contains('active')).toBe(true);
    }
  });

  it('führt „Stacks“ direkt nach „Container“', () => {
    const fixture = TestBed.createComponent(Shell);
    fixture.detectChanges();
    const links = [...(fixture.nativeElement as HTMLElement).querySelectorAll('header nav a')].map((a) => a.getAttribute('href'));
    expect(links.slice(0, 3)).toEqual(['/dashboard', '/containers', '/stacks']);
    expect((fixture.nativeElement as HTMLElement).querySelector('header nav a[href="/stacks"]')?.textContent?.trim()).toBe(de['nav.stacks']);
  });

  it('zeigt das Layout-Schloss nur im Dashboard und lässt es ohne Verwaltungszugriff bedienen', () => {
    const fixture = TestBed.createComponent(Shell);
    const layout = TestBed.inject(DashboardLayout);
    const root = fixture.nativeElement as HTMLElement;
    const lock = () => root.querySelector<HTMLButtonElement>('.topbar .layout-lock');
    fixture.detectChanges();
    expect(lock()).toBeNull();

    layout.mount();
    fixture.detectChanges();
    expect(root.querySelector<HTMLButtonElement>('.admin')?.disabled).toBe(true);
    expect(lock()?.getAttribute('aria-pressed')).toBe('false');
    lock()?.click();
    fixture.detectChanges();
    expect(lock()?.getAttribute('aria-pressed')).toBe('true');

    layout.unmount();
    fixture.detectChanges();
    expect(lock()).toBeNull();
  });
});
