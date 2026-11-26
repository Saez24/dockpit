import { Component, Injector, computed, inject, signal } from '@angular/core';
import { FormField, form } from '@angular/forms/signals';
import { MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle } from '@angular/material/dialog';
import { firstValueFrom } from 'rxjs';
import { LocaleService } from '../../core/i18n/locale.service';
import { ConfirmDialogData } from './confirm.service';

/** Öffnet die Bestätigung und liefert `true` nur bei Klick auf die Bestätigen-Schaltfläche. */
export async function openConfirmDialog(injector: Injector, data: ConfirmDialogData): Promise<boolean> {
  const ref = injector.get(MatDialog).open<ConfirmDialog, ConfirmDialogData, boolean>(ConfirmDialog, {
    data,
    ariaDescribedBy: 'cf-body',
    autoFocus: 'input',
    restoreFocus: true,
    width: 'min(520px, 92vw)',
    panelClass: 'app-dialog',
  });
  return (await firstValueFrom(ref.afterClosed())) === true;
}

@Component({
  selector: 'app-confirm-dialog',
  imports: [FormField, MatDialogTitle, MatDialogContent, MatDialogActions],
  styles: `
    label { display: block; margin-top: 1rem; }
    input { width: 100%; margin: .4rem 0 .5rem; padding: .6rem; background: var(--bg); color: var(--text); border: 1px solid var(--border); border-radius: 6px; }
    pre { margin: .4rem 0; padding: .6rem .75rem; background: var(--bg); border: 1px solid var(--border); border-radius: 6px; white-space: pre-wrap; overflow-wrap: anywhere; }
    pre code { background: none; padding: 0; }
    h3 { margin: 1rem 0 0; font-size: .95rem; }
    .danger { background: var(--bad); border-color: var(--bad); color: var(--bg); }`,
  template: `
    <h2 mat-dialog-title>{{ data.title }}</h2>
    <form novalidate (submit)="onSubmit($event)">
      <mat-dialog-content>
        <p id="cf-body">{{ data.body }}</p>
        @if (data.previewCommands.length) {
          <h3>{{ locale.t('confirm.previewTitle') }}</h3>
          <pre><code>{{ preview }}</code></pre>
          @if (data.previewNote) { <p class="muted">{{ data.previewNote }}</p> }
        }
        <p class="muted">{{ locale.t('confirm.audit') }}</p>
        <label for="cf-name">{{ locale.format('confirm.typeName', { name: data.name }) }}</label>
        <input id="cf-name" type="text" [formField]="f.typed" autocomplete="off" autocapitalize="off" spellcheck="false" />
      </mat-dialog-content>
      <mat-dialog-actions align="end">
        <button type="button" (click)="ref.close(false)">{{ locale.t('common.cancel') }}</button>
        <button type="submit" class="danger" [disabled]="!matches()">{{ data.submitLabel }}</button>
      </mat-dialog-actions>
    </form>`,
})
export class ConfirmDialog {
  protected readonly data = inject<ConfirmDialogData>(MAT_DIALOG_DATA);
  protected readonly ref = inject<MatDialogRef<ConfirmDialog, boolean>>(MatDialogRef);
  protected readonly locale = inject(LocaleService);
  /** Nur als Text interpoliert (nie innerHTML); Zeilenumbrüche erhält das <pre>. */
  protected readonly preview = this.data.previewCommands.join('\n');

  private readonly model = signal({ typed: '' });
  protected readonly f = form(this.model);
  /** Exakter Vergleich: Groß-/Kleinschreibung und Leerzeichen zählen. */
  protected readonly matches = computed(() => this.model().typed === this.data.name);

  protected onSubmit(event: Event) {
    event.preventDefault();
    if (this.matches()) this.ref.close(true);
  }
}
