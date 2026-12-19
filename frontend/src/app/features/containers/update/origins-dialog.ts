import { HttpErrorResponse } from '@angular/common/http';
import { Component, Injector, computed, inject, signal } from '@angular/core';
import { MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle } from '@angular/material/dialog';
import { firstValueFrom } from 'rxjs';
import { UpdateService } from '../../../core/api/update.service';
import { MAX_ORIGIN_REFS } from '../../../core/api/updates';
import { LocaleService } from '../../../core/i18n/locale.service';

export interface OriginsDialogData {
  /** `true`: Prüfung erlauben (einzeln anhaken), `false`: Erlaubnis zurücknehmen. */
  allowed: boolean;
  refs: string[];
}

/** `true`, wenn die Änderung gespeichert wurde. */
export async function openOriginsDialog(injector: Injector, data: OriginsDialogData): Promise<boolean> {
  const ref = injector.get(MatDialog).open<OriginsDialog, OriginsDialogData, boolean>(OriginsDialog, {
    data,
    ariaDescribedBy: data.allowed ? 'od-body od-warning' : 'od-body',
    autoFocus: 'first-tabbable',
    restoreFocus: true,
    width: 'min(560px, 92vw)',
    panelClass: 'app-dialog',
  });
  return (await firstValueFrom(ref.afterClosed())) === true;
}

/**
 * Zustimmung je Referenz (container-update.md §5.5): voller Name und Registry, nichts
 * vorausgewählt, kein „Alle erlauben“. Zurücknehmen braucht keine Namenseingabe.
 */
@Component({
  selector: 'app-origins-dialog',
  imports: [MatDialogTitle, MatDialogContent, MatDialogActions],
  styles: `
    ul { list-style: none; margin: 1rem 0 0; padding: 0; }
    label { display: flex; align-items: center; gap: .75rem; min-block-size: 44px; }
    input { flex: none; inline-size: 1.15rem; block-size: 1.15rem; }
    .ref { display: block; overflow-wrap: anywhere; font-family: var(--font-mono); }
    button { min-block-size: 44px; border-radius: 12px; }
    @media (pointer: fine) and (not (any-pointer: coarse)) { button, label { min-block-size: 32px; } }`,
  template: `
    <h2 mat-dialog-title>{{ locale.t(data.allowed ? 'updates.dialog.allowTitle' : 'updates.dialog.revokeTitle') }}</h2>
    <mat-dialog-content>
      <p id="od-body">{{ locale.t(data.allowed ? 'updates.dialog.allowBody' : 'updates.dialog.revokeBody') }}</p>
      @if (data.allowed) { <p class="warn" id="od-warning">{{ locale.t('updates.dialog.allowWarning') }}</p> }
      <ul>
        @for (ref of data.refs; track ref) {
          <li>
            @if (data.allowed) {
              <label>
                <input type="checkbox" [checked]="selected().has(ref)" (change)="toggle(ref, $event.target.checked)"
                  [disabled]="busy() || (full() && !selected().has(ref))" />
                <span><span class="ref">{{ ref }}</span>
                  <span class="muted">{{ locale.format('updates.dialog.registry', { registry: registry(ref) }) }}</span></span>
              </label>
            } @else {
              <span class="ref">{{ ref }}</span>
              <span class="muted">{{ locale.format('updates.dialog.registry', { registry: registry(ref) }) }}</span>
            }
          </li>
        }
      </ul>
      @if (full()) { <p class="muted">{{ locale.format('updates.dialog.limit', { n: max }) }}</p> }
      <div role="alert">@if (error()) { <p class="err">{{ error() }}</p> }</div>
    </mat-dialog-content>
    <mat-dialog-actions align="end">
      <button type="button" (click)="ref.close(false)">{{ locale.t('common.cancel') }}</button>
      <button type="button" data-action="submit" [disabled]="busy() || (data.allowed && !selected().size)" (click)="submit()">
        {{ locale.t(data.allowed ? 'updates.dialog.allowSubmit' : 'updates.dialog.revokeSubmit') }}
      </button>
    </mat-dialog-actions>`,
})
export class OriginsDialog {
  private readonly api = inject(UpdateService);
  protected readonly data = inject<OriginsDialogData>(MAT_DIALOG_DATA);
  protected readonly ref = inject<MatDialogRef<OriginsDialog, boolean>>(MatDialogRef);
  protected readonly locale = inject(LocaleService);
  protected readonly max = MAX_ORIGIN_REFS;

  protected readonly selected = signal<ReadonlySet<string>>(new Set());
  protected readonly full = computed(() => this.selected().size >= MAX_ORIGIN_REFS);
  protected readonly busy = signal(false);
  protected readonly error = signal('');

  /** Kanonische Referenzen beginnen mit der Registry. */
  protected registry(ref: string): string {
    return ref.split('/', 1)[0];
  }

  protected toggle(ref: string, on: boolean) {
    this.selected.update((set) => {
      const next = new Set(set);
      if (on) next.add(ref);
      else next.delete(ref);
      return next;
    });
  }

  protected async submit() {
    const refs = this.data.allowed ? [...this.selected()] : this.data.refs;
    if (this.busy() || !refs.length) return;
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.setOrigins(refs, this.data.allowed);
      this.ref.close(true);
    } catch (e) {
      // Hier heißt `invalid_input`: die Liste hat sich inzwischen geändert.
      this.error.set(e instanceof HttpErrorResponse && e.error?.error === 'invalid_input'
        ? this.locale.t('updates.dialog.outdated') : this.locale.errorText(e));
      this.busy.set(false);
    }
  }
}
