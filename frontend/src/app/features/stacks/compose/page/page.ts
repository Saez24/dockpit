import { DatePipe, NgTemplateOutlet } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import {
  Component, DestroyRef, ElementRef, Injector, OnInit, afterNextRender, computed, effect, inject, linkedSignal, signal,
  untracked, viewChild,
} from '@angular/core';
import { FormField, form, max, min, required, validate } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { Title } from '@angular/platform-browser';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import {
  COMPOSE_WAIT_DEFAULT, COMPOSE_WAIT_MAX, COMPOSE_WAIT_MIN, COMPOSE_YAML_MAX_BYTES, CheckResult, ComposeDetail, ComposeResponseError,
  Finding, JOB_ID, MAX_UPDATE_SERVICES, RegistryLogins, Selection, Warning, isComposeName, isServiceName, parseFindings,
} from '../../../../core/api/compose';
import { ComposeService } from '../../../../core/api/compose.service';
import { composeListResource, reloadEvery } from '../../../../core/api/resources';
import { createCountdown } from '../../../../core/api/retry-after';
import { AuthService } from '../../../../core/auth/auth.service';
import { LocaleService } from '../../../../core/i18n/locale.service';
import type { LeaveGuarded } from '../../../../shared/leave-dialog/leave.guard';
import { SafeText } from '../../../../shared/safe-text/safe-text';
import type { CheckDialogResult } from '../check-dialog/check-dialog';
import { ComposeJobView } from '../job/job';
import { ComposeMissing } from '../missing/missing';
import { composeErrorBody, composeErrorText, mergeNoService, retrySeconds } from '../shared/compose-texts';
import { ComposeFindings } from '../shared/findings';
import { canStart, canStop } from '../shared/lifecycle';
import { ComposeSelection } from '../shared/selection';
import { confirmDiscard } from '../shared/leave';
import { imperativeState } from '../shared/nav-state';
import { ComposeRegistryLogins, hasRegistryLogins } from '../shared/registry-logins';
import { ComposeWarnings } from '../shared/warnings';
import { YamlEditor } from '../shared/yaml-editor';
import { ComposeVars } from '../vars/vars';
import { VarsDraft } from '../vars/vars-draft';
import { ComposeServiceUpdates } from './service-updates';
import type { PageStartState } from './start-state';

type Phase = 'loading' | 'ready' | 'job' | 'notFound' | 'elevation' | 'unreadable' | 'loadError';
type Action = 'deploy' | 'check' | 'save' | 'stop' | 'start' | 'unregister';
/** Woher der Stand kommt: Datei, gespeicherter Stand (`pull: missing`) oder Aktualisieren (`always`). */
type Origin = 'file' | 'previous' | 'update';
const UNFINISHED: ReadonlySet<string> = new Set(['failed', 'cancelled', 'interrupted']);

/** Antworten von `deploy`, nach denen einmal neu geprüft und erneut gefragt wird. */
const RECHECK_ERRORS: ReadonlySet<string> = new Set(['conflict', 'compose_ack_required', 'denied']);

/**
 * Stack-Seite `/stacks/:name` (stack-compose-ui.md §4): Datei, Variablen, Prüfen, Bereitstellen, Job.
 * „Bereitstellen“ ist Speichern, Prüfen und Deploy; gefragt wird nur bei `needsAck`, nie automatisch
 * erneut bereitgestellt. YAML und Werte leben nur in dieser Komponente.
 */
