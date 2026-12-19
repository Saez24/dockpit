import { DatePipe } from '@angular/common';
import { Component, computed, DestroyRef, inject, Injector, signal } from '@angular/core';
import { FormField, form } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import {
  MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle,
} from '@angular/material/dialog';
import { firstValueFrom } from 'rxjs';
import { SecretFolderChange } from '../../../core/api/secret-folder';
import { createCountdown } from '../../../core/api/retry-after';
import { LocaleService } from '../../../core/i18n/locale.service';
import { minutesSeconds, STACK_EXPIRES_SOON_SECONDS, stackNonceSeconds } from '../shared/stack-errors';
import { SecretFolderChanges } from './secret-folder-changes';

export interface SecretFolderDialogData {
  mode: 'release' | 'revoke';
  /** Relativer Pfad, zugleich der einzugebende Name. */
  path: string;
  fullPath: string;
  expiresAt: string;
  /** Freigeben: Dateien, die bei `loose_mode` lesbar bleiben; kann trotz Warnung leer sein. */
  loose: string[];
  looseWarning: boolean;
  /** Freigeben: Änderungen, die Dockpit dabei ausführt (alle), samt Home zur Anzeige. */
  changes?: SecretFolderChange[];
  home?: string;
  strict?: boolean;
  /** Der Eintrag eines abgebrochenen Laufs entfällt (`interrupted_cleared`). */
  interruptedCleared?: boolean;
  /** Widerrufen. */
  owner?: { name: string; uid: number; own: boolean; createdAt: string };
  submit: (confirmName: string) => Promise<void>;
}

/** Die Nonce ist nach jeder Antwort verbraucht; die Seite zeigt den Fehler und prüft neu. */
export type SecretFolderDialogResult = { kind: 'done' } | { kind: 'failed'; error: unknown };

export async function openSecretFolderDialog(
  injector: Injector, data: SecretFolderDialogData,
): Promise<SecretFolderDialogResult | undefined> {
  const ref = injector.get(MatDialog).open<SecretFolderDialog, SecretFolderDialogData, SecretFolderDialogResult>(SecretFolderDialog, {
    data, role: 'alertdialog', ariaLabelledBy: 'secret-folder-title', autoFocus: 'first-heading',
    restoreFocus: true, width: 'min(560px, 94vw)', maxHeight: '92vh', panelClass: 'app-dialog',
  });
  const unregister = injector.get(DestroyRef).onDestroy(() => ref.close());
  try {
    return await firstValueFrom(ref.afterClosed());
  } finally {
    unregister();
  }
}

