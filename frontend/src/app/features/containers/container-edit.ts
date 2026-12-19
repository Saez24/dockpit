import { DatePipe, DOCUMENT, JsonPipe } from '@angular/common';
import { HttpContext, HttpErrorResponse } from '@angular/common/http';
import {
  afterNextRender, Component, computed, DestroyRef, effect, ElementRef, inject, Injector, OnInit, runInInjectionContext, signal,
  untracked, ViewEncapsulation,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { MatButton } from '@angular/material/button';
import { MatCheckbox } from '@angular/material/checkbox';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MAT_SELECT_CONFIG, MatSelectConfig } from '@angular/material/select';
import { Title } from '@angular/platform-browser';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import { firstValueFrom } from 'rxjs';
import { ContainerEditService } from '../../core/api/container-edit.service';
import { REMOVABLE_STATES } from '../../core/api/container-remove';
import { containersResource, dockerNetworksResource, stacksResource } from '../../core/api/resources';
import {
  EditInspection, EditJobLastState, EditJobStatus, EditOutcome, EditPreview, EditSpec, EditViolation,
} from '../../core/api/edit-spec';
import { isStackName, SERVICE_NAME } from '../../core/api/stack';
import { NO_ELEVATION_PROMPT } from '../../core/auth/auth.interceptor';
import { AuthService } from '../../core/auth/auth.service';
import { LocaleService } from '../../core/i18n/locale.service';
import type { LeaveGuarded } from '../../shared/leave-dialog/leave.guard';
import { deepEqual, ROW_LIST_ANNOUNCER } from '../../shared/row-list/row-list';
import { EditAvailability } from './edit-availability';
import { EditAdvanced } from './edit/edit-advanced/edit-advanced';
import { EditBasics } from './edit/edit-basics/edit-basics';
import { duplicateBlockers, emptyCreateSpec, suggestName, toDuplicateSpec } from './edit/create-spec';
import { EditDevices } from './edit/edit-devices/edit-devices';
import { EditEnv } from './edit/edit-env/edit-env';
import { messageText } from './edit/edit-field-errors';
import { EditFormContext, focusId, FormIssue } from './edit/edit-form';
import { parseSpecJson, SpecJsonResult } from './edit/edit-json';
import { EditLabels } from './edit/edit-labels/edit-labels';
import { EditMounts } from './edit/edit-mounts/edit-mounts';
import { EditNetwork, networkChoices } from './edit/edit-network/edit-network';
import { EditPorts } from './edit/edit-ports/edit-ports';
import { PullHost } from './pull/pull-host';
import { RemoveLauncher } from './remove/remove-launcher';
import { EditSectionHead } from './edit/edit-section-head';
import { WARNING_LABELS } from './edit/edit-warnings';
import { type EditIssue, issueTarget, validateEditSpec, violationMessage } from './edit/edit-spec.validators';

/**
 * Docker-ID (64 hex), eindeutiges Präfix oder Name (`[a-zA-Z0-9][a-zA-Z0-9_.-]+`). Alles andere ist
 * kein Container: Fehlerzustand ohne Anfrage. Der Server prüft unabhängig davon selbst.
 */
const CONTAINER_REF = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/;

const OUTCOME_LABELS: Readonly<Record<EditOutcome, string>> = {
  applied: 'edit.applied',
  rolled_back: 'edit.rolled_back',
  rollback_failed: 'edit.rollback_failed',
};

/** Ergebnis eines Anlege-Jobs (container-create.md §5.4); Details stehen in `message`. */
const CREATE_OUTCOME_LABELS: Readonly<Record<EditOutcome, string>> = {
  applied: 'create.applied',
  rolled_back: 'create.rolled_back',
  rollback_failed: 'create.rollback_failed',
};

const LAST_STATE_LABELS: Readonly<Record<EditJobLastState, string>> = {
  created: 'create.lastState.created',
  exited: 'create.lastState.exited',
  restarting: 'create.lastState.restarting',
  unhealthy: 'create.lastState.unhealthy',
};

interface SummaryEntry {
  text: string;
  /** Fokusziel im Formular; `null` = nur Text (nicht zuordenbar bzw. JSON-Modus). */
  id: string | null;
  /** Ziel liegt in „Erweitert“: vor dem Fokussieren aufklappen (Inhalt lädt verzögert). */
  advanced: boolean;
}

/** Fokussierbare Elemente, falls das Ziel ein Wrapper ist (mat-checkbox, Listenbereich). */
const FOCUSABLE = 'input:not([type="hidden"]), textarea, select, button, [tabindex]:not([tabindex="-1"])';

/** Eine `aria-live`-Region je Seite (Spec §9.4); Zeilenlisten melden über `ROW_LIST_ANNOUNCER`. */
class EditLiveRegion {
  readonly message = signal('');
  private flip = false;
  /** Gleicher Text zweimal hintereinander wird durch ein unsichtbares Zeichen erneut angesagt. */
  readonly announce = (text: string) => {
    this.flip = !this.flip;
    this.message.set(this.flip ? text : `${text}\u00a0`);
  };
}

/**
 * Seite „Container bearbeiten“ (`/containers/:id/edit`): Inspektion → Formular (bzw. vorübergehend
 * JSON) → Vorschau → Namen eintippen → Apply-Job → Ergebnis. Die Abschnitte liegen unter `edit/`.
 * Verlassen mit Entwurf oder laufendem Vorgang fragt nach (`confirmLeave`, app.routes.ts).
 *
 * Dieselbe Seite legt unter `/containers/new` (Routendaten `mode: 'create'`) einen Container an
 * (docs/specs/container-create.md): leerer Entwurf bzw. mit `?from=<id>` ein Duplikat der Vorlage.
 */
