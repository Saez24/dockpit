import { DatePipe, JsonPipe } from '@angular/common';
import { HttpClient, HttpErrorResponse } from '@angular/common/http';
import { Component, computed, DestroyRef, effect, inject, OnInit, signal } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { MAT_DIALOG_DATA, MatDialogModule, MatDialogRef } from '@angular/material/dialog';
import { firstValueFrom, exhaustMap, takeWhile, timer } from 'rxjs';
import { AuthService } from '../../core/auth/auth.service';
import { LocaleService } from '../../core/i18n/locale.service';

export type ContainerEditResult = 'refresh' | 'unavailable' | 'unsupported';

export interface ContainerEditData {
  id: string;
  name: string;
}

interface Violation { code: string; path?: string }
interface Inspection {
  id: string;
  revision: string;
  editable: boolean;
  spec: { image: string } | null;
  violations: Violation[];
}
interface Change { path: string; old: string; new: string; sensitive?: boolean }
interface Preview {
  confirmName: string;
  confirmNonce: string;
  expiresAt: string;
  changes: Change[];
  adjustments: Change[] | null;
  impact: {
    downtime: boolean;
    willStart: boolean;
    writableLayerLost: boolean;
    anonymousVolumesKept: { name: string; target: string }[];
    anonymousVolumesDetached: { name: string; target: string }[];
    namedVolumesCreated: string[];
    backupName: string;
  };
  warnings: string[];
  calls: string[];
  createBody: unknown;
}
const OUTCOME_LABELS = {
  applied: 'edit.applied',
  rolled_back: 'edit.rolled_back',
  rollback_failed: 'edit.rollback_failed',
} as const;

const WARNING_LABELS: Readonly<Partial<Record<string, string>>> = {
  host_network: 'edit.host_network',
  writable_home_bind: 'edit.writable_home_bind',
  writable_bind_setuid: 'edit.writable_bind_setuid',
  entrypoint_drops_image_cmd: 'edit.entrypoint_drops_image_cmd',
};

interface JobStatus {
  outcome: keyof typeof OUTCOME_LABELS | null;
  message: string;
}

