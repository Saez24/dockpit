import { HttpErrorResponse } from '@angular/common/http';
import { afterNextRender, Component, computed, DestroyRef, effect, ElementRef, inject, Injector, linkedSignal, signal, untracked } from '@angular/core';
import { FormField, form } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { MatCheckbox } from '@angular/material/checkbox';
import { MatRadioButton, MatRadioGroup } from '@angular/material/radio';
import { secretFoldersResource } from '../../../core/api/resources';
import { createCountdown } from '../../../core/api/retry-after';
import {
  isSecretFolderPath, parseSecretFolderFindings, SecretFolder, SecretFolderApplied, SecretFolderFinding, SecretFolderFix,
  SecretFolderList, SecretFolderPreview,
} from '../../../core/api/secret-folder';
import { SecretFolderService } from '../../../core/api/secret-folder.service';
import { StackResponseError } from '../../../core/api/stack';
import { AuthService } from '../../../core/auth/auth.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { isUncertain, stackErrorBody, stackErrorCode, stackRetrySeconds } from '../shared/stack-errors';
import { SecretFolderChanges } from './secret-folder-changes';
import { SecretFolderCommand } from './secret-folder-command';
import { SecretFolderDialogData } from './secret-folder-dialog';
import { SecretFolderFindings } from './secret-folder-findings';
import { SecretFolderInterrupted } from './secret-folder-interrupted';

/** Ausgang von `apply` offen oder nicht zurückgenommen: „Ordner prüfen“. */
interface ToCheck {
  /** Wer `apply` ausgelöst hat; nur er sieht den Hinweis, auch ohne Verwaltungszugriff. */
  user: string | null;
  path: string;
  /** Der Helper meldet `rolledBack: false`; sonst fehlt eine eindeutige Antwort. */
  notRolledBack: boolean;
  undoCommands: string[];
}

interface Options {
  path: string;
  create: boolean;
  fix: SecretFolderFix;
}

const NO_INPUT: Options = { path: '', create: false, fix: 'minimal' };

/**
 * Nur diese Antworten belegen, dass `apply` nichts verändert hat. Alles andere (Netz, Abbruch, `502`,
 * `500 internal`, unlesbare Antwort) lässt offen, ob Änderungen ausgeführt sind.
 */
function nothingChanged(error: unknown): boolean {
  const code = stackErrorCode(error);
  if (!code || !(error instanceof HttpErrorResponse)) return false;
  if (code === 'secret_folder_apply_failed') return stackErrorBody(error)['rolledBack'] === true;
  return (error.status >= 400 && error.status < 500) || code === 'secret_folders_disabled' || code === 'secret_folders_unavailable';
}

interface Failure {
  text: string;
  /** Befunde bei `secret_folder_blocked`. */
  findings: SecretFolderFinding[];
}

/**
 * Bereich „Secrets-Ordner“ auf `/stacks` (stack-folders.md §12): Liste, Prüfen, Anlegen und
 * Korrigieren, Freigeben, Widerrufen. Die Liste lädt nur mit Verwaltungszugriff und nur auf Anlass
 * (kein Polling, nach einem Fehler nur auf Klick); Pfade leben nur in dieser Komponente.
 */