@Component({
  imports: [
    RouterLink, MatButton, MatCheckbox, MatFormFieldModule, MatInputModule, DatePipe, JsonPipe,
    EditBasics, EditNetwork, EditMounts, EditPorts, EditEnv, EditLabels, EditDevices, EditSectionHead, EditAdvanced,
  ],
  providers: [
    { provide: EditLiveRegion, useFactory: () => new EditLiveRegion() },
    PullHost,
    { provide: ROW_LIST_ANNOUNCER, useFactory: () => inject(EditLiveRegion).announce },
    // Select-Panels der Abschnitte liegen im Overlay außerhalb von .edit-page: eigene Klasse fürs Styling.
    { provide: MAT_SELECT_CONFIG, useValue: { overlayPanelClass: 'edit-select-panel' } satisfies MatSelectConfig },
  ],
  // Zentrierte Spalte: Kopf, Inhalt (Karte), Aktionsleiste (sticky) – container-edit.scss.
  host: { class: 'edit-page', '(window:beforeunload)': 'onBeforeUnload($event)' },
  // Drei Dateien wegen des 6-kB-Budgets je Stylesheet: Layout/Typo, Formularraster, Modus/Material-Overrides.
  styleUrls: ['./container-edit.scss', './container-edit-form.scss', './container-edit-theme.scss'],
  // Formular-Stile gelten für die Abschnittskomponenten (alle unter `.edit-body`).
  encapsulation: ViewEncapsulation.None,
  template: `
    <header class="edit-head">
      <a class="back-link" routerLink="/containers">
        <svg viewBox="0 0 24 24" aria-hidden="true" focusable="false">
          <path d="m15 5-7 7 7 7" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" />
        </svg>
        {{ locale.t('edit.page.back') }}
      </a>
      <div class="edit-title">
        <h2 id="edit-heading" tabindex="-1">{{ heading() }}</h2>
        @if (editForm() && editable() && !preview() && !jobId()) {
          <!-- Schalter in der Titelzeile, Hinweis darunter über die volle Breite (kompakter Kopf). -->
          <button matButton type="button" class="json-toggle" data-action="json" [attr.aria-pressed]="jsonMode()"
            aria-describedby="edit-json-help" [disabled]="pending()" (click)="toggleJson()">
            <span aria-hidden="true">{{ jsonMode() ? '● ' : '○ ' }}</span>{{ locale.t('edit.json.enable') }}
          </button>
          <p class="hint edit-title-note" id="edit-json-help">{{ locale.t('edit.help.json.enable') }}</p>
          @if (jsonError()) { <p class="err edit-title-note" id="edit-json-err" role="alert">{{ jsonError() }}</p> }
        }
      </div>
    </header>
    <div class="edit-body" [attr.aria-busy]="pending()">
      @if (error()) {
        <p role="alert" id="edit-error" tabindex="-1" [class.err]="!errorWarn()" [class.edit-warn]="errorWarn()">{{ error() }}</p>
        @if (removeStack(); as stack) {
          <a [routerLink]="['/stacks', stack]">{{ locale.t('stacks.integration.openEditor') }}</a>
        }
      }
      @if (loadFailed()) {
        <p class="load-failed"><a routerLink="/containers">{{ locale.t('edit.page.back') }}</a></p>
      }
      @if (blockerTexts().length) {
        <!-- Vorlage mit Policy-Befunden (Compose, Swarm, …): kein Duplizieren, Gründe nennen (§7 Punkt 2). -->
        <div class="error-summary" role="alert">
          <h3>{{ locale.t('create.duplicate.blocked') }}</h3>
          <ul>
            @for (text of blockerTexts(); track $index) { <li>{{ text }}</li> }
          </ul>
        </div>
      }
      @if (composeViolation()) {
        <section class="error-summary" role="status" data-compose-notice>
          <p>{{ composeNotice() }}</p>
          @if (managedProject(); as project) {
            <a matButton="filled" [routerLink]="['/stacks', project]" [queryParams]="composeServiceParams()">
              {{ locale.t('stacks.integration.openEditor') }}
            </a>
          } @else if (importableComposeProject()) {
            <a matButton="outlined" routerLink="/stacks">{{ locale.t('stacks.integration.openImport') }}</a>
          }
        </section>
      }
      @if (!composeViolation() && summary().length && !preview() && !jobId()) {
        <div class="error-summary" role="alert">
          <h3 id="edit-summary" tabindex="-1">
            {{ locale.format(summary().length === 1 ? 'edit.form.errors.title.one' : 'edit.form.errors.title.other', { n: summary().length }) }}
          </h3>
          <ul>
            @for (entry of summary(); track $index) {
              <li>
                @if (entry.id) {
                  <button matButton type="button" class="summary-link" (click)="focusField(entry)">{{ entry.text }}</button>
                } @else { <span>{{ entry.text }}</span> }
              </li>
            }
          </ul>
        </div>
      }
      @if (jobId(); as id) {
        <div role="status" id="edit-job-status" tabindex="-1">
          <p>{{ locale.format('edit.job', { id }) }}</p>
          @if (status(); as job) {
            @if (statusText(job); as text) { <p>{{ text }}</p> }
            @if (job.message) { <p>{{ job.message }}</p> }
            @if (lastStateText(job); as state) { <p>{{ state }}</p> }
          } @else if (pending()) { <p>{{ locale.t(runningKey) }}</p> }
        </div>
      } @else {
        @if (preview(); as plan) {
          <h3 id="edit-preview-title" tabindex="-1">{{ locale.t('confirm.previewTitle') }}</h3>
          @if (plan.impact.downtime) { <p>{{ locale.t('edit.downtime') }}</p> }
          @if (!plan.impact.willStart) { <p>{{ locale.t(create ? 'create.staysStopped' : 'edit.staysStopped') }}</p> }
          @if (plan.impact.writableLayerLost) {
            <p class="err">{{ locale.t('edit.layerLost') }}</p>
          }
          @for (volume of plan.impact.anonymousVolumesKept ?? []; track $index) {
            <p>{{ locale.t('edit.volumeKept') }} <code>{{ volume.target }} · {{ volume.name }}</code></p>
          }
          @for (volume of plan.impact.anonymousVolumesDetached ?? []; track $index) {
            <p>{{ locale.t('edit.volumeDetached') }} <code>{{ volume.target }} · {{ volume.name }}</code></p>
          }
          @for (name of plan.impact.namedVolumesCreated ?? []; track name) {
            <p>{{ locale.t('edit.volumeCreated') }} <code>{{ name }}</code></p>
          }
          @for (target of plan.impact.imageVolumesCreated ?? []; track $index) {
            <p>{{ locale.t('create.imageVolume') }} <code>{{ target }}</code></p>
          }
          @if (keepBackup() && !create) {
            <p>{{ locale.t('edit.backupName') }} <code>{{ plan.impact.backupName }}</code></p>
          }
          @for (warning of plan.warnings; track $index) {
            <p>{{ warningLabels[warning] ? locale.t(warningLabels[warning]!) : warning }}</p>
          }
          <ul>
            @for (change of changes(); track $index) {
              <li>
                @if (change.sensitive !== false) {
                  <details #sensitive (toggle)="0">
                    <summary><code>{{ change.path }}</code> · {{ locale.t('edit.reveal') }}</summary>
                    @if (sensitive.open) { <code>{{ create ? change.new : change.old + ' → ' + change.new }}</code> }
                  </details>
                } @else if (create) {
                  <code>{{ change.path }} · {{ change.new }}</code>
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
          <!-- Bleibt während der Vorschau im DOM: aufgeklappte Zeilen und Eingaben bleiben erhalten (Spec §10). -->
          <div class="edit-form" [hidden]="!!preview()">
            @if (jsonMode()) {
              <label class="json-label" for="edit-json">{{ locale.t('edit.json.label') }}</label>
              <p class="hint" id="edit-json-hint">{{ locale.t('edit.help.json') }}</p>
              <textarea #json id="edit-json" class="json" autocomplete="off" spellcheck="false"
                [attr.aria-invalid]="!!jsonError()" [attr.aria-describedby]="jsonError() ? 'edit-json-hint edit-json-err' : 'edit-json-hint'"
                [value]="jsonText()" [disabled]="pending()" [readOnly]="form.readOnly" (input)="changeJson(json.value)"></textarea>
            } @else {
              <app-edit-basics [ctx]="form" [suggestion]="suggestion()" />
              <app-edit-network [ctx]="form" [networks]="networks()" [networksFailed]="networksFailed()" />
              <app-edit-mounts [ctx]="form" />
              <app-edit-ports [ctx]="form" />
              <app-edit-env [ctx]="form" />
              <app-edit-labels [ctx]="form" />
              <app-edit-devices [ctx]="form" />
              <section class="advanced" aria-labelledby="es-advanced">
                <app-edit-section-head [resetMode]="form.resetMode" headingId="es-advanced" controls="edit-advanced-body" [title]="locale.t('edit.form.section.advanced')"
                  [expanded]="form.advancedOpen()" [errors]="form.submitted() ? form.advancedErrors() : 0"
                  [changes]="form.changes().advanced" [readOnly]="form.readOnly"
                  (toggled)="form.advancedOpen.set(!form.advancedOpen())" (reset)="form.reset('advanced')" />
                <div id="edit-advanced-body">
                  <!-- Eigener Chunk: lädt im Leerlauf vor, rendert erst beim Aufklappen. -->
                  @defer (when form.advancedOpen(); prefetch on idle) {
                    @if (form.advancedOpen()) { <app-edit-advanced [ctx]="form" /> }
                  } @loading {
                    <p class="muted">{{ locale.t('common.loading') }}</p>
                  }
                </div>
              </section>
            }
            @if (editable()) {
              <section class="apply-options" aria-labelledby="edit-apply-options">
                <h3 id="edit-apply-options" class="visually-hidden">{{ locale.t(create ? 'create.form.apply.group' : 'edit.form.apply.group') }}</h3>
                <div class="field-row">
                  <span class="label" id="edit-apply-group">{{ locale.t(create ? 'create.form.apply.group' : 'edit.form.apply.group') }}</span>
                  <div class="field" role="group" aria-labelledby="edit-apply-group">
                    @if (create) {
                      <mat-checkbox data-option="start" [checked]="startAfter()" [disabled]="pending()" (change)="setStart($event.checked)">
                        {{ locale.t('create.start') }}
                      </mat-checkbox>
                    } @else {
                      <mat-checkbox [checked]="keepBackup()" [disabled]="pending()" (change)="keepBackup.set($event.checked)">
                        {{ locale.t('edit.keepBackup') }}
                      </mat-checkbox>
                    }
                  </div>
                </div>
                <!-- Anlegen ohne Start: keine Prüfung nach dem Start, Wartezeit ausgeblendet (Wert geht weiter mit). -->
                <div class="field-row" [hidden]="create && !startAfter()">
                  <label for="edit-wait">{{ locale.t('edit.form.apply.wait.label') }}</label>
                  <div class="field">
                    <mat-form-field appearance="outline" subscriptSizing="dynamic" class="w-num">
                      <input matInput id="edit-wait" type="number" min="10" max="120" step="1" inputmode="numeric" aria-describedby="edit-wait-help"
                        [attr.aria-invalid]="waitInvalid()" [value]="waitSeconds()" [disabled]="pending()"
                        (input)="waitSeconds.set($event.target.valueAsNumber); waitInvalid.set(false)" />
                      <span matTextSuffix aria-hidden="true">s</span>
                    </mat-form-field>
                    <p class="hint" id="edit-wait-help">{{ locale.t('edit.help.apply.wait') }}</p>
                  </div>
                </div>
              </section>
            }
          </div>
        }
      }
      @if (pending() && !jobId()) { <p role="status">{{ locale.t('common.loading') }}</p> }
      @if (!create && inspection() && !preview() && !jobId()) {
        <!-- Gefahrenzone (container-remove §12): eigener Dialog, unabhängig vom Entwurf. -->
        <section class="danger-zone" aria-labelledby="edit-danger-title">
          <h3 id="edit-danger-title">{{ locale.t('edit.danger.title') }}</h3>
          <div class="field-row">
            <span class="label">{{ locale.t('edit.danger.removeLabel') }}</span>
            <div class="field">
              <button matButton="outlined" type="button" class="remove-button" data-action="remove" disabledInteractive
                aria-describedby="edit-danger-hint" [disabled]="pending() || removing() || !!removeBlock()" (click)="removeContainer()">
                {{ locale.t('edit.danger.remove') }}
              </button>
              <p class="hint" id="edit-danger-hint">{{ removeBlock() ? locale.t(removeBlock()) : locale.t('edit.danger.removeHint') }}
                @if (!removeBlock() && dirty()) { <span data-dirty>{{ locale.t('edit.danger.dirty') }}</span> }</p>
            </div>
          </div>
        </section>
      }
    </div>
    @if (showActions()) {
      <div class="edit-actions">
        <button matButton="outlined" type="button" data-action="leave" [disabled]="pending()" (click)="toList()">
          {{ locale.t(draftOpen() ? 'common.cancel' : 'edit.page.back') }}
        </button>
        @if (!pending() && jobId() && !status()?.outcome && error()) {
          <button matButton="filled" type="button" (click)="retryStatus()">{{ locale.t('edit.retryStatus') }}</button>
        } @else if (preview(); as plan) {
          <button matButton="outlined" type="button" (click)="back()">{{ locale.t('edit.back') }}</button>
          <button matButton="filled" type="button" [disabled]="typed() !== plan.confirmName" (click)="apply(plan)">
            {{ locale.t(create ? 'create.apply' : 'edit.apply') }}
          </button>
        } @else if (!jobId() && editable() && !applyUncertain()) {
          <button matButton="filled" type="button" data-action="preview" [disabled]="pending()" (click)="makePreview()">
            {{ locale.t('edit.preview') }}
          </button>
        }
      </div>
    }
    <p class="visually-hidden" aria-live="polite" data-live>{{ live.message() }}</p>
  `,
})
export class ContainerEdit implements OnInit, LeaveGuarded {
  private readonly route = inject(ActivatedRoute).snapshot;
  /** Container-ID bzw. -Name aus der Route (`/containers/:id/edit`). */
  private readonly id = this.route.paramMap.get('id') ?? '';
  /** Modus „Anlegen“ (`/containers/new`, Routendaten `mode: 'create'`). */
  protected readonly create = this.route.data?.['mode'] === 'create';
  /** Vorlage beim Duplizieren (`/containers/new?from=<id>`), sonst `''`. */
  private readonly from = this.create ? this.route.queryParamMap?.get('from') ?? '' : '';
  protected readonly runningKey = this.create ? 'create.running' : 'edit.running';
  private readonly router = inject(Router);
  private readonly availability = inject(EditAvailability);
  protected readonly locale = inject(LocaleService);
  protected readonly warningLabels = WARNING_LABELS;
  private readonly api = inject(ContainerEditService);
  private readonly remover = inject(RemoveLauncher);
  private readonly auth = inject(AuthService);
  private readonly user = this.auth.user();
  private readonly destroyRef = inject(DestroyRef);
  private readonly injector = inject(Injector);
  private readonly document = inject(DOCUMENT);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  protected readonly live = inject(EditLiveRegion);

