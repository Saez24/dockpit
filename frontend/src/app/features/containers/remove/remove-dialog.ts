import { DatePipe, formatDate } from '@angular/common';
import {
  afterNextRender, Component, computed, DestroyRef, ElementRef, inject, Injector, LOCALE_ID, signal, viewChild,
} from '@angular/core';
import { FormField, form } from '@angular/forms/signals';
import {
  MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle,
} from '@angular/material/dialog';
import { RouterLink } from '@angular/router';
import { firstValueFrom } from 'rxjs';
import { REMOVE_WARNINGS, RemovePreview, RemoveWarning } from '../../../core/api/container-remove';
import { ContainerRemoveService } from '../../../core/api/container-remove.service';
import { composeListResource } from '../../../core/api/resources';
import { isComposeName } from '../../../core/api/compose';
import { ComposeService } from '../../../core/api/compose.service';
import { createCountdown } from '../../../core/api/retry-after';
import { LocaleService } from '../../../core/i18n/locale.service';
import { formatBytes } from '../../../shared/format/units';
import { RemoveErrorAction, removeErrorInfo } from './remove-errors';
import { FirstPreview, RemoveOutcome, RemoveTarget } from './remove-launcher';

/** Gültigkeit der Nonce laut Spec §6.2. */
export const REMOVE_NONCE_TTL_SECONDS = 120;
/** Ab dieser Restzeit kommt eine einmalige Ansage (D-7). */
export const REMOVE_EXPIRES_SOON_SECONDS = 20;
/** Abzug, wenn die Uhr des Browsers deutlich von der des Servers abweicht. */
const CLOCK_SKEW_MARGIN_SECONDS = 5;

/** Katalogschlüssel der Warnungen (Spec §9, Warnungstexte). */
export const REMOVE_WARNING_KEYS: Readonly<Record<RemoveWarning, string>> = {
  is_backup: 'remove.warning.is_backup',
  backup_becomes_orphan: 'remove.warning.backup_becomes_orphan',
  writable_layer_lost: 'remove.warning.writable_layer_lost',
  writable_layer_unknown: 'remove.warning.writable_layer_unknown',
  anonymous_volumes_orphaned: 'remove.warning.anonymous_volumes_orphaned',
  network_dependents: 'remove.warning.network_dependents',
  dependents_unknown: 'remove.warning.dependents_unknown',
  restart_policy_set: 'remove.warning.restart_policy_set',
};

const STATE_KEYS: Readonly<Record<string, string>> = {
  exited: 'remove.state.exited',
  created: 'remove.state.created',
  dead: 'remove.state.dead',
};

/**
 * Restzeit der Nonce in Sekunden aus `expiresAt`. Liegt der Wert außerhalb von (0, TTL] – die Uhr
 * des Browsers weicht ab, die Vorschau ist gerade erst gekommen –, zählt die TTL abzüglich Reserve;
 * eine dennoch abgelaufene Nonce lehnt der Server mit `403 denied` ab (dann neue Vorschau).
 */
export function nonceSeconds(expiresAt: string, now = Date.now()): number {
  const left = Math.floor((Date.parse(expiresAt) - now) / 1000);
  if (!Number.isFinite(left) || left <= 0 || left > REMOVE_NONCE_TTL_SECONDS) {
    return REMOVE_NONCE_TTL_SECONDS - CLOCK_SKEW_MARGIN_SECONDS;
  }
  return left;
}

interface RemoveDialogData {
  target: RemoveTarget;
  preview: RemovePreview;
}

/**
 * Wertet die erste Vorschau aus und öffnet bei Erfolg den Dialog. Fehler der ersten Vorschau
 * (z. B. `remove_refused`) zeigt der Aufrufer; der Dialog öffnet dann nicht.
 */
