import { Component, Injector, inject } from '@angular/core';
import { MatButton } from '@angular/material/button';
import {
  MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle,
} from '@angular/material/dialog';
import { firstValueFrom } from 'rxjs';

/** Texte der Rückfrage, bereits übersetzt; Serverdaten nur als Text. */
export interface LeaveDialogData {
  title: string;
  body: string;
  stayLabel: string;
  leaveLabel: string;
}

/** Fragt vor dem Verlassen einer Seite nach; `true` nur bei Klick auf „Verlassen“. */
export async function openLeaveDialog(injector: Injector, data: LeaveDialogData): Promise<boolean> {
  const ref = injector.get(MatDialog).open<LeaveDialog, LeaveDialogData, boolean>(LeaveDialog, {
    data,
    ariaDescribedBy: 'leave-body',
    // Erster Button = „Bleiben“: Enter verwirft nichts aus Versehen.
    autoFocus: 'first-tabbable',
    restoreFocus: true,
    width: 'min(440px, 92vw)',
    panelClass: 'app-dialog',
  });
  return (await firstValueFrom(ref.afterClosed())) === true;
}

@Component({
  selector: 'app-leave-dialog',
  imports: [MatButton, MatDialogTitle, MatDialogContent, MatDialogActions],
  // Verwerfen ist destruktiv: --bad mit Text in --bg (5,3:1, WCAG 1.4.3).
  styles: `
    p { margin: 0; font-size: inherit; }
    button { min-block-size: 44px; }
    .danger {
      --mat-button-filled-container-color: var(--bad);
      --mat-button-filled-label-text-color: var(--bg);
      --mat-button-filled-state-layer-color: var(--bg);
    }`,
  template: `
    <h2 mat-dialog-title>{{ data.title }}</h2>
    <mat-dialog-content><p id="leave-body">{{ data.body }}</p></mat-dialog-content>
    <mat-dialog-actions align="end">
      <button matButton="outlined" type="button" data-action="stay" (click)="ref.close(false)">{{ data.stayLabel }}</button>
      <button matButton="filled" type="button" class="danger" data-action="leave" (click)="ref.close(true)">{{ data.leaveLabel }}</button>
    </mat-dialog-actions>`,
})
export class LeaveDialog {
  protected readonly data = inject<LeaveDialogData>(MAT_DIALOG_DATA);
  protected readonly ref = inject<MatDialogRef<LeaveDialog, boolean>>(MatDialogRef);
}