@Component({
  selector: 'app-secret-folders',
  imports: [
    FormField, MatButton, MatCheckbox, MatRadioButton, MatRadioGroup, SecretFolderChanges, SecretFolderCommand, SecretFolderFindings,
    SecretFolderInterrupted,
  ],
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
  private readonly model = signal<Options>(NO_INPUT);
  protected readonly fields = form(this.model);
  protected readonly fixes: SecretFolderFix[] = ['none', 'minimal', 'strict'];
  protected readonly changesUnavailable = computed(() => !!this.data()?.changesUnavailable);
  /** Was „Prüfen“ sendet: ohne Änderungsmöglichkeit nur prüfen. */
  private readonly request = computed<Options>(() =>
    this.changesUnavailable() ? { path: this.model().path, create: false, fix: 'none' } : this.model());
  private readonly preview = signal<{ request: Options; value: SecretFolderPreview } | null>(null);
  /** Nur solange Pfad und Optionen zur Prüfung passen; die Nonce bindet beides. */
  private readonly checked = computed(() => {
    const checked = this.preview();
    const now = this.request();
    return checked && checked.request.path === now.path && checked.request.create === now.create
      && checked.request.fix === now.fix ? checked : null;
  });
  protected readonly result = computed(() => this.checked()?.value ?? null);
  protected readonly checkedStrict = computed(() => this.checked()?.request.fix === 'strict');
  /** Angelegt werden sollte, aber der Helper plant nichts (etwa Elternordner ohne `u+w`). */
  protected readonly noMkdir = computed(() => {
    const checked = this.checked();
    if (!checked?.request.create || checked.value.releasable || checked.value.changes.some((c) => c.op === 'mkdir')) return false;
    const codes = checked.value.findings.map((f) => f.code);
    // Diese Befunde erklären den Grund selbst.
    return codes.includes('missing') && !codes.some((c) => c === 'special_bits' || c === 'acl_present' || c === 'tree_too_large');
  });
  /** Bleibt bis „Schließen“ oder erfolgreiches `apply` desselben Pfads, je Pfad ein Eintrag. */
  private readonly checks = signal<ToCheck[]>([]);
  protected readonly toCheck = computed(() => this.checks().filter((check) => check.user === this.auth.user()));
  protected readonly applied = signal<SecretFolderApplied | null>(null);
  protected readonly pathInvalid = signal(false);
  protected readonly busy = signal(false);
  /** Nur während „Prüfen“, für die Beschriftung des Buttons. */
  protected readonly checking = signal(false);
  protected readonly retry = createCountdown();
  protected readonly failure = signal<Failure | null>(null);
  protected readonly done = signal('');
  /** `loose_mode`-Dateien, die nach der Freigabe lesbar bleiben (§7.3). */
  protected readonly releasedLoose = signal<string[]>([]);
  protected readonly releasedWarnings = signal<string[]>([]);
  protected readonly loose = computed(() => (this.looseWarning() ? this.looseEntries(this.result()) : []));
  /**
   * Die Warnung gilt für den Stand nach den Änderungen; nur ohne Änderungen belegen auch die Befunde
   * (auf 200 gekappt) lesbare Dateien.
   */
  protected readonly looseWarning = computed(() => {
    const checked = this.checked();
    if (!checked) return false;
    const unchanged = !checked.request.create && checked.request.fix === 'none';
    return checked.value.warnings.includes('loose_mode') || (unchanged && this.looseEntries(checked.value).length > 0);
  });

  constructor() {
    // Nach einem Benutzerwechsel verfallen die Hinweise; der Ablauf des Zugriffs lässt sie stehen.
    effect(() => {
      const user = this.auth.user();
      untracked(() => this.checks.update((checks) => checks.filter((check) => check.user === user)));
    });
    effect(() => {
      this.owner();
      untracked(() => {
        // Auch ohne Leser neu berechnen, damit die alte Liste nicht als Vorwert bleibt.
        this.data();
        this.preview.set(null);
        this.model.set(NO_INPUT);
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

  protected fixText(fix: SecretFolderFix): string {
    return this.locale.t(`secretFolders.fix.${fix}`);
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
    await this.runCheck();
  }

  /** „Erneut prüfen“ eines abgebrochenen Laufs, mit den gewählten Optionen. */
  protected async recheck(path: string) {
    if (this.busy() || this.retry.seconds()) return;
    this.model.update((model) => ({ ...model, path }));
    await this.runCheck();
  }

  private async runCheck() {
    if (this.busy() || this.retry.seconds()) return;
    this.clearFeedback();
    this.preview.set(null);
    const request = this.request();
    if (!isSecretFolderPath(request.path)) {
      this.pathInvalid.set(true);
      return;
    }
    this.checking.set(true);
    await this.run(async (stale) => {
      const value = await this.api.preview(request.path, request.create, request.fix);
      if (stale()) return;
      this.preview.set({ request, value });
      this.focusAfterRender('#secret-folder-result');
    });
    if (!this.destroyRef.destroyed) this.checking.set(false);
  }

  protected async release() {
    const preview = this.result();
    if (!preview?.releasable || this.busy()) return;
    this.clearFeedback();
    const home = this.home();
    const fullPath = `${home}/${preview.path}`;
    const user = this.auth.user();
    const loose = this.loose();
    let applied: SecretFolderApplied | undefined;
    await this.run(() => this.confirm({
      mode: 'release', path: preview.path, fullPath, expiresAt: preview.expiresAt, loose, looseWarning: this.looseWarning(),
      changes: preview.changes, home, strict: this.checkedStrict(),
      interruptedCleared: preview.warnings.includes('interrupted_cleared'),
      submit: async (confirmName) => {
        applied = await this.api.apply({ confirmNonce: preview.confirmNonce, confirmName });
      },
    }, {
      done: () => {
        this.dropCheck(fullPath);
        this.applied.set(applied ?? null);
        this.releasedWarnings.set(applied?.warnings ?? []);
        this.releasedLoose.set(loose);
        this.done.set(this.locale.format('secretFolders.release.done', { path: fullPath }));
        this.preview.set(null);
        this.model.set(NO_INPUT);
      },
      failed: (error) => this.applyFailed(error, user, fullPath),
      spent: () => this.preview.set(null),
    }));
  }

  private applyFailed(error: unknown, user: string | null, path: string) {
    if (nothingChanged(error)) {
      this.fail(error);
      return;
    }
    const notRolledBack = stackErrorCode(error) === 'secret_folder_apply_failed';
    const commands: unknown = notRolledBack ? stackErrorBody(error)['undoCommands'] : [];
    const check: ToCheck = {
      user, path, notRolledBack,
      undoCommands: Array.isArray(commands) ? commands.filter((c): c is string => typeof c === 'string') : [],
    };
    this.dropCheck(path);
    this.checks.update((checks) => [...checks, check]);
  }

  protected closeCheck(path: string) {
    this.dropCheck(path);
    // Der Knopf verschwindet mit dem Hinweis.
    this.focusAfterRender('#secret-folders-title');
  }

  private dropCheck(path: string) {
    this.checks.update((checks) => checks.filter((check) => check.path !== path || check.user !== this.auth.user()));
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
      }, { done: () => this.done.set(this.locale.format('secretFolders.revoke.done', { path: fullPath })) });
    });
  }

  private async confirm(
    data: SecretFolderDialogData,
    on: { done: () => void; failed?: (error: unknown) => void; spent?: () => void },
  ) {
    const stale = this.staleCheck();
    const before = this.toCheck();
    const { openSecretFolderDialog } = await import('./secret-folder-dialog');
    if (stale()) return;
    const result = await openSecretFolderDialog(this.injector, data);
    if (!result || stale()) return;
    on.spent?.();
    if (result.kind === 'done') on.done();
    else if (on.failed) on.failed(result.error);
    else this.fail(result.error);
    this.list.reload();
    // Ein neuer Hinweis bekommt den Fokus.
    const added = this.toCheck().some((check) => !before.includes(check));
    if (added) {
      // Neue Einträge stehen am Ende.
      afterNextRender(() => [...this.host.nativeElement.querySelectorAll<HTMLElement>('[data-check]')].at(-1)?.focus(),
        { injector: this.injector });
    } else {
      this.focusAfterRender('#secret-folders-title');
    }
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
      // Nur noch mit `rolledBack: true`, sonst „Ordner prüfen“ (`applyFailed`).
      text = `${text} ${this.locale.t('secretFolders.error.rolledBack')}`;
    } else if (code === 'secret_folders_unavailable' && body['changesUnavailable'] === true) {
      text = `${text} ${this.locale.t('secretFolders.changesUnavailable')}`;
      // Die Liste kennt den Stand noch nicht; mit ihm verschwinden die Optionen.
      this.list.reload();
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
    this.applied.set(null);
  }

  private focusAfterRender(selector: string) {
    afterNextRender(() => this.host.nativeElement.querySelector<HTMLElement>(selector)?.focus(), { injector: this.injector });
  }
}
