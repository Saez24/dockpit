import { HttpClient, HttpErrorResponse } from '@angular/common/http';
import { Component, OnInit, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Router } from '@angular/router';
import { firstValueFrom } from 'rxjs';

@Component({
  imports: [FormsModule],
  styles: `.box { max-width: 460px; margin: 8vh auto; } input:not([type=checkbox]) { width: 100%; margin: .25rem 0 1rem; padding: .6rem; background: var(--bg); color: var(--text); border: 1px solid var(--border); border-radius: 6px; } button[type=submit] { width: 100%; padding: .6rem; } .chk { display: flex; gap: .6rem; align-items: flex-start; margin-bottom: 1rem; }`,
  template: `
    <form class="box card" (ngSubmit)="submit()">
      <h2>Dockpit einrichten</h2>
      <p class="muted">Es gibt noch keinen Administrator. Den Einrichtungscode findest du auf dem Server:
        <code>sudo dockpit-helper setup-info</code> (oder in der Ausgabe der Installation).</p>
      <label>Einrichtungscode<input name="c" [(ngModel)]="code" autocomplete="off" placeholder="XXXX-XXXX-XXXX-XXXX" required /></label>
      <label>Benutzername<input name="u" [(ngModel)]="username" autocomplete="username" required /></label>
      <label>Passwort (mind. 12 Zeichen)<input name="p" type="password" [(ngModel)]="password" autocomplete="new-password" required /></label>
      <label>Passwort wiederholen<input name="p2" type="password" [(ngModel)]="password2" autocomplete="new-password" required /></label>
      <label class="chk"><input name="s" type="checkbox" [(ngModel)]="sudo" />
        <span>Verwaltungszugriff erlauben (Gruppe <code>sudo</code>) – nötig für Updates und Systemänderungen.<br>
        <span class="muted">Das Konto ist nur für Dockpit gedacht (keine Shell, kein SSH-Login).</span></span></label>
      @if (error()) { <p class="err">{{ error() }}</p> }
      <button type="submit" [disabled]="busy()">Administrator anlegen</button>
    </form>`,
})
export class Setup implements OnInit {
  private http = inject(HttpClient);
  private router = inject(Router);
  protected code = ''; protected username = ''; protected password = ''; protected password2 = ''; protected sudo = true;
  protected busy = signal(false);
  protected error = signal('');

  async ngOnInit() {
    try {
      const r = await firstValueFrom(this.http.get<{ needed: boolean }>('/api/setup/status'));
      if (!r.needed) this.router.navigate(['/login']);
    } catch { this.error.set('Dienst nicht erreichbar.'); }
  }

  async submit() {
    if (this.password !== this.password2) { this.error.set('Die Passwörter stimmen nicht überein.'); return; }
    this.busy.set(true); this.error.set('');
    try {
      await firstValueFrom(this.http.post('/api/setup', { code: this.code, username: this.username, password: this.password, sudo: this.sudo }));
      this.password = this.password2 = '';
      this.router.navigate(['/login'], { queryParams: { setup: 'ok' } });
    } catch (e) {
      const he = e as HttpErrorResponse;
      this.error.set(he.error?.error ?? 'Einrichtung fehlgeschlagen.');
    } finally { this.busy.set(false); }
  }
}