  protected readonly inspection = signal<EditInspection | null>(null);
  protected readonly composeViolation = computed(() => this.create ? undefined
    : this.inspection()?.violations.find(violation => violation.code === 'compose_managed'));
  private readonly composeProject = computed(() => {
    const project = this.composeViolation()?.project;
    return isStackName(project) && project !== 'new' ? project : null;
  });
  private readonly stackList = stacksResource(() => this.composeProject() !== null);
  protected readonly managedProject = computed(() => {
    const project = this.composeProject();
    if (!project || !this.stackList.hasValue()) return null;
    return this.stackList.value()?.stacks.some(stack => stack.name === project) ? project : null;
  });
  protected readonly importableComposeProject = computed(() => {
    const project = this.composeProject();
    return !!project && this.stackList.hasValue() && this.stackList.value().unmanagedProjects.includes(project);
  });
  protected readonly composeServiceParams = computed(() => {
    const service = this.inspection()?.spec?.labels?.['com.docker.compose.service'];
    return service && SERVICE_NAME.test(service) ? { service } : null;
  });
  protected readonly composeNotice = computed(() => {
    const project = this.composeProject();
    if (!project) return this.locale.t('stacks.integration.composeNoticeNoName');
    if (this.managedProject()) {
      const service = this.composeServiceParams()?.service;
      return service ? this.locale.format('stacks.integration.composeNoticeService', { name: project, service })
        : this.locale.format('stacks.integration.composeNotice', { name: project });
    }
    return this.locale.format(this.importableComposeProject()
      ? 'stacks.integration.composeNoticeForeign' : 'stacks.integration.composeNoticeUnknown', { project });
  });
  protected readonly preview = signal<EditPreview | null>(null);
  protected readonly changes = computed(() => {
    const plan = this.preview();
    // Maskierung nur über das Server-Feld `sensitive` (API.md „Maskierung“), kein eigenes Pfadmuster.
    return plan ? [...plan.changes, ...(plan.adjustments ?? [])] : [];
  });
  /** Entwurf: Formularmodell samt Original (Schritt 6a). */
  protected readonly editForm = signal<EditFormContext | null>(null);
  /** Netzwerkliste einmalig, sobald ein bearbeitbares Formular steht (Spec §13.4). */
  private readonly networkList = dockerNetworksResource(() => {
    const form = this.editForm();
    return !!form && !form.readOnly;
  });
  /** Wählbare Netzwerke; `null` solange unbekannt oder bei Fehler (Freitext). */
  protected readonly networks = computed(() => (this.networkList.hasValue() ? networkChoices(this.networkList.value()) : null));
  protected readonly networksFailed = computed(() => this.networkList.status() === 'error');
  /** JSON-Expertenmodus (Spec §8): Text wird roh gesendet, das Formular ruht. */
  protected readonly jsonMode = signal(false);
  protected readonly jsonText = signal('');
  /** Text beim Wechsel ins JSON: unverändert zurück → Modell bleibt, wie es war. */
  private jsonSource = '';
  /** Meldung unter dem Schalter (Parsen bzw. Form), `''` = keine. */
  protected readonly jsonError = signal('');
  /** Client-Prüfung des JSON-Texts (`validateEditSpec`), nur Fehlerübersicht. */
  private readonly jsonIssues = signal<EditIssue[]>([]);
  protected readonly typed = signal('');
  protected readonly keepBackup = signal(false);
  /** Anlegen: „Nach dem Anlegen starten“ (Standard an, wie der Server). */
  protected readonly startAfter = signal(true);
  /** Duplizieren: Befunde der Vorlage, die das Duplizieren verhindern. */
  protected readonly blockers = signal<EditViolation[]>([]);
  protected readonly blockerTexts = computed(() => this.blockers().map((v) => {
    const msg = violationMessage(v);
    return messageText(this.locale, msg.key, msg.params);
  }));
  /** Name der Vorlage beim Duplizieren (Überschrift, Namensvorschlag). */
  private readonly sourceName = signal('');
  /** Belegte Namen nur beim Duplizieren laden (Vorschlag `<name>-2` …). */
  private readonly existing = containersResource(() => this.create && !!this.from);
  protected readonly suggestion = computed(() => {
    const source = this.sourceName();
    if (!source) return '';
    const names = this.existing.hasValue() ? (this.existing.value() ?? []).flatMap((c) => c.names ?? []) : [];
    return suggestName(source, names);
  });
  /** Bearbeiten: laut Inspektion bearbeitbar. Anlegen: Entwurf steht. */
  protected readonly editable = computed(() => {
    if (!this.create) return !!this.inspection()?.editable && !this.composeViolation();
    const form = this.editForm();
    return !!form && !form.readOnly;
  });
  /** Anlegen: Verwaltungszugriff war schon da (nur dann führt sein Verlust zurück zur Liste). */
  private hadElevation = false;
  protected readonly waitSeconds = signal(30);
  /** Vorschau-Versuch mit Wartezeit außerhalb 10–120: Feld markieren, bis wieder getippt wird. */
  protected readonly waitInvalid = signal(false);
  protected readonly jobId = signal('');
  protected readonly status = signal<EditJobStatus | null>(null);
  protected readonly error = signal('');
  protected readonly removeStack = signal<string | null>(null);
  /** Server-Verletzungen im Rohformat (JSON-Modus bzw. ohne Formular). */
  protected readonly violations = signal<EditViolation[]>([]);
  protected readonly pending = signal(false);
  protected readonly applyUncertain = signal(false);
  /** Meldung in Warnfarbe statt rot (Ausgang einer Entfernung unklar, D-12). */
  protected readonly errorWarn = signal(false);
  /** Für den Hinweis der Gefahrenzone: ungespeicherte Änderungen gehen beim Entfernen verloren (D-19). */
  protected readonly dirty = computed(() => this.isDirty());
  /** Entfernen-Dialog offen bzw. Vorschau läuft. */
  protected readonly removing = signal(false);
  /** Grund, warum Entfernen gesperrt ist (Katalogschlüssel), sonst leer. Maßgeblich bleibt der Helper. */
  protected readonly removeBlock = computed(() => {
    const info = this.inspection();
    if (!info) return '';
    if (this.managedProject()) return 'stacks.integration.removeNotYet';
    if (info.violations?.some((v) => v.code === 'compose_managed' || v.code === 'swarm_managed')) return 'edit.danger.stack';
    return REMOVABLE_STATES.includes(info.state) ? '' : 'edit.danger.notStopped';
  });
  /** Apply-Anfrage unterwegs (vor der Job-ID): Verlassen nur nach Hinweis. */
  private readonly applying = signal(false);
  /** Name aus der Inspektion; bleibt nach dem Apply für Überschrift und Titel stehen. */
  private readonly name = signal('');

