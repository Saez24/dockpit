import { Component, inject } from '@angular/core';
import { Router, RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { AuthService } from '../core/auth/auth.service';
import { LocaleService } from '../core/i18n/locale.service';
import { DashboardLayout } from '../core/layout/dashboard-layout';

/** App-Rahmen: Navigation, Statusleiste (Verwaltungszugriff) und Router-Outlet. */
@Component({
  imports: [RouterOutlet, RouterLink, RouterLinkActive],
  selector: 'app-shell',
  styleUrl: './shell.scss',
  templateUrl: './shell.html',
})
export class Shell {
  protected auth = inject(AuthService);
  protected readonly locale = inject(LocaleService);
  protected readonly dashboardLayout = inject(DashboardLayout);
  private router = inject(Router);
  protected readonly nav = [
    { path: '/dashboard', labelKey: 'nav.dashboard' },
    { path: '/containers', labelKey: 'nav.containers' },
    { path: '/stacks', labelKey: 'nav.stacks' },
    { path: '/users', labelKey: 'nav.users' },
    { path: '/shares', labelKey: 'nav.shares' },
  ];

  protected async logout() {
    await this.auth.logout();
    this.router.navigate(['/login']);
  }

  protected toggleAdmin() {
    if (this.auth.elevated()) void this.auth.dropElevation();
    else void this.auth.requestElevation();
  }
}
