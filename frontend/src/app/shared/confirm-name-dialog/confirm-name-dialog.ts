import { Component, Injector, inject, signal } from '@angular/core';
import { MatButton } from '@angular/material/button';
import {
  MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle,
} from '@angular/material/dialog';
import { firstValueFrom } from 'rxjs';
import { LocaleService } from '../../core/i18n/locale.service';
import { SafeText } from '../safe-text/safe-text';

export interface ConfirmNameData {
  title: string;
  intro: string;
  /** Was betroffen ist. Kürzt der Server die Liste, sagt `intro` das. */
  items: string[];
  /** Einzutippender Name. */
  name: string;
  submitLabel: string;
}

/** Destruktive Bestätigung durch Eintippen des Namens; `true` nur dann. */
export async function openConfirmName(injector: Injector, data: ConfirmNameData): Promise<boolean> {
  const ref = injector.get(MatDialog).open<ConfirmNameDialog, ConfirmNameData, boolean>(ConfirmNameDialog, {
    data,
    role: 'alertdialog',
    autoFocus: 'first-heading',
    restoreFocus: true,
    width: 'min(440px, 92vw)',
    panelClass: 'app-dialog',
  });
  return (await firstValueFrom(ref.afterClosed())) === true;
}

@Component({
  selector: 'app-confirm-name-dialog',
  imports: [MatButton, MatDialogTitle, MatDialogContent, MatDialogActions, SafeText],
  styles: `
    ul { max-block-size: 40dvh; overflow: auto; font-family: var(--font-mono); }
    label { display: block; margin-block: var(--space-3) var(--space-1); }
    input {
      box-sizing: border-box; inline-size: 100%; min-block-size: 44px; padding: 0 var(--space-3); font: inherit;
      color: var(--text); background: var(--bg); border: 1px solid var(--field-outline); border-radius: var(--r-sm);
    }
    button { min-block-size: 44px; }
    .danger {
      --mat-button-filled-container-color: var(--bad);
      --mat-button-filled-label-text-color: var(--bg);
    }`,
  template: `
    <h2 mat-dialog-title tabindex="-1">{{ data.title }}</h2>
    <mat-dialog-content>
      <p>{{ data.intro }}</p>
      @if (data.items.length) {
        <ul>@for (item of data.items; track item) { <li><app-safe-text [text]="item" [note]="false" /></li> }</ul>
      }
      <label for="confirm-name">{{ locale.format('confirm.typeName', { name: data.name }) }}</label>
      <input id="confirm-name" type="text" autocomplete="off" autocapitalize="off" spellcheck="false" [value]="typed()"
        (input)="typed.set($any($event.target).value)" />
    </mat-dialog-content>
    <mat-dialog-actions align="end">
      <button matButton="outlined" type="button" data-action="cancel" (click)="ref.close(false)">{{ locale.t('common.cancel') }}</button>
      <button matButton="filled" type="button" class="danger" data-action="confirm" [disabled]="typed() !== data.name"
        (click)="ref.close(true)">{{ data.submitLabel }}</button>
    </mat-dialog-actions>`,
})
export class ConfirmNameDialog {
  protected readonly locale = inject(LocaleService);
  protected readonly data = inject<ConfirmNameData>(MAT_DIALOG_DATA);
  protected readonly ref = inject<MatDialogRef<ConfirmNameDialog, boolean>>(MatDialogRef);
  protected readonly typed = signal('');
}
