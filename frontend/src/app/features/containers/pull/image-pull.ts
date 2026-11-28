import { DOCUMENT } from '@angular/common';
import { afterNextRender, Component, computed, DestroyRef, effect, inject, Injector, input, LOCALE_ID, signal, untracked } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { PullConfig, PullStatus } from '../../../core/api/image-pull';
import { ImagePullService } from '../../../core/api/image-pull.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { formatBytes, UnitContext } from '../../../shared/format/units';
import { PullHost } from './pull-host';
import { isImagePresent, PULL_PHASE_KEYS, PULL_REF_KEYS, pinnedTag, pullResultText, pullStartErrorText } from './pull-messages';
import { normalizePullRef } from './pull-ref';

const DISABLED_KEYS = {
  registries_not_set: 'pull.disabled.policy',
  registries_empty: 'pull.disabled.policy',
  unavailable: 'pull.disabled.unavailable',
} as const;

/**
 * „Image laden“ unter dem Feld „Image“ (docs/specs/image-pull.md §9): Vorprüfung der Referenz,
 * kurze Bestätigung, Fortschritt (Phase, Bytes, Layer), Abbrechen mit Rückfrage, Ergebnis.
 * Nach `pulled` (bzw. `409 image_present`) für die unveränderte Referenz → Vorschau erneut.
 * Eigener Chunk: `@defer` in `EditBasics`.
 */
@Component({
  selector: 'app-image-pull',
  imports: [MatButton],
  styleUrl: './image-pull.scss',
  template: `
    @if (job(); as job) {
      <div class="pull-job" data-pull-job>
        <p class="pull-ref">{{ locale.t('pull.job.ref') }} <code>{{ job.ref }}</code></p>
        @if (jobTag(); as tag) { <p class="hint">{{ locale.format('pull.pinned', { tag }) }}</p> }
        <!-- Nur Phase und Ergebnis werden angesagt, nicht jede Byte-Änderung. -->
        <p role="status" class="pull-phase" [class.err]="failed()">{{ statusLine() }}</p>
        @if (pull.running()) {
          <div class="pull-bar" role="progressbar" aria-valuemin="0" aria-valuemax="100" [class.indeterminate]="percent() === null"
            [attr.aria-label]="locale.t('pull.progress.label')" [attr.aria-valuenow]="percent()" [attr.aria-valuetext]="progressText()">
            <svg viewBox="0 0 100 1" preserveAspectRatio="none" aria-hidden="true" focusable="false">
              <rect x="0" y="0" height="1" [attr.width]="percent() ?? 30" />
            </svg>
          </div>
          <p class="hint" aria-hidden="true">{{ progressText() }}</p>
        }
        @switch (pull.stream()) {
          @case ('reconnecting') { <p class="hint">{{ locale.t('pull.stream.reconnecting') }}</p> }
          @case ('elevation') {
            <p class="hint">{{ locale.t('pull.stream.elevation') }}</p>
            <button matButton="outlined" type="button" data-action="pull-resume" (click)="resume()">{{ locale.t('pull.stream.resume') }}</button>
          }
          @case ('unavailable') {
            <p class="hint">{{ locale.t('pull.stream.unavailable') }}</p>
            <button matButton="outlined" type="button" data-action="pull-resume" (click)="resume()">{{ locale.t('pull.stream.retry') }}</button>
          }
        }
        @if (pull.running()) {
          @if (confirmCancel()) {
            <div class="pull-confirm" role="group" aria-labelledby="pull-cancel-q">
              <p id="pull-cancel-q">{{ locale.t('pull.cancel.question') }}</p>
              <button matButton="filled" type="button" class="danger" data-action="pull-cancel-confirm" [disabled]="busy()" (click)="cancel()">
                {{ locale.t('pull.cancel.confirm') }}
              </button>
              <button matButton="outlined" type="button" data-action="pull-cancel-keep" (click)="keepGoing()">{{ locale.t('pull.cancel.keep') }}</button>
            </div>
          } @else {
            <button matButton="outlined" type="button" data-action="pull-cancel" [disabled]="busy()" (click)="askCancel()">
              {{ locale.t('pull.cancel') }}
            </button>
          }
        } @else {
          <button matButton type="button" data-action="pull-dismiss" (click)="pull.dismiss()">{{ locale.t('pull.dismiss') }}</button>
        }
      </div>
    }
    @if (missing() && !pull.running()) {
      <div class="pull-start">
        @if (configError()) {
          <p class="err">{{ configError() }}</p>
        } @else if (!config()) {
          <p class="hint">{{ locale.t('pull.config.loading') }}</p>
        } @else if (!config()!.enabled) {
          <p class="hint" data-pull-disabled>{{ locale.t(disabledKey()) }}</p>
        } @else {
          @if (check(); as c) {
            @if (c.ok) {
              <p class="hint" id="pull-target">{{ locale.t('pull.target') }} <code>{{ c.canonical }}</code> {{ locale.t('pull.platform') }}</p>
              @if (c.pinnedByDigest && c.tag) { <p class="hint">{{ locale.format('pull.pinned', { tag: c.tag }) }}</p> }
            } @else {
              <p class="hint" id="pull-target">{{ refHint() }}</p>
            }
            @if (confirmStart() && c.ok) {
              <div class="pull-confirm" role="group" aria-labelledby="pull-start-q">
                <p id="pull-start-q">{{ locale.t('pull.start.question') }}</p>
                <button matButton="filled" type="button" data-action="pull-start-confirm" [disabled]="busy()" (click)="start()">
                  {{ locale.t('pull.start.confirm') }}
                </button>
                <button matButton="outlined" type="button" data-action="pull-start-keep" [disabled]="busy()" (click)="closeStart()">
                  {{ locale.t('common.cancel') }}
                </button>
              </div>
            } @else {
              <button matButton="filled" type="button" data-action="pull" disabledInteractive aria-describedby="pull-target"
                [disabled]="!c.ok || busy()" (click)="askStart()">{{ locale.t('pull.start') }}</button>
            }
          }
        }
        @if (startError()) { <p class="err" role="alert" data-pull-error>{{ startError() }}</p> }
      </div>
    }
  `,
})
export class ImagePull {
  protected readonly locale = inject(LocaleService);
  protected readonly pull = inject(ImagePullService);
  private readonly host = inject(PullHost, { optional: true });
  private readonly document = inject(DOCUMENT);
  private readonly injector = inject(Injector);
  private readonly destroyRef = inject(DestroyRef);
  private readonly units: UnitContext = {
    localeId: inject(LOCALE_ID),
    t: (key) => this.locale.t(key),
    format: (key, params) => this.locale.format(key, params),
  };

