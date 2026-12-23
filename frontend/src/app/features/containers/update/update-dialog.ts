import { DatePipe, JsonPipe } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import {
  afterNextRender, Component, computed, DestroyRef, ElementRef, inject, Injector, LOCALE_ID, signal,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { FormField, form, max, min } from '@angular/forms/signals';
import {
  MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle,
} from '@angular/material/dialog';
import { RouterLink } from '@angular/router';
import { firstValueFrom } from 'rxjs';
import { ContainerUpdateService } from '../../../core/api/container-update.service';
import { UpdatePreview } from '../../../core/api/container-update';
import { EditJobStatus } from '../../../core/api/edit-spec';
import { createCountdown } from '../../../core/api/retry-after';
import { AuthService } from '../../../core/auth/auth.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { formatBytes } from '../../../shared/format/units';
import { WARNING_LABELS } from '../edit/edit-warnings';
import { ImagePull, PullSettled } from '../pull/image-pull';
import { imageChangeRows } from './image-change-rows';
import { LayerChangesList } from './layer-changes';
import { updateErrorInfo, UpdateErrorInfo } from './update-errors';
import { UpdateNotice } from './update-notice';

export interface UpdateDialogData {
  id: string;
  name: string;
  /** Ziel-Digest laut Prüfstand (nur Erwartung, CU-6). */
  remoteDigest: string;
}

/** `true`, wenn `apply` gesendet wurde (die Liste kann sich geändert haben). */
export async function openUpdateDialog(injector: Injector, data: UpdateDialogData): Promise<boolean> {
  const ref = injector.get(MatDialog).open<UpdateDialog, UpdateDialogData, boolean>(UpdateDialog, {
    data,
    ariaLabelledBy: 'ud-title',
    autoFocus: 'first-heading',
    restoreFocus: true,
    width: 'min(680px, 94vw)',
    maxHeight: '92vh',
    panelClass: 'app-dialog',
  });
  return (await firstValueFrom(ref.afterClosed())) === true;
}

const WARNING_ORDER = ['rollback_data_compat', 'origin_unverified'];
const warningRank = (code: string) => (WARNING_ORDER.indexOf(code) + 1 || WARNING_ORDER.length + 1);

const OUTCOME_KEYS = {
  applied: 'update.outcome.applied',
  rolled_back: 'update.outcome.rolled_back',
  rollback_failed: 'update.outcome.rollback_failed',
} as const;

/**
 * „Aktualisieren“ (updates-registry-settings.md §6.2): ggf. neues Image laden → Vorschau → ohne
 * Warnung sofort anwenden, sonst „Trotzdem aktualisieren“ → Job → Ergebnis. Serverwerte nur als
 * Text gebunden. `apply` wird nie automatisch wiederholt.
 */
@Component({
  selector: 'app-update-dialog',
  imports: [DatePipe, JsonPipe, FormField, ImagePull, LayerChangesList, MatDialogTitle, MatDialogContent, MatDialogActions, RouterLink],
  styleUrl: './update-dialog.scss',
  template: `
    <h2 mat-dialog-title id="ud-title" tabindex="-1">{{ locale.format('update.title', { name: data.name }) }}</h2>
    <form novalidate (submit)="apply($event)">
      <mat-dialog-content [attr.aria-busy]="pending()">
        <div role="status">
          @if (pending() && !sent()) { <p class="muted">{{ locale.t('update.loading') }}</p> }
          @if (upToDate()) { <p data-up-to-date>{{ locale.t('update.upToDate') }}</p> }
          @if (ackNotice() && !sent()) { <p class="warn" data-ack>{{ locale.t('errors.ack_required') }}</p> }
          @if (sent() && !jobId() && pending()) { <p>{{ locale.t('update.starting') }}</p> }
          @if (jobId()) {
            @if (job(); as job) {
              @if (job.outcome; as outcome) {
                <p data-outcome [class.err]="outcome !== 'applied'">{{ locale.t(outcomeKeys[outcome]) }}</p>
              } @else { <p>{{ locale.t('update.running') }}</p> }
              @if (job.message) { <p>{{ job.message }}</p> }
              @for (key of hintKeys(); track key) { <p class="warn" data-hint>{{ locale.t(key) }}</p> }
            } @else if (!pollError()) { <p>{{ locale.t('update.running') }}</p> }
          }
        </div>
        <div role="alert">
          @if (error(); as e) {
            @if (e.action !== 'pull' && e.action !== 'upToDate') {
              <p data-error [class.err]="e.action !== 'uncertain'" [class.warn]="e.action === 'uncertain'">{{ e.text }}</p>
              @if (e.settings) {
                <a class="settings-link" routerLink="/settings" (click)="close()">{{ locale.t('common.openSettings') }}</a>
              }
              @if (e.details.length) {
                <ul class="err">@for (text of e.details; track $index) { <li>{{ text }}</li> }</ul>
              }
            }
          }
          @if (pollError()) { <p class="warn" data-poll-error>{{ pollError() }}</p> }
        </div>

        @if (pullRef(); as ref) {
          <p>{{ locale.t('update.pull.intro') }}</p>
          <app-image-pull [ref]="ref" [missing]="true" [autoStart]="true" [confirm]="false" (settled)="onPull($event)" />
        }

        @if (plan(); as plan) {
          @if (!sent()) {
            <p class="image-line"><code>{{ plan.update.ref }}</code></p>
            <p class="muted">{{ locale.format('update.images', { old: short(plan.update.oldImageId), new: short(plan.update.newImageId) }) }}</p>

            @if (warnings().length) {
              <section class="warnings" aria-labelledby="ud-warnings">
                <h3 id="ud-warnings">{{ locale.t('update.warningsHeading') }}</h3>
                <ul data-warnings>
                  @for (w of warnings(); track w.code) {
                    <li>{{ w.text }}@if (w.changes) { <app-layer-changes [changes]="w.changes" /> }</li>
                  }
                </ul>
              </section>
            }

            <h3>{{ locale.t('confirm.previewTitle') }}</h3>
            <ul data-impact>
              <li>{{ locale.t(plan.impact.downtime ? 'update.downtime' : 'update.noDowntime') }}</li>
              @if (!plan.impact.willStart) { <li>{{ locale.t('edit.staysStopped') }}</li> }
              @if (plan.impact.writableLayerLost) { <li class="err">{{ layerText() }}</li> }
              @for (v of plan.impact.anonymousVolumesKept ?? []; track $index) {
                <li>{{ locale.t('edit.volumeKept') }} <code>{{ v.target }} · {{ v.name }}</code></li>
              }
              @for (v of plan.impact.anonymousVolumesDetached ?? []; track $index) {
                <li>{{ locale.t('edit.volumeDetached') }} <code>{{ v.target }} · {{ v.name }}</code></li>
              }
              @for (name of plan.impact.namedVolumesCreated ?? []; track $index) {
                <li>{{ locale.t('edit.volumeCreated') }} <code>{{ name }}</code></li>
              }
              @for (target of plan.impact.imageVolumesCreated ?? []; track $index) {
                <li>{{ locale.t('create.imageVolume') }} <code>{{ target }}</code></li>
              }
              @if (backupPlanned()) { <li>{{ locale.t('edit.backupName') }} <code>{{ plan.impact.backupName }}</code></li> }
            </ul>

            @if (imageRows().length) {
              <h3>{{ locale.t('update.imageChanges') }}</h3>
              <dl data-image-changes>
                @for (row of imageRows(); track row.label) {
                  <dt>{{ row.label }}</dt>
                  @for (line of row.lines; track $index) { <dd>{{ line }}</dd> }
                }
              </dl>
            }

            @if (plan.adjustments.length) {
              <ul>
                @for (change of plan.adjustments; track $index) {
                  <li>
                    @if (change.sensitive !== false) {
                      <details #sensitive (toggle)="0">
                        <summary><code>{{ change.path }}</code> · {{ locale.t('edit.reveal') }}</summary>
                        @if (sensitive.open) { <code>{{ change.old }} → {{ change.new }}</code> }
                      </details>
                    } @else { <code>{{ change.path }} · {{ change.old }} → {{ change.new }}</code> }
                  </li>
                }
              </ul>
            }

            <details>
              <summary>{{ locale.t('edit.dockerCalls') }}</summary>
              <pre data-calls>{{ plan.calls.join('\n') }}</pre>
              <pre>{{ plan.createBody | json }}</pre>
            </details>
          }
        }

        @if (optionsVisible()) {
          <fieldset>
            <legend>{{ locale.t('edit.form.apply.group') }}</legend>
            <label class="check">
              <input type="checkbox" data-keep-backup [formField]="f.keepBackup" aria-describedby="ud-backup-note" />
              {{ locale.t('edit.keepBackup') }}
            </label>
            <p class="hint" id="ud-backup-note">{{ locale.t('update.backupNote') }}</p>
            <label for="ud-wait">{{ locale.t('edit.form.apply.wait.label') }}</label>
            <input id="ud-wait" type="number" step="1" inputmode="numeric" [formField]="f.wait"
              [attr.aria-invalid]="!waitValid()" aria-describedby="ud-wait-help" />
            <p class="hint" id="ud-wait-help">{{ locale.t('edit.help.apply.wait') }}</p>
          </fieldset>
        }

        @if (plan(); as plan) {
          @if (confirmable()) {
            @if (changedOptions()) {
              <p class="warn" role="status">{{ locale.t('update.optionsChanged') }}</p>
            }
            <p class="muted">{{ locale.t('confirm.audit') }}</p>
            <p class="muted">{{ locale.t('edit.expires') }} {{ plan.expiresAt | date:'HH:mm:ss' }}</p>
          }
        }
      </mat-dialog-content>
      <mat-dialog-actions align="end">
        <button type="button" data-action="close" [disabled]="pending()" (click)="close()">
          {{ locale.t(sent() || upToDate() ? 'common.close' : 'common.cancel') }}
        </button>
        @if (needsElevation()) {
          <button type="button" data-action="elevate" [disabled]="pending()" (click)="elevate()">{{ locale.t('update.elevate') }}</button>
        } @else if (jobId() && pollError()) {
          <button type="button" data-action="poll" (click)="poll()">{{ locale.t('edit.retryStatus') }}</button>
        }
        @if (canReload()) {
          <button type="button" data-action="reload" [disabled]="pending() || retry.seconds() > 0 || !waitValid()" (click)="reload()">
            {{ retry.seconds() > 0 ? locale.format('update.reloadIn', { seconds: retry.seconds() }) : locale.t('update.reload') }}
          </button>
        }
        @if (confirmable()) {
          <button type="submit" class="primary" data-action="apply" [disabled]="!canSubmit()">
            {{ locale.t(warnings().length ? 'update.submitAnyway' : 'update.submit') }}
          </button>
        }
      </mat-dialog-actions>
    </form>`,
})
export class UpdateDialog {
  protected readonly data = inject<UpdateDialogData>(MAT_DIALOG_DATA);
  private readonly ref = inject<MatDialogRef<UpdateDialog, boolean>>(MatDialogRef);
  private readonly api = inject(ContainerUpdateService);
  private readonly auth = inject(AuthService);
  private readonly notice = inject(UpdateNotice);
  protected readonly locale = inject(LocaleService);
  protected readonly outcomeKeys = OUTCOME_KEYS;
  private readonly localeId = inject(LOCALE_ID);
  private readonly injector = inject(Injector);
  private readonly destroyRef = inject(DestroyRef);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);

  private readonly model = signal({ keepBackup: false, wait: 30 });
  protected readonly f = form(this.model, (p) => {
    min(p.wait, 10);
    max(p.wait, 120);
  });
  protected readonly plan = signal<UpdatePreview | null>(null);
  /** Optionen, mit denen die Vorschau erstellt wurde. */
  private readonly planned = signal({ keepBackup: false, wait: 30 });
  protected readonly error = signal<UpdateErrorInfo | null>(null);
  protected readonly pullRef = signal('');
  protected readonly pending = signal(false);
  /** `apply` wurde gesendet: ab hier gibt es keine neue Vorschau mehr. */
  protected readonly sent = signal(false);
  protected readonly jobId = signal('');
  protected readonly job = signal<EditJobStatus | null>(null);
  protected readonly pollError = signal('');
  private readonly pollElevation = signal(false);
  protected readonly retry = createCountdown();
  private digest = this.data.remoteDigest;
  private pulled = false;
  /** Gesetzt nach Warnung, `apply` oder „Vorschau neu erstellen“: nichts mehr ohne Klick anwenden. */
  private needsClick = false;
  /** `apply` wurde mit `ack_required` abgelehnt. */
  protected readonly ackNotice = signal(false);

  protected readonly upToDate = computed(() => this.error()?.action === 'upToDate');
  protected readonly waitValid = computed(() => {
    const wait = this.model().wait;
    return Number.isInteger(wait) && wait >= 10 && wait <= 120;
  });
  protected readonly changedOptions = computed(() =>
    this.model().keepBackup !== this.planned().keepBackup || this.model().wait !== this.planned().wait);
  protected readonly backupPlanned = computed(() => this.planned().keepBackup);
  /** Vorschau steht und ihre Nonce ist noch nicht verbraucht. */
  protected readonly confirmable = computed(() => !!this.plan() && !this.sent() && !this.error() && !this.pending());
  protected readonly optionsVisible = computed(() => !this.sent() && !this.upToDate() && !this.pullRef()
    && (!!this.plan() || !!this.error() && this.error()!.action !== 'none'));
  protected readonly canReload = computed(() => {
    if (this.sent() || this.pullRef()) return false;
    const action = this.error()?.action;
    return action === 'retry' || action === 'conflict' || this.confirmable() && this.changedOptions();
  });
  protected readonly canSubmit = computed(() => {
    return this.confirmable() && !this.changedOptions();
  });
  protected readonly needsElevation = computed(() => this.pollElevation());
  protected readonly hintKeys = computed(() =>
    (this.job()?.hints ?? []).map((h) => `update.hint.${h}`).filter((k) => this.locale.has(k)));
  protected readonly layerText = computed(() => {
    const bytes = this.plan()?.impact.writableLayerBytes;
    if (bytes === null || bytes === undefined) return this.locale.t('edit.layerLost');
    const size = formatBytes(bytes, {
      localeId: this.localeId,
      t: (key) => this.locale.t(key),
      format: (key, params) => this.locale.format(key, params),
    });
    return `${this.locale.t('edit.layerLost')} ${this.locale.format('update.layerSize', { size })}`;
  });
  /** `rollback_data_compat` zuerst, dann `origin_unverified`; unbekannte Codes als Code. */
  protected readonly warnings = computed(() => {
    const plan = this.plan();
    if (!plan) return [];
    return [...new Set(plan.warnings)].sort((a, b) => warningRank(a) - warningRank(b)).map((code) => ({
      code, text: this.warningText(code, plan), changes: code === 'writable_layer' ? plan.impact.changes : undefined,
    }));
  });
  protected readonly imageRows = computed(() => {
    const changes = this.plan()?.update.imageChanges;
    return changes ? imageChangeRows(changes, this.locale) : [];
  });

  constructor() {
    // Dialog weg (z. B. Zurück-Taste), bevor das Ergebnis da war: Hinweis bleibt auf der Seite.
    this.destroyRef.onDestroy(() => {
      if (this.sent() && !this.job()?.outcome && this.error()?.action !== 'uncertain') {
        this.notice.set(this.data.id, this.locale.format('update.notice.running', { name: this.data.name }));
      }
    });
    void this.preview();
  }

  protected short(id: string): string {
    return id.replace(/^sha256:/, '').slice(0, 12);
  }

  protected close(): void {
    if (!this.pending()) this.ref.close(this.sent());
  }

  protected reload(): void {
    if (this.pending() || this.retry.seconds() > 0 || !this.waitValid() || this.sent()) return;
    this.needsClick = true;
    void this.preview(this.error()?.action === 'conflict');
  }

  protected onPull(result: PullSettled): void {
    if (result.kind !== 'pulled' && result.kind !== 'present') return;
    this.pulled = true;
    this.pullRef.set('');
    void this.preview();
  }

  protected apply(event: Event): void {
    event.preventDefault();
    void this.send();
  }

  private async send(): Promise<void> {
    const plan = this.plan();
    if (!plan || !this.canSubmit()) return;
    if (Date.now() >= Date.parse(plan.expiresAt)) {
      this.fail({ text: this.locale.t('edit.expired'), action: 'retry', details: [], retryAfter: 0, pullRef: '' });
      return;
    }
    this.needsClick = true;
    this.ackNotice.set(false);
    this.sent.set(true);
    this.busy(true);
    this.focus('#ud-title');
    try {
      const job = await firstValueFrom(this.api.apply(this.data.id,
        { confirmNonce: plan.confirmNonce, acknowledged: [...plan.warnings] }));
      this.busy(false);
      if (this.destroyRef.destroyed) return;
      this.jobId.set(job.jobId);
      this.poll();
    } catch (error) {
      this.busy(false);
      let info = updateErrorInfo(error, 'apply', this.locale, this.digest);
      // Image inzwischen weg (z. B. `prune`): geladen wird erst über eine neue Vorschau.
      if (info.action === 'pull') info = { ...info, text: this.locale.t('errors.image_missing'), action: 'retry' };
      if (info.action === 'uncertain') {
        this.notice.set(this.data.id, this.locale.format('update.notice.uncertain', { name: this.data.name }));
      } else {
        // Klare Ablehnung: nichts wurde verändert, die Nonce ist aber verbraucht.
        this.sent.set(false);
        if (this.destroyRef.destroyed) this.notice.clear(this.data.id);
      }
      if (info.action === 'ack') {
        // Die Nonce ist verbraucht: neue Vorschau, angewendet wird erst wieder per Klick.
        if (this.destroyRef.destroyed) return;
        this.ackNotice.set(true);
        this.focus('#ud-title');
        void this.preview();
        return;
      }
      // Ein `error` bei `none` lässt keine weitere Vorschau zu; nach `404` ist das richtig.
      this.fail(info);
    }
  }

  protected poll(): void {
    this.pollError.set('');
    this.pollElevation.set(false);
    this.api.watchJob(this.jobId()).pipe(takeUntilDestroyed(this.destroyRef)).subscribe({
      next: (job) => {
        this.job.set(job);
        if (job.outcome) this.finished(job);
      },
      error: (error: unknown) => {
        const status = error instanceof HttpErrorResponse ? error.status : 0;
        const elevation = status === 403 && (error as HttpErrorResponse).error?.error === 'elevation_required';
        this.pollElevation.set(elevation);
        this.pollError.set(elevation ? this.locale.t('update.poll.elevation')
          : status === 404 ? this.locale.t('edit.jobMissing') : this.locale.t('update.poll.failed'));
        this.notice.set(this.data.id, this.locale.format('update.notice.running', { name: this.data.name }));
      },
    });
  }

  protected async elevate(): Promise<void> {
    if (await this.auth.requestElevation() && !this.destroyRef.destroyed) this.poll();
  }

  /** Rollback-Probleme und Hinweise bleiben auch nach dem Schließen sichtbar; sonst alten Hinweis löschen. */
  private finished(job: EditJobStatus): void {
    const texts = (job.hints ?? []).map((h) => `update.hint.${h}`).filter((k) => this.locale.has(k)).map((k) => this.locale.t(k));
    if (job.outcome === 'rollback_failed') texts.unshift(this.locale.t('update.outcome.rollback_failed'));
    if (texts.length) this.notice.set(this.data.id, `${this.data.name}: ${texts.join(' ')}`);
    else this.notice.clear(this.data.id);
    this.focus('#ud-title');
  }

  private async preview(refreshDigest = false): Promise<void> {
    this.busy(true);
    this.error.set(null);
    this.plan.set(null);
    const options = { keepBackup: this.model().keepBackup, wait: this.model().wait };
    try {
      if (refreshDigest) this.digest = (await this.api.currentDigest(this.data.id)) || this.digest;
      const plan = await firstValueFrom(this.api.preview(this.data.id,
        { remoteDigest: this.digest, waitSeconds: options.wait, keepBackup: options.keepBackup }));
      this.busy(false);
      if (this.destroyRef.destroyed) return;
      this.planned.set(options);
      this.plan.set(plan);
      if (plan.warnings.length) this.needsClick = true;
      else if (!this.needsClick) void this.send();
    } catch (error) {
      this.busy(false);
      if (this.destroyRef.destroyed) return;
      const info = updateErrorInfo(error, 'preview', this.locale, this.digest);
      // Nach erfolgreichem Laden kein zweiter automatischer Pull.
      if (info.action === 'pull' && this.pulled) {
        this.pulled = false;
        this.fail({ ...info, text: this.locale.t('errors.image_missing'), action: 'retry' });
      } else if (info.action === 'pull') {
        this.error.set(info);
        this.pullRef.set(info.pullRef);
      } else {
        this.fail(info);
      }
    }
  }

  private fail(info: UpdateErrorInfo): void {
    this.error.set(info);
    if (info.retryAfter) this.retry.start(info.retryAfter);
    this.focus('#ud-title');
  }

  /** Verschwundene Knöpfe: Fokus im Dialog halten. */
  private focus(selector: string): void {
    afterNextRender(() => this.host.nativeElement.querySelector<HTMLElement>(selector)?.focus(), { injector: this.injector });
  }

  private busy(on: boolean): void {
    this.pending.set(on);
    // Während einer Anfrage weder Escape noch Klick auf den Hintergrund: das Ergebnis muss ankommen.
    this.ref.disableClose = on;
  }

  private warningText(code: string, plan: UpdatePreview): string {
    const { containers, stacks } = plan.update.sharedTag;
    switch (code) {
      case 'rollback_data_compat':
      case 'tag_points_elsewhere':
      case 'image_user_root':
      case 'origin_unverified':
      case 'writable_layer':
        return this.locale.t(`update.warning.${code}`);
      case 'shared_tag':
        return this.locale.format('update.warning.shared_tag', {
          names: [...containers, ...stacks.map((s) => this.locale.format('update.stackName', { name: s }))].join(', '),
        });
      case 'image_new_published_ports':
        return this.locale.format('update.warning.image_new_published_ports', {
          ports: plan.update.imageChanges.exposedPorts?.added.join(', ') ?? '',
        });
      default: {
        const key = WARNING_LABELS[code];
        return key ? this.locale.t(key) : code;
      }
    }
  }
}