  protected readonly heading = computed(() => {
    if (this.create) {
      const source = this.sourceName();
      return source ? this.locale.format('create.titleDuplicate', { name: source }) : this.locale.t('create.title');
    }
    const name = this.name();
    return name ? this.locale.format('edit.title', { name }) : this.locale.t('edit.page.titleLoading');
  });
  /** Laden fehlgeschlagen (unbekannte ID, nicht unterstützt …): Fehlerzustand mit Zurück-Link. */
  protected readonly loadFailed = computed(() =>
    !this.inspection() && !this.editForm() && !this.jobId() && !this.applyUncertain() && !this.pending() && !!this.error());
  /** Aktionsleiste erst, wenn es etwas zu tun gibt (nicht beim Laden und im Fehlerzustand). */
  protected readonly showActions = computed(() =>
    !!this.inspection() || !!this.editForm() || !!this.jobId() || this.applyUncertain());
  /** Bearbeitbarer Entwurf offen: Sekundärbutton heißt „Abbrechen“, sonst „Zur Container-Liste“. */
  protected readonly draftOpen = computed(() =>
    !!this.editForm() && this.editable() && !this.jobId() && !this.applyUncertain());
  /** Apply bzw. Job läuft: Ergebnis kommt nur auf dieser Seite an. */
  private readonly running = computed(() => this.applying() || (!!this.jobId() && this.pending()));
  /** Leave-Dialog offen: zweite Navigation nicht doppelt fragen. */
  private asking: Promise<boolean> | null = null;