  /** Aktueller Wert des Felds „Image“. */
  readonly ref = input.required<string>();
  /** Vorschau meldet `image_missing` für den aktuellen Wert: Button anbieten. */
  readonly missing = input(false);

  protected readonly job = this.pull.job;
  protected readonly config = signal<PullConfig | null>(null);
  protected readonly configError = signal('');
  protected readonly confirmStart = signal(false);
  protected readonly confirmCancel = signal(false);
  protected readonly busy = signal(false);
  protected readonly startError = signal('');
  /** Hier gestartet: Job-ID und Feldwert beim Start (Zuordnung zur Vorschau). */
  private origin: { jobId: string; ref: string } | null = null;
  private previewed = '';

  protected readonly check = computed(() => {
    const config = this.config();
    return config ? normalizePullRef(this.ref().trim(), config.registries) : null;
  });
  protected readonly disabledKey = computed(() => DISABLED_KEYS[this.config()?.reason ?? 'unavailable']);
  protected readonly refHint = computed(() => {
    const c = this.check();
    if (!c || c.ok) return '';
    const text = this.locale.t(PULL_REF_KEYS[c.code]);
    return c.code === 'registry_not_allowed'
      ? `${text} ${this.locale.format('pull.registries', { list: this.config()?.registries.join(', ') ?? '' })}`
      : text;
  });
  protected readonly jobTag = computed(() => {
    const job = this.job();
    return job?.pinnedByDigest ? pinnedTag(job.ref) : '';
  });
  protected readonly failed = computed(() => {
    const outcome = this.job()?.status?.outcome;
    return outcome === 'failed' || outcome === 'cancelled' || this.pull.stream() === 'lost';
  });
  protected readonly statusLine = computed(() => {
    const status = this.job()?.status;
    if (this.pull.stream() === 'lost') return this.locale.t('pull.stream.lost');
    if (!status) return this.locale.t('pull.phase.starting');
    if (status.outcome) return pullResultText(this.locale, status);
    return this.locale.t(PULL_PHASE_KEYS[status.phase]);
  });
  /** Prozent erst ab `extracting` (Layer fertig/gesamt); vorher ist die Summe unsicher (Spec §7). */
  protected readonly percent = computed(() => {
    const status = this.job()?.status;
    if (!status || status.phase === 'starting' || status.phase === 'downloading') return null;
    if (status.phase !== 'extracting') return 100;
    const { done, total } = status.layers;
    return total > 0 ? Math.min(100, Math.round((done / total) * 100)) : null;
  });
  protected readonly progressText = computed(() => progressText(this.locale, this.units, this.job()?.status ?? null));

