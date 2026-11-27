import { DatePipe, DOCUMENT, JsonPipe } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import {
  afterNextRender, Component, computed, DestroyRef, effect, inject, Injector, OnInit, runInInjectionContext, signal,
  ViewEncapsulation,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { MatButton } from '@angular/material/button';
import { MatCheckbox } from '@angular/material/checkbox';
import { MAT_DIALOG_DATA, MatDialogModule, MatDialogRef } from '@angular/material/dialog';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { firstValueFrom } from 'rxjs';
import { ContainerEditService } from '../../core/api/container-edit.service';
import { EditInspection, EditJobStatus, EditOutcome, EditPreview, EditSpec, EditViolation } from '../../core/api/edit-spec';
import { AuthService } from '../../core/auth/auth.service';
import { LocaleService } from '../../core/i18n/locale.service';
import { EditBasics } from './edit/edit-basics/edit-basics';
import { EditDevices } from './edit/edit-devices/edit-devices';
import { EditEnv } from './edit/edit-env/edit-env';
import { messageText } from './edit/edit-field-errors';
import { EditFormContext, focusId, FormIssue } from './edit/edit-form';
import { EditLabels } from './edit/edit-labels/edit-labels';
import { EditMounts } from './edit/edit-mounts/edit-mounts';
import { EditNetwork } from './edit/edit-network/edit-network';
import { EditPorts } from './edit/edit-ports/edit-ports';
import { toFormModel, toSpec } from './edit/edit-spec.mapper';
import { violationMessage } from './edit/edit-spec.validators';

export type ContainerEditResult = 'refresh' | 'unavailable' | 'unsupported';

export interface ContainerEditData {
  id: string;
  name: string;
}

const OUTCOME_LABELS: Readonly<Record<EditOutcome, string>> = {
  applied: 'edit.applied',
  rolled_back: 'edit.rolled_back',
  rollback_failed: 'edit.rollback_failed',
};

const WARNING_LABELS: Readonly<Partial<Record<string, string>>> = {
  host_network: 'edit.host_network',
  writable_home_bind: 'edit.writable_home_bind',
  writable_bind_setuid: 'edit.writable_bind_setuid',
  entrypoint_drops_image_cmd: 'edit.entrypoint_drops_image_cmd',
};

interface SummaryEntry {
  text: string;
  /** Fokusziel im Formular; `null` = nur Text (nicht zuordenbar bzw. noch nicht dargestellt). */
  id: string | null;
}

/** Grobe Formprüfung vor JSON → Formular: Objekt mit allen Schlüsseln des Originals. */
function parseSpec(text: string, original: EditSpec): EditSpec | null {
  try {
    const spec = JSON.parse(text) as unknown;
    if (spec === null || typeof spec !== 'object' || Array.isArray(spec)) return null;
    if (!Object.keys(original).every((k) => Object.hasOwn(spec, k))) return null;
    toSpec(toFormModel(spec as EditSpec), spec as EditSpec);
    return spec as EditSpec;
  } catch {
    return null;
  }
}

/**
 * Ablauf des Bearbeiten-Dialogs: Inspektion → Formular (bzw. vorübergehend JSON) →
 * Vorschau → Namen eintippen → Apply-Job → Ergebnis. Die Abschnitte liegen unter `edit/`.
 */
@Component({
  imports: [
    MatDialogModule, MatButton, MatCheckbox, MatFormFieldModule, MatInputModule, DatePipe, JsonPipe,
    EditBasics, EditNetwork, EditMounts, EditPorts, EditEnv, EditLabels, EditDevices,
  ],
  styleUrl: './container-edit.scss',
  // Formular-Stile gelten für die Abschnittskomponenten (alle unter `.edit-body`).
  encapsulation: ViewEncapsulation.None,
  template: `
    <div class="edit-title">
      <h2 mat-dialog-title>{{ locale.format('edit.title', { name: data.name }) }}</h2>
      @if (editForm() && inspection()?.editable && !preview() && !jobId()) {
        <div class="json-toggle">
          <button matButton type="button" data-action="json" [attr.aria-pressed]="jsonMode()" aria-describedby="edit-json-help"
            [disabled]="pending()" (click)="toggleJson()">
            {{ locale.t('edit.json.enable') }}
          </button>
          <p class="hint" id="edit-json-help">{{ locale.t('edit.help.json.enable') }}</p>
        </div>
      }
    </div>
    <mat-dialog-content class="edit-body" [attr.aria-busy]="pending()">
      @if (error()) { <p class="err" role="alert">{{ error() }}</p> }
      @if (summary().length && !preview() && !jobId()) {
        <div class="error-summary" role="alert">
          <h3 id="edit-summary" tabindex="-1">
            {{ locale.format(summary().length === 1 ? 'edit.form.errors.title.one' : 'edit.form.errors.title.other', { n: summary().length }) }}
          </h3>
          <ul>
            @for (entry of summary(); track $index) {
              <li>
                @if (entry.id; as id) {
                  <button matButton type="button" class="summary-link" (click)="focusField(id)">{{ entry.text }}</button>
                } @else { <span>{{ entry.text }}</span> }
              </li>
            }
          </ul>
        </div>
      }
      @if (jobId(); as id) {
        <div role="status">
          <p>{{ locale.format('edit.job', { id }) }}</p>
          @if (status(); as job) {
            <p>{{ job.outcome ? locale.t(outcomeLabels[job.outcome]) : locale.t('edit.running') }}</p>
            @if (job.message) { <p>{{ job.message }}</p> }
          } @else if (pending()) { <p>{{ locale.t('edit.running') }}</p> }
        </div>
      } @else {
        @if (preview(); as plan) {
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
          <label class="confirm-name">
            {{ locale.format('confirm.typeName', { name: plan.confirmName }) }}
            <input type="text" autocomplete="off" autocapitalize="off" spellcheck="false" data-confirm-name
              [value]="typed()" (input)="typed.set($event.target.value)" />
          </label>
        }
        @if (editForm(); as form) {
          <!-- Bleibt während der Vorschau im DOM: Scrollposition und aufgeklappte Zeilen bleiben erhalten (Spec §10). -->
          <div class="edit-form" [hidden]="!!preview()">
            @if (jsonMode()) {
              <label class="json-label" for="edit-json">{{ locale.t('edit.json.label') }}</label>
              <p class="hint" id="edit-json-hint">{{ locale.t('edit.help.json') }}</p>
              <textarea #json id="edit-json" class="json" rows="20" autocomplete="off" spellcheck="false"
                [attr.aria-invalid]="jsonError()" [attr.aria-describedby]="jsonError() ? 'edit-json-hint edit-json-err' : 'edit-json-hint'"
                [value]="jsonText()" [disabled]="pending()" (input)="changeJson(json.value)"></textarea>
              @if (jsonError()) { <p class="err" id="edit-json-err" role="alert">{{ locale.t('edit.validation.json.invalid') }}</p> }
            } @else {
              <app-edit-basics [ctx]="form" />
              <app-edit-network [ctx]="form" />
              <app-edit-mounts [ctx]="form" />
              <app-edit-ports [ctx]="form" />
              <app-edit-env [ctx]="form" />
              <app-edit-labels [ctx]="form" />
              <app-edit-devices [ctx]="form" />
            }
            @if (inspection()?.editable) {
              <section class="apply-options" aria-labelledby="edit-apply-options">
                <h3 id="edit-apply-options" class="visually-hidden">{{ locale.t('edit.preview') }}</h3>
                <mat-checkbox [checked]="keepBackup()" [disabled]="pending()" (change)="keepBackup.set($event.checked)">
                  {{ locale.t('edit.keepBackup') }}
                </mat-checkbox>
                <div class="field-row">
                  <label for="edit-wait">{{ locale.t('edit.wait') }}</label>
                  <div class="field">
                    <mat-form-field appearance="outline" subscriptSizing="dynamic" class="short">
                      <input matInput id="edit-wait" type="number" min="10" max="120" step="1" inputmode="numeric"
                        [value]="waitSeconds()" [disabled]="pending()" (input)="waitSeconds.set($event.target.valueAsNumber)" />
                    </mat-form-field>
                  </div>
                </div>
              </section>
            }
          </div>
        }
      }
      @if (pending() && !jobId()) { <p role="status">{{ locale.t('common.loading') }}</p> }
    </mat-dialog-content>
    <mat-dialog-actions align="end">
      <button matButton type="button" [disabled]="pending()" (click)="ref.close(blocked() ?? (jobId() || applyUncertain() ? 'refresh' : undefined))">
        {{ locale.t('common.close') }}
      </button>
      @if (!pending() && jobId() && !status()?.outcome && error()) {
        <button matButton="filled" type="button" (click)="poll()">{{ locale.t('edit.retryStatus') }}</button>
      } @else if (preview(); as plan) {
        <button matButton type="button" (click)="back()">{{ locale.t('edit.back') }}</button>
        <button matButton="filled" type="button" [disabled]="typed() !== plan.confirmName" (click)="apply(plan)">
          {{ locale.t('edit.apply') }}
        </button>
      } @else if (!jobId() && inspection()?.editable && !applyUncertain()) {
        <button matButton="filled" type="button" data-action="preview" [disabled]="pending()" (click)="makePreview()">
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
  private readonly api = inject(ContainerEditService);
  private readonly auth = inject(AuthService);
  private readonly user = this.auth.user();
  private readonly destroyRef = inject(DestroyRef);
  private readonly injector = inject(Injector);
  private readonly document = inject(DOCUMENT);

  protected readonly inspection = signal<EditInspection | null>(null);
  protected readonly preview = signal<EditPreview | null>(null);
  protected readonly changes = computed(() => {
    const plan = this.preview();
    return plan ? [...plan.changes, ...(plan.adjustments ?? []).map((change) => ({
      ...change, sensitive: /^(env|labels|command|entrypoint|healthcheck\.test)(\.|\[|$)/.test(change.path),
    }))] : [];
  });
  /** Entwurf: Formularmodell samt Original (Schritt 6a). */
  protected readonly editForm = signal<EditFormContext | null>(null);
  /** Vorübergehender JSON-Rückfall (Schritt 6b baut den Expertenmodus richtig). */
  protected readonly jsonMode = signal(false);
  protected readonly jsonText = signal('');
  protected readonly jsonError = signal(false);
  protected readonly typed = signal('');
  protected readonly keepBackup = signal(false);
  protected readonly waitSeconds = signal(30);
  protected readonly jobId = signal('');
  protected readonly status = signal<EditJobStatus | null>(null);
  protected readonly error = signal('');
  /** Server-Verletzungen im Rohformat (JSON-Modus bzw. ohne Formular). */
  protected readonly violations = signal<EditViolation[]>([]);
  protected readonly pending = signal(false);
  protected readonly blocked = signal<'unavailable' | 'unsupported' | undefined>(undefined);
  protected readonly applyUncertain = signal(false);

  /** Fehlerübersicht (Spec §6): nach einem Vorschau-Versuch bzw. bei `editable: false`. */
  protected readonly summary = computed<SummaryEntry[]>(() => {
    const form = this.editForm();
    if (form && !this.jsonMode()) {
      if (!form.submitted() && this.inspection()?.editable) return [];
      return form.errors().map((issue) => ({ text: this.issueText(issue), id: focusId(issue.target) }));
    }
    return this.violations().map((v) => {
      const msg = violationMessage(v);
      return { text: messageText(this.locale, msg.key, msg.params), id: null };
    });
  });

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
      const result = await firstValueFrom(this.api.inspect(this.data.id).pipe(takeUntilDestroyed(this.destroyRef)));
      if (this.destroyRef.destroyed || this.auth.user() !== this.user || !this.auth.elevated()) return;
      this.inspection.set(result);
      this.violations.set(result.violations ?? []);
      if (result.spec) {
        const spec = result.spec;
        const form = runInInjectionContext(this.injector, () =>
          new EditFormContext(spec, { pending: this.pending, readOnly: !result.editable }));
        form.setServerViolations(result.violations ?? []);
        this.editForm.set(form);
      }
    });
  }

  protected changeJson(value: string) {
    this.jsonText.set(value);
    this.jsonError.set(false);
  }

  /** Formular ↔ JSON. Zurück zum Formular nur mit gültigem JSON; sonst bleibt der JSON-Modus. */
  protected toggleJson() {
    const form = this.editForm();
    if (!form || this.pending()) return;
    if (!this.jsonMode()) {
      form.revealed.set(new Set());
      this.jsonText.set(JSON.stringify(form.spec(), null, 2));
      this.jsonError.set(false);
      this.jsonMode.set(true);
      return;
    }
    const spec = parseSpec(this.jsonText(), form.original);
    if (!spec) {
      this.jsonError.set(true);
      return;
    }
    form.replaceSpec(spec);
    this.jsonMode.set(false);
  }

  protected async makePreview() {
    const inspected = this.inspection();
    const form = this.editForm();
    const waitSeconds = this.waitSeconds();
    if (!inspected?.editable || !form || this.pending() || this.applyUncertain()) return;
    this.violations.set([]);
    form.clearServerViolations();
    const waitOk = Number.isInteger(waitSeconds) && waitSeconds >= 10 && waitSeconds <= 120;
    let rawSpec: string;
    if (this.jsonMode()) {
      rawSpec = this.jsonText();
      try {
        const spec = JSON.parse(rawSpec) as { image?: unknown } | null;
        if (typeof spec?.image !== 'string' || !waitOk) throw new Error();
      } catch {
        this.error.set(this.locale.t('edit.invalid'));
        return;
      }
    } else {
      if (form.submit()) {
        this.error.set('');
        this.focusAfterRender('edit-summary');
        return;
      }
      if (!waitOk) {
        this.error.set(this.locale.t('edit.invalid'));
        return;
      }
      rawSpec = JSON.stringify(form.spec());
    }
    await this.run(async () => {
      const plan = await firstValueFrom(this.api.preview(inspected.id, {
        revision: inspected.revision, keepBackup: this.keepBackup(), waitSeconds,
      }, rawSpec).pipe(takeUntilDestroyed(this.destroyRef)));
      if (!this.inspection() || this.destroyRef.destroyed) return;
      this.typed.set('');
      this.preview.set(plan);
    });
    if (this.summary().length) this.focusAfterRender('edit-summary');
  }

  protected back() {
    this.preview.set(null);
    this.focusAfterRender(null, '[data-action="preview"]');
  }

  protected async apply(plan: EditPreview) {
    const inspected = this.inspection();
    if (!inspected || this.pending() || this.preview() !== plan || this.typed() !== plan.confirmName) return;
    this.preview.set(null);
    this.typed.set('');
    if (Date.now() >= Date.parse(plan.expiresAt)) {
      this.error.set(this.locale.t('edit.expired'));
      return;
    }
    await this.run(async () => {
      try {
        const job = await firstValueFrom(this.api.apply(inspected.id, {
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
      await new Promise<void>((resolve, reject) => {
        this.api.watchJob(id).pipe(takeUntilDestroyed(this.destroyRef)).subscribe({
          next: (job) => { if (this.auth.user() === this.user) this.status.set(job); },
          error: reject, complete: resolve,
        });
      });
    });
  }

  /** Fehlerübersicht → Feld: aufklappen geschieht über den Fehlerzustand, dann scrollen und fokussieren. */
  protected focusField(id: string) {
    const el = this.document.getElementById(id);
    if (!el) return;
    if (el.tabIndex < 0 && !el.hasAttribute('tabindex')) el.setAttribute('tabindex', '-1');
    el.scrollIntoView?.({ block: 'center' });
    el.focus();
  }

  private focusAfterRender(id: string | null, selector?: string) {
    afterNextRender(() => {
      const el = id ? this.document.getElementById(id) : this.document.querySelector<HTMLElement>(selector ?? '');
      el?.focus();
    }, { injector: this.injector });
  }

  private issueText(issue: FormIssue): string {
    const t = issue.target;
    const parts: string[] = [];
    if (t.field === 'hostname') parts.push(this.locale.t('edit.form.section.network'));
    else if (t.section) parts.push(this.locale.t(`edit.form.section.${t.section}`));
    if (t.rowKey) parts.push(t.rowKey);
    parts.push(messageText(this.locale, issue.messageKey, issue.params));
    return parts.join(' · ');
  }

  private clearDraft() {
    this.inspection.set(null);
    this.preview.set(null);
    this.typed.set('');
    this.editForm.set(null);
    this.jsonMode.set(false);
    this.jsonText.set('');
    this.jsonError.set(false);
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
      if (Array.isArray(body?.violations)) {
        const violations = body.violations as EditViolation[];
        this.violations.set(violations);
        this.editForm()?.setServerViolations(violations);
      }
      this.error.set(this.applyUncertain() ? this.locale.t('edit.applyUncertain')
        : this.jobId() && error instanceof HttpErrorResponse && error.status === 404
          ? this.locale.t('edit.jobMissing') : this.locale.errorText(error));
    } finally {
      this.pending.set(false);
      this.ref.disableClose = !!this.blocked() || !!this.jobId() || this.applyUncertain();
    }
  }
}
