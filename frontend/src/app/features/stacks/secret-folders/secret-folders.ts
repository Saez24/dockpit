import { afterNextRender, Component, computed, DestroyRef, effect, ElementRef, inject, Injector, linkedSignal, signal, untracked } from '@angular/core';
import { FormField, form } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { secretFoldersResource } from '../../../core/api/resources';
import { createCountdown } from '../../../core/api/retry-after';
import {
  isSecretFolderPath, parseSecretFolderFindings, SecretFolder, SecretFolderFinding, SecretFolderList, SecretFolderPreview,
} from '../../../core/api/secret-folder';
import { SecretFolderService } from '../../../core/api/secret-folder.service';
import { StackResponseError } from '../../../core/api/stack';
import { AuthService } from '../../../core/auth/auth.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { isUncertain, stackErrorBody, stackErrorCode, stackRetrySeconds } from '../shared/stack-errors';
import { SecretFolderDialogData } from './secret-folder-dialog';
import { SecretFolderFindings } from './secret-folder-findings';

interface Failure {
  text: string;
  /** Befunde bei `secret_folder_blocked`. */
  findings: SecretFolderFinding[];
}

/**
 * Bereich „Secrets-Ordner“ auf `/stacks` (stack-folders.md §12, Phase P3): Liste, Prüfen, Freigeben,
 * Widerrufen. Anlegen und Korrigieren kommen mit P6. Die Liste lädt nur mit Verwaltungszugriff und
 * nur auf Anlass (kein Polling); Pfade leben nur in dieser Komponente.
 */