@Component({
  imports: [
    ComposeFindings, ComposeJobView, ComposeMissing, ComposeRegistryLogins, ComposeSelection, ComposeServiceUpdates, ComposeVars,
    ComposeWarnings, DatePipe, FormField, MatButton, NgTemplateOutlet, RouterLink, SafeText, YamlEditor,
  ],
  host: { '(window:beforeunload)': 'onBeforeUnload($event)' },
  styleUrl: './page.scss',
  templateUrl: './page.html',
})
export class ComposeStackPage implements OnInit, LeaveGuarded {
  protected readonly locale = inject(LocaleService);
  private readonly api = inject(ComposeService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly injector = inject(Injector);
  private readonly destroyRef = inject(DestroyRef);
  private readonly user = this.auth.user();

  protected readonly name = inject(ActivatedRoute).snapshot.paramMap.get('name') ?? '';
  /** Ein ungültiger Name aus der URL wird nicht angezeigt. */
  protected readonly validName = isComposeName(this.name) ? this.name : '';
  private readonly navState = imperativeState(this.router);
  private start = this.navState?.['compose'] as PageStartState | undefined;

  private readonly list = composeListResource(() => isComposeName(this.name));
  protected readonly listEntry = computed(() =>
    this.list.hasValue() ? this.list.value()!.projects.find((p) => p.registered && p.name === this.name) : undefined);

  private jobFromList: unknown = this.navState?.['composeJob'];

  protected readonly phase = signal<Phase>('loading');
  /** Metadaten ohne YAML (der Text liegt nur in `text`). */
  protected readonly detail = signal<Omit<ComposeDetail, 'yaml'> | null>(null);
  protected readonly text = signal('');
  private readonly savedText = signal('');
  protected readonly vars = new VarsDraft();
  private readonly editor = viewChild(YamlEditor);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);

  protected readonly check = signal<CheckResult | null>(null);
  /** Stand, zu dem Prüfergebnis und Befunde gehören. */
  private readonly checkedText = signal('');
  protected readonly findings = signal<Finding[]>([]);
  protected readonly composeOutput = signal('');
  protected readonly stale = computed(() =>
    (!!this.check() || this.findings().length > 0) && this.checkedText() !== this.text());
  private readonly available = signal<string[]>([]);
  protected readonly profiles = computed(() => [...new Set([...this.available(), ...this.selected()])]);
  /** Vorbelegung aus dem letzten Bereitstellen; Speichern (neue Revision) setzt die Wahl nicht zurück. */
  protected readonly selected = linkedSignal<string[] | undefined, string[]>({
    source: () => this.detail()?.profiles,
    computation: (profiles) => profiles ?? [],
  });

  private readonly options = signal<{ pull: 'missing' | 'always'; wait: number | null }>(
    { pull: 'missing', wait: COMPOSE_WAIT_DEFAULT });
  protected readonly f = form(this.options, (p) => {
    const message = 'compose.page.waitInvalid';
    required(p.wait, { message });
    min(p.wait, COMPOSE_WAIT_MIN, { message });
    max(p.wait, COMPOSE_WAIT_MAX, { message });
    validate(p.wait, ({ value }) => (value() !== null && !Number.isInteger(value()) ? { kind: 'integer', message } : undefined));
  });

  protected readonly busy = signal<Action | ''>('');
  protected readonly error = signal('');
  protected readonly conflict = signal(false);
  protected readonly status = signal('');
  protected readonly retry = createCountdown();
  protected readonly jobId = signal('');
  /** Der Job ist ein Aktualisieren (Art `deploy`): eigene Überschrift. */
  protected readonly jobUpdate = signal(false);
  protected readonly hints = signal<Warning[]>([]);
  protected readonly jobNotes = signal<string[]>([]);
  /** Anmeldungen der Prüfung zum Job: ohne Dialog sähe sonst niemand eine weggelassene. */
  protected readonly jobLogins = signal<RegistryLogins | null>(null);
  /** Auswahl des Dienst-Updates zum Job: ohne Dialog erfährt sonst niemand, was mitgewählt wurde. */
  protected readonly jobSelection = signal<Selection | null>(null);
  /** i18n-Key: der Auftrag aus der Containerliste wurde nicht gestartet. */
  protected readonly updateSkipped = signal('');
  /** Dienste des laufenden Vorgangs; `null`: ganzer Stack. Gilt auch für „erneut prüfen“. */
  private services: string[] | null = null;
  protected readonly hasLogins = hasRegistryLogins;
  private origin: Origin = 'file';
  /** i18n-Key zum Befundbereich, wenn das Starten abgelehnt wurde. */
  protected readonly findingsIntro = signal('');
  protected readonly unreadableText = signal('');
  /** Nach dem Anlegen eines Netzwerks bzw. Volumes weiter bereitstellen. */
  private pendingDeploy = false;
  private leaving = false;