  /** Fehlerübersicht (Spec §6): nach einem Vorschau-Versuch bzw. bei `editable: false`. */
  protected readonly summary = computed<SummaryEntry[]>(() => {
    const form = this.editForm();
    if (form && !this.jsonMode()) {
      if (!form.submitted() && this.editable()) return [];
      return form.errors().map((issue) => ({
        text: this.issueText(issue), id: focusId(issue.target), advanced: issue.target.section === 'advanced',
      }));
    }
    // JSON-Modus: nur Text, ohne Sprung zum Feld (Spec §8).
    const client = this.jsonIssues().map((i) => ({
      text: this.issueText({ ...i, source: 'client', target: issueTarget(i) }), id: null, advanced: false,
    }));
    return [...client, ...this.violations().map((v) => {
      const msg = violationMessage(v);
      return { text: messageText(this.locale, msg.key, msg.params), id: null, advanced: false };
    })];
  });

  constructor() {
    effect(() => {
      if (this.auth.user() !== this.user) {
        // Benutzerwechsel bzw. Abmeldung: nichts vom Entwurf oder Vorgang bleibt sichtbar.
        this.clearDraft();
        this.name.set('');
        this.jobId.set('');
        this.status.set(null);
        this.error.set('');
        this.applyUncertain.set(false);
        if (untracked(() => this.auth.user())) this.leave();
      } else if (this.create) {
        // Anlegen lädt ohne Erhöhung; erst ihr Verlust nach dem Erteilen verwirft den Entwurf.
        if (this.auth.elevated()) this.hadElevation = true;
        else if (this.hadElevation && untracked(() => !!this.editForm() || !!this.inspection())) {
          this.clearDraft();
          this.leave();
        }
      } else if (this.inspection() && !this.auth.elevated()) {
        // Verwaltungszugriff abgelaufen: Entwurf verwerfen, zurück zur Liste.
        this.clearDraft();
        this.leave();
      }
    });
    const title = inject(Title);
    const previousTitle = title.getTitle();
    effect(() => title.setTitle(this.locale.format('edit.page.docTitle', { title: this.heading() })));
    this.destroyRef.onDestroy(() => title.setTitle(previousTitle));
    // Seitenaufruf: Fokus auf die Überschrift, Screenreader hören den Seitenwechsel.
    this.focusAfterRender('edit-heading');
    // Image geladen (bzw. schon vorhanden): Vorschau erneut, nie automatisch anlegen (image-pull §9).
    inject(PullHost).retryPreview = () => {
      if (!this.preview() && !this.jobId() && !this.pending()) void this.makePreview();
    };
  }

  async ngOnInit() {
    if (this.create) return this.initCreate();
    if (!CONTAINER_REF.test(this.id)) {
      this.error.set(this.locale.t('edit.page.notFound'));
      return;
    }
    await this.run(async () => {
      const result = await firstValueFrom(this.api.inspect(this.id).pipe(takeUntilDestroyed(this.destroyRef)));
      if (this.destroyRef.destroyed || this.auth.user() !== this.user || !this.auth.elevated()) return;
      this.name.set(result.name || this.id);
      // Fokus steht schon auf der Überschrift (vorher ohne Namen): einmal mit Namen ansagen.
      this.live.announce(this.heading());
      this.inspection.set(result);
      this.violations.set(result.violations ?? []);
      if (this.composeViolation()) this.editForm.set(null);
      else if (result.spec) {
        const spec = result.spec;
        const form = runInInjectionContext(this.injector, () =>
          new EditFormContext(spec, { pending: this.pending, readOnly: !result.editable }));
        form.setServerViolations(result.violations ?? []);
        this.openAdvancedOnErrors(form);
        this.editForm.set(form);
      }
    });
  }

