import { HttpClient } from '@angular/common/http';
import { Component, OnInit, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute, Router } from '@angular/router';
import { firstValueFrom } from 'rxjs';
import { AuthService } from '../../core/auth/auth.service';
import { LocaleService } from '../../core/i18n/locale.service';

@Component({
  imports: [FormsModule],
  styles: `.box { max-width: 340px; margin: 12vh auto; } input { width: 100%; margin: .25rem 0 1rem; padding: .6rem; background: var(--bg); color: var(--text); border: 1px solid var(--border); border-radius: 6px; } button { width: 100%; padding: .6rem; }`,
  template: `
    <form class="box card" [attr.aria-label]="locale.t('login.ariaForm')" (ngSubmit)="submit()">
      <h2>{{ locale.t('login.title') }}</h2>
      <p class="muted">{{ locale.t('login.subtitle') }}</p>
      @if (created) { <p class="ok">{{ locale.t('login.setupDone') }}</p> }
      <label>{{ locale.t('login.username') }}<input name="u" [(ngModel)]="username" autocomplete="username" autofocus required /></label>
      <label>{{ locale.t('login.password') }}<input name="p" type="password" [(ngModel)]="password" autocomplete="current-password" required /></label>
      @if (error()) { <p class="err">{{ error() }}</p> }
      <button type="submit" [disabled]="busy()">{{ locale.t(busy() ? 'login.submitBusy' : 'login.submit') }}</button>
    </form>`,
})
export class Login implements OnInit {
  protected readonly locale = inject(LocaleService);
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
      this.error.set(this.locale.errorText(e));
    } finally { this.busy.set(false); }
  }
}