export async function runRemoveDialog(injector: Injector, target: RemoveTarget, first: FirstPreview): Promise<RemoveOutcome> {
  if (!first.ok) {
    const info = removeErrorInfo(first.error, 'preview', injector.get(LocaleService));
    if (info.action === 'gone') return { kind: 'gone', text: info.text };
    const project = info.project;
    if (isComposeName(project)) {
      const list = await injector.get(ComposeService).list().catch(() => null);
      if (list?.projects.some(p => p.registered && p.name === project)) {
        return { kind: 'failed', text: info.text, stack: project };
      }
    }
    return { kind: 'failed', text: info.text };
  }
  const ref = injector.get(MatDialog).open<RemoveDialog, RemoveDialogData, RemoveOutcome>(RemoveDialog, {
    data: { target, preview: first.preview },
    role: 'alertdialog',
    ariaLabelledBy: 'rm-title',
    // Warnungen gehören zur Beschreibung, wenn es welche gibt (D-4).
    ariaDescribedBy: first.preview.warnings.some((w) => (REMOVE_WARNINGS as readonly string[]).includes(w))
      ? 'rm-summary rm-warnings' : 'rm-summary',
    // Erst Titel und Zusammenfassung lesen, dann tippen (D-3); das Namensfeld folgt per Tab.
    autoFocus: 'first-heading',
    restoreFocus: true,
    width: 'min(640px, 94vw)',
    maxHeight: '92vh',
    panelClass: 'app-dialog',
  });
  return (await firstValueFrom(ref.afterClosed())) ?? { kind: 'cancelled' };
}

/**
 * Dialog „Container entfernen“ (Spec §12): Vorschau dessen, was bleibt und was verloren geht,
 * Warnungen, Befehlsvorschau, Bestätigung durch exaktes Eintippen des Namens. Alle Serverwerte
 * (Namen, Pfade, Projekt) nur als Text gebunden – nie `[innerHTML]`.
 */