@Component({
  imports: [MatDialogModule, DatePipe, JsonPipe],
  styles: `
    label { display: block; margin-block: .65rem; }
    input:not([type=checkbox]), textarea { display: block; max-inline-size: 100%; }
    textarea, input[type=text] { inline-size: 100%; }
    textarea, pre { font-family: monospace; }
    pre { white-space: pre-wrap; }
    pre, li, code { overflow-wrap: anywhere; }
    summary { cursor: pointer; }
  `,
  template: `
    <h2 mat-dialog-title>{{ locale.format('edit.title', { name: data.name }) }}</h2>
    <mat-dialog-content>
      @if (error()) { <p class="err" role="alert">{{ error() }}</p> }
      @if (violations().length) {
        <ul>@for (violation of violations(); track $index) {
          <li>{{ violation.code }} @if (violation.path) { <code>{{ violation.path }}</code> }</li>
        }</ul>
      }
      @if (jobId(); as id) {
        <div role="status">
          <p>{{ locale.format('edit.job', { id }) }}</p>
          @if (status(); as job) {
            <p>{{ job.outcome ? locale.t(outcomeLabels[job.outcome]) : locale.t('edit.running') }}</p>
            @if (job.message) { <p>{{ job.message }}</p> }
          } @else if (pending()) { <p>{{ locale.t('edit.running') }}</p> }
        </div>
      } @else if (preview(); as plan) {
        <h3>{{ locale.t('confirm.previewTitle') }}</h3>
        @if (plan.impact.downtime) { <p>{{ locale.t('edit.downtime') }}</p> }
        @if (!plan.impact.willStart) { <p>{{ locale.t('edit.staysStopped') }}</p> }
        @if (plan.impact.writableLayerLost) {
          <p class="err">{{ locale.t('edit.layerLost') }}</p>
        }
        @for (volume of plan.impact.anonymousVolumesKept; track $index) {
          <p>{{ locale.t('edit.volumeKept') }} <code>{{ volume.target }} · {{ volume.name }}</code></p>
        }
        @for (volume of plan.impact.anonymousVolumesDetached; track $index) {
          <p>{{ locale.t('edit.volumeDetached') }} <code>{{ volume.target }} · {{ volume.name }}</code></p>
        }
        @for (name of plan.impact.namedVolumesCreated; track name) {
          <p>{{ locale.t('edit.volumeCreated') }} <code>{{ name }}</code></p>
        }
        @if (keepBackup()) {
          <p>{{ locale.t('edit.backupName') }} <code>{{ plan.impact.backupName }}</code></p>
        }
        @for (warning of plan.warnings; track $index) {
          <p>{{ warningLabels[warning] ? locale.t(warningLabels[warning]!) : warning }}</p>
        }
        <ul>
          @for (change of changes(); track $index) {
            <li>
              @if (change.sensitive) {
                <details #sensitive (toggle)="0">
                  <summary><code>{{ change.path }}</code> · {{ locale.t('edit.reveal') }}</summary>
                  @if (sensitive.open) { <code>{{ change.old }} → {{ change.new }}</code> }
                </details>
              } @else {
                <code>{{ change.path }} · {{ change.old }} → {{ change.new }}</code>
              }
            </li>
          }
        </ul>
        <details>
          <summary>{{ locale.t('edit.dockerCalls') }}</summary>
          <pre>{{ plan.calls.join('\n') }}</pre>
          <pre>{{ plan.createBody | json }}</pre>
        </details>
        <p class="muted">{{ locale.t('confirm.audit') }}</p>
        <p>{{ locale.t('edit.expires') }} {{ plan.expiresAt | date:'HH:mm:ss' }}</p>
        <label>
          {{ locale.format('confirm.typeName', { name: plan.confirmName }) }}
          <input type="text" autocomplete="off" autocapitalize="off" spellcheck="false"
            [value]="typed()" (input)="typed.set($event.target.value)" />
        </label>
      } @else if (inspection()?.spec) {
        @if (inspection()?.editable) {
          <fieldset [disabled]="pending()">
            <label>
              {{ locale.t('edit.image') }}
              <input type="text" [value]="image()" [disabled]="advancedEdited()" (input)="changeImage($event.target.value)"
                autocomplete="off" spellcheck="false" />
            </label>
            <details #advanced (toggle)="0">
              <summary>{{ locale.t('edit.advanced') }}</summary>
              @if (advanced.open) { <label>
                {{ locale.t('edit.json') }}
                <textarea #json rows="12" [value]="draft()" (input)="changeDraft(json.value)"
                  autocomplete="off" spellcheck="false"></textarea>
              </label> }
            </details>
            <label><input type="checkbox" [checked]="keepBackup()" (change)="keepBackup.set($event.target.checked)" />
              {{ locale.t('edit.keepBackup') }}
            </label>
            <label>{{ locale.t('edit.wait') }}
              <input type="number" min="10" max="120" step="1" [value]="waitSeconds()"
                (input)="waitSeconds.set($event.target.valueAsNumber)" />
            </label>
          </fieldset>
        } @else {
          <details #readOnly (toggle)="0">
            <summary>{{ locale.t('edit.advanced') }}</summary>
            @if (readOnly.open) { <pre>{{ draft() }}</pre> }
          </details>
        }
      }
      @if (pending() && !jobId()) { <p role="status">{{ locale.t('common.loading') }}</p> }
    </mat-dialog-content>
    <mat-dialog-actions align="end">
      <button type="button" [disabled]="pending()" (click)="ref.close(blocked() ?? (jobId() || applyUncertain() ? 'refresh' : undefined))">
        {{ locale.t('common.close') }}
      </button>
      @if (!pending() && jobId() && !status()?.outcome && error()) {
        <button type="button" (click)="poll()">{{ locale.t('edit.retryStatus') }}</button>
      } @else if (preview(); as plan) {
        <button type="button" (click)="preview.set(null)">{{ locale.t('edit.back') }}</button>
        <button type="button" [disabled]="typed() !== plan.confirmName" (click)="apply(plan)">
          {{ locale.t('edit.apply') }}
        </button>
      } @else if (!jobId() && inspection()?.editable && !applyUncertain()) {
        <button type="button" [disabled]="pending()" (click)="makePreview()">
          {{ locale.t('edit.preview') }}
        </button>
      }
    </mat-dialog-actions>
  `,
})
export class ContainerEdit implements OnInit {
  protected readonly data = inject<ContainerEditData>(MAT_DIALOG_DATA);
  protected readonly ref = inject(MatDialogRef<ContainerEdit, ContainerEditResult>);
  protected readonly locale = inject(LocaleService);
  protected readonly outcomeLabels = OUTCOME_LABELS;
  protected readonly warningLabels = WARNING_LABELS;
  private readonly http = inject(HttpClient);
  private readonly auth = inject(AuthService);
  private readonly user = this.auth.user();
  private readonly destroyRef = inject(DestroyRef);