  protected readonly writable = computed(() => this.detail()?.writable === true);
  protected readonly fileMissing = computed(() => this.detail()?.fileState === 'missing');
  protected readonly textDirty = computed(() => this.writable() && this.text() !== this.savedText());
  protected readonly dirty = computed(() => this.textDirty() || this.vars.dirty());
  private readonly tooLarge = computed(() => new TextEncoder().encode(this.text()).length > COMPOSE_YAML_MAX_BYTES);
  /** Grund, aus dem Speichern, Prüfen und Bereitstellen gesperrt sind. */
  protected readonly blockReason = computed(() => {
    if (this.fileMissing()) return this.locale.t('compose.editor.fileMissing');
    if (this.tooLarge()) return this.locale.t('compose.page.tooLarge');
    if (!this.vars.valid()) return this.locale.t('errors.compose_variable_invalid');
    if (!this.f.wait().valid()) return this.locale.t('compose.page.waitInvalid');
    return '';
  });
  protected readonly blocked = computed(() => !!this.busy() || !!this.blockReason() || this.retry.seconds() > 0);
  protected readonly readonlyText = computed(() => {
    const d = this.detail();
    if (!d || d.writable) return '';
    const key = `compose.editor.readonly.${d.readonlyReason}`;
    return this.locale.has(key) ? this.locale.format(key, { owner: d.owner }) : '';
  });
  protected readonly aclNote = computed(() => !!this.detail()?.acl && this.writable());

  private readonly owner = computed(() => this.detail()?.owner ?? this.listEntry()?.owner ?? '');
  private readonly isOwner = computed(() => !!this.owner() && this.owner() === this.auth.user());
  protected readonly canAct = computed(() => this.auth.canElevate());
  /** Fehlt die Datei, handelt nur der Eigentümer. */
  private readonly actsOnDeployed = computed(() => this.canAct() && (!this.fileMissing() || this.isOwner()));
  protected readonly canRedeploy = computed(() => !!this.detail()?.deployed && this.actsOnDeployed());
  protected readonly unfinished = computed(() => {
    const outcome = this.detail()?.lastOutcome ?? '';
    return UNFINISHED.has(outcome) && this.canRedeploy() ? outcome : '';
  });
  protected readonly unfinishedText = computed(() =>
    this.locale.format('compose.list.lastOutcome', { outcome: this.locale.t(`compose.outcome.${this.unfinished()}`) }));
  protected readonly showStop = computed(() => {
    const state = this.listEntry()?.state;
    return this.canAct() && !!state && canStop(state);
  });
  protected readonly showStart = computed(() => {
    const state = this.listEntry()?.state;
    return this.actsOnDeployed() && !!state && canStart(state);
  });
  protected readonly hasContainers = computed(() => (this.listEntry()?.containers.total ?? 0) > 0);
  protected readonly idle = computed(() => !this.busy() && this.retry.seconds() === 0);

  constructor() {
    reloadEvery(5000, this.list);
    // Benutzerwechsel bzw. Abmeldung: nichts vom Entwurf bleibt stehen.
    effect(() => {
      if (this.auth.user() === this.user) return;
      untracked(() => {
        this.clear();
        this.leaving = true;
        if (this.auth.user()) void this.router.navigateByUrl('/stacks');
      });
    });
    const title = inject(Title);
    const previous = title.getTitle();
    effect(() => title.setTitle(this.locale.format('stacks.docTitle', {
      title: this.locale.format('compose.editor.title', { name: isComposeName(this.name) ? this.name : '' }),
    })));
    this.destroyRef.onDestroy(() => {
      title.setTitle(previous);
      this.clear();
    });
  }

  async ngOnInit() {
    if (!isComposeName(this.name)) {
      this.phase.set('notFound');
      return;
    }
    const requested = updateServices(this.navState?.['composeUpdate']);
    await this.load();
    if (this.destroyRef.destroyed) return;
    const jobFromList = this.jobFromList;
    this.jobFromList = undefined;
    if (typeof jobFromList === 'string' && JOB_ID.test(jobFromList) && (this.phase() === 'ready' || this.phase() === 'unreadable')) {
      this.showJob(jobFromList);
      if (requested) this.skipUpdate('job');
      return;
    }
    if (this.phase() !== 'ready') {
      const phase = this.phase();
      if (requested) this.skipUpdate(phase === 'elevation' || phase === 'unreadable' ? phase : 'other');
      return;
    }
    const start = this.start;
    this.start = undefined;
    if (start) {
      this.options.set({ pull: start.pull, wait: start.wait });
      if (start.deploy) await this.run('deploy');
      return;
    }
    await this.resumeJob();
    // Seite inzwischen verlassen: nichts mehr prüfen oder bereitstellen.
    if (this.destroyRef.destroyed || !requested) return;
    if (this.phase() === 'job') this.skipUpdate('job');
    else if (!this.canRedeploy()) this.skipUpdate('other');
    else await this.redeploy('update', requested);
  }

