import { DatePipe } from '@angular/common';
import {
  afterNextRender, Component, computed, DestroyRef, ElementRef, inject, Injector, LOCALE_ID, signal,
} from '@angular/core';
import { FormField, form, max, min } from '@angular/forms/signals';
import {
  MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle,
} from '@angular/material/dialog';
import { firstValueFrom } from 'rxjs';
import { createCountdown } from '../../../core/api/retry-after';
import { MissingImage } from '../../../core/api/stack';
import { StackJobs } from '../../../core/api/stack-jobs';
import { StackUpdatePreview, StackUpdateService, StackUpdateTarget } from '../../../core/api/stack-update';
import { StackService } from '../../../core/api/stack.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { formatBytes } from '../../../shared/format/units';
import { WARNING_LABELS } from '../../containers/edit/edit-warnings';
import { imageChangeRows } from '../../containers/update/image-change-rows';
import { LayerChangesList } from '../../containers/update/layer-changes';
import { stackNoticeId, UpdateNotice } from '../../containers/update/update-notice';
import type { StackJobPlan } from '../shared/stack-job-plan';
import { StackPreviewSources } from '../shared/stack-preview-sources';
import { StackPullChain } from '../stack-pull-chain/stack-pull-chain';
import { StackUpdateErrorInfo, stackUpdateErrorInfo } from './stack-update-errors';

export interface StackUpdateDialogData {
  name: string;
  targets: StackUpdateTarget[];
  /** Der Entwurf weicht vom bereitgestellten Stand ab. */
  draftDiffers: boolean;
}

/** Nach `202`; die Vorschau verlässt den Dialog nie. */
export interface StackUpdateStarted { jobId: string; plan: StackJobPlan }

export async function openStackUpdateDialog(injector: Injector, data: StackUpdateDialogData): Promise<StackUpdateStarted | null> {
  const ref = injector.get(MatDialog).open<StackUpdateDialog, StackUpdateDialogData, StackUpdateStarted | null>(StackUpdateDialog, {
    data,
    ariaLabelledBy: 'su-title',
    autoFocus: 'first-heading',
    restoreFocus: true,
    width: 'min(720px, 94vw)',
    maxHeight: '92vh',
    panelClass: 'app-dialog',
  });
  return (await firstValueFrom(ref.afterClosed())) || null;
}

/** `name@sha256:…`; die genaue Prüfung macht die Pull-Komponente. */
const PULL_REF = /^[a-z0-9][a-z0-9._:/-]{0,254}@sha256:[a-f0-9]{64}$/;

/**
 * „Aktualisieren“ für einen Stack (updates-registry-settings.md §6.2): Vorschau → ggf. fehlende Images
 * laden → sofort `apply` nur ohne Warnung, mit genau einem Image und ohne abweichenden Entwurf; sonst
 * Klick („Aktualisieren“ bzw. „Trotzdem aktualisieren“). Den Fortschritt zeigt danach die Stack-Seite (`app-stack-job`).
 * Serverwerte nur als Text gebunden. `apply` wird nie automatisch wiederholt.
 */