@Component({
  selector: 'app-remove-dialog',
  imports: [DatePipe, FormField, RouterLink, MatDialogTitle, MatDialogContent, MatDialogActions],
  styles: `
    .facts { display: grid; grid-template-columns: minmax(7rem, 11rem) minmax(0, 1fr); gap: .3rem .9rem; margin: .5rem 0 0; }
    .facts dt { color: var(--muted); text-align: end; }
    .facts dd { margin: 0; overflow-wrap: anywhere; }
    .facts dd + dd { grid-column: 2; }
    @media (max-width: 30rem) {
      .facts { grid-template-columns: minmax(0, 1fr); gap: .15rem; }
      .facts dt { text-align: start; margin-top: .35rem; }
      .facts dd + dd { grid-column: auto; }
    }
    h3 { margin: 1.1rem 0 .2rem; font-size: .95rem; }
    .keep-note { margin-top: .4rem; font-weight: 600; }
    .warnings { margin: .9rem 0 0; padding: .6rem .8rem; border: 1px solid var(--warn); border-radius: var(--r-md); }
    .warnings h3 { margin: 0 0 .3rem; color: var(--warn); }
    .warnings ul { margin: 0; padding-inline-start: 1.1rem; }
    .warnings li { font-size: small; }
    .warnings li + li { margin-top: .3rem; }
    .tag { margin-inline-start: .35rem; color: var(--warn); }
    .lost { margin: .2rem 0 0; padding-inline-start: 1.2rem; }
    .lost li { font-size: small; }
    details { margin-top: 1rem; }
    summary { display: list-item; cursor: pointer; font-size: small; min-block-size: 44px; padding-block: .7rem; box-sizing: border-box; }
    pre { margin: .4rem 0; padding: .6rem .75rem; background: var(--bg); border: 1px solid var(--border); border-radius: var(--r-sm); white-space: pre-wrap; overflow-wrap: anywhere; }
    pre code { background: none; padding: 0; }
    .confirm { display: block; margin-top: 1rem; font-size: small; }
    .confirm-name { font-family: var(--font-mono, ui-monospace, SFMono-Regular, Menlo, Consolas, monospace); overflow-wrap: anywhere; }
    input {
      display: block; box-sizing: border-box; width: 100%; max-inline-size: 24rem; min-block-size: 44px; margin: .4rem 0 .5rem;
      padding: .5rem .6rem; font: inherit; background: var(--bg); color: var(--text);
      border: 1px solid var(--field-outline); border-radius: var(--r-sm);
    }
    .expiry-warn { color: var(--warn); }
    .alerts p { margin-top: .4rem; }
    mat-dialog-actions { gap: .5rem; flex-wrap: wrap; }
    mat-dialog-actions button { min-block-size: 44px; border-radius: var(--r-md); }
    @media (pointer: fine) and (not (any-pointer: coarse)) {
      summary { min-block-size: 32px; padding-block: .35rem; }
      input { min-block-size: 32px; }
    }
    .danger { background: var(--bad); border-color: var(--bad); color: var(--bg); font-weight: 600; }
    .danger:hover:not(:disabled) { box-shadow: 0 0 0 4px var(--danger-glow); }`,
  template: `
    <h2 mat-dialog-title id="rm-title">{{ locale.format('remove.title', { name: p().name }) }}</h2>
    <form novalidate (submit)="onSubmit($event)">
      <mat-dialog-content [attr.aria-busy]="pending()">
        <div id="rm-summary">
          <p>{{ locale.t('remove.summary') }}</p>
          <p class="keep-note" data-keep-note>{{ locale.t('remove.keepNote') }}</p>
        </div>
        <dl class="facts" data-facts>
          <dt>{{ locale.t('remove.state') }}</dt>
          <dd>{{ stateText() }}@if (p().exitCode !== undefined) { · {{ locale.format('remove.exitCode', { code: p().exitCode! }) }} }</dd>
          @if (p().createdAt) { <dt>{{ locale.t('remove.createdAt') }}</dt><dd>{{ p().createdAt | date:'dd.MM.yyyy HH:mm' }}</dd> }
          @if (p().finishedAt) { <dt>{{ locale.t('remove.finishedAt') }}</dt><dd>{{ p().finishedAt | date:'dd.MM.yyyy HH:mm' }}</dd> }
        </dl>

        @if (warningTexts().length) {
          <section class="warnings" id="rm-warnings" aria-labelledby="rm-warnings-title" data-warnings>
            <h3 id="rm-warnings-title">{{ locale.t('remove.warningsLabel') }}</h3>
            <ul>
              @for (text of warningTexts(); track $index) { <li>{{ text }}</li> }
            </ul>
          </section>
        }

        <h3>{{ locale.t('remove.kept') }}</h3>
        <dl class="facts" data-kept>
          <dt>{{ locale.t('remove.namedVolumes') }}</dt>
          @for (v of p().impact.namedVolumes; track $index) { <dd>{{ v.name }} → {{ v.target }}</dd> }
          @empty { <dd class="muted">{{ locale.t('remove.none') }}</dd> }
          @if (p().impact.namedVolumesTruncated) { <dd class="muted" data-truncated>{{ truncatedText(p().impact.namedVolumes.length) }}</dd> }

          <dt>{{ locale.t('remove.anonymousVolumes') }}</dt>
          @for (v of p().impact.anonymousVolumes; track $index) {
            <dd><code>{{ v.name }}</code> → {{ v.target }}<span class="tag">{{ locale.t('remove.orphaned') }}</span></dd>
          } @empty { <dd class="muted">{{ locale.t('remove.none') }}</dd> }
          @if (p().impact.anonymousVolumesTruncated) { <dd class="muted" data-truncated>{{ truncatedText(p().impact.anonymousVolumes.length) }}</dd> }

          <dt>{{ locale.t('remove.bindMounts') }}</dt>
          @for (b of p().impact.bindMounts; track $index) {
            <dd>{{ b.source }} → {{ b.target }}@if (b.readOnly) { · {{ locale.t('remove.readOnly') }} }</dd>
          } @empty { <dd class="muted">{{ locale.t('remove.none') }}</dd> }
          @if (p().impact.bindMountsTruncated) { <dd class="muted" data-truncated>{{ truncatedText(p().impact.bindMounts.length) }}</dd> }

          <dt>{{ locale.t('remove.networks') }}</dt>
          @for (n of p().impact.networks; track $index) { <dd>{{ n.name }}</dd> }
          @empty { <dd class="muted">{{ locale.t('remove.none') }}</dd> }
          @if (p().impact.networksTruncated) { <dd class="muted" data-truncated>{{ truncatedText(p().impact.networks.length) }}</dd> }

          <dt>{{ locale.t('remove.image') }}</dt><dd>{{ p().image || locale.t('common.noValue') }}</dd>
        </dl>

        <h3>{{ locale.t('remove.lost') }}</h3>
        <ul class="lost" data-lost>
          <li>{{ locale.t('remove.lostConfig') }}</li>
          <li>{{ layerText() }}</li>
        </ul>

        <details>
          <summary>{{ locale.t('remove.commandPreview') }}</summary>
          <pre><code data-call>{{ p().calls[0] }}</code></pre>
          <p class="muted">{{ locale.t('remove.commandNote') }}</p>
        </details>

        <p class="muted">{{ locale.t('confirm.audit') }}</p>
        @if (!needsReload()) {
          <p class="muted" aria-live="off" data-expiry [class.expiry-warn]="expiry.seconds() <= 30">
            {{ locale.format('remove.expiresInTime', { time: expiryTime() }) }}</p>
        }
        <!-- Einmalige, höfliche Ansage kurz vor Ablauf (D-7); der Countdown selbst bleibt stumm. -->
        <p class="visually-hidden" aria-live="polite" data-expires-soon>@if (expiresSoon()) { {{ locale.t('remove.expiresSoon') }} }</p>

        <label class="confirm" for="rm-name">{{ locale.t('remove.typeName') }} <strong class="confirm-name">{{ p().confirmName }}</strong></label>
        <input #nameInput id="rm-name" type="text" [formField]="f.typed" autocomplete="off" autocapitalize="off" spellcheck="false"
          [attr.aria-describedby]="message() ? 'rm-message' : null" />

        <!-- Immer im DOM, damit Fehler zuverlässig angesagt werden. -->
        <div class="alerts" role="alert" aria-live="assertive">
          @if (message()) { <p class="err" id="rm-message" data-error>{{ message() }}</p> }
          @if (managedStack(); as stack) {
            <a [routerLink]="['/stacks', stack]" (click)="close({ kind: 'cancelled' })">{{ locale.t('stacks.integration.openEditor') }}</a>
          }
          @else if (!message() && expired() && !stale()) { <p class="err" data-expired>{{ locale.t('remove.expired') }}</p> }
        </div>
      </mat-dialog-content>
      <mat-dialog-actions align="end">
        <button type="button" [disabled]="pending()" (click)="close({ kind: 'cancelled' })">{{ locale.t('common.cancel') }}</button>
        @if (action() === 'stop' && data.target.canStop) {
          <button type="button" data-action="stop" [disabled]="pending()" (click)="close({ kind: 'stop' })">
            {{ locale.t('remove.stopFirst') }}
          </button>
        }
        @if (needsReload()) {
          <button type="button" data-action="reload" [disabled]="pending() || retry.seconds() > 0" (click)="reload()">
            {{ retry.seconds() > 0 ? locale.format('remove.reloadIn', { seconds: retry.seconds() }) : locale.t('remove.reload') }}
          </button>
        }
        <button type="submit" class="danger" data-action="remove" [disabled]="!canSubmit()">
          {{ locale.t(pending() ? 'remove.submitBusy' : 'remove.submit') }}
        </button>
      </mat-dialog-actions>
    </form>`,
})
export class RemoveDialog {
  protected readonly data = inject<RemoveDialogData>(MAT_DIALOG_DATA);
  private readonly ref = inject<MatDialogRef<RemoveDialog, RemoveOutcome>>(MatDialogRef);
  private readonly api = inject(ContainerRemoveService);
  protected readonly locale = inject(LocaleService);
  private readonly localeId = inject(LOCALE_ID);
  private readonly injector = inject(Injector);
  private readonly destroyRef = inject(DestroyRef);
  private readonly nameInput = viewChild<ElementRef<HTMLInputElement>>('nameInput');
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);

  protected readonly p = signal(this.data.preview);
  private readonly model = signal({ typed: '' });
  protected readonly f = form(this.model);
  protected readonly pending = signal(false);
  /** Nonce verbraucht oder ungültig (nach einem Fehler): erst neue Vorschau, dann wieder bestätigbar. */
  protected readonly stale = signal(false);
  protected readonly message = signal('');
  private readonly refusedProject = signal<string | null>(null);
  private readonly stacks = composeListResource(() => this.refusedProject() !== null);
  protected readonly managedStack = computed(() => {
    const project = this.refusedProject();
    if (!project || !this.stacks.hasValue()) return null;
    return this.stacks.value()?.projects.some(p => p.registered && p.name === project) ? project : null;
  });
  protected readonly action = signal<RemoveErrorAction>('none');
  protected readonly expiry = createCountdown();
  protected readonly retry = createCountdown();
  /** Erneuter Versuch nach `busy`: eingetippten Namen behalten, wenn er gleich bleibt. */
  private keepTyped = false;

  protected readonly expired = computed(() => this.expiry.seconds() === 0);
  /** Restzeit als m:ss (D-17). */
  protected readonly expiryTime = computed(() => {
    const s = this.expiry.seconds();
    return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
  });
  /**
   * Wird genau einmal je Nonce wahr (Text bleibt dann gleich, die Live-Region sagt ihn nicht erneut an);
   * eine neue Vorschau setzt die Restzeit zurück und damit auch die Ansage.
   */
  protected readonly expiresSoon = computed(() => {
    const s = this.expiry.seconds();
    return !this.stale() && s > 0 && s <= REMOVE_EXPIRES_SOON_SECONDS;
  });
  protected readonly needsReload = computed(() => this.stale() || this.expired());
  /** Byte-genau: kein Trimmen, keine Toleranz bei Groß-/Kleinschreibung (Spec §12). */
  protected readonly matches = computed(() => this.model().typed === this.p().confirmName);
  protected readonly canSubmit = computed(() => this.matches() && !this.pending() && !this.needsReload());

  protected readonly stateText = computed(() => {
    const key = STATE_KEYS[this.p().state];
    return key ? this.locale.t(key) : this.p().state;
  });
  protected readonly layerText = computed(() => {
    const bytes = this.p().impact.writableLayerBytes;
    return bytes === null
      ? this.locale.t('remove.layerUnknown')
      : this.locale.format('remove.layer', { size: this.bytes(bytes) });
  });
  protected readonly warningTexts = computed(() => {
    const p = this.p();
    return REMOVE_WARNINGS.filter((w) => p.warnings.includes(w)).map((w) => this.warningText(w, p));
  });

  constructor() {
    this.expiry.start(nonceSeconds(this.data.preview.expiresAt));
  }

  protected truncatedText(n: number): string {
    return this.locale.format('remove.truncated', { n });
  }

  protected close(outcome: RemoveOutcome) {
    if (!this.pending()) this.ref.close(outcome);
  }

  protected async onSubmit(event: Event) {
    event.preventDefault();
    if (!this.canSubmit()) return;
    const plan = this.p();
    this.busy(true);
    this.message.set('');
    this.refusedProject.set(null);
    this.action.set('none');
    try {
      await firstValueFrom(this.api.remove(plan.id, { confirmNonce: plan.confirmNonce, confirmName: plan.confirmName }));
      this.busy(false);
      this.ref.close({ kind: 'removed', name: plan.name });
      return;
    } catch (error) {
      this.busy(false);
      if (this.destroyRef.destroyed) return;
      const info = removeErrorInfo(error, 'remove', this.locale);
      if (info.action === 'uncertain' || info.action === 'gone') {
        this.ref.close({ kind: info.action, text: info.text });
        return;
      }
      // Jede andere Antwort nach dem Senden hat die Nonce verbraucht bzw. ungültig gemacht (§6.3).
      this.stale.set(true);
      this.message.set(info.text);
      this.setRefusedProject(info.project);
      this.action.set(info.action);
      this.keepTyped = info.action === 'retry';
      if (info.action === 'retry') this.retry.start(info.retryAfter ?? 0);
      if (info.action === 'reload') {
        await this.reload(info.text);
        return;
      }
      // Der Absenden-Knopf ist jetzt gesperrt: Fokus nicht im Dokument verlieren (D-6).
      this.focusAfterRender(info.action === 'stop' && this.data.target.canStop ? 'button[data-action="stop"]' : '#rm-name');
    }
  }

  private setRefusedProject(project: string | undefined) {
    this.refusedProject.set(isComposeName(project) ? project : null);
  }

  /**
   * Neue Vorschau (neue Nonce). `hint`: Grund des automatischen Neuladens (`denied`/`conflict`),
   * bleibt mit dem Zusatz „Vorschau neu geladen“ stehen; der Name ist dann neu einzutippen.
   */
  protected async reload(hint = '') {
    if (this.pending()) return;
    const before = this.p().confirmName;
    // Nach `busy` oder abgelaufener Nonce darf der getippte Name stehen bleiben (D-7), nicht nach denied/conflict.
    const keep = (this.keepTyped || (this.expired() && !this.stale())) && !hint;
    this.busy(true);
    if (!hint) this.message.set('');
    this.refusedProject.set(null);
    try {
      const next = await firstValueFrom(this.api.preview(this.data.target.id));
      this.busy(false);
      if (this.destroyRef.destroyed) return;
      this.p.set(next);
      this.stale.set(false);
      this.action.set('none');
      this.retry.stop();
      this.keepTyped = false;
      this.expiry.start(nonceSeconds(next.expiresAt));
      if (!keep || next.confirmName !== before) this.model.set({ typed: '' });
      this.message.set(hint ? `${hint} ${this.locale.t('remove.reloaded')}` : '');
      this.focusAfterRender('#rm-name');
    } catch (error) {
      this.busy(false);
      if (this.destroyRef.destroyed) return;
      const info = removeErrorInfo(error, 'preview', this.locale);
      if (info.action === 'gone') {
        this.ref.close({ kind: 'gone', text: info.text });
        return;
      }
      this.stale.set(true);
      this.message.set(info.text);
      this.setRefusedProject(info.project);
      this.action.set(info.action === 'reload' ? 'none' : info.action);
      if (info.action === 'retry') this.retry.start(info.retryAfter ?? 0);
    }
  }

  private focusAfterRender(selector: string) {
    afterNextRender(() => {
      const el = selector === '#rm-name' ? this.nameInput()?.nativeElement : this.host.nativeElement.querySelector<HTMLElement>(selector);
      el?.focus();
    }, { injector: this.injector });
  }

  private busy(on: boolean) {
    this.pending.set(on);
    // Während einer Anfrage weder Escape noch Klick auf den Hintergrund: das Ergebnis muss ankommen.
    this.ref.disableClose = on;
  }

  private bytes(value: number): string {
    return formatBytes(value, {
      localeId: this.localeId,
      t: (key) => this.locale.t(key),
      format: (key, params) => this.locale.format(key, params),
    });
  }

  private warningText(w: RemoveWarning, p: RemovePreview): string {
    const key = REMOVE_WARNING_KEYS[w];
    switch (w) {
      case 'writable_layer_lost':
        return this.locale.format(key, { size: this.bytes(p.impact.writableLayerBytes ?? 0) });
      case 'network_dependents': {
        const names = p.impact.dependents.join(', ');
        return this.locale.format(key, {
          names: p.impact.dependentsTruncated ? `${names} ${this.truncatedText(p.impact.dependents.length)}` : names,
        });
      }
      case 'backup_becomes_orphan':
        return p.orphanedBackup
          ? this.locale.format(key, { backupName: p.orphanedBackup })
          : this.locale.t('remove.warning.backup_becomes_orphan_unnamed');
      case 'is_backup':
        return p.backup
          ? this.locale.format(key, {
            originalName: p.backup.originalName,
            keepUntil: this.date(p.backup.keepUntil),
          })
          : this.locale.t('remove.warning.is_backup_unnamed');
      default:
        return this.locale.t(key);
    }
  }

  private date(value: string): string {
    try {
      return formatDate(value, 'dd.MM.yyyy HH:mm', this.localeId);
    } catch {
      return value;
    }
  }
}
