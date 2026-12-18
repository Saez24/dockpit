import { Component, inject, input, signal } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { SecretFolderFinding } from '../../../core/api/secret-folder';
import { LocaleService } from '../../../core/i18n/locale.service';

/** Codes, die laut stack-folders.md §6 eine Freigabe nie blockieren; die Antwort nennt das nicht selbst. */
const NOTES = new Set(['loose_mode', 'symlink_entry', 'hardlinked', 'special_file', 'name_unsupported', 'contains_compose_files', 'tree_too_large']);

/** Obergrenze des Helpers je Antwort; ist sie erreicht, können Befunde fehlen. */
const MAX_FINDINGS = 200;

/** Befunde als Text mit Symbol; kopierbare Befehle (§6.1) nur, wenn der Server sie liefert. */
@Component({
  selector: 'app-secret-folder-findings',
  imports: [MatButton],
  template: `
    @if (findings().length >= maxFindings) {
      <p class="warn" data-truncated>{{ locale.t('secretFolders.finding.truncated') }}</p>
    }
    <ul role="list">
      @for (finding of findings(); track $index) {
        <li [class.note]="isNote(finding)" [attr.data-finding]="finding.code">
          <p>
            <span class="symbol" aria-hidden="true">{{ isNote(finding) ? 'ℹ' : '⚠' }}</span>
            <strong>{{ locale.t(isNote(finding) ? 'secretFolders.finding.note' : 'secretFolders.finding.problem') }}:</strong>
            {{ text(finding.code) }}
          </p>
          <p class="entry"><span class="mono">{{ place(finding.entry) }}</span>
            @if (finding.mode) { <span class="muted">{{ locale.format('secretFolders.finding.mode', { mode: finding.mode }) }}</span> }
          </p>
          @if (finding.manualCommand) {
            <div class="command">
              <code>{{ finding.manualCommand }}</code>
              <button matButton="outlined" type="button" data-action="copy"
                [attr.aria-label]="locale.format('secretFolders.command.copyFor', { entry: place(finding.entry) })"
                (click)="copy(finding.manualCommand)">{{ locale.t('secretFolders.command.copy') }}</button>
            </div>
            @if (finding.manualCommand.startsWith('sudo ')) {
              <p class="warn" data-warning="sudo_chown">{{ locale.t('secretFolders.warning.sudo_chown') }}</p>
            } @else if (finding.manualCommand.startsWith('mv ')) {
              <p class="warn" data-warning="renamed_folder">{{ locale.t('secretFolders.warning.renamed_folder') }}</p>
            }
          }
        </li>
      }
    </ul>
    <p role="status" class="muted">{{ copied() }}</p>
  `,
  styles: `
    ul { margin: 0; padding: 0; list-style: none; }
    li { padding-block: var(--space-2); border-top: 1px solid var(--border); }
    p { margin: 0 0 var(--space-1); }
    .symbol { color: var(--warn); margin-inline-end: .25rem; }
    .note .symbol { color: var(--muted); }
    .mono, code { font-family: var(--font-mono); overflow-wrap: anywhere; }
    .entry span + span { margin-inline-start: var(--space-2); }
    .command { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); }
    code { flex: 1 1 16rem; min-inline-size: 0; white-space: pre-wrap; user-select: all; }
    .warn { color: var(--warn); font-size: .85rem; }
  `,
})
export class SecretFolderFindings {
  protected readonly locale = inject(LocaleService);
  readonly findings = input.required<SecretFolderFinding[]>();
  readonly home = input.required<string>();
  protected readonly copied = signal('');
  protected readonly maxFindings = MAX_FINDINGS;

  protected isNote(finding: SecretFolderFinding): boolean {
    return NOTES.has(finding.code);
  }

  protected text(code: string): string {
    const key = `secretFolders.code.${code}`;
    return this.locale.has(key) ? this.locale.t(key) : this.locale.t('secretFolders.code.unknown');
  }

  protected place(entry: string): string {
    if (entry === '') return this.locale.t('secretFolders.finding.system');
    return entry === '.' ? this.home() : `${this.home()}/${entry}`;
  }

  protected async copy(command: string) {
    this.copied.set('');
    try {
      await navigator.clipboard.writeText(command);
      this.copied.set(this.locale.t('secretFolders.command.copied'));
    } catch {
      this.copied.set(this.locale.t('secretFolders.command.copyFailed'));
    }
  }
}