  /**
   * Anlegen: leerer Entwurf, oder Duplikat der Vorlage `from` (Inspektion wie beim Bearbeiten,
   * Mapper `toDuplicateSpec`). Vorlagen mit Policy-Befunden zeigen nur die Gründe.
   */
  private async initCreate() {
    if (!this.from) {
      this.setForm(emptyCreateSpec(), false);
      return;
    }
    if (!CONTAINER_REF.test(this.from)) {
      this.error.set(this.locale.t('edit.page.notFound'));
      return;
    }
    await this.run(async () => {
      const result = await firstValueFrom(this.api.inspect(this.from).pipe(takeUntilDestroyed(this.destroyRef)));
      if (this.destroyRef.destroyed || this.auth.user() !== this.user || !this.auth.elevated()) return;
      this.sourceName.set(result.name || this.from);
      this.live.announce(this.heading());
      this.inspection.set(result);
      const blockers = duplicateBlockers(result.violations);
      this.blockers.set(blockers);
      if (blockers.length) return;
      if (!result.spec) {
        this.error.set(this.locale.t('errors.edit_unsupported'));
        return;
      }
      this.setForm(toDuplicateSpec(result.spec), true);
    });
  }

  /** Entwurf für „Anlegen“; beim Duplizieren Hinweise der Vorlage (z. B. `com.docker.*`) sofort zeigen. */
  private setForm(spec: EditSpec, showIssues: boolean) {
    const form = runInInjectionContext(this.injector, () =>
      new EditFormContext(spec, { pending: this.pending, readOnly: false, create: true, template: showIssues }));
    if (showIssues && untracked(() => form.hasClientErrors())) {
      // Nur echte Vorlagen-Befunde (reservierte Labels …), nicht der leere Pflichtname.
      const onlyName = untracked(() => form.errors().every((i) => i.target.field === 'name'));
      if (!onlyName) form.submitted.set(true);
      this.openAdvancedOnErrors(form);
    }
    this.editForm.set(form);
  }

  /**
   * CanDeactivate (`confirmLeave`): Entwurf mit Änderungen bzw. laufender Vorgang → Rückfrage.
   * Ohne Rückfrage bei Benutzerwechsel/Abmeldung und Sitzungsende (Ziel `/login`): der Entwurf
   * ist dann ohnehin verworfen.
   */
  canLeave(nextUrl: string): boolean | Promise<boolean> {
    if (this.auth.user() !== this.user || !this.auth.user() || nextUrl.startsWith('/login')) return true;
    const running = this.running();
    if (!running && !this.isDirty()) return true;
    if (this.asking) return false;
    const name = this.name() || this.sourceName();
    const create = this.create;
    this.asking = (async () => {
      try {
        const { openLeaveDialog } = await import('../../shared/leave-dialog/leave-dialog');
        return await openLeaveDialog(this.injector, running
          ? {
            title: this.locale.t('edit.leave.runningTitle'),
            body: this.locale.format(create ? 'create.leave.runningBody' : 'edit.leave.runningBody', { name }),
            stayLabel: this.locale.t('edit.leave.runningStay'),
            leaveLabel: this.locale.t('edit.leave.runningLeave'),
          }
          : {
            title: this.locale.t('edit.leave.title'),
            body: create ? this.locale.t('create.leave.body') : this.locale.format('edit.leave.body', { name }),
            stayLabel: this.locale.t('edit.leave.stay'),
            leaveLabel: this.locale.t('edit.leave.discard'),
          });
      } catch {
        // Dialog-Chunk nicht ladbar: lieber bleiben als Änderungen stillschweigend verlieren.
        return false;
      } finally {
        this.asking = null;
      }
    })();
    return this.asking;
  }

  /** Neu laden oder Tab schließen: Browser fragt selbst nach (eigener Text ist dort nicht möglich). */
  protected onBeforeUnload(event: BeforeUnloadEvent) {
    if (this.running() || this.isDirty()) event.preventDefault();
  }

  /** „Abbrechen“ bzw. „Zur Container-Liste“; Rückfrage übernimmt der Guard. */
  protected toList() {
    void this.router.navigateByUrl('/containers');
  }

  /**
   * „Container entfernen…“ (container-remove §12): nach Erfolg Entwurf verwerfen und zur Liste,
   * dort steht die Erfolgsmeldung (Router-State `removed`). Sonst Meldung auf dieser Seite.
   */
  protected async removeContainer() {
    const info = this.inspection();
    if (!info || this.pending() || this.removing() || this.removeBlock()) return;
    this.removeStack.set(null);
    this.removing.set(true);
    let outcome;
    try {
      outcome = await this.remover.open({ id: info.id, name: this.name() || info.name, canStop: false });
    } catch (error) {
      outcome = { kind: 'failed', text: this.locale.errorText(error) } as const;
    } finally {
      this.removing.set(false);
    }
    if (this.destroyRef.destroyed || this.auth.user() !== this.user) return;
    if (outcome.kind === 'removed') {
      this.clearDraft();
      void this.router.navigateByUrl('/containers', { state: { removed: outcome.name } });
    } else if (outcome.kind === 'gone' || outcome.kind === 'uncertain') {
      // Container weg bzw. womöglich weg: Entwurf verwerfen, Fehlerzustand mit Zurück-Link (D-12).
      this.clearDraft();
      this.error.set(outcome.text);
      this.errorWarn.set(outcome.kind === 'uncertain');
      this.focusAfterRender('edit-error');
    } else if (outcome.kind === 'failed') {
      this.removeStack.set('stack' in outcome ? outcome.stack ?? null : null);
      this.error.set(outcome.text);
      this.errorWarn.set(false);
      this.focusAfterRender('edit-error');
    }
  }

  /** Ungespeichert: geänderte Felder oder bearbeiteter JSON-Text, solange nichts angewendet wurde. */
  private isDirty(): boolean {
    const form = this.editForm();
    if (!form || form.readOnly || this.jobId() || this.applyUncertain()) return false;
    if (this.jsonMode() && this.jsonText() !== this.jsonSource) return true;
    return Object.values(form.changes()).some((n) => n > 0);
  }

  private leave() {
    void this.router.navigateByUrl('/containers');
  }

  protected changeJson(value: string) {
    this.jsonText.set(value);
    this.jsonError.set('');
    this.jsonIssues.set([]);
  }

