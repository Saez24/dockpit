import { DOCUMENT } from '@angular/common';
import { Component, DestroyRef, Injector, afterNextRender, effect, inject, input, output, signal, untracked } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { ImportResult } from '../../../../core/api/compose';
import { ComposeService } from '../../../../core/api/compose.service';
import { AuthService } from '../../../../core/auth/auth.service';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { hasHiddenChars } from '../../../../shared/safe-text/safe-text';
import { composeErrorText } from '../shared/compose-texts';
import { VarRow, VarsDraft } from './vars-draft';

/**
 * Variablen eines Stacks (stack-compose-ui.md §5). Gespeicherte Werte sind verdeckt; „Anzeigen“ holt
 * genau einen Wert, der nur in diesem Signal liegt und bei Tabwechsel, Ende des Verwaltungszugriffs,
 * Benutzerwechsel und Zerstören verworfen wird.
 */
@Component({
  selector: 'app-compose-vars',
  imports: [MatButton],
  styleUrl: './vars.scss',
  templateUrl: './vars.html',
})
export class ComposeVars {
  protected readonly locale = inject(LocaleService);
  private readonly api = inject(ComposeService);
  private readonly auth = inject(AuthService);
  private readonly injector = inject(Injector);
  private readonly document = inject(DOCUMENT);

  readonly draft = input.required<VarsDraft>();
  /** Stack-Name; leer beim Anlegen (dann kein Anzeigen und kein Import). */
  readonly name = input('');
  readonly writable = input(true);
  readonly busy = input(false);
  readonly imported = output<ImportResult>();

  private readonly revealed = signal<ReadonlyMap<string, string>>(new Map());
  private readonly shown = signal<ReadonlySet<string>>(new Set());
  protected readonly overwrite = signal(false);
  protected readonly importing = signal(false);
  protected readonly result = signal<ImportResult | null>(null);
  protected readonly error = signal('');

  constructor() {
    effect(() => {
      this.draft().generation();
      untracked(() => this.discard());
    });
    const user = this.auth.user();
    effect(() => {
      if (this.auth.elevated() && this.auth.user() === user) return;
      untracked(() => this.discard());
    });
    const onVisibility = () => {
      if (this.document.visibilityState === 'hidden') this.discard();
    };
    this.document.addEventListener('visibilitychange', onVisibility);
    inject(DestroyRef).onDestroy(() => {
      this.document.removeEventListener('visibilitychange', onVisibility);
      this.discard();
    });
  }

  discard() {
    this.revealed.set(new Map());
    this.shown.set(new Set());
  }

  protected readonly hasHiddenChars = hasHiddenChars;

  protected value(name: string): string | undefined {
    return this.revealed().get(name);
  }

  protected isShown(key: string): boolean {
    return this.shown().has(key);
  }

  protected toggleShown(key: string) {
    this.shown.update((set) => {
      const next = new Set(set);
      if (!next.delete(key)) next.add(key);
      return next;
    });
  }

  protected async reveal(name: string) {
    this.error.set('');
    const generation = this.draft().generation();
    try {
      const value = await this.api.reveal(this.name(), name);
      // Tab inzwischen verborgen oder Stand neu geladen: nichts behalten.
      if (this.document.visibilityState !== 'hidden' && generation === this.draft().generation()) this.revealed.update((m) => new Map(m).set(name, value));
    } catch (error) {
      this.error.set(composeErrorText(this.locale, error));
    }
  }

  protected hide(name: string) {
    this.revealed.update((m) => {
      const next = new Map(m);
      next.delete(name);
      return next;
    });
  }

  protected add() {
    this.draft().add();
    const id = this.draft().added().at(-1)!.id;
    afterNextRender(() => this.document.getElementById(`var-name-${id}`)?.focus(), { injector: this.injector });
  }

  protected status(row: VarRow): string {
    if (row.deleted) return 'compose.vars.markedDelete';
    if (row.value !== '') return row.stored ? 'compose.vars.changed' : 'compose.vars.new';
    if (row.stored) return 'compose.vars.stored';
    if (row.missing) return 'compose.vars.required';
    return row.hasDefault ? 'compose.vars.hasDefault' : 'compose.vars.unset';
  }

  protected issueText(issue: string): string {
    if (issue === 'duplicate') return this.locale.t('compose.vars.duplicate');
    return this.locale.t(issue === 'reserved' ? 'compose.vars.error.reserved' : 'compose.vars.error.name');
  }

  protected skippedText(line: number, reason: string): string {
    const key = `compose.vars.skip.${reason}`;
    return this.locale.format('compose.vars.skippedLine',
      { line, reason: this.locale.t(this.locale.has(key) ? key : 'compose.vars.skip.syntax') });
  }

  protected async importEnv() {
    this.error.set('');
    this.result.set(null);
    this.importing.set(true);
    try {
      const result = await this.api.importVars(this.name(), this.overwrite());
      this.draft().load([...new Set([...this.draft().stored(), ...result.imported])], result.varsRevision);
      this.discard();
      this.result.set(result);
      this.imported.emit(result);
    } catch (error) {
      this.error.set(composeErrorText(this.locale, error));
    } finally {
      this.importing.set(false);
      // Überschreiben gilt nur für diesen einen Import.
      this.overwrite.set(false);
    }
  }
}
