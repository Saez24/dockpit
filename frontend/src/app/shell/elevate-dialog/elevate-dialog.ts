import { Component, ElementRef, effect, inject, signal, viewChild } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { HttpErrorResponse } from '@angular/common/http';
import { AuthService } from '../../core/auth/auth.service';

@Component({
  selector: 'app-elevate-dialog',
  imports: [FormsModule],
  styles: `
    .backdrop { position: fixed; inset: 0; background: rgba(0,0,0,.6); display: grid; place-items: center; z-index: 10; }
    .box { width: min(420px, 92vw); } input { width: 100%; margin: .5rem 0 1rem; padding: .6rem; background: var(--bg); color: var(--text); border: 1px solid var(--border); border-radius: 6px; }
    .row { display: flex; gap: .5rem; justify-content: flex-end; }`,
  template: `
    @if (auth.dialogOpen()) {
      <div class="backdrop" (click)="cancel()">
        <form class="box card" role="dialog" aria-modal="true" aria-labelledby="el-t" (click)="$event.stopPropagation()" (ngSubmit)="submit()" (keydown.escape)="cancel()">
          <h2 id="el-t">Verwaltungszugriff</h2>
          <p class="muted">Für diese Aktion sind erweiterte Rechte nötig. Bestätige mit deinem Passwort
            ({{ auth.user() }}). Der Zugriff endet nach 15 Minuten Inaktivität oder wenn du ihn selbst beendest.</p>
          <input #pw name="pw" type="password" [(ngModel)]="password" autocomplete="current-password" placeholder="Passwort" required />
          @if (error()) { <p class="err">{{ error() }}</p> }
          <div class="row">
            <button type="button" (click)="cancel()">Abbrechen</button>
            <button type="submit" [disabled]="busy()">Freischalten</button>
          </div>
        </form>
      </div>
    }`,
})
export class ElevateDialog {
  protected auth = inject(AuthService);
  protected password = '';
  protected busy = signal(false);
  protected error = signal('');
  private pw = viewChild<ElementRef<HTMLInputElement>>('pw');

  constructor() {
    effect(() => {
      if (this.auth.dialogOpen()) {
        this.password = ''; this.error.set('');
        setTimeout(() => this.pw()?.nativeElement.focus());
      }
    });
  }

  protected async submit() {
    this.busy.set(true); this.error.set('');
    try {
      await this.auth.elevate(this.password);
      this.password = '';
    } catch (e) {
      const s = (e as HttpErrorResponse).status;
      this.error.set(s === 429 ? 'Zu viele Versuche. Bitte später erneut versuchen.'
        : s === 401 ? 'Passwort falsch oder dein Benutzer darf keinen Verwaltungszugriff erhalten (Gruppe sudo).'
        : 'Dienst nicht erreichbar.');
    } finally { this.busy.set(false); }
  }

  protected cancel() { this.auth.closeDialog(false); }
}