/** Namensbestätigung für Freigeben und Widerrufen (stack-folders.md §9, §12). */
@Component({
  imports: [DatePipe, FormField, MatButton, MatDialogActions, MatDialogContent, MatDialogTitle, SecretFolderChanges],
  template: `
    <h2 mat-dialog-title id="secret-folder-title">
      {{ locale.t(release ? 'secretFolders.release.title' : 'secretFolders.revoke.title') }}
    </h2>
    <form novalidate (submit)="submit($event)">
      <mat-dialog-content [attr.aria-busy]="busy()">
        <p class="mono">{{ data.fullPath }}</p>
        @if (data.owner; as owner) {
          <p>{{ locale.format(owner.own ? 'secretFolders.revoke.ownOwner' : 'secretFolders.revoke.foreignOwner', { owner: owner.name, uid: owner.uid }) }}
            · {{ owner.createdAt | date: 'dd.MM.yyyy, HH:mm' }}</p>
          <p>{{ locale.t('secretFolders.revoke.effect') }}</p>
          <p class="warn" data-values-remain>{{ locale.t('secretFolders.revoke.valuesRemain') }}</p>
        } @else {
          @if (data.changes?.length) {
            <p>{{ locale.t('secretFolders.release.effectChanges') }}</p>
            <app-secret-folder-changes [changes]="data.changes!" [home]="data.home!" />
          } @else {
            <p>{{ locale.t('secretFolders.release.effect') }}</p>
          }
          @if (data.strict) {
            <p class="warn" data-strict-hint><span aria-hidden="true">⚠</span> {{ locale.t('secretFolders.strictHint') }}</p>
          }
          @if (data.interruptedCleared) {
            <p class="warn" data-warning="interrupted_cleared">
              <span aria-hidden="true">⚠</span> {{ locale.t('secretFolders.warning.interrupted_cleared') }}
            </p>
          }
          <p class="warn">{{ locale.t('secretFolders.release.values') }}</p>
        }
        @if (data.looseWarning) {
          <div class="warn" data-warning="loose_mode">
            <p>{{ locale.t('secretFolders.warning.loose_mode') }}</p>
            <ul>@for (entry of data.loose; track $index) { <li class="mono">{{ entry }}</li> }</ul>
          </div>
        }
        <label for="secret-folder-name">{{ locale.format('secretFolders.confirm.typeName', { name: data.path }) }}</label>
        <input id="secret-folder-name" [formField]="fields.name" autocomplete="off" autocapitalize="off" spellcheck="false">
        <p class="muted" data-countdown>
          @if (busy()) {
            {{ locale.t('secretFolders.confirm.running') }}
          } @else {
            {{ seconds() ? locale.format('stacks.preview.expiresIn', { time: expiryText() }) : locale.t('secretFolders.confirm.expired') }}
          }
        </p>
        <!-- Angesagt werden nur „läuft gleich ab“ und der Ablauf, nicht jede Sekunde. -->
        <p class="visually-hidden" role="status">{{ announcement() }}</p>
      </mat-dialog-content>
      <mat-dialog-actions align="end">
        <button matButton type="button" disabledInteractive [disabled]="busy()" (click)="cancel()">{{ locale.t('common.cancel') }}</button>
        <button matButton="filled" type="submit" [class.destructive]="!release" disabledInteractive [disabled]="!canSubmit()">
          {{ locale.t(release ? 'secretFolders.release.submit' : 'secretFolders.revoke.submit') }}
        </button>
      </mat-dialog-actions>
    </form>
  `,
  styles: `
    p { margin: 0 0 var(--space-2); }
    .mono { font-family: var(--font-mono); overflow-wrap: anywhere; }
    .warn { color: var(--warn); }
    input { display: block; box-sizing: border-box; inline-size: min(100%, 24rem); min-block-size: 44px; font-size: 16px; margin-block: .4rem; padding-inline: var(--space-2); font-family: var(--font-mono); color: var(--text); background: var(--bg); border: 1px solid var(--field-outline); border-radius: var(--r-sm); }
    @media (pointer: fine) and (not (any-pointer: coarse)) { input { font-size: 13px; } }
    mat-dialog-actions { gap: .5rem; flex-wrap: wrap; }
    .destructive:not([aria-disabled='true']) { background: var(--bad); color: var(--bg); }
  `,
})
export class SecretFolderDialog {
  protected readonly data = inject<SecretFolderDialogData>(MAT_DIALOG_DATA);
  private readonly ref = inject<MatDialogRef<SecretFolderDialog, SecretFolderDialogResult>>(MatDialogRef);
  private readonly destroyRef = inject(DestroyRef);
  protected readonly locale = inject(LocaleService);
  protected readonly release = this.data.mode === 'release';
  private readonly expiry = createCountdown();
  protected readonly seconds = this.expiry.seconds;
  protected readonly expiryText = computed(() => minutesSeconds(this.seconds()));
  protected readonly announcement = computed(() => {
    // Die Frist gilt bis zum Absenden; ein Lauf darf länger dauern.
    if (this.busy()) return this.locale.t('secretFolders.confirm.running');
    const seconds = this.seconds();
    if (!seconds) return this.locale.t('secretFolders.confirm.expired');
    return seconds <= STACK_EXPIRES_SOON_SECONDS ? this.locale.t('stacks.preview.expiresSoon') : '';
  });
  private readonly typed = signal({ name: '' });
  protected readonly fields = form(this.typed);
  protected readonly busy = signal(false);
  /** Byte-genau, ohne Trimmen. */
  protected readonly canSubmit = computed(() => !this.busy() && this.seconds() > 0 && this.typed().name === this.data.path);

  constructor() {
    this.expiry.start(stackNonceSeconds(this.data.expiresAt));
  }

  protected cancel() {
    if (!this.busy()) this.ref.close();
  }

  protected async submit(event: Event) {
    event.preventDefault();
    if (!this.canSubmit()) return;
    this.busy.set(true);
    this.ref.disableClose = true;
    let result: SecretFolderDialogResult = { kind: 'done' };
    try {
      await this.data.submit(this.typed().name);
    } catch (error) {
      result = { kind: 'failed', error };
    }
    if (!this.destroyRef.destroyed) this.ref.close(result);
  }
}
