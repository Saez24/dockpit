import { HttpClient } from '@angular/common/http';
import { Component, OnInit, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { HttpErrorResponse } from '@angular/common/http';
import { ActivatedRoute, Router } from '@angular/router';
import { firstValueFrom } from 'rxjs';
import { AuthService } from '../../core/auth/auth.service';

@Component({
  imports: [FormsModule],
  styles: `.box { max-width: 340px; margin: 12vh auto; } input { width: 100%; margin: .25rem 0 1rem; padding: .6rem; background: var(--bg); color: var(--text); border: 1px solid var(--border); border-radius: 6px; } button { width: 100%; padding: .6rem; }`,
  template: `
    <form class="box card" (ngSubmit)="submit()">
      <h2>Dockpit</h2>
      @if (created) { <p class="ok">Administrator angelegt. Du kannst dich jetzt anmelden.</p> }
      <label>Benutzername<input name="u" [(ngModel)]="username" autocomplete="username" autofocus required /></label>
      <label>Passwort<input name="p" type="password" [(ngModel)]="password" autocomplete="current-password" required /></label>
      @if (error()) { <p class="err">{{ error() }}</p> }
      <button type="submit" [disabled]="busy()">Anmelden</button>
    </form>`,
})
export class Login implements OnInit {
  private http = inject(HttpClient);
  protected created = inject(ActivatedRoute).snapshot.queryParamMap.get('setup') === 'ok';
  private auth = inject(AuthService);
  private router = inject(Router);
  protected username = '';
  protected password = '';
  protected busy = signal(false);
  protected error = signal('');

  async ngOnInit() {
    try { // Noch kein Administrator? Dann zur Ersteinrichtung.
      const r = await firstValueFrom(this.http.get<{ needed: boolean }>('/api/setup/status'));
      if (r.needed) this.router.navigate(['/setup']);
    } catch { /* Login trotzdem anzeigen */ }
  }

  async submit() {
    this.busy.set(true); this.error.set('');
    try {
      await this.auth.login(this.username, this.password);
      this.password = '';
      this.router.navigateByUrl('/dashboard');
    } catch (e) {
      const s = (e as HttpErrorResponse).status;
      this.error.set(s === 429 ? 'Zu viele Versuche. Bitte später erneut versuchen.'
        : s === 401 ? 'Anmeldung fehlgeschlagen.' : 'Anmeldedienst nicht erreichbar.');
    } finally { this.busy.set(false); }
  }
}