  /**
   * Formular → JSON immer (auch mit Feldfehlern). JSON → Formular nur, wenn der Text
   * parst, nur bekannte Schlüssel hat und die Typen passen; sonst bleibt der Modus,
   * die Meldung nennt die Schlüssel. Der Fokus bleibt in beiden Fällen auf dem Schalter.
   */
  protected toggleJson() {
    const form = this.editForm();
    if (!form || this.pending()) return;
    if (!this.jsonMode()) {
      form.revealed.set(new Set());
      this.jsonSource = JSON.stringify(form.spec(), null, 2);
      this.jsonText.set(this.jsonSource);
      this.jsonError.set('');
      this.jsonIssues.set([]);
      this.jsonMode.set(true);
      return;
    }
    const text = this.jsonText();
    if (text !== this.jsonSource) {
      const parsed = parseSpecJson(text);
      if (!parsed.ok) {
        this.jsonError.set(this.jsonMessage(parsed));
        return;
      }
      if (!deepEqual(parsed.spec, form.spec())) {
        form.replaceSpec(parsed.spec);
        this.live.announce(this.locale.t('edit.form.status.jsonApplied'));
      }
    }
    this.jsonError.set('');
    this.jsonIssues.set([]);
    this.violations.set([]);
    this.jsonMode.set(false);
  }

  protected async makePreview() {
    const inspected = this.inspection();
    const form = this.editForm();
    const waitSeconds = this.waitSeconds();
    if (!this.editable() || !form || this.pending() || this.applyUncertain()) return;
    if (!this.create && !inspected) return;
    this.violations.set([]);
    form.clearServerViolations();
    const waitOk = Number.isInteger(waitSeconds) && waitSeconds >= 10 && waitSeconds <= 120;
    let rawSpec: string;
    if (this.jsonMode()) {
      // Roh senden: der Server muss doppelte Schlüssel und unbekannte Felder selbst sehen.
      rawSpec = this.jsonText();
      const parsed = parseSpecJson(rawSpec);
      if (!parsed.ok) {
        this.jsonError.set(this.jsonMessage(parsed));
        this.focusAfterRender('edit-json');
        return;
      }
      const issues = validateEditSpec(parsed.spec, { originalLabels: form.labelBaseline })
        .filter((i) => i.severity === 'error');
      this.jsonIssues.set(issues);
      if (issues.length) {
        this.error.set('');
        this.focusAfterRender('edit-summary');
        return;
      }
      if (!waitOk) return this.rejectWait();
    } else {
      if (form.submit()) {
        this.error.set('');
        this.openAdvancedOnErrors(form);
        this.focusAfterRender('edit-summary');
        return;
      }
      if (!waitOk) return this.rejectWait();
      rawSpec = JSON.stringify(form.spec());
    }
    await this.run(async () => {
      const request = this.create || !inspected
        ? this.api.createPreview({ start: this.startAfter(), waitSeconds }, rawSpec)
        : this.api.preview(inspected.id, { revision: inspected.revision, keepBackup: this.keepBackup(), waitSeconds }, rawSpec);
      const plan = await firstValueFrom(request.pipe(takeUntilDestroyed(this.destroyRef)));
      if (!this.editForm() || this.destroyRef.destroyed) return;
      this.typed.set('');
      this.preview.set(plan);
    });
    if (this.summary().length) this.focusAfterRender('edit-summary');
    // Vorschau steht oben in der Karte: Fokus (und Scroll) dorthin, sonst bleibt er am Seitenende.
    else if (this.preview()) this.focusAfterRender('edit-preview-title');
  }

  /** Wartezeit ungültig: Hinweis, Feld markieren und fokussieren. */
  private rejectWait() {
    this.error.set(this.locale.t('edit.invalid'));
    this.waitInvalid.set(true);
    this.focusAfterRender('edit-wait');
  }

  /** „Nach dem Anlegen starten“; beim Ausblenden der Wartezeit bleibt ein gültiger Wert. */
  protected setStart(start: boolean) {
    this.startAfter.set(start);
    const wait = this.waitSeconds();
    if (!start && !(Number.isInteger(wait) && wait >= 10 && wait <= 120)) {
      this.waitSeconds.set(30);
      this.waitInvalid.set(false);
    }
  }

  protected back() {
    this.preview.set(null);
    this.focusAfterRender(null, '[data-action="preview"]');
  }

  protected async apply(plan: EditPreview) {
    const inspected = this.inspection();
    if (!this.create && !inspected) return;
    if (this.pending() || this.preview() !== plan || this.typed() !== plan.confirmName) return;
    this.preview.set(null);
    this.typed.set('');
    if (Date.now() >= Date.parse(plan.expiresAt)) {
      this.error.set(this.locale.t('edit.expired'));
      this.focusAfterRender('edit-error');
      return;
    }
    this.applying.set(true);
    await this.run(async () => {
      try {
        const confirm = { confirmNonce: plan.confirmNonce, confirmName: plan.confirmName };
        const request = this.create || !inspected
          // Duplizieren: volle ID der Vorlage nur fürs Audit von dockpitd (§6.2).
          ? this.api.createApply({ ...confirm, ...(inspected ? { duplicateOf: inspected.id } : {}) })
          : this.api.apply(inspected.id, confirm);
        const job = await firstValueFrom(request.pipe(takeUntilDestroyed(this.destroyRef)));
        if (this.auth.user() !== this.user) return;
        // Anlegen: Zielname für Leave-Dialog und Titel nach dem Apply.
        if (this.create) this.name.set(plan.confirmName);
        this.jobId.set(job.jobId);
        this.clearDraft();
      } catch (error) {
        if (!(error instanceof HttpErrorResponse) || error.status === 0 || error.status >= 500) {
          this.applyUncertain.set(true);
        }
        throw error;
      }
    });
    this.applying.set(false);
    // Vorschau ist weg: Fokus auf den Jobstatus bzw. die Meldung, sonst landet er im Dokument.
    if (this.jobId()) this.focusAfterRender('edit-job-status');
    else if (this.summary().length) this.focusAfterRender('edit-summary');
    else if (this.error()) this.focusAfterRender('edit-error');
    if (this.jobId()) await this.poll();
  }

  /** Polling endete mit `403`: erst der ausdrückliche Knopfdruck öffnet den Passwort-Dialog. */
  private pollElevation = false;

  /** „Status erneut abrufen“: nach abgelaufener Erhöhung zuerst neu freischalten (D4-3). */
  protected async retryStatus() {
    const id = this.jobId();
    if (this.pollElevation) {
      const elevated = await this.auth.requestElevation({ forcePrompt: true });
      if (!elevated || this.destroyRef.destroyed || this.auth.user() !== this.user || id !== this.jobId()) return;
    }
    await this.poll();
  }