  private skipUpdate(reason: 'job' | 'elevation' | 'unreadable' | 'other') {
    this.updateSkipped.set(`compose.services.skipped.${reason}`);
  }

  /** `keepDraft`: nach einem Job bleiben ungespeicherte Eingaben samt Ausgangsrevision stehen. */
  protected async load(keepDraft = false) {
    const draft = keepDraft ? this.detail() : null;
    this.phase.set('loading');
    this.error.set('');
    this.conflict.set(false);
    try {
      const { yaml, ...meta } = await this.api.get(this.name);
      if (this.destroyRef.destroyed) return;
      if (draft) {
        this.detail.set({ ...meta, revision: draft.revision });
      } else {
        this.text.set(yaml);
        this.savedText.set(yaml);
        this.detail.set(meta);
        this.vars.load(meta.variables, meta.varsRevision);
      }
      this.resetCheck();
      this.phase.set('ready');
    } catch (error) {
      if (this.destroyRef.destroyed) return;
      const code = composeErrorBody(error).error;
      if (code === 'stack_not_found') this.phase.set('notFound');
      else if (code === 'elevation_required') this.phase.set('elevation');
      else if (code === 'compose_file_unreadable') {
        this.unreadableText.set(composeErrorText(this.locale, error));
        this.phase.set('unreadable');
      } else {
        this.error.set(composeErrorText(this.locale, error));
        this.phase.set('loadError');
      }
    }
  }

  protected async requestElevation() {
    if (await this.auth.requestElevation()) await this.load();
  }

  /** Laufender Job: wieder einsteigen. Beendet oder unbekannt: still die normale Ansicht. */
  private async resumeJob() {
    const id = this.detail()?.lastJobId;
    if (!id) return;
    try {
      const job = await this.api.job(id, 0);
      if (!job.outcome && !this.destroyRef.destroyed) this.showJob(id);
    } catch {
      // 404 (abgelaufen, fremder Benutzer) und Netzfehler: normale Ansicht.
    }
  }

  protected async run(action: Action) {
    if (this.blocked()) return;
    this.updateSkipped.set('');
    this.busy.set(action);
    this.error.set('');
    this.conflict.set(false);
    this.status.set('');
    this.findingsIntro.set('');
    this.pendingDeploy = false;
    this.origin = 'file';
    this.services = null;
    try {
      if (!(await this.persist())) return;
      if (action === 'save') {
        this.status.set(this.locale.t('compose.editor.saved'));
        return;
      }
      const result = await this.runCheck();
      if (!result) return;
      if (result.findings.length) {
        this.pendingDeploy = action === 'deploy';
        this.focus('#compose-missing-title');
      } else if (action === 'deploy') {
        await this.confirmAndDeploy(result, false);
      } else {
        this.status.set(this.locale.t('compose.editor.checkOk'));
        this.focus('#compose-result-title');
      }
    } catch (error) {
      this.fail(error);
    } finally {
      this.busy.set('');
    }
  }

  /** Vorherigen Stand bereitstellen bzw. Aktualisieren: aus dem gespeicherten Stand, ohne zu speichern. */
  protected async redeploy(origin: 'previous' | 'update', services: string[] | null = null) {
    if (!this.idle() || !this.f.wait().valid()) return;
    this.updateSkipped.set('');
    this.busy.set('deploy');
    this.error.set('');
    this.status.set('');
    this.resetCheck();
    this.pendingDeploy = false;
    this.origin = origin;
    this.services = services;
    try {
      const result = await this.runCheck();
      if (!result) return;
      if (result.findings.length) {
        this.pendingDeploy = true;
        this.focus('#compose-missing-title');
      } else {
        await this.confirmAndDeploy(result, false);
      }
    } catch (error) {
      this.fail(error);
    } finally {
      this.busy.set('');
    }
  }

