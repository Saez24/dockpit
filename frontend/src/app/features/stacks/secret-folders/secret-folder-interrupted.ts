import { DatePipe } from '@angular/common';
import { Component, inject, input, output } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { SecretFolderChange, SecretFolderInterrupted as Entry } from '../../../core/api/secret-folder';
import { LocaleService } from '../../../core/i18n/locale.service';
import { SecretFolderCommand } from './secret-folder-command';
import { secretFolderPlace } from './secret-folder-place';

/** Eigene abgebrochene Läufe (§7.5). Es gibt kein Verwerfen, nur „erneut prüfen“. */
@Component({
  selector: 'app-secret-folder-interrupted',
  imports: [DatePipe, MatButton, SecretFolderCommand],
  template: `
    <div class="box" data-interrupted>
      <p><strong><span aria-hidden="true">⚠</span> {{ locale.format(entries().length === 1 ? 'secretFolders.interrupted.title.one' : 'secretFolders.interrupted.title.other', { n: entries().length }) }}</strong></p>
      <p>{{ locale.t('secretFolders.interrupted.intro') }}</p>
      @for (entry of entries(); track entry.path) {
        <section [attr.data-path]="entry.path">
          <h4 class="mono">{{ home() }}/{{ entry.path }}</h4>
          <p class="muted">{{ locale.format('secretFolders.interrupted.since', { time: (entry.since | date: 'dd.MM.yyyy, HH:mm') ?? '' }) }}</p>
          @if (entry.truncated) {
            <p class="warn" data-truncated>{{ locale.t('secretFolders.interrupted.truncated') }}</p>
          }
          <ul role="list">
            @for (change of entry.changes; track $index) {
              <li>
                <p><span class="mono">{{ place(change.entry) }}</span>
                  {{ locale.format(changeKey(change.op), { from: change.from, to: change.to }) }}</p>
                @if (change.command) {
                  <app-secret-folder-command [command]="change.command" [entry]="place(change.entry)" />
                } @else {
                  <p class="muted">{{ locale.t('secretFolders.interrupted.noCommand') }}</p>
                }
              </li>
            }
          </ul>
          @if (canCheck()) {
            <button matButton="outlined" class="compact" type="button" data-action="recheck" disabledInteractive [disabled]="busy()"
              [attr.aria-label]="locale.format('secretFolders.interrupted.recheckFor', { path: home() + '/' + entry.path })"
              (click)="recheck.emit(entry.path)">{{ locale.t('secretFolders.interrupted.recheck') }}</button>
          }
        </section>
      }
    </div>
  `,
  styles: [`
    .box { padding: var(--space-2) var(--space-3); margin: var(--space-2) 0; border: 1px solid var(--warn); border-radius: var(--r-md); }
    section { padding-block: var(--space-2); border-top: 1px solid var(--border); }
    h4 { margin: 0 0 var(--space-1); font-size: .9rem; }
    p { margin: 0 0 var(--space-1); }
    ul { margin: 0 0 var(--space-2); padding: 0; list-style: none; }
    .mono { font-family: var(--font-mono); overflow-wrap: anywhere; }
    .warn { color: var(--warn); }
    @media (forced-colors: active) { .box { border-color: CanvasText; } }
  `, `@use './compact'; @include compact.buttons;`],
})
export class SecretFolderInterrupted {
  protected readonly locale = inject(LocaleService);
  readonly entries = input.required<Entry[]>();
  readonly home = input.required<string>();
  /** Nur mit eingeschaltetem Feature gibt es etwas zu prüfen. */
  readonly canCheck = input(false);
  readonly busy = input(false);
  readonly recheck = output<string>();

  protected changeKey(op: SecretFolderChange['op']): string {
    return `secretFolders.change.${op}`;
  }

  protected place(entry: string): string {
    return secretFolderPlace(entry, this.home(), this.locale);
  }
}