  /** Ohne Erhöhungsdialog: das Polling fragt nie ungefragt nach dem Passwort. */
  private async poll() {
    const id = this.jobId();
    if (!id || this.pending()) return;
    await this.run(async () => {
      await new Promise<void>((resolve, reject) => {
        this.api.watchJob(id, new HttpContext().set(NO_ELEVATION_PROMPT, true)).pipe(takeUntilDestroyed(this.destroyRef)).subscribe({
          next: (job) => { if (this.auth.user() === this.user) this.status.set(job); },
          error: reject, complete: resolve,
        });
      });
    });
    // Anlegen erfolgreich: zur Liste, dort steht der neue Container.
    if (this.create && this.status()?.outcome === 'applied' && !this.destroyRef.destroyed) {
      // Erfolgsmeldung in der Liste (Router-State, containers.ts).
      void this.router.navigateByUrl('/containers', { state: { created: this.name() } });
    }
  }

  /**
   * Zeile über der Servermeldung. Bearbeiten: Ausgang immer (die Meldung nennt die
   * Wiederherstellung nicht immer). Anlegen: die Servermeldung nennt den Ausgang selbst,
   * der eigene Text ist nur Ersatz, wenn sie fehlt (keine Doppelung).
   */
  protected statusText(job: EditJobStatus): string {
    if (!job.outcome) return this.locale.t(this.runningKey);
    if (this.create) return job.message ? '' : this.locale.t(CREATE_OUTCOME_LABELS[job.outcome]);
    return this.locale.t(OUTCOME_LABELS[job.outcome]);
  }

  /** Anlegen fehlgeschlagen: letzter Zustand und Exit-Code des entfernten Containers (fehlend = unbekannt). */
  protected lastStateText(job: EditJobStatus): string {
    const state = job.lastState && Object.hasOwn(LAST_STATE_LABELS, job.lastState) ? job.lastState : null;
    const code = typeof job.exitCode === 'number' && Number.isInteger(job.exitCode) ? job.exitCode : null;
    if (!state && code === null) return '';
    const stateText = state ? this.locale.t(LAST_STATE_LABELS[state]) : this.locale.t('create.lastState.unknown');
    return code === null
      ? this.locale.format('create.lastState', { state: stateText })
      : this.locale.format('create.lastStateExit', { state: stateText, code });
  }

  /**
   * Fehlerübersicht → Feld: Zeilen klappen über den Fehlerzustand auf, „Erweitert“
   * wird hier geöffnet (Inhalt lädt verzögert); dann scrollen und fokussieren.
   */
  protected async focusField(entry: SummaryEntry) {
    const form = this.editForm();
    if (!entry.id) return;
    if (entry.advanced && form && !form.advancedOpen()) form.advancedOpen.set(true);
    const el = this.document.getElementById(entry.id) ?? await this.waitForElement(entry.id);
    if (!el) return;
    const native = el.matches(FOCUSABLE) || el.hasAttribute('tabindex');
    const target = native ? el : el.querySelector<HTMLElement>(FOCUSABLE) ?? el;
    if (target === el && !native) el.setAttribute('tabindex', '-1');
    target.scrollIntoView?.({ block: 'center' });
    target.focus();
  }

  /** Wartet, bis ein Element mit `id` auf der Seite erscheint (z. B. nach dem Laden von „Erweitert“). */
  private waitForElement(id: string, timeoutMs = 5000): Promise<HTMLElement | null> {
    return new Promise((resolve) => {
      const done = (el: HTMLElement | null) => {
        observer.disconnect();
        clearTimeout(timer);
        resolve(el);
      };
      const root = this.host.nativeElement;
      const observer = new MutationObserver(() => {
        const el = this.document.getElementById(id);
        if (el && root.contains(el)) done(el);
      });
      const timer = setTimeout(() => done(null), timeoutMs);
      // Nur die Seite beobachten, nicht das ganze Dokument (Elena I-4).
      observer.observe(root, { childList: true, subtree: true });
    });
  }

  /** Spec §6: Fehler in „Erweitert“ klappen den Abschnitt auf. */
  private openAdvancedOnErrors(form: EditFormContext) {
    if (untracked(() => form.advancedErrors()) > 0) form.advancedOpen.set(true);
  }

  private jsonMessage(result: Exclude<SpecJsonResult, { ok: true }>): string {
    switch (result.reason) {
      case 'parse':
        return this.locale.t('edit.validation.json.invalid');
      case 'unknown':
        return this.locale.format('edit.validation.json.unknownKeys', { keys: result.keys.join(', ') });
      case 'type':
        return this.locale.format('edit.validation.json.invalidTypes', { keys: result.keys.join(', ') });
    }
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
    if (t.section) parts.push(this.locale.t(`edit.form.section.${t.section}`));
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
    this.jsonSource = '';
    this.jsonError.set('');
    this.jsonIssues.set([]);
    this.violations.set([]);
    this.blockers.set([]);
  }

  private async run(action: () => Promise<void>) {
    this.removeStack.set(null);
    this.pending.set(true);
    this.error.set('');
    this.errorWarn.set(false);
    try {
      await action();
    } catch (error) {
      if (this.destroyRef.destroyed || this.auth.user() !== this.user) return;
      const body = error instanceof HttpErrorResponse ? error.error : null;
      const loading = !this.inspection() && !this.editForm() && !this.jobId();
      if (loading && error instanceof HttpErrorResponse && body?.error === 'edit_unsupported') {
        // Liste sperrt den Menüeintrag danach (global bzw. für diesen Container).
        if (error.status === 503) this.availability.unavailable.set(true);
        else this.availability.markUnsupported(this.create ? this.from : this.id);
      }
      // `422 image_missing` hat keinen Befund: am Feld „Image“ zeigen, dort mit „Image laden“ (image-pull §9).
      const imageMissing = body?.error === 'image_missing' && !Array.isArray(body?.violations);
      if (Array.isArray(body?.violations) || imageMissing) {
        const violations: EditViolation[] = imageMissing ? [{ code: 'image_missing', path: 'image' }] : body.violations;
        this.violations.set(violations);
        const form = this.editForm();
        if (form) {
          form.setServerViolations(violations);
          this.openAdvancedOnErrors(form);
        }
      }
      const notFound = error instanceof HttpErrorResponse && error.status === 404;
      this.pollElevation = !!this.jobId() && error instanceof HttpErrorResponse && error.status === 403
        && body?.error === 'elevation_required';
      this.error.set(this.applyUncertain() ? this.locale.t('edit.applyUncertain')
        : this.pollElevation ? this.locale.t('edit.poll.elevation')
        : this.jobId() && notFound ? this.locale.t('edit.jobMissing')
          : loading && notFound ? this.locale.t('edit.page.notFound') : this.locale.errorText(error));
    } finally {
      this.pending.set(false);
    }
  }
}
