import { HttpClient } from '@angular/common/http';
import { Component, OnInit, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Router } from '@angular/router';
import { firstValueFrom } from 'rxjs';
import { LocaleService } from '../../core/i18n/locale.service';

@Component({
  imports: [FormsModule],
  styles: `.box { max-width: 460px; margin: 8vh auto; } input:not([type=checkbox]) { width: 100%; margin: .25rem 0 1rem; padding: .6rem; background: var(--bg); color: var(--text); border: 1px solid var(--border); border-radius: 6px; } button[type=submit] { width: 100%; padding: .6rem; } .chk { display: flex; gap: .6rem; align-items: flex-start; margin-bottom: 1rem; }`,
  template: `
    <form class="box card" [attr.aria-label]="locale.t('setup.ariaForm')" (ngSubmit)="submit()">
      <h2>{{ locale.t('setup.title') }}</h2>
      <p class="muted">{{ locale.t('setup.intro') }} {{ locale.t('setup.codeHint') }}
        <code>sudo dockpit-helper setup-info</code> {{ locale.t('setup.codeHintAlt') }}</p>
      <label>{{ locale.t('setup.code') }}<input name="c" [(ngModel)]="code" autocomplete="off" [placeholder]="locale.t('setup.codePlaceholder')" required /></label>
      <label>{{ locale.t('setup.username') }}<input name="u" [(ngModel)]="username" autocomplete="username" required /></label>
      <label>{{ locale.t('setup.password') }}<input name="p" type="password" [(ngModel)]="password" autocomplete="new-password" required /></label>
      <label>{{ locale.t('setup.passwordRepeat') }}<input name="p2" type="password" [(ngModel)]="password2" autocomplete="new-password" required /></label>
      <label class="chk"><input name="s" type="checkbox" [(ngModel)]="sudo" />
        <span>{{ locale.t('setup.sudoLabel') }}<br>
        <span class="muted">{{ locale.t('setup.sudoHelp') }} {{ locale.t('setup.sudoNote') }}</span></span></label>
      @if (error()) { <p class="err">{{ error() }}</p> }
      <button type="submit" [disabled]="busy()">{{ locale.t(busy() ? 'setup.submitBusy' : 'setup.submit') }}</button>
    </form>`,
})
export class Setup implements OnInit {
  protected readonly locale = inject(LocaleService);
  private http = inject(HttpClient);
  private router = inject(Router);
  protected code = ''; protected username = ''; protected password = ''; protected password2 = ''; protected sudo = true;
  protected busy = signal(false);
  protected error = signal('');

  async ngOnInit() {
    try {
      const r = await firstValueFrom(this.http.get<{ needed: boolean }>('/api/setup/status'));
      if (!r.needed) this.router.navigate(['/login']);
    } catch (e) { this.error.set(this.locale.errorText(e)); }
  }

  async submit() {
    if (this.password !== this.password2) { this.error.set(this.locale.t('setup.passwordsMismatch')); return; }
    this.busy.set(true); this.error.set('');
    try {
      await firstValueFrom(this.http.post('/api/setup', { code: this.code, username: this.username, password: this.password, sudo: this.sudo }));
      this.password = this.password2 = '';
      this.router.navigate(['/login'], { queryParams: { setup: 'ok' } });
    } catch (e) {
      this.error.set(this.locale.errorText(e));
    } finally { this.busy.set(false); }
  }
}