@Component({
  selector: 'app-stack-update-dialog',
  imports: [DatePipe, FormField, LayerChangesList, StackPreviewSources, StackPullChain, MatDialogTitle, MatDialogContent, MatDialogActions],
  styleUrls: ['../../containers/update/update-dialog.scss', './stack-update-dialog.scss'],
  template: `
    <h2 mat-dialog-title id="su-title" tabindex="-1">{{ locale.format('update.stack.title', { name: data.name }) }}</h2>
    <form novalidate (submit)="apply($event)">
      <mat-dialog-content [attr.aria-busy]="pending()">
        <p class="muted" data-base>{{ locale.t('update.stack.base') }}</p>
        @if (data.draftDiffers) { <p class="warn" data-draft>{{ locale.t('update.stack.draftDiffers') }}</p> }
        <div role="status">
          @if (pending()) { <p class="muted">{{ locale.t(sent() ? 'update.starting' : 'update.stack.loading') }}</p> }
          @if (upToDate()) { <p data-up-to-date>{{ error()!.text }}</p> }
          @if (ackNotice() && !sent()) { <p class="warn" data-ack>{{ locale.t('errors.ack_required') }}</p> }
        </div>
        <div role="alert">
          @if (error(); as e) {
            @if (e.action !== 'pull' && e.action !== 'upToDate') {
              <p data-error [class.err]="e.action !== 'uncertain'" [class.warn]="e.action === 'uncertain'">{{ e.text }}</p>
              @if (e.details.length) {
                <ul class="err">@for (text of e.details; track $index) { <li>{{ text }}</li> }</ul>
              }
            }
          }
        </div>

        @if (missing().length) {
          <p>{{ locale.t('update.stack.pullIntro') }}</p>
          <app-stack-pull-chain [images]="missing()" (completed)="onPulled()" />
        }

        @if (!sent() && !upToDate() && !missing().length) {
          @if (targets().length > 1) {
            <fieldset>
              <legend>{{ locale.t('update.stack.refs') }}</legend>
              <ul class="refs">
                @for (t of targets(); track t.ref) {
                  <li>
                    <label class="check">
                      <input type="checkbox" [attr.data-ref]="t.ref" [checked]="!excluded().has(t.ref)" [disabled]="pending()"
                        (change)="toggle(t.ref)" />
                      <span><span class="mono">{{ t.ref }}</span> · {{ t.services.join(', ') }}</span>
                    </label>
                  </li>
                }
              </ul>
            </fieldset>
          }
        }

        @if (plan(); as plan) {
          @if (!sent()) {
            @for (u of plan.updates; track u.ref) {
              <p class="image-line"><code>{{ u.ref }}</code><br />
                <span class="muted">{{ locale.format('update.images', { old: short(u.tagImageId), new: short(u.newImageId) }) }}</span></p>
            }

            @if (warnings().length) {
              <section class="warnings" aria-labelledby="su-warnings">
                <h3 id="su-warnings">{{ locale.t('update.warningsHeading') }}</h3>
                <ul data-warnings>
                  @for (w of warnings(); track $index) {
                    <li>{{ w.text }}@if (w.changes) { <app-layer-changes [changes]="w.changes" /> }</li>
                  }
                </ul>
              </section>
            }

            <app-stack-preview-sources [preview]="plan" />

            <h3>{{ locale.t('stacks.list.colServices') }}</h3>
            @for (s of services(); track s.service) {
              <section class="svc" [attr.data-service]="s.service" [attr.aria-labelledby]="'su-svc-' + s.service">
                <h4 [id]="'su-svc-' + s.service"><span class="mono">{{ s.service }}</span> · {{ actionLabel(s) }}</h4>
                @if (withheldChanges(s); as withheld) {
                  @if (withheld.length) {
                    <ul data-env-changes>
                      @for (change of withheld; track change.path) {
                        @let kindKey = 'stacks.preview.changeKind.' + change.kind;
                        <li><code>{{ change.path }}</code> {{ locale.t(kindKey) }}</li>
                      }
                    </ul>
                  }
                }
                @if (s.action === 'replace') {
                  <ul data-impact>
                    <li>{{ locale.t(s.impact?.downtime ? 'update.stack.downtime' : 'update.stack.noDowntime') }}</li>
                    @if (s.impact?.writableLayerLost) { <li class="err">{{ layerText(s) }}</li> }
                    @for (v of s.impact?.anonymousVolumesKept ?? []; track $index) {
                      <li>{{ locale.t('edit.volumeKept') }} <code>{{ volumeText(v) }}</code></li>
                    }
                    @for (v of s.impact?.anonymousVolumesDetached ?? []; track $index) {
                      <li class="warn">{{ locale.t('edit.volumeDetached') }} <code>{{ volumeText(v) }}</code></li>
                    }
                    @for (change of s.adjustments ?? []; track $index) { <li><code>{{ change.path }}</code></li> }
                  </ul>
                  @if (rows(s); as list) {
                    @if (list.length) {
                      <p>{{ locale.t('update.imageChanges') }}</p>
                      <dl data-image-changes>
                        @for (row of list; track row.label) {
                          <dt>{{ row.label }}</dt>
                          @for (line of row.lines; track $index) { <dd>{{ line }}</dd> }
                        }
                      </dl>
                    }
                  }
                }
              </section>
            }

            <details>
              <summary>{{ locale.t('edit.dockerCalls') }}</summary>
              <pre data-calls>{{ plan.calls.join('\n') }}</pre>
            </details>
          }
        }

        @if (!sent() && !upToDate() && !missing().length && error()?.action !== 'none') {
          <fieldset>
            <legend>{{ locale.t('edit.form.apply.group') }}</legend>
            <label class="check">
              <input type="checkbox" data-keep-backup [formField]="f.keepBackup" aria-describedby="su-backup-note" />
              {{ locale.t('stacks.preview.keepBackup') }}
            </label>
            <p class="hint" id="su-backup-note">{{ locale.t('update.stack.backupNote') }}</p>
            <label for="su-wait">{{ locale.t('edit.form.apply.wait.label') }}</label>
            <input id="su-wait" type="number" step="1" inputmode="numeric" [formField]="f.wait"
              [attr.aria-invalid]="!waitValid()" aria-describedby="su-wait-help" />
            <p class="hint" id="su-wait-help">{{ locale.t('stacks.editor.waitHelp') }}</p>
          </fieldset>
        }

        @if (plan(); as plan) {
          @if (confirmable()) {
            @if (changedOptions()) { <p class="warn" role="status">{{ locale.t('update.optionsChanged') }}</p> }
            <p class="muted">{{ locale.t('confirm.audit') }}</p>
            <p class="muted">{{ locale.t('edit.expires') }} {{ plan.expiresAt | date:'HH:mm:ss' }}</p>
          }
        }
      </mat-dialog-content>
      <mat-dialog-actions align="end">
        <button type="button" data-action="close" [disabled]="pending()" (click)="close()">
          {{ locale.t(sent() || upToDate() ? 'common.close' : 'common.cancel') }}
        </button>
        @if (canReload()) {
          <button type="button" data-action="reload" [disabled]="pending() || retry.seconds() > 0 || !waitValid() || !selected().length"
            (click)="reload()">
            {{ retry.seconds() > 0 ? locale.format('update.reloadIn', { seconds: retry.seconds() }) : locale.t('update.reload') }}
          </button>
        }
        @if (confirmable()) {
          <button type="submit" class="primary" data-action="apply" [disabled]="!canSubmit()">
            {{ locale.t(warnings().length ? 'update.submitAnyway' : 'update.stack.submit') }}
          </button>
        }
      </mat-dialog-actions>
    </form>`,
})
export class StackUpdateDialog {
  protected readonly data = inject<StackUpdateDialogData>(MAT_DIALOG_DATA);
  private readonly ref = inject<MatDialogRef<StackUpdateDialog, StackUpdateStarted | null>>(MatDialogRef);
  private readonly api = inject(StackService);
  private readonly jobs = inject(StackJobs);
  private readonly notice = inject(UpdateNotice);
  protected readonly locale = inject(LocaleService);
  private readonly localeId = inject(LOCALE_ID);
  private readonly injector = inject(Injector);
  private readonly destroyRef = inject(DestroyRef);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);

  private readonly model = signal({ keepBackup: false, wait: 30 });
  protected readonly f = form(this.model, (p) => {
    min(p.wait, 10);
    max(p.wait, 120);
  });
  protected readonly targets = signal(this.data.targets);
  protected readonly excluded = signal<ReadonlySet<string>>(new Set());
  protected readonly selected = computed(() => this.targets().filter((t) => !this.excluded().has(t.ref)));
  protected readonly plan = signal<StackUpdatePreview | null>(null);
  /** Auswahl und Optionen, mit denen die Vorschau erstellt wurde. */
  private readonly planned = signal('');
  private readonly options = computed(() => JSON.stringify(
    [this.selected().map((t) => t.ref), this.model().keepBackup, this.model().wait]));
  protected readonly error = signal<StackUpdateErrorInfo | null>(null);
  protected readonly missing = signal<MissingImage[]>([]);
  protected readonly pending = signal(false);
  /** `apply` wurde gesendet: ab hier gibt es keine neue Vorschau mehr. */
  protected readonly sent = signal(false);
  protected readonly retry = createCountdown();
  /** Schon geladene Refs: fehlt eines erneut, wird nicht weiter geladen. */
  private readonly pulled = new Set<string>();
  /** Gesetzt nach Warnung, `apply` oder „Vorschau neu erstellen“: nichts mehr ohne Klick anwenden. */
  private needsClick = false;
  /** `apply` wurde mit `ack_required` abgelehnt. */
  protected readonly ackNotice = signal(false);

  protected readonly upToDate = computed(() => this.error()?.action === 'upToDate');
  protected readonly waitValid = computed(() => {
    const wait = this.model().wait;
    return Number.isInteger(wait) && wait >= 10 && wait <= 120;
  });
  protected readonly changedOptions = computed(() => this.options() !== this.planned());
  protected readonly confirmable = computed(() => !!this.plan() && !this.sent() && !this.error() && !this.pending());
  protected readonly canReload = computed(() => {
    if (this.sent() || this.missing().length) return false;
    const action = this.error()?.action;
    return action === 'retry' || action === 'conflict' || this.confirmable() && this.changedOptions();
  });
  protected readonly canSubmit = computed(() => {
    return this.confirmable() && !this.changedOptions();
  });
  protected readonly services = computed(() => {
    const plan = this.plan();
    if (!plan) return [];
    const byName = new Map(plan.services.map((s) => [s.service, s]));
    const ordered = plan.order.flatMap((n) => byName.get(n) ?? []);
    return [...ordered, ...plan.services.filter((s) => !plan.order.includes(s.service))];
  });
  /**
   * `rollback_data_compat` zuerst; Dienst-Warnungen mit Dienstname. Jeder Code steht hier: Aus
   * genau dieser Liste entsteht `acknowledged`, nichts wird ungesehen bestätigt.
   */
  protected readonly warnings = computed(() => {
    const plan = this.plan();
    if (!plan) return [];
    const list = this.services().flatMap((s) => (s.warnings ?? [])
      .map((code) => ({
        code, text: `${this.locale.format('stacks.images.service', { service: s.service })}: ${this.warningText(code, s)}`,
        changes: code === 'writable_layer' ? s.impact?.changes : undefined,
      })));
    list.sort((a, b) => Number(b.code === 'rollback_data_compat') - Number(a.code === 'rollback_data_compat'));
    return [...list, ...plan.warnings.map((code) => ({ code, text: this.stackWarningText(code, plan), changes: undefined }))];
  });

  constructor() {
    void this.preview();
  }

  protected actionLabel(s: StackUpdateService): string {
    return this.locale.t(`stacks.action.${s.action}`);
  }

  /** Env-Änderungen ohne Werte (EF-6a). */
  protected withheldChanges(s: StackUpdateService) {
    return (s.changes ?? []).filter((c) => !!c.kind);
  }

  protected short(id: string): string {
    return id.replace(/^sha256:/, '').slice(0, 12);
  }

  protected rows(s: StackUpdateService) {
    return s.imageChanges ? imageChangeRows(s.imageChanges, this.locale) : [];
  }

  protected volumeText(v: unknown): string {
    const o = typeof v === 'object' && v !== null ? v as Record<string, unknown> : {};
    return [o['target'], o['name']].filter((x) => typeof x === 'string' && x).join(' · ');
  }

  protected layerText(s: StackUpdateService): string {
    const bytes = s.impact?.writableLayerBytes;
    if (bytes === null || bytes === undefined) return this.locale.t('edit.layerLost');
    const size = formatBytes(bytes, {
      localeId: this.localeId,
      t: (key) => this.locale.t(key),
      format: (key, params) => this.locale.format(key, params),
    });
    return `${this.locale.t('edit.layerLost')} ${this.locale.format('update.layerSize', { size })}`;
  }

  protected toggle(ref: string): void {
    this.excluded.update((set) => {
      const next = new Set(set);
      if (!next.delete(ref)) next.add(ref);
      return next;
    });
  }

  protected close(): void {
    if (!this.pending()) this.ref.close(null);
  }

  protected reload(): void {
    if (this.pending() || this.retry.seconds() > 0 || !this.waitValid() || !this.selected().length || this.sent()) return;
    this.needsClick = true;
    void this.preview(this.error()?.action === 'conflict');
  }

  protected onPulled(): void {
    for (const m of this.missing()) this.pulled.add(m.ref);
    this.missing.set([]);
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
      this.fail({ text: this.locale.t('edit.expired'), action: 'retry', details: [], retryAfter: 0, missing: [] });
      return;
    }
    const name = this.data.name;
    const id = stackNoticeId(name);
    this.needsClick = true;
    this.ackNotice.set(false);
    this.sent.set(true);
    this.busy(true);
    this.focus('#su-title');
    // Steht, bis die Stack-Seite ein Ergebnis hat (auch wenn der Dialog vorher verschwindet).
    this.notice.set(id, this.locale.format('update.stack.notice.running', { name }));
    try {
      const { jobId } = await this.api.updateApply(name, {
        confirmNonce: plan.confirmNonce,
        acknowledged: [...new Set(this.warnings().map((w) => w.code))],
      });
      this.jobs.set(name, jobId, 'update');
      this.busy(false);
      if (this.destroyRef.destroyed) return;
      this.ref.close({
        jobId,
        plan: {
          order: [...plan.order],
          actions: Object.fromEntries(plan.services.map((s) => [s.service, s.action])),
          compat: plan.services.filter((s) => s.warnings?.includes('rollback_data_compat')).map((s) => s.service),
          update: true,
        },
      });
    } catch (error) {
      this.busy(false);
      let info = stackUpdateErrorInfo(error, 'apply', this.locale);
      // Image inzwischen weg (z. B. `prune`): geladen wird erst über eine neue Vorschau.
      if (info.action === 'pull') info = { ...info, action: 'retry', missing: [] };
      if (info.action === 'uncertain') {
        this.notice.set(id, this.locale.format('update.stack.notice.uncertain', { name }));
      } else {
        // Klare Ablehnung: nichts wurde verändert, die Nonce ist aber verbraucht.
        this.sent.set(false);
        this.notice.clear(id);
      }
      if (info.action === 'ack') {
        // Die Nonce ist verbraucht: neue Vorschau, angewendet wird erst wieder per Klick.
        if (this.destroyRef.destroyed) return;
        this.ackNotice.set(true);
        this.focus('#su-title');
        void this.preview();
        return;
      }
      this.fail(info);
    }
  }

  private async preview(refresh = false): Promise<void> {
    this.busy(true);
    this.error.set(null);
    this.plan.set(null);
    try {
      if (refresh) {
        const targets = await this.api.updateTargets(this.data.name);
        if (!targets.length) {
          this.busy(false);
          this.fail({ text: this.locale.t('update.stack.upToDate'), action: 'upToDate', details: [], retryAfter: 0, missing: [] });
          return;
        }
        this.targets.set(targets);
      }
      const options = this.options();
      const plan = await this.api.updatePreview(this.data.name, {
        updates: this.selected(), waitSeconds: this.model().wait, keepBackup: this.model().keepBackup,
      });
      this.busy(false);
      if (this.destroyRef.destroyed) return;
      this.planned.set(options);
      this.plan.set(plan);
      if (this.warnings().length) this.needsClick = true;
      // Bei Auswahl oder abweichendem Entwurf erst lesen bzw. wählen lassen.
      else if (!this.needsClick && this.targets().length === 1 && !this.data.draftDiffers) void this.send();
    } catch (error) {
      this.busy(false);
      if (this.destroyRef.destroyed) return;
      const info = stackUpdateErrorInfo(error, 'preview', this.locale);
      if (info.action === 'pull') this.offerPull(info);
      else this.fail(info);
    }
  }

  /** Nur Images mit dem erwarteten Digest laden; sonst nichts. */
  private offerPull(info: StackUpdateErrorInfo): void {
    const digests = this.selected().map((t) => `@${t.remoteDigest}`);
    const loadable = info.missing.every((m) => PULL_REF.test(m.ref) && digests.some((d) => m.ref.endsWith(d)));
    if (!loadable) {
      const byDigest = info.missing.some((m) => m.ref.includes('@'));
      this.fail({ ...info, action: byDigest ? 'conflict' : 'retry', text: this.locale.t(byDigest ? 'update.stack.error.conflict' : 'update.stack.error.tagMissing') });
    } else if (info.missing.some((m) => this.pulled.has(m.ref))) {
      this.pulled.clear();
      this.fail({ ...info, action: 'retry', text: this.locale.t('stacks.images.stillMissing') });
    } else {
      this.error.set(info);
      this.missing.set(info.missing);
    }
  }

  private fail(info: StackUpdateErrorInfo): void {
    this.error.set(info);
    if (info.retryAfter) this.retry.start(info.retryAfter);
    this.focus('#su-title');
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

  private warningText(code: string, s: StackUpdateService): string {
    if (code === 'image_user_root') return this.locale.t('update.stack.warning.image_user_root');
    if (code === 'origin_unverified' || code === 'writable_layer') return this.locale.t(`update.warning.${code}`);
    if (code === 'image_new_published_ports') {
      return this.locale.format('update.warning.image_new_published_ports', { ports: s.imageChanges?.exposedPorts?.added?.join(', ') ?? '' });
    }
    if (this.locale.has(`stacks.warning.${code}`)) return this.locale.t(`stacks.warning.${code}`);
    const key = WARNING_LABELS[code];
    return key ? this.locale.t(key) : code;
  }

  private stackWarningText(code: string, plan: StackUpdatePreview): string {
    if (code === 'shared_tag') {
      const names = plan.updates.flatMap((u) => [
        ...u.sharedTag.containers, ...u.sharedTag.stacks.map((s) => this.locale.format('update.stackName', { name: s })),
      ]);
      return this.locale.format('update.warning.shared_tag', { names: [...new Set(names)].join(', ') });
    }
    if (code === 'tag_points_elsewhere') return this.locale.t('update.warning.tag_points_elsewhere');
    return this.locale.has(`stacks.warning.${code}`) ? this.locale.t(`stacks.warning.${code}`) : code;
  }
}