  protected async redeployAfterJob() {
    await this.closeJob();
    await this.redeploy('previous');
  }

  protected async startAfterJob() {
    await this.closeJob();
    await this.control('start');
  }

  /** Stoppen bzw. Starten: ein Klick, dann die Job-Ansicht. */
  protected async control(action: 'stop' | 'start') {
    if (!this.idle()) return;
    this.updateSkipped.set('');
    this.busy.set(action);
    this.error.set('');
    this.status.set('');
    this.resetCheck();
    try {
      const jobId = await (action === 'stop' ? this.api.stop(this.name) : this.api.start(this.name));
      this.jobNotes.set([]);
      this.hints.set([]);
      this.showJob(jobId);
    } catch (error) {
      const body = composeErrorBody(error);
      if (body.error !== 'compose_invalid') {
        this.fail(error);
        return;
      }
      this.checkedText.set(this.text());
      this.findingsIntro.set('compose.start.findingsIntro');
      this.findings.set(parseFindings(body.findings));
      this.focus('#compose-findings-title');
    } finally {
      this.busy.set('');
    }
  }

  protected async remove() {
    if (!this.idle()) return;
    this.error.set('');
    const { openRemoveDialog } = await import('../remove-dialog/remove-dialog');
    const answer = await openRemoveDialog(this.injector, { name: this.name });
    if (this.destroyRef.destroyed || !answer) return;
    if (answer.kind === 'started') {
      this.jobNotes.set([]);
      this.hints.set([]);
      this.showJob(answer.jobId);
    } else {
      this.error.set(this.locale.t('compose.remove.uncertain'));
      this.list.reload();
      this.focus('#compose-error');
    }
  }

  protected async unregister() {
    if (!this.idle() || this.hasContainers()) return;
    this.error.set('');
    // Nicht aus `detail()`: das veraltet beim Speichern. Ohne Datei sind die Namen unbekannt.
    const names = this.detail() ? this.vars.stored() : undefined;
    const intro = [
      this.locale.t('compose.unregister.body'),
      this.locale.t('compose.unregister.deletes'),
      names?.length ? this.locale.t('compose.unregister.variables') : names ? this.locale.t('compose.unregister.noVariables') : '',
      this.isOwner() ? '' : this.locale.t('compose.unregister.foreign'),
    ].filter(Boolean).join(' ');
    const { openConfirmName } = await import('../../../../shared/confirm-name-dialog/confirm-name-dialog');
    const confirmed = await openConfirmName(this.injector, {
      title: this.locale.format('compose.unregister.title', { name: this.name }),
      intro,
      items: names ?? [],
      name: this.name,
      submitLabel: this.locale.t('compose.unregister.submit'),
    });
    if (!confirmed || this.destroyRef.destroyed) return;
    this.busy.set('unregister');
    try {
      await this.api.unregister(this.name);
      this.leaving = true;
      this.clear();
      await this.router.navigate(['/stacks'], { state: { composeUnregistered: this.name } });
    } catch (error) {
      const { error: code, reason } = composeErrorBody(error);
      if (code === 'conflict') this.showError(this.locale.t('compose.unregister.blocked'));
      else if (code === 'compose_file_readonly') {
        this.showError(this.locale.t(reason === 'account' ? 'compose.unregister.account' : 'compose.unregister.owner'));
      } else this.fail(error);
    } finally {
      this.busy.set('');
    }
  }

  private showError(text: string) {
    this.error.set(text);
    this.focus('#compose-error');
  }

  /** Speichert Datei und Variablen; `false`, wenn das Löschen nicht bestätigt wurde. */
  private async persist(): Promise<boolean> {
    if (!this.writable()) return true;
    const names = this.vars.toDelete();
    if (names.length) {
      const { openConfirmName } = await import('../../../../shared/confirm-name-dialog/confirm-name-dialog');
      const confirmed = await openConfirmName(this.injector, {
        title: this.locale.format('compose.vars.deleteTitle', { name: this.name }),
        intro: this.locale.t('compose.vars.pendingDelete.title'),
        items: names,
        name: this.name,
        submitLabel: this.locale.t('compose.vars.deleteSubmit'),
      });
      if (!confirmed) return false;
    }
    if (this.textDirty()) {
      const text = this.text();
      const revision = await this.api.save(this.name, text, this.detail()!.revision);
      this.savedText.set(text);
      this.detail.update((d) => d && { ...d, revision, changedOutside: false, acl: false });
    }
    if (this.vars.dirty()) {
      const saved = await this.api.saveVars(this.name, this.vars.request());
      this.vars.load(saved.variables, saved.varsRevision);
    }
    return true;
  }

