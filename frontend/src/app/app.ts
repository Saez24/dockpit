import { Component, inject } from '@angular/core';
import { Router, RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { AuthService } from './auth.service';
import { ElevateDialog } from './elevate-dialog';

@Component({
  imports: [RouterOutlet, RouterLink, RouterLinkActive, ElevateDialog],
  selector: 'app-root',
  styleUrl: './app.scss',
  templateUrl: './app.html',
})
export class App {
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