@Component({
  selector: 'app-secret-folders',
  imports: [FormField, MatButton, SecretFolderFindings],
  templateUrl: './secret-folders.html',
  styleUrl: './secret-folders.scss',
})
export class SecretFolders {
  protected readonly locale = inject(LocaleService);
  private readonly auth = inject(AuthService);
  private readonly api = inject(SecretFolderService);
  private readonly injector = inject(Injector);
  private readonly destroyRef = inject(DestroyRef);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);

  protected readonly canElevate = this.auth.canElevate;
  protected readonly elevated = this.auth.elevated;
  /** Wem die angezeigten Daten gehören: Benutzer mit Verwaltungszugriff. */
  private readonly owner = computed(() => (this.auth.elevated() ? this.auth.user() : null));
  private readonly list = secretFoldersResource(this.owner);
  /** Bleibt beim Neuladen stehen, aber nie über Ablauf oder Benutzerwechsel hinweg. */
  protected readonly data = linkedSignal<
    { owner: string | null; status: string; value: SecretFolderList | undefined }, SecretFolderList | undefined
  >({
    source: () => ({ owner: this.owner(), status: this.list.status(), value: this.list.hasValue() ? this.list.value() : undefined }),
    computation: ({ owner, status, value }, prev) => {
      if (!owner || status === 'idle' || status === 'error') return undefined;
      return value ?? (prev?.source.owner === owner ? prev.value : undefined);
    },
  });
  protected readonly loadError = computed(() => (this.list.status() === 'error' ? this.locale.errorText(this.list.error()) : ''));
  protected readonly denied = computed(() => stackErrorCode(this.list.error()) === 'elevation_required');

  /** Festes Präfix des Eingabefelds; ohne zulässiges Konto liefert die Liste kein Home. */
  protected readonly home = computed(() => this.data()?.home || `/home/${this.auth.user() ?? ''}`);
  private readonly model = signal({ path: '' });
  protected readonly fields = form(this.model);
  private readonly preview = signal<SecretFolderPreview | null>(null);
  /** Nur solange die Eingabe zum geprüften Pfad passt. */
  protected readonly result = computed(() => {
    const preview = this.preview();
    return preview?.path === this.model().path ? preview : null;
  });
  protected readonly pathInvalid = signal(false);
  protected readonly busy = signal(false);
  protected readonly retry = createCountdown();
  protected readonly failure = signal<Failure | null>(null);
  protected readonly done = signal('');
  /** `loose_mode`-Dateien, die nach der Freigabe lesbar bleiben (§7.3). */
  protected readonly releasedLoose = signal<string[]>([]);
  protected readonly releasedWarnings = signal<string[]>([]);
  protected readonly loose = computed(() => this.looseEntries(this.result()));
  /** Die Warnung zählt alle Befunde, die Liste ist auf 200 gekappt: Dateien können fehlen. */
  protected readonly looseWarning = computed(() => !!this.result()?.warnings.includes('loose_mode') || this.loose().length > 0);

  constructor() {
    effect(() => {
      this.owner();
      untracked(() => {
        // Auch ohne Leser neu berechnen, damit die alte Liste nicht als Vorwert bleibt.
        this.data();
        this.preview.set(null);
        this.model.set({ path: '' });
        this.clearFeedback();
      });
    });
  }

  focusTitle() {
    const title = this.host.nativeElement.querySelector<HTMLElement>('#secret-folders-title');
    title?.focus();
    title?.scrollIntoView?.({ block: 'start' });
  }

  protected async unlock() {
    // Lehnt der Server ab, gilt die lokale Restlaufzeit nicht mehr.
    const denied = this.denied();
    if (!(await this.auth.requestElevation({ forcePrompt: denied })) || this.destroyRef.destroyed) return;
    if (denied) this.list.reload();
    // Der Button verschwindet mit dem Freischalten.
    this.focusAfterRender('#secret-folders-title');
  }

  protected reload() {
    this.list.reload();
    // Der Button verschwindet sofort mit dem Fehler.
    this.focusAfterRender('#secret-folders-title');
  }

  protected fullPath(folder: SecretFolder): string {
    const base = folder.source === 'ui' ? `/home/${folder.owner}` : this.home();
    return `${base}/${folder.path}`;
  }

  protected stateText(folder: SecretFolder): string {
    return this.locale.t(`secretFolders.state.${folder.state}`);
  }

  protected codeText(code: string): string {
    const key = `secretFolders.code.${code}`;
    return this.locale.has(key) ? this.locale.t(key) : this.locale.t('secretFolders.code.unknown');
  }

  protected warningText(code: string): string {
    const key = `secretFolders.warning.${code}`;
    return this.locale.has(key) ? this.locale.t(key) : this.locale.t('secretFolders.code.unknown');
  }

  protected async check(event: Event) {
    event.preventDefault();
    if (this.busy() || this.retry.seconds()) return;
    this.clearFeedback();
    this.preview.set(null);
    const { path } = this.model();
    if (!isSecretFolderPath(path)) {
      this.pathInvalid.set(true);
      return;
    }
    await this.run(async (stale) => {
      const preview = await this.api.preview(path);
      if (stale()) return;
      this.preview.set(preview);
      this.focusAfterRender('#secret-folder-result');
    });
  }

  protected async release() {
    const preview = this.result();
    if (!preview?.releasable || this.busy()) return;
    this.clearFeedback();
    let warnings: string[] = [];
    await this.run(() => this.confirm({
      mode: 'release', path: preview.path, fullPath: `${this.home()}/${preview.path}`,
      expiresAt: preview.expiresAt, loose: this.looseEntries(preview), looseWarning: this.looseWarning(),
      submit: async (confirmName) => {
        warnings = (await this.api.apply({ confirmNonce: preview.confirmNonce, confirmName })).warnings;
      },
    }, () => {
      this.releasedWarnings.set(warnings);
      this.releasedLoose.set(this.looseEntries(preview));
      this.done.set(this.locale.format('secretFolders.release.done', { path: `${this.home()}/${preview.path}` }));
      this.preview.set(null);
      this.model.set({ path: '' });
    }, () => this.preview.set(null)));
  }

  protected async revoke(folder: SecretFolder) {
    if (folder.source !== 'ui' || this.busy()) return;
    this.clearFeedback();
    await this.run(async (stale) => {
      const preview = await this.api.revokePreview(folder.id);
      if (stale()) return;
      const fullPath = `/home/${preview.owner}/${preview.path}`;
      await this.confirm({
        mode: 'revoke', path: preview.confirmName, fullPath, expiresAt: preview.expiresAt, loose: [], looseWarning: false,
        owner: { name: preview.owner, uid: preview.ownerUid, own: preview.own, createdAt: preview.createdAt },
        submit: (confirmName) => this.api.revoke(preview.id, { confirmNonce: preview.confirmNonce, confirmName }),
      }, () => this.done.set(this.locale.format('secretFolders.revoke.done', { path: fullPath })));
    });
  }

  private async confirm(data: SecretFolderDialogData, done: () => void, spent?: () => void) {
    const stale = this.staleCheck();
    const { openSecretFolderDialog } = await import('./secret-folder-dialog');
    if (stale()) return;
    const result = await openSecretFolderDialog(this.injector, data);
    if (!result || stale()) return;
    spent?.();
    if (result.kind === 'done') done();
    else this.fail(result.error);
    this.list.reload();
    this.focusAfterRender('#secret-folders-title');
  }

  /** `true`, sobald die Komponente weg ist oder inzwischen ein anderer Benutzer angemeldet ist. */
  private staleCheck(): () => boolean {
    const user = this.auth.user();
    return () => this.destroyRef.destroyed || this.auth.user() !== user;
  }

  private async run(action: (stale: () => boolean) => Promise<void>) {
    this.busy.set(true);
    const stale = this.staleCheck();
    try {
      await action(stale);
    } catch (error) {
      if (stale()) return;
      this.fail(error);
      if (stackErrorCode(error) === 'secret_folder_not_found') {
        // Die Zeile samt fokussiertem Button verschwindet beim Neuladen.
        this.list.reload();
        this.focusAfterRender('#secret-folders-title');
      }
    } finally {
      if (!this.destroyRef.destroyed) this.busy.set(false);
    }
  }

  private fail(error: unknown) {
    const code = stackErrorCode(error);
    const body = stackErrorBody(error);
    if (code === 'busy' || code === 'rate_limited' || code === 'too_many_confirmations') this.retry.start(stackRetrySeconds(error));
    let text = this.locale.errorText(error);
    let findings: SecretFolderFinding[] = [];
    if (isUncertain(error) || error instanceof StackResponseError) {
      text = this.locale.t('secretFolders.error.uncertain');
    } else if (code === 'conflict' || code === 'busy') {
      // Die allgemeinen Texte zu diesen Codes sprechen von Containern.
      text = this.locale.t(`secretFolders.error.${code}`);
    } else if (code === 'secret_folder_account') {
      const key = `secretFolders.reason.${String(body['reason'])}`;
      if (this.locale.has(key)) text = `${text} ${this.locale.t(key)}`;
    } else if (code === 'secret_folder_apply_failed') {
      text = `${text} ${this.locale.t(body['rolledBack'] === true ? 'secretFolders.error.rolledBack' : 'secretFolders.error.notRolledBack')}`;
    } else if (code === 'secret_folder_blocked') {
      try { findings = parseSecretFolderFindings(body['findings'] ?? []); } catch { findings = []; }
    }
    this.failure.set({ text, findings });
  }

  private looseEntries(preview: SecretFolderPreview | null): string[] {
    return (preview?.findings ?? []).filter((f) => f.code === 'loose_mode')
      .map((f) => (f.entry === '.' ? this.home() : `${this.home()}/${f.entry}`));
  }

  private clearFeedback() {
    this.pathInvalid.set(false);
    this.failure.set(null);
    this.done.set('');
    this.releasedWarnings.set([]);
    this.releasedLoose.set([]);
  }

  private focusAfterRender(selector: string) {
    afterNextRender(() => this.host.nativeElement.querySelector<HTMLElement>(selector)?.focus(), { injector: this.injector });
  }
}