  /** `null`: die Prüfung wurde mit Befunden abgelehnt (`compose_invalid`). */
  private async runCheck(): Promise<CheckResult | null> {
    // Das alte Ergebnis bleibt bis zur Antwort stehen: Eingaben im Netzwerk-Formular gehen nicht verloren.
    this.composeOutput.set('');
    this.findingsIntro.set('');
    const fromFile = this.origin === 'file';
    const waitSeconds = this.options().wait ?? COMPOSE_WAIT_DEFAULT;
    try {
      const result = await this.api.check(this.name, fromFile
        ? { source: 'file', revision: this.detail()!.revision, profiles: this.selected(), pull: this.options().pull, waitSeconds }
        : {
          source: 'deployed', pull: this.origin === 'update' ? 'always' : 'missing', waitSeconds,
          ...(this.services ? { services: this.services } : {}),
        });
      // Ohne passende Auswahl gälte der Lauf womöglich dem ganzen Stack: nichts anwenden.
      if (this.services && !this.services.every((s) => result.selection?.selected.includes(s))) throw new ComposeResponseError();
      this.checkedText.set(this.text());
      this.check.set(result);
      this.findings.set(result.findings);
      if (!fromFile) return result;
      this.available.set(result.availableProfiles);
      this.vars.fromCheck(result.variables, result.findings.flatMap((f) => (f.code === 'variable_missing' && f.name ? [f.name] : [])));
      return result;
    } catch (error) {
      const body = composeErrorBody(error);
      if (body.error !== 'compose_invalid') throw error;
      const { findings, profiles } = mergeNoService(parseFindings(body.findings));
      // Die abgelehnte Antwort hat kein `availableProfiles`: die Befunde nennen die Auswahl.
      if (fromFile && profiles.length) this.available.set(profiles);
      this.checkedText.set(this.text());
      this.check.set(null);
      this.findings.set(findings);
      if (this.services) this.findingsIntro.set('compose.services.findingsIntro');
      this.composeOutput.set(body.composeOutput);
      if (fromFile) this.vars.fromCheck([], findings.flatMap((f) => (f.code === 'variable_missing' && f.name ? [f.name] : [])));
      this.focus('#compose-findings-title');
      return null;
    }
  }

  /** Dialog nur bei `needsAck` oder nach einer ungültig gewordenen Bestätigung (`changed`). */
  private async confirmAndDeploy(result: CheckResult, changed: boolean): Promise<void> {
    if (this.destroyRef.destroyed) return;
    let confirmName: string | undefined;
    if (result.needsAck.length || changed) {
      const { openCheckDialog } = await import('../check-dialog/check-dialog');
      const answer: CheckDialogResult = await openCheckDialog(this.injector, { name: this.name, result, changed, source: this.origin });
      if (this.destroyRef.destroyed || !answer) return;
      if (answer.action === 'goto') {
        this.goTo(answer.line);
        return;
      }
      if (answer.action === 'recheck') return this.recheckAndDeploy();
      confirmName = answer.confirmName;
    }
    try {
      const jobId = await this.api.deploy(this.name, {
        confirmNonce: result.confirmNonce, acknowledged: result.needsAck,
        ...(confirmName === undefined ? {} : { confirmName }),
      });
      this.hints.set(result.warnings.filter((w) => !w.new));
      this.jobNotes.set(this.notesFor(result));
      this.resetCheck();
      this.showJob(jobId, this.origin === 'update', result.registryLogins, result.selection);
    } catch (error) {
      if (changed || !RECHECK_ERRORS.has(composeErrorBody(error).error)) throw error;
      await this.recheckAndDeploy();
    }
  }