  protected readonly inspection = signal<Inspection | null>(null);
  protected readonly preview = signal<Preview | null>(null);
  protected readonly changes = computed(() => {
    const plan = this.preview();
    return plan ? [...plan.changes, ...(plan.adjustments ?? []).map((change) => ({
      ...change, sensitive: /^(env|labels|command|entrypoint|healthcheck\.test)(\.|\[|$)/.test(change.path),
    }))] : [];
  });
  protected readonly draft = signal('');
  protected readonly image = signal('');
  protected readonly advancedEdited = signal(false);
  protected readonly typed = signal('');
  protected readonly keepBackup = signal(false);
  protected readonly waitSeconds = signal(30);
  protected readonly jobId = signal('');
  protected readonly status = signal<JobStatus | null>(null);
  protected readonly error = signal('');
  protected readonly violations = signal<Violation[]>([]);
  protected readonly pending = signal(false);
  protected readonly blocked = signal<'unavailable' | 'unsupported' | undefined>(undefined);
  protected readonly applyUncertain = signal(false);

  constructor() {
    effect(() => {
      if (this.auth.user() !== this.user) {
        this.clearDraft();
        this.jobId.set('');
        this.status.set(null);
        this.error.set('');
        this.ref.close();
      } else if (this.inspection() && !this.auth.elevated()) {
        this.clearDraft();
        this.ref.close();
      }
    });
  }

  async ngOnInit() {
    this.ref.disableClose = true;
    await this.run(async () => {
      const result = await firstValueFrom(this.http.get<Inspection>(this.editPath(this.data.id)).pipe(takeUntilDestroyed(this.destroyRef)));
      if (this.destroyRef.destroyed || this.auth.user() !== this.user || !this.auth.elevated()) return;
      this.inspection.set(result);
      this.draft.set(result.spec ? JSON.stringify(result.spec, null, 2) : '');
      this.image.set(result.spec?.image ?? '');
      this.violations.set(result.violations ?? []);
    });
  }

  protected changeImage(image: string) {
    const spec = this.inspection()?.spec;
    if (!spec || this.advancedEdited()) return;
    this.image.set(image);
    this.draft.set(JSON.stringify({ ...spec, image }, null, 2));
  }

  protected changeDraft(value: string) {
    this.advancedEdited.set(true);
    this.draft.set(value);
    try {
      const spec = JSON.parse(value) as { image?: unknown } | null;
      if (typeof spec?.image === 'string') this.image.set(spec.image);
    } catch { /* Keep the last valid image while typing. */ }
  }

  protected async makePreview() {
    const inspected = this.inspection();
    const waitSeconds = this.waitSeconds();
    if (!inspected?.editable || this.pending() || this.applyUncertain()) return;
    this.violations.set([]);
    const rawSpec = this.draft();
    try {
      const spec = JSON.parse(rawSpec) as { image?: unknown } | null;
      if (typeof spec?.image !== 'string' || !Number.isInteger(waitSeconds) ||
          waitSeconds < 10 || waitSeconds > 120) throw new Error();
    } catch {
      this.error.set(this.locale.t('edit.invalid'));
      return;
    }
    await this.run(async () => {
      const options = JSON.stringify({
        revision: inspected.revision, keepBackup: this.keepBackup(), waitSeconds,
      });
      const body = `${options.slice(0, -1)},"spec":${rawSpec}}`;
      const plan = await firstValueFrom(this.http.post<Preview>(`${this.editPath(inspected.id)}/preview`, body, {
        headers: { 'Content-Type': 'application/json' },
      }).pipe(takeUntilDestroyed(this.destroyRef)));
      if (!this.inspection() || this.destroyRef.destroyed) return;
      this.typed.set('');
      this.preview.set(plan);
    });
  }

  protected async apply(plan: Preview) {
    const inspected = this.inspection();
    if (!inspected || this.pending() || this.preview() !== plan || this.typed() !== plan.confirmName) return;
    this.preview.set(null);
    this.typed.set('');
    if (Date.now() >= Date.parse(plan.expiresAt)) {
      this.error.set(this.locale.t('edit.expired'));
      return;
    }
    await this.run(async () => {
      const path = `${this.editPath(inspected.id)}/apply`;
      try {
        const job = await firstValueFrom(this.http.post<{ jobId: string }>(path, {
          confirmNonce: plan.confirmNonce, confirmName: plan.confirmName,
        }).pipe(takeUntilDestroyed(this.destroyRef)));
        if (this.auth.user() !== this.user) return;
        this.jobId.set(job.jobId);
        this.clearDraft();
      } catch (error) {
        if (!(error instanceof HttpErrorResponse) || error.status === 0 || error.status >= 500) {
          this.applyUncertain.set(true);
        }
        throw error;
      }
    });
    if (this.jobId()) await this.poll();
  }

  protected async poll() {
    const id = this.jobId();
    if (!id || this.pending()) return;
    await this.run(async () => {
      const path = `/api/docker/edit-jobs/${encodeURIComponent(id)}`;
      await new Promise<void>((resolve, reject) => {
        timer(0, 2000).pipe(
          exhaustMap(() => this.http.get<JobStatus>(path)),
          takeWhile((job) => !job.outcome, true),
          takeUntilDestroyed(this.destroyRef),
        ).subscribe({ next: (job) => { if (this.auth.user() === this.user) this.status.set(job); }, error: reject, complete: resolve });
      });
    });
  }

  private editPath(id: string): string {
    return `/api/docker/containers/${encodeURIComponent(id)}/edit`;
  }

  private clearDraft() {
    this.inspection.set(null);
    this.preview.set(null);
    this.typed.set('');
    this.draft.set('');
    this.image.set('');
    this.violations.set([]);
  }

  private async run(action: () => Promise<void>) {
    this.pending.set(true);
    this.ref.disableClose = true;
    this.error.set('');
    try {
      await action();
    } catch (error) {
      if (this.destroyRef.destroyed || this.auth.user() !== this.user) return;
      const body = error instanceof HttpErrorResponse ? error.error : null;
      if (!this.inspection() && error instanceof HttpErrorResponse && body?.error === 'edit_unsupported') {
        this.blocked.set(error.status === 503 ? 'unavailable' : 'unsupported');
      }
      if (Array.isArray(body?.violations)) this.violations.set(body.violations);
      this.error.set(this.applyUncertain() ? this.locale.t('edit.applyUncertain')
        : this.jobId() && error instanceof HttpErrorResponse && error.status === 404
          ? this.locale.t('edit.jobMissing') : this.locale.errorText(error));
    } finally {
      this.pending.set(false);
      this.ref.disableClose = !!this.blocked() || !!this.jobId() || this.applyUncertain();
    }
  }
}
