import { Component, inject, input } from '@angular/core';
import { SecretFolderChange, SecretFolderFinding } from '../../../core/api/secret-folder';
import { LocaleService } from '../../../core/i18n/locale.service';
import { SecretFolderCommand } from './secret-folder-command';
import { secretFolderPlace } from './secret-folder-place';

/** Codes, die laut stack-folders.md §6 eine Freigabe nie blockieren; die Antwort nennt das nicht selbst. */
const NOTES = new Set(['loose_mode', 'symlink_entry', 'hardlinked', 'special_file', 'name_unsupported', 'contains_compose_files', 'tree_too_large']);

/** Obergrenze des Helpers je Antwort; ist sie erreicht, können Befunde fehlen. */
const MAX_FINDINGS = 200;

/** Befunde als Text mit Symbol; kopierbare Befehle (§6.1) nur, wenn der Server sie liefert. */
@Component({
  selector: 'app-secret-folder-findings',
  imports: [SecretFolderCommand],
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
          @if (isResolved(finding)) {
            <p data-resolved>{{ locale.t('secretFolders.finding.resolved') }}</p>
          }
          @if (finding.manualCommand) {
            <app-secret-folder-command [command]="finding.manualCommand" [entry]="place(finding.entry)" />
          }
        </li>
      }
    </ul>
  `,
  styles: `
    ul { margin: 0; padding: 0; list-style: none; }
    li { padding-block: var(--space-2); border-top: 1px solid var(--border); }
    p { margin: 0 0 var(--space-1); }
    .symbol { color: var(--warn); margin-inline-end: .25rem; }
    .note .symbol { color: var(--muted); }
    .mono { font-family: var(--font-mono); overflow-wrap: anywhere; }
    .entry span + span { margin-inline-start: var(--space-2); }
    .warn { color: var(--warn); font-size: .85rem; }
  `,
})
export class SecretFolderFindings {
  protected readonly locale = inject(LocaleService);
  readonly findings = input.required<SecretFolderFinding[]>();
  readonly home = input.required<string>();
  protected readonly maxFindings = MAX_FINDINGS;
  /** Änderungen einer freigebbaren Vorschau; ihre Befunde sind damit erledigt. */
  readonly changes = input<SecretFolderChange[]>([]);

  protected isResolved(finding: SecretFolderFinding): boolean {
    const op = finding.code === 'missing' ? 'mkdir' : finding.code === 'group_or_other_writable' ? 'chmod' : '';
    return this.changes().some((change) => change.op === op && change.entry === finding.entry);
  }

  protected isNote(finding: SecretFolderFinding): boolean {
    return NOTES.has(finding.code);
  }

  protected text(code: string): string {
    const key = `secretFolders.code.${code}`;
    return this.locale.has(key) ? this.locale.t(key) : this.locale.t('secretFolders.code.unknown');
  }

  protected place(entry: string): string {
    return secretFolderPlace(entry, this.home(), this.locale);
  }
}
