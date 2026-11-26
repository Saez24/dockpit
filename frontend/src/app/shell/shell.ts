import { Component, inject } from '@angular/core';
import { Router, RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { AuthService } from '../core/auth/auth.service';

/** App-Rahmen: Navigation, Statusleiste (Verwaltungszugriff) und Router-Outlet. */
@Component({
  imports: [RouterOutlet, RouterLink, RouterLinkActive],
  selector: 'app-shell',
  styleUrl: './shell.scss',
  templateUrl: './shell.html',
})
export class Shell {
  protected auth = inject(AuthService);
  private router = inject(Router);
  protected readonly nav = [
    { path: '/dashboard', label: 'Dashboard' },
    { path: '/containers', label: 'Container' },
    { path: '/users', label: 'Benutzer' },
    { path: '/shares', label: 'Freigaben' },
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