  /** Was ohne Dialog sonst niemand erfährt. */
  private notesFor(result: CheckResult): string[] {
    if (this.origin === 'update') return ['compose.update.notEffective'];
    if (this.origin !== 'previous') return [];
    return [
      'compose.previous.help',
      ...(result.plan.orphans.length ? ['compose.previous.newServices'] : []),
      ...(result.plan.services.some((s) => s.previousImage) ? ['compose.previous.imageNote'] : []),
    ];
  }

  private async recheckAndDeploy(): Promise<void> {
    const fresh = await this.runCheck();
    if (!fresh) return;
    if (fresh.findings.length) {
      this.pendingDeploy = true;
      return;
    }
    await this.confirmAndDeploy(fresh, true);
  }

  /** Netzwerk oder Volume angelegt (bzw. Nonce abgelaufen): neu prüfen, ggf. weiter bereitstellen. */
  protected async recheck() {
    if (this.busy()) return;
    const deploy = this.pendingDeploy || this.origin !== 'file';
    this.busy.set(deploy ? 'deploy' : 'check');
    this.error.set('');
    try {
      const result = await this.runCheck();
      if (result && !result.findings.length && deploy) {
        this.pendingDeploy = false;
        await this.confirmAndDeploy(result, false);
      } else {
        this.pendingDeploy = deploy;
      }
    } catch (error) {
      this.fail(error);
    } finally {
      this.busy.set('');
    }
  }

  private fail(error: unknown) {
    const code = composeErrorBody(error).error;
    // Abgebrochener Passwort-Dialog: der Entwurf bleibt stehen.
    this.conflict.set(code === 'stack_revision_conflict');
    this.error.set(composeErrorText(this.locale, error));
    if (error instanceof HttpErrorResponse) this.retry.start(retrySeconds(error));
    this.focus('#compose-error');
  }

  private showJob(jobId: string, update = false, logins: RegistryLogins | null = null, selection: Selection | null = null) {
    this.jobLogins.set(logins);
    this.jobSelection.set(selection);
    this.jobUpdate.set(update);
    this.jobId.set(jobId);
    this.phase.set('job');
  }

  protected onJobFinished() {
    this.list.reload();
  }

  protected async closeJob() {
    this.jobId.set('');
    this.jobNotes.set([]);
    this.jobLogins.set(null);
    this.jobSelection.set(null);
    this.list.reload();
    await this.load(this.dirty());
    this.focus('#compose-heading');
  }

  protected toggleProfile(profile: string, on: boolean) {
    this.selected.update((list) => (on ? [...list, profile] : list.filter((p) => p !== profile)));
  }

  protected goTo(line: number) {
    afterNextRender(() => this.editor()?.goToLine(line), { injector: this.injector });
  }

  protected async copyText() {
    try {
      await navigator.clipboard.writeText(this.text());
      this.status.set(this.locale.t('compose.page.copied'));
    } catch {
      this.status.set(this.locale.t('compose.page.copyFailed'));
    }
  }

  private focus(selector: string) {
    if (this.destroyRef.destroyed) return;
    afterNextRender(() => this.host.nativeElement.querySelector<HTMLElement>(selector)?.focus(), { injector: this.injector });
  }

  private resetCheck() {
    this.check.set(null);
    this.findingsIntro.set('');
    this.findings.set([]);
    this.composeOutput.set('');
  }

  private clear() {
    this.text.set('');
    this.savedText.set('');
    this.vars.clear();
    this.resetCheck();
    this.hints.set([]);
    this.jobLogins.set(null);
    this.jobSelection.set(null);
  }

  canLeave(nextUrl: string): boolean | Promise<boolean> {
    if (this.leaving || !this.dirty() || !this.auth.user() || nextUrl.startsWith('/login')) return true;
    return confirmDiscard(this.injector, this.locale);
  }

  protected onBeforeUnload(event: BeforeUnloadEvent) {
    if (this.dirty()) event.preventDefault();
  }
}

/** Dienste aus dem Router-State der Containerliste; alles andere wird ignoriert. */
function updateServices(raw: unknown): string[] | null {
  return Array.isArray(raw) && raw.length > 0 && raw.length <= MAX_UPDATE_SERVICES && raw.every(isServiceName) ? [...raw] : null;
}