  constructor() {
    const watch = this.pull.watch();
    this.destroyRef.onDestroy(() => watch.stop());
    // Konfiguration erst, wenn der Button gebraucht wird (Abfrage braucht Verwaltungszugriff).
    effect(() => {
      if (this.missing() && !untracked(() => this.config() || this.configError())) void this.loadConfig();
    });
    // Ergebnis eines hier gestarteten Pulls: bei unverändertem Feld Vorschau erneut (Spec §9).
    effect(() => {
      const job = this.job();
      const lost = this.pull.stream() === 'lost';
      const origin = this.origin;
      if (!job || !origin || job.jobId !== origin.jobId || this.previewed === job.jobId) return;
      if (job.status?.outcome === 'pulled' || lost) {
        this.previewed = job.jobId;
        if (untracked(() => this.ref().trim()) === origin.ref) untracked(() => this.host?.retryPreview());
      }
    });
  }

  protected askStart(): void {
    if (!this.check()?.ok || this.busy()) return;
    this.startError.set('');
    this.confirmStart.set(true);
    this.focus('[data-action="pull-start-confirm"]');
  }

  protected closeStart(): void {
    this.confirmStart.set(false);
    this.focus('[data-action="pull"]');
  }

  protected async start(): Promise<void> {
    const ref = this.ref().trim();
    if (this.busy() || !this.check()?.ok) return;
    this.busy.set(true);
    this.startError.set('');
    try {
      const started = await this.pull.start(ref);
      if (this.destroyRef.destroyed) return;
      this.origin = { jobId: started.jobId, ref };
      this.previewed = '';
      this.focus('[data-pull-job] [role="status"]');
    } catch (error) {
      if (this.destroyRef.destroyed) return;
      if (isImagePresent(error)) {
        // Image ist schon da (anderer Pull, Konsole): gleich weiter mit der Vorschau.
        this.host?.retryPreview();
        return;
      }
      this.startError.set(pullStartErrorText(this.locale, error));
    } finally {
      this.busy.set(false);
      this.confirmStart.set(false);
    }
  }

  protected askCancel(): void {
    this.confirmCancel.set(true);
    this.focus('[data-action="pull-cancel-keep"]');
  }

  protected keepGoing(): void {
    this.confirmCancel.set(false);
    this.focus('[data-action="pull-cancel"]');
  }

  protected async cancel(): Promise<void> {
    if (this.busy()) return;
    this.busy.set(true);
    try {
      await this.pull.cancel();
    } catch (error) {
      if (!this.destroyRef.destroyed) this.startError.set(this.locale.errorText(error));
    } finally {
      this.busy.set(false);
      this.confirmCancel.set(false);
    }
  }

  protected resume(): void {
    void this.pull.resume();
  }

  private async loadConfig(): Promise<void> {
    try {
      const config = await this.pull.loadConfig();
      if (!this.destroyRef.destroyed) this.config.set(config);
    } catch (error) {
      if (!this.destroyRef.destroyed) this.configError.set(this.locale.errorText(error));
    }
  }

  private focus(selector: string): void {
    afterNextRender(() => this.document.querySelector<HTMLElement>(`app-image-pull ${selector}`)?.focus(), { injector: this.injector });
  }
}

/** „40 MB von mindestens 70 MB · Layer 2 von 7 (1 vorhanden)“; Gesamtsumme bis `extracting` unsicher. */
export function progressText(locale: LocaleService, units: UnitContext, status: PullStatus | null): string {
  if (!status || (status.bytes.total === 0 && status.layers.total === 0)) return locale.t('pull.progress.waiting');
  const parts: string[] = [];
  if (status.bytes.total > 0) {
    const key = status.phase === 'starting' || status.phase === 'downloading' ? 'pull.progress.bytesAtLeast' : 'pull.progress.bytes';
    parts.push(locale.format(key, { current: formatBytes(status.bytes.current, units), total: formatBytes(status.bytes.total, units) }));
  }
  if (status.layers.total > 0) {
    const { done, total, cached } = status.layers;
    parts.push(cached > 0
      ? locale.format('pull.progress.layersCached', { done, total, cached })
      : locale.format('pull.progress.layers', { done, total }));
  }
  return parts.join(' · ');
}
