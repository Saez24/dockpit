import { DatePipe, DOCUMENT } from '@angular/common';
import {
  afterNextRender, Component, computed, DestroyRef, effect, ElementRef, inject, Injector, linkedSignal, OnInit, runInInjectionContext, signal, untracked, viewChild,
} from '@angular/core';
import { FormField, form, max, min, required, validate } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { MatCheckbox } from '@angular/material/checkbox';
import { Title } from '@angular/platform-browser';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import { createCountdown } from '../../../core/api/retry-after';
import {
  isStackName, MissingImage, parseFindings, parseMissingImages, SERVICE_NAME, STACK_YAML_MAX_BYTES, StackDetail, StackFinding, utf8Length,
} from '../../../core/api/stack';
import { secretFoldersResource } from '../../../core/api/resources';
import { isSecretFolderPath } from '../../../core/api/secret-folder';
import { StackJobs } from '../../../core/api/stack-jobs';
import { StackService } from '../../../core/api/stack.service';
import { AuthService } from '../../../core/auth/auth.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { showFieldErrors } from '../../../shared/field-errors/field-errors';
import type { LeaveGuarded } from '../../../shared/leave-dialog/leave.guard';
import { PullHost } from '../../containers/pull/pull-host';
import { EnvFileHint } from '../shared/env-file-hint';
import { stackErrorBody, stackErrorCode, stackRetrySeconds } from '../shared/stack-errors';
import { stackRemoveErrorText } from '../shared/stack-remove-errors';
import { injectStackFindingText } from '../shared/stack-finding-text';
import type { StackJobPlan } from '../shared/stack-job-plan';
import { StackJob } from '../stack-job/stack-job';
import { StackJobPoller } from '../stack-job/stack-job-poller';
import type { StackUpdateStarted } from '../stack-update/stack-update-dialog';
import { StackUpdateEntry } from '../stack-update/stack-update-entry';
import { StackPullChain } from '../stack-pull-chain/stack-pull-chain';
import type { StackPreviewOutcome } from '../stack-preview-dialog/stack-preview-dialog';
import { KnownNames, stackNameIssue } from './stack-name';
import { findServiceLine, indentEdit, lineRange, Position, positionAt, scaffoldYaml } from '../compose/shared/yaml-text';

/** Seitenzustand: Laden, bereit oder einer der Fehlerzustände ohne Formular. */
type Phase = 'loading' | 'ready' | 'job' | 'notFound' | 'elevation' | 'loadError';
/** Herkunft der angezeigten Befunde (stack-ui.md §5.5). */
type FindingSource = 'save' | 'check' | 'error';
type Action = 'save' | 'prepare' | 'check' | 'preview' | 'refresh' | 'discard' | 'remove';

interface PreviewAttempt {
  revision: string;
  waitSeconds: number;
  profiles: string[];
  previousRefs?: ReadonlySet<string>;
}

interface PendingPull {
  attempt: PreviewAttempt;
  refs: ReadonlySet<string>;
  editVersion: number;
}

/** Befunde, die nur Hinweise sind (stack-ui-copy.md §8, Spec §14). */
const NOTE_CODES: ReadonlySet<string> = new Set(['version_obsolete', 'network_external_create']);
/** Fehlercodes, deren Befunde den Entwurf blockieren (Rahmen `--bad`, Fokus auf die Überschrift). */
const FINDING_ERRORS: ReadonlySet<string> = new Set(['yaml_invalid', 'stack_invalid', 'policy_violation']);
/** Zuerst angezeigte Befunde, danach „Alle n anzeigen“. */
export const FINDINGS_PAGE = 50;
const MODIFIERS: ReadonlySet<string> = new Set(['Shift', 'Control', 'Alt', 'Meta', 'AltGraph', 'CapsLock']);

/** Metadaten des Entwurfs **ohne** YAML (der Text liegt nur in `text`). */
interface DraftMeta {
  revision: string;
  savedAt: string;
  savedBy: string;
  deployed: StackDetail['deployed'];
  imported: boolean;
  availableProfiles: string[];
  draftDiffersFromDeployed: boolean;
  broken: boolean;
  hasDraft: boolean;
  lastOutcome: StackDetail['lastOutcome'];
}

/** Eine `aria-live`-Region je Seite (Muster `EditLiveRegion`): gleiche Texte werden erneut angesagt. */
class LiveRegion {
  readonly message = signal('');
  private flip = false;
  announce(text: string) {
    this.flip = !this.flip;
    this.message.set(this.flip ? text : `${text} `);
  }
}

/**
 * Stack-Editor `/stacks/:name` und Neuanlage `/stacks/new` (Routendaten `mode: 'create'`),
 * docs/specs/stack-ui.md §4–§5. Natives Textfeld mit Tab-Einrückung, Esc-dann-Tab-Ausweg, Zeile:Spalte,
 * Speichern (`baseRevision`, Konflikt), Prüfen und Befundliste.
 *
 * **E5:** Der YAML-Text lebt nur in Signalen dieser Komponente. Kein Storage, keine URL, kein
 * `history.state`, kein Titel, kein Root-Service. Beim Zerstören werden Signal und Textfeld geleert.
 *
 * Vorschau und Fortschritt einer Bereitstellung sind Teil derselben Seite (§7–§8).
 */
@Component({
  imports: [EnvFileHint, DatePipe, FormField, MatButton, MatCheckbox, RouterLink, StackJob, StackPullChain, StackUpdateEntry],
  providers: [PullHost],
  host: { class: 'stack-page', '(window:beforeunload)': 'onBeforeUnload($event)' },
  templateUrl: './stack-editor.html',
  styleUrls: ['./stack-editor.scss', './stack-editor-text.scss'],
})
export class StackEditor implements OnInit, LeaveGuarded {
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly api = inject(StackService);
  private readonly auth = inject(AuthService);
  private readonly jobs = inject(StackJobs);
  private readonly destroyRef = inject(DestroyRef);
  private readonly injector = inject(Injector);
  private readonly document = inject(DOCUMENT);
  protected readonly locale = inject(LocaleService);

  protected readonly create = this.route.snapshot.data['mode'] === 'create';
  /** Name aus der Route (nur im Bearbeiten-Modus). */
  private readonly routeName: string = this.create ? '' : (this.route.snapshot.paramMap.get('name') ?? '');
  private readonly user = this.auth.user();
  protected readonly live = new LiveRegion();
  private readonly textarea = viewChild<ElementRef<HTMLTextAreaElement>>('yaml');
  private readonly nameInput = viewChild<ElementRef<HTMLInputElement>>('nameInput');

  protected readonly phase = signal<Phase>(this.create ? 'ready' : 'loading');
  protected readonly meta = signal<DraftMeta | null>(null);
  protected readonly availableProfiles = computed(() => this.meta()?.availableProfiles ?? []);
  protected readonly selectedProfiles = linkedSignal<string[], string[]>({
    source: this.availableProfiles,
    computation: (profiles, previous) => previous?.value.filter(profile => profiles.includes(profile)) ?? [],
  });

  // ── Text (E5: nur hier) ──
  private readonly scaffold = scaffoldYaml(this.locale.t('stacks.new.scaffoldComment'));
  /** Aktueller Text des Felds. */
  protected readonly text = signal(this.create ? this.scaffold : '');
  /** Wert fürs `[value]`-Binding; ändert sich nur beim Laden, nie beim Tippen (Einfügemarke bleibt). */
  protected readonly loadedText = signal(this.text());
  /** Zuletzt gespeicherter bzw. geladener Text (Vergleich für „ungespeichert“). */
  private readonly savedText = signal(this.text());
  protected readonly caret = signal<Position>({ line: 1, column: 1 });
  protected readonly bytes = computed(() => utf8Length(this.text()));
  protected readonly tooLarge = computed(() => this.bytes() > STACK_YAML_MAX_BYTES);
  protected readonly sizeKiB = computed(() => (Math.ceil(this.bytes() / 102.4) / 10).toLocaleString('de-DE', { maximumFractionDigits: 1 }));
  /** Esc gedrückt: die nächste Tab-Taste verlässt das Feld (stack-ui.md §5.3, D-6). */
  protected readonly tabEscape = signal(false);

  // ── Projektordner (stack-env-folders.md §4) ──
  private readonly directoryModel = signal({ path: '' });
  protected readonly directoryForm = form(this.directoryModel);
  protected readonly directory = computed(() => this.directoryModel().path);
  private readonly savedDirectory = signal('');
  /** Nur für den Vorschlag: lädt still, und nur solange kein Ordner gespeichert ist. */
  private readonly folders = secretFoldersResource(
    () => (this.phase() === 'ready' && this.auth.elevated() && !this.savedDirectory() ? this.auth.user() : null));
  /** Elternordner der eigenen Freigaben plus Stack-Name; nichts davon gilt ohne Übernahme ins Feld. */
  protected readonly suggestions = computed(() => {
    const list = this.folders.hasValue() ? this.folders.value() : undefined;
    const name = this.stackName();
    if (!list?.home || this.directory() || !isStackName(name)) return [];
    const dirs = list.folders
      .filter((f) => f.own && f.state === 'active' && isSecretFolderPath(f.path))
      .map((f) => [list.home, ...f.path.split('/').slice(0, -1), name].join('/'));
    return [...new Set(dirs)].slice(0, 3);
  });

  // ── Name (nur Neuanlage) ──
  private readonly model = signal({ name: '' });
  private readonly known = signal<KnownNames | null>(null);
  /** Name, den der Server abgelehnt hat (`stack_exists`, `stack_name_foreign`), bis er geändert wird. */
  private readonly rejectedName = signal<{ name: string; message: string } | null>(null);
  protected readonly f = form(this.model, (p) => {
    validate(p.name, ({ value }) => {
      const name = value();
      const rejected = this.rejectedName();
      if (rejected && rejected.name === name) return { kind: 'server', message: rejected.message };
      return stackNameIssue(name, this.known());
    });
  });
  protected readonly nameErrors = showFieldErrors;
  protected readonly stackName = computed(() => (this.create ? this.model().name : this.routeName));
  protected readonly nameValid = computed(() => this.f.name().valid());

  // ── Befunde ──
  protected readonly findings = signal<StackFinding[]>([]);
  protected readonly findingsBlocking = signal(false);
  protected readonly outsideProject = computed(() => this.findings().some((f) => f.code === 'env_file_outside_project'));
  protected readonly findingsSource = signal<FindingSource | null>(null);
  /** Text zum Zeitpunkt der Befunde: weicht er ab, können Zeilen verschoben sein. */
  private readonly findingsBase = signal<string | null>(null);
  private readonly findingsDirectory = signal('');
  protected readonly findingsStale = computed(() => this.findingsBase() !== null
    && (this.findingsBase() !== this.text() || this.findingsDirectory() !== this.directory()));
  /** Befund am Feld, bis der Wert geändert wird. */
  protected readonly directoryInvalid = computed(() => this.findingsDirectory() === this.directory()
    && this.findings().some((f) => f.path === 'projectDirectory'));
  protected readonly showAllFindings = signal(false);
  protected readonly visibleFindings = computed(() =>
    this.showAllFindings() ? this.findings() : this.findings().slice(0, FINDINGS_PAGE));
  protected readonly findingErrors = computed(() => this.findings().filter((f) => !NOTE_CODES.has(f.code)).length);
  private readonly findingTexts = injectStackFindingText();
  protected readonly missingImages = signal<MissingImage[]>([]);
  protected readonly pullRequest = signal<PendingPull | null>(null);
  protected readonly pulling = signal(false);
  private editVersion = 0;

  // ── Bereitstellen ──
  private readonly waitModel = signal<{ seconds: number | null }>({ seconds: 30 });
  protected readonly options = form(this.waitModel, (p) => {
    const message = 'stacks.editor.waitInvalid';
    required(p.seconds, { message });
    min(p.seconds, 10, { message });
    max(p.seconds, 120, { message });
    validate(p.seconds, ({ value }) => {
      const seconds = value();
      return seconds !== null && !Number.isInteger(seconds) ? { kind: 'integer', message } : undefined;
    });
  });
  protected readonly job = signal<{ poller: StackJobPoller; plan: StackJobPlan | null } | null>(null);
  protected readonly budget = signal<{ estimated: number; allowed: number } | null>(null);
  protected readonly uncertain = signal(false);
  private readonly discardRefused = signal(false);
  protected readonly canDiscard = computed(() => {
    const meta = this.meta();
    // Eine Übernahme blockiert nicht (stack-remove.md §8); mit Containern antwortet der Server `stack_deployed`.
    return !this.create && !!meta?.hasDraft && !meta.deployed && !meta.broken && !this.discardRefused();
  });
  /** Alles, was Ressourcen haben kann: bereitgestellt, übernommen oder schon einmal ausgeführt. */
  protected readonly canRemove = computed(() => {
    const meta = this.meta();
    return !this.create && !!meta && !meta.broken && (!!meta.deployed || meta.imported || meta.lastOutcome !== '');
  });
  private dialogLifetime: AbortController | null = null;

  // ── Vorgang und Meldungen ──
  protected readonly pending = signal(false);
  protected readonly actionsBlocked = computed(() => this.pending() || this.pulling());
  protected readonly pendingAction = signal<Action | null>(null);
  protected readonly error = signal('');
  protected readonly conflict = signal(false);
  protected readonly yamlInvalid = signal(false);
  protected readonly statusText = signal('');
  protected readonly retry = createCountdown();
  private retryAction: (() => void) | null = null;
  protected readonly canRetry = signal(false);
  /** Bewusstes Verlassen (nach dem Anlegen): ohne Rückfrage. */
  private leaving = false;
  private asking: Promise<boolean> | null = null;

  protected readonly readOnly = computed(() =>
    this.pending() || this.phase() !== 'ready' || (this.meta()?.broken ?? false));
  protected readonly dirty = computed(() => {
    if (this.phase() !== 'ready') return false;
    if (this.create) return this.model().name !== '' || this.text() !== this.scaffold || this.directory() !== '';
    return this.text() !== this.savedText() || this.directory() !== this.savedDirectory();
  });

  /** Sperrgründe je Button (sichtbar in der Aktionsleiste, per `aria-describedby`). */
  protected readonly saveReason = computed(() => {
    if (this.meta()?.broken) return this.locale.t('stacks.editor.broken');
    if (this.tooLarge()) return this.locale.t('stackFindings.yaml_too_large');
    if (!this.create && !this.dirty()) return this.locale.t('stacks.editor.noChanges');
    return '';
  });
  protected readonly checkReason = computed(() => {
    if (this.meta()?.broken) return this.locale.t('stacks.editor.broken');
    if (this.tooLarge()) return this.locale.t('stackFindings.yaml_too_large');
    if (this.create && !this.nameValid()) return this.locale.t('stacks.new.nameFirst');
    return '';
  });
  protected readonly previewReason = computed(() => {
    if (this.meta()?.broken) return this.locale.t('stacks.editor.broken');
    if (this.tooLarge()) return this.locale.t('stackFindings.yaml_too_large');
    if (this.dirty()) return this.locale.t('stacks.editor.previewDisabled');
    if (!this.options.seconds().valid()) return this.locale.t('stacks.editor.waitInvalid');
    return '';
  });
  /** Gründe ohne Doppel: jeder Text erscheint einmal, Buttons verweisen auf dieselbe ID. */
  protected readonly reasons = computed(() => {
    const texts = [this.saveReason(), this.checkReason(), this.create ? '' : this.previewReason()].filter(Boolean);
    return [...new Set(texts)].map((text, i) => ({ id: `stack-reason-${i}`, text }));
  });

  protected readonly heading = computed(() => (this.create ? this.locale.t('stacks.new.title') : this.routeName));

  constructor() {
    // Benutzerwechsel bzw. Abmeldung: nichts vom Entwurf bleibt sichtbar (E5).
    effect(() => {
      if (this.auth.user() === this.user) return;
      untracked(() => {
        this.dialogLifetime?.abort();
        this.job()?.poller.stop();
        this.job.set(null);
        this.clearText();
        this.pullRequest.set(null);
        this.pulling.set(false);
        this.findings.set([]);
        this.meta.set(null);
        if (this.auth.user()) void this.router.navigateByUrl('/stacks');
      });
    });
    effect(() => {
      const poller = this.job()?.poller;
      const state = poller?.state();
      if (poller && (state === 'done' || state === 'lost')) {
        untracked(() => this.forgetJob(poller));
      }
    });
    // Titel enthält nie YAML, nur den geprüften Namen.
    const title = inject(Title);
    const previous = title.getTitle();
    effect(() => {
      const page = this.create ? this.locale.t('stacks.new.title')
        : this.locale.format('stacks.editor.title', { name: isStackName(this.routeName) ? this.routeName : '' });
      title.setTitle(this.locale.format('stacks.docTitle', { title: page }));
    });
    this.destroyRef.onDestroy(() => {
      this.dialogLifetime?.abort();
      title.setTitle(previous);
      this.clearText();
    });
    const onSelection = () => {
      if (this.document.activeElement === this.textarea()?.nativeElement) this.updateCaret();
    };
    this.document.addEventListener('selectionchange', onSelection);
    this.destroyRef.onDestroy(() => this.document.removeEventListener('selectionchange', onSelection));
  }

  async ngOnInit() {
    if (this.create) {
      this.focusAfterRender('#stack-name');
      // Vorprüfung „gibt es schon“ bzw. „fremdes Projekt“; scheitert das Laden, entscheidet der Server.
      try {
        const list = await this.api.list();
        if (this.destroyRef.destroyed) return;
        this.known.set({ stacks: new Set(list.stacks.map((s) => s.name)), foreign: new Set(list.unmanagedProjects) });
      } catch { /* ohne Vorprüfung */ }
      return;
    }
    if (!isStackName(this.routeName)) {
      // Ungültiger Name: Fehlerzustand ohne Anfrage (Muster CONTAINER_REF).
      this.phase.set('notFound');
      this.focusAfterRender('#stack-heading');
      return;
    }
    const jobId = this.jobs.get(this.routeName);
    if (jobId) {
      const kind = this.jobs.kind(jobId);
      this.startJob(jobId, kind ? { order: [], actions: {}, compat: [], [kind]: true } : null);
      return;
    }
    const nav = untracked(() => this.router.currentNavigation())?.extras.state;
    await this.load(true, nav?.['created'] === true ? nav['findings'] : undefined);
  }

  // ── Laden ──

  /**
   * `GET …/{name}`. Ohne Verwaltungszugriff öffnet der Interceptor den Erhöhungsdialog; bei Abbruch
   * zeigt die Seite einen Zustand mit „Verwaltungszugriff anfordern“ (kein automatischer Loop).
   */
  private async load(first: boolean, createdFindings?: unknown) {
    this.phase.set('loading');
    this.pending.set(true);
    this.error.set('');
    this.conflict.set(false);
    let detail: StackDetail;
    try {
      detail = await this.api.get(this.routeName);
    } catch (e) {
      if (!this.current()) return;
      const code = stackErrorCode(e);
      if (code === 'stack_not_found') this.phase.set('notFound');
      else if (code === 'elevation_required') this.phase.set('elevation');
      else {
        this.phase.set('loadError');
        this.error.set(this.locale.errorText(e));
      }
      this.focusAfterRender('#stack-heading');
      return;
    } finally {
      this.pending.set(false);
    }
    if (!this.current()) return;
    const yaml = detail.draft?.yaml ?? '';
    this.updateMeta(detail);
    this.setText(yaml);
    this.savedText.set(yaml);
    this.directoryModel.set({ path: detail.projectDirectory ?? '' });
    this.savedDirectory.set(detail.projectDirectory ?? '');
    this.phase.set('ready');
    if (detail.state === 'broken') this.error.set(this.locale.t('errors.stack_storage_invalid'));

    if (!first) {
      this.focusAfterRender('#stack-heading');
      return;
    }
    // Befunde aus dem Anlegen (Router-State, geprüft: nur Codes, Pfade, Zahlen – nie YAML).
    const created = createdFindings !== undefined;
    if (created) {
      const findings = parseFindings(createdFindings) ?? [];
      this.setFindings(findings, 'save', false);
    }
    const service = this.route.snapshot.queryParamMap.get('service');
    afterNextRender(() => {
      if (!this.current()) return;
      const line = service && SERVICE_NAME.test(service) ? findServiceLine(this.text(), service) : 0;
      if (line) {
        this.goToLine(line, 1);
        this.live.announce(this.locale.format('stacks.integration.editorOpened', { service: service! }));
      } else {
        this.focus('#stack-heading');
        this.live.announce(created ? this.locale.format('stacks.new.created', { name: this.routeName }) : this.routeName);
        if (service && SERVICE_NAME.test(service)) this.statusText.set(this.locale.format('stacks.editor.serviceNotFound', { service }));
      }
      // Parameter entfernen, damit Neuladen nicht erneut springt (enthält nur den Dienstnamen).
      if (service !== null) void this.router.navigate([], { relativeTo: this.route, queryParams: {}, replaceUrl: true });
    }, { injector: this.injector });
  }

  private updateMeta(detail: StackDetail) {
    this.meta.set({
      revision: detail.draft?.revision ?? '',
      savedAt: detail.draft?.savedAt ?? '',
      savedBy: detail.draft?.savedBy ?? '',
      deployed: detail.deployed,
      imported: detail.imported === true,
      availableProfiles: detail.availableProfiles ?? [],
      draftDiffersFromDeployed: detail.draftDiffersFromDeployed,
      broken: detail.state === 'broken',
      hasDraft: !!detail.draft,
      lastOutcome: detail.lastOutcome,
    });
  }

  protected async requestElevation() {
    if (await this.auth.requestElevation()) await this.load(true);
  }

  /** „Neu laden“ nach `stack_revision_conflict`; bei ungespeichertem Text vorher die Rückfrage. */
  protected async reloadDraft() {
    if (this.dirty() && !(await this.askLeave())) return;
    this.findings.set([]);
    this.findingsBase.set(null);
    await this.load(false);
  }

  /** „Meine Fassung kopieren“: nur auf Klick, direkt in die Zwischenablage (kein Speicher der App). */
  protected async copyText() {
    try {
      await navigator.clipboard.writeText(this.text());
      this.live.announce(this.locale.t('stacks.conflict.copied'));
    } catch {
      this.live.announce(this.locale.t('errors.unknown'));
    }
  }

  // ── Speichern und Prüfen ──

  protected async save() {
    if (this.actionsBlocked()) return;
    if (this.saveReason()) {
      this.live.announce(this.saveReason());
      return;
    }
    if (this.create) {
      this.f.name().markAsTouched();
      if (!this.nameValid()) {
        this.focus('#stack-name');
        return;
      }
    }
    const name = this.stackName();
    const yaml = this.text();
    const base = this.create ? '' : (this.meta()?.revision ?? '');
    const directory = this.directory();
    this.retryAction = () => void this.save();
    await this.run('save', async () => {
      const result = await this.api.save(name, yaml, base, directory);
      if (!this.current()) return;
      if (this.create) {
        this.leaving = true;
        // Nur Befunde (ohne Werte, ST-27) im Router-State – der YAML-Text nie (D-11).
        await this.router.navigate(['/stacks', name], { replaceUrl: true, state: { created: true, findings: result.findings } });
        return;
      }
      this.savedText.set(yaml);
      this.savedDirectory.set(directory);
      this.meta.update((m) => m && {
        ...m, revision: result.revision, savedAt: new Date().toISOString(), savedBy: this.auth.user() ?? '',
        availableProfiles: result.availableProfiles ?? [],
      });
      this.yamlInvalid.set(false);
      this.setFindings(result.findings, 'save', false, yaml, directory);
      const n = result.findings.length;
      this.live.announce(n
        ? this.locale.format(`stacks.editor.savedWithFindings.${n === 1 ? 'one' : 'other'}`, { n })
        : this.locale.t('stacks.editor.saved'));
    });
  }

  protected async prepareCompose() {
    if (this.actionsBlocked() || this.readOnly() || (this.create && !this.nameValid())) return;
    const name = this.stackName();
    const initialYaml = this.text();
    this.retryAction = () => void this.prepareCompose();
    await this.run('prepare', async () => {
      const { openStackPreparation } = await import('../stack-import-dialog/stack-import-dialog');
      if (!this.current()) return;
      const lifetime = new AbortController();
      this.dialogLifetime = lifetime;
      try {
        const prepared = await openStackPreparation(this.injector, name, initialYaml, lifetime.signal);
        if (prepared === 'folders') {
          if (this.current()) void this.showSecretFolders();
          return;
        }
        if (!prepared || !this.current() || this.stackName() !== name) return;
        this.editVersion++;
        this.setText(prepared.yaml);
        this.yamlInvalid.set(false);
        this.setFindings(prepared.findings, 'check', false, prepared.yaml);
        this.statusText.set(this.locale.t('stacks.import.editorReady'));
        this.focusAfterRender('#stack-yaml');
      } finally {
        this.dialogLifetime = null;
      }
    });
  }

  /** Die Verlassen-Rückfrage schützt ungespeicherte Änderungen. */
  protected showSecretFolders() {
    return this.router.navigate(['/stacks'], { state: { secretFolders: true } });
  }

  protected selectProfile(profile: string, checked: boolean) {
    this.selectedProfiles.update(profiles => checked
      ? [...new Set([...profiles, profile])]
      : profiles.filter(value => value !== profile));
  }

  protected async check() {
    if (this.actionsBlocked()) return;
    if (this.checkReason()) {
      this.live.announce(this.checkReason());
      return;
    }
    const yaml = this.text();
    const directory = this.directory();
    this.retryAction = () => void this.check();
    await this.run('check', async () => {
      const result = await this.api.validate(this.stackName(), yaml, directory);
      if (!this.current()) return;
      this.setFindings(result.findings, 'check', !result.valid, yaml, directory);
      this.missingImages.set(result.missingImages);
      if (result.valid && !result.findings.length) {
        this.statusText.set(this.locale.t('stacks.editor.validOk'));
        this.live.announce(this.locale.t('stacks.editor.validOk'));
      } else if (!result.valid) {
        this.focusAfterRender('#stack-findings-title');
      }
    });
  }

  protected async discardDraft() {
    const revision = this.meta()?.revision;
    if (this.actionsBlocked() || !this.canDiscard() || !revision) return;
    this.retryAction = () => void this.discardDraft();
    await this.run('discard', async () => {
      const [preview, { openStackDiscard }] = await Promise.all([
        this.api.discardPreview(this.routeName),
        import('../stack-discard-dialog/stack-discard-dialog'),
      ]);
      if (!this.current()) return;
      const lifetime = new AbortController();
      this.dialogLifetime = lifetime;
      try {
        const outcome = await openStackDiscard(this.injector, { preview, revision }, lifetime.signal);
        if (!this.current()) return;
        if (outcome === 'deployed') await this.refreshAfterDiscard();
        if (outcome === 'discarded') {
          this.leaving = true;
          this.clearText();
          this.meta.set(null);
          this.phase.set('notFound');
          await this.router.navigate(['/stacks'], { state: { discarded: this.routeName } });
        }
      } finally {
        this.dialogLifetime = null;
      }
    });
  }

  private async refreshAfterDiscard() {
    this.discardRefused.set(true);
    this.error.set(this.locale.t('errors.stack_deployed'));
    this.focusAfterRender('#stack-error');
    const detail = await this.api.get(this.routeName);
    if (!this.current()) return;
    this.meta.update(meta => meta ? { ...meta, deployed: detail.deployed } : null);
  }

  // ── Entfernen ──

  protected async removeStack() {
    if (this.actionsBlocked() || this.job() || !this.canRemove()) return;
    this.retryAction = () => void this.removeStack();
    await this.run('remove', async () => {
      const [preview, { openStackRemove }] = await Promise.all([
        this.api.removePreview(this.routeName, false).catch((error: unknown) => {
          // Ohne Volume-Löschung nichts zu tun: Der Dialog zeigt das und bietet die Wahl trotzdem an.
          if (stackErrorCode(error) === 'no_changes') return null;
          throw error;
        }),
        import('../stack-remove-dialog/stack-remove-dialog'),
      ]);
      if (!this.current()) return;
      const lifetime = new AbortController();
      this.dialogLifetime = lifetime;
      try {
        const outcome = await openStackRemove(this.injector, { name: this.routeName, preview }, lifetime.signal);
        if (!this.current()) return;
        if (outcome.kind === 'started') {
          this.loadedText.set(this.text());
          this.jobs.set(this.routeName, outcome.jobId, 'remove');
          this.startJob(outcome.jobId, { order: [], actions: {}, compat: [], remove: true });
        } else if (outcome.kind === 'uncertain') {
          this.uncertain.set(true);
          this.error.set(this.locale.t('stacks.remove.uncertain'));
          this.focusAfterRender('#stack-error');
        }
      } finally {
        this.dialogLifetime = null;
      }
    });
  }

  // ── Vorschau und Fortschritt ──

  protected async preview(afterPull?: PreviewAttempt) {
    const revision = this.meta()?.revision;
    const waitSeconds = afterPull?.waitSeconds ?? this.waitModel().seconds;
    if (this.actionsBlocked() || this.job() || !revision || waitSeconds === null) return;
    if (afterPull ? this.dirty() || revision !== afterPull.revision : this.previewReason()) return;
    const profiles = afterPull?.profiles ?? this.selectedProfiles();
    const attempt: PreviewAttempt = { revision, waitSeconds, profiles, previousRefs: afterPull?.previousRefs };

    this.retryAction = () => void this.preview();
    await this.run('preview', async () => {
      const [preview, { openStackPreview }] = await Promise.all([
        this.api.preview(this.routeName, { revision, waitSeconds, keepBackup: false, profiles }),
        import('../stack-preview-dialog/stack-preview-dialog'),
      ]);
      if (!this.current()) return;
      const lifetime = new AbortController();
      this.dialogLifetime = lifetime;
      try {
        const outcome = await openStackPreview(this.injector, { name: this.routeName, revision, waitSeconds, preview }, lifetime.signal);
        if (this.current()) this.handlePreviewOutcome(outcome, attempt);
      } finally {
        this.dialogLifetime = null;
      }
    }, attempt);
  }

  private handlePreviewOutcome(outcome: StackPreviewOutcome, attempt: PreviewAttempt) {
    switch (outcome.kind) {
      case 'started':
        this.loadedText.set(this.text());
        this.jobs.set(this.routeName, outcome.jobId);
        this.startJob(outcome.jobId, outcome.plan);
        break;
      case 'conflict':
        this.showConflict();
        this.focusAfterRender('#stack-error');
        break;
      case 'budget':
        this.showBudget(outcome.estimated, outcome.budget);
        break;
      case 'imageMissing':
        this.showMissingImages(outcome.images, attempt);
        break;
      case 'findings':
        this.showFindingsError(outcome.code, outcome.findings, 'preview');
        break;
      case 'uncertain':
        this.uncertain.set(true);
        this.error.set(this.locale.t('stacks.job.applyUncertain'));
        this.focusAfterRender('#stack-error');
        break;
    }
  }

  private showBudget(estimated: unknown, allowed: unknown) {
    const minutes = (value: unknown) =>
      typeof value === 'number' && Number.isSafeInteger(value) && value >= 0 ? Math.ceil(value / 60) : null;
    const duration = minutes(estimated);
    const limit = minutes(allowed);
    if (duration !== null && limit !== null) this.budget.set({ estimated: duration, allowed: limit });
    else this.error.set(this.locale.t('errors.stack_budget_exceeded'));
    this.focusAfterRender('#stack-error');
  }

  protected focusWait() {
    this.focus('#stack-wait');
  }

  private showMissingImages(images: MissingImage[], attempt?: PreviewAttempt) {
    if (!images.length) {
      this.error.set(this.locale.t('errors.image_missing'));
      this.focusAfterRender('#stack-error');
      return;
    }
    const refs = new Set(images.map(image => image.ref));
    const previous = attempt?.previousRefs;
    if (previous && refs.size === previous.size && [...refs].every(ref => previous.has(ref))) {
      this.error.set(this.locale.t('stacks.images.stillMissing'));
      this.focusAfterRender('#stack-error');
      return;
    }
    this.missingImages.set(images);
    if (attempt) this.pullRequest.set({ attempt, refs, editVersion: this.editVersion });
    else this.focusAfterRender('#stack-images-title');
  }

  protected async onPullCompleted() {
    const request = this.pullRequest();
    if (!request || !this.current()) return;
    if (request.editVersion !== this.editVersion || this.dirty() || this.meta()?.revision !== request.attempt.revision) {
      this.pullRequest.set(null);
      this.missingImages.set([]);
      this.statusText.set(this.locale.t('stacks.editor.previewDisabled'));
      this.live.announce(this.locale.t('stacks.editor.previewDisabled'));
      return;
    }
    await this.preview({ ...request.attempt, previousRefs: request.refs });
  }

  /** Der Dialog hat den Job schon in `StackJobs` vermerkt. */
  protected onUpdateStarted(started: StackUpdateStarted) {
    this.loadedText.set(this.text());
    this.startJob(started.jobId, started.plan);
  }

  private startJob(jobId: string, plan: StackJobPlan | null) {
    const poller = runInInjectionContext(this.injector, () => new StackJobPoller(jobId));
    this.job.set({ poller, plan });
    this.phase.set('job');
  }

  private forgetJob(poller: StackJobPoller) {
    if (this.jobs.get(this.routeName) === poller.jobId) this.jobs.clear(this.routeName);
  }

  protected async closeJob() {
    const poller = this.job()?.poller;
    if (!poller || poller.running()) return;
    this.forgetJob(poller);
    this.job.set(null);
    const previous = this.meta();
    if (!previous) {
      await this.load(true);
      return;
    }

    this.phase.set('ready');
    this.retryAction = () => void this.refreshAfterJob(previous.revision);
    await this.refreshAfterJob(previous.revision);
  }

  private async refreshAfterJob(revision: string) {
    await this.run('refresh', async () => {
      const detail = await this.api.get(this.routeName);
      if (!this.current()) return;
      if (revision !== (detail.draft?.revision ?? '')) {
        this.showConflict();
        this.focusAfterRender('#stack-error');
        return;
      }
      this.updateMeta(detail);
      this.focusAfterRender('#stack-heading');
    });
  }

  private showConflict() {
    this.conflict.set(true);
    this.error.set(this.locale.t('errors.stack_revision_conflict'));
  }

  protected retryNow() {
    if (this.retry.seconds() > 0) return;
    this.retryAction?.();
  }

  private async run(action: Action, task: () => Promise<void>, attempt?: PreviewAttempt) {
    this.pending.set(true);
    this.pendingAction.set(action);
    this.error.set('');
    this.conflict.set(false);
    this.canRetry.set(false);
    this.budget.set(null);
    this.uncertain.set(false);
    this.statusText.set('');
    this.missingImages.set([]);
    this.pullRequest.set(null);
    try {
      await task();
    } catch (e) {
      if (this.current()) await this.showError(e, action, attempt);
    } finally {
      this.pending.set(false);
      this.pendingAction.set(null);
    }
  }

  private async showError(e: unknown, action: Action, attempt?: PreviewAttempt) {
    const body = stackErrorBody(e);
    const code = stackErrorCode(e);
    if (action === 'remove') {
      this.error.set(stackRemoveErrorText(this.locale, e));
      if (code === 'busy' || code === 'rate_limited' || code === 'too_many_confirmations') {
        this.retry.start(stackRetrySeconds(e));
        this.canRetry.set(true);
      }
      this.focusAfterRender('#stack-error');
      return;
    }
    if (FINDING_ERRORS.has(code)) {
      this.showFindingsError(code, parseFindings(body['findings'] ?? []) ?? [], action);
      return;
    }
    if (action === 'discard' && code === 'stack_deployed') {
      await this.refreshAfterDiscard().catch(error => {
        if (this.current()) this.error.set(this.locale.errorText(error));
      });
      return;
    }
    if (action === 'preview') {
      if (code === 'no_changes') {
        this.statusText.set(this.locale.t('stacks.editor.noChangesDeploy'));
        return;
      }
      if (code === 'image_missing') {
        this.showMissingImages(parseMissingImages(body['missingImages'] ?? []) ?? [], attempt);
        return;
      }
      if (code === 'stack_budget_exceeded') {
        this.showBudget(body['estimatedSeconds'], body['budgetSeconds']);
        return;
      }
    }
    if (this.create && (code === 'stack_exists' || code === 'stack_name_foreign')) {
      this.rejectedName.set({ name: this.model().name, message: `errors.${code}` });
      this.f.name().markAsTouched();
      this.focusAfterRender('#stack-name');
      return;
    }
    if (code === 'stack_revision_conflict') this.showConflict();
    else if (code === 'stack_service_state' && typeof body['service'] === 'string' && SERVICE_NAME.test(body['service'])) {
      const state = typeof body['state'] === 'string' && /^[a-z]+$/.test(body['state']) && this.locale.has(`stacks.state.${body['state']}`)
        ? this.locale.t(`stacks.state.${body['state']}`) : this.locale.t('stacks.job.lastState.unknown');
      this.error.set(this.locale.format('errors.stack_service_state', { service: body['service'], state }));
    } else {
      this.error.set(this.locale.errorText(e));
    }
    if (code === 'busy' || code === 'rate_limited') {
      this.retry.start(stackRetrySeconds(e));
      this.canRetry.set(true);
    }
    this.focusAfterRender('#stack-error');
  }

  private showFindingsError(code: string, findings: StackFinding[], action: Action) {
    this.setFindings(findings, 'error', true);
    this.yamlInvalid.set(code === 'yaml_invalid' && action === 'save');
    this.error.set(code === 'yaml_invalid'
      ? `${this.locale.t('errors.yaml_invalid')} ${this.locale.t('stacks.editor.yamlInvalidHint')}` : this.locale.t(`errors.${code}`));
    this.focusAfterRender(findings.length ? '#stack-findings-title' : '#stack-error');
  }

  // ── Befunde ──

  private setFindings(
    findings: StackFinding[], source: FindingSource, blocking: boolean, base: string | null = this.text(), directory = this.directory(),
  ) {
    this.findingsDirectory.set(directory);
    this.findings.set(findings);
    this.findingsSource.set(findings.length ? source : null);
    this.findingsBlocking.set(blocking && findings.some((f) => !NOTE_CODES.has(f.code)));
    this.findingsBase.set(findings.length ? base : null);
    this.showAllFindings.set(false);
    this.findingTexts.load(findings);
  }

  protected findingText(f: StackFinding): string {
    return this.findingTexts.text(f);
  }

  protected isNote(f: StackFinding): boolean {
    return NOTE_CODES.has(f.code);
  }

  /** Befund angeklickt: Auswahl von der Spalte bis zum Zeilenende, Fokus ins Textfeld. */
  protected goToLine(line: number, column: number) {
    const el = this.textarea()?.nativeElement;
    if (!el || line < 1) return;
    const { start, end } = lineRange(el.value, line);
    const from = Math.min(start + Math.max(column - 1, 0), end);
    el.focus();
    el.setSelectionRange(from, end);
    const style = getComputedStyle(el);
    const lineHeight = parseFloat(style.lineHeight) || 20;
    el.scrollTop = Math.max(0, (line - 1) * lineHeight - el.clientHeight / 3);
    const charWidth = (parseFloat(style.fontSize) || 14) * 0.6;
    const x = (column - 1) * charWidth;
    el.scrollLeft = x > el.clientWidth - 4 * charWidth ? Math.max(0, x - el.clientWidth / 3) : 0;
    this.tabEscape.set(false);
    this.updateCaret();
  }

  // ── Projektordner ──

  /** Nur auf Klick; bis zum Speichern zählt der Wert als ungespeichert. */
  protected useSuggestion(path: string) {
    this.editVersion++;
    this.directoryModel.set({ path });
    this.focusAfterRender('#stack-directory');
  }

  protected onDirectoryInput() {
    this.editVersion++;
  }

  // ── Textfeld ──

  protected onInput(event: Event) {
    const value = (event.target as HTMLTextAreaElement).value;
    if (value !== this.text()) this.editVersion++;
    this.text.set(value);
    this.yamlInvalid.set(false);
    this.updateCaret();
  }

  /** Tab/Umschalt+Tab rücken ein bzw. aus, Esc erlaubt einmal das Verlassen per Tab, Strg/Cmd+S speichert. */
  protected onKeydown(event: KeyboardEvent) {
    const mod = event.ctrlKey || event.metaKey;
    if (mod && !event.altKey && !event.shiftKey && event.key.toLowerCase() === 's') {
      event.preventDefault();
      void this.save();
      return;
    }
    if (event.key === 'Escape') {
      if (!this.tabEscape()) {
        this.tabEscape.set(true);
        this.live.announce(this.locale.t('stacks.editor.tabEscapes'));
      }
      return;
    }
    if (event.key === 'Tab') {
      // Ausweg (Esc, dann Tab) bzw. schreibgeschützt: Browser bewegt den Fokus (keine Tastaturfalle).
      if (this.tabEscape() || mod || event.altKey || this.readOnly()) {
        this.tabEscape.set(false);
        return;
      }
      event.preventDefault();
      this.indent(event.shiftKey);
      return;
    }
    if (!MODIFIERS.has(event.key)) this.tabEscape.set(false);
  }

  protected endTabEscape() {
    this.tabEscape.set(false);
  }

  protected updateCaret() {
    const el = this.textarea()?.nativeElement;
    if (!el) return;
    this.caret.set(positionAt(el.value, el.selectionDirection === 'backward' ? el.selectionStart : el.selectionEnd));
  }

  private indent(outdent: boolean) {
    const el = this.textarea()?.nativeElement;
    if (!el) return;
    const edit = indentEdit(el.value, el.selectionStart, el.selectionEnd, outdent);
    if (!edit) return;
    const expected = el.value.slice(0, edit.start) + edit.text + el.value.slice(edit.end);
    el.setSelectionRange(edit.start, edit.end);
    // execCommand erhält die Rückgängig-Historie; Rückfall setRangeText + input-Ereignis.
    let done = false;
    try {
      done = typeof this.document.execCommand === 'function' && this.document.execCommand('insertText', false, edit.text);
    } catch { /* nicht unterstützt */ }
    if (!done) el.setRangeText(edit.text, edit.start, edit.end);
    else if (el.value !== expected) el.value = expected;
    if (!done || this.text() !== expected) el.dispatchEvent(new Event('input', { bubbles: true }));
    el.setSelectionRange(edit.selectionStart, edit.selectionEnd);
    this.updateCaret();
  }

  private setText(value: string) {
    this.text.set(value);
    this.loadedText.set(value);
    const el = this.textarea()?.nativeElement;
    if (el) el.value = value;
  }

  private clearText() {
    this.text.set('');
    this.loadedText.set('');
    this.savedText.set('');
    this.directoryModel.set({ path: '' });
    this.savedDirectory.set('');
    this.findingsBase.set(null);
    const el = this.textarea()?.nativeElement;
    if (el) el.value = '';
  }

  // ── Verlassen ──

  /** CanDeactivate (`confirmLeave`): ungespeicherter Text → Rückfrage; beim Verlassen ist der Text weg (E5). */
  canLeave(nextUrl: string): boolean | Promise<boolean> {
    if (this.leaving || this.auth.user() !== this.user || !this.auth.user() || nextUrl.startsWith('/login')) return true;
    if (this.job()?.poller.running()) return this.askLeave('job');
    if (this.pending()) return this.askLeave('pending');
    if (this.pulling()) return this.askLeave('pull');
    if (!this.dirty()) return true;
    return this.askLeave();
  }

  private askLeave(reason: 'dirty' | 'pending' | 'job' | 'pull' = 'dirty'): Promise<boolean> {
    if (this.asking) return Promise.resolve(false);
    this.asking = (async () => {
      try {
        const { openLeaveDialog } = await import('../../../shared/leave-dialog/leave-dialog');
        return await openLeaveDialog(this.injector, {
          title: this.locale.t(reason === 'dirty' ? 'stacks.leave.title' : 'edit.leave.runningTitle'),
          body: reason === 'job' ? this.locale.format('stacks.leave.runningBody', { name: this.routeName })
            : this.locale.t(reason === 'pending' ? 'stacks.leave.pendingBody' : reason === 'pull' ? 'stacks.leave.pullBody' : 'stacks.leave.body'),
          stayLabel: this.locale.t(reason === 'dirty' ? 'stacks.leave.stay' : 'edit.leave.runningStay'),
          leaveLabel: this.locale.t(reason === 'dirty' ? 'stacks.leave.discard' : 'edit.leave.runningLeave'),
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

  /** Neu laden oder Tab schließen: Browser fragt selbst (eigener Text ist dort nicht möglich). */
  protected onBeforeUnload(event: BeforeUnloadEvent) {
    if (!this.leaving && (this.dirty() || this.actionsBlocked() || this.job()?.poller.running())) event.preventDefault();
  }

  // ── Hilfen ──

  /** ID der sichtbaren Zeile mit dem Sperrgrund (`aria-describedby`), sonst `null`. */
  protected reasonId(text: string): string | null {
    return text ? (this.reasons().find((r) => r.text === text)?.id ?? null) : null;
  }

  protected outcomeText(outcome: string): string {
    return this.locale.format('stacks.list.lastOutcome', { outcome: this.locale.t(`stacks.outcome.${outcome}`) });
  }

  /** Kurzform der Revision (8 Zeichen); die volle steht im `title` und als Screenreader-Text. */
  protected shortRevision(revision: string): string {
    return revision.slice(0, 8);
  }

  protected plural(base: string, n: number): string {
    return this.locale.format(`${base}.${n === 1 ? 'one' : 'other'}`, { n });
  }

  /** Antwort gehört noch zu dieser Seite und diesem Benutzer. */
  private current(): boolean {
    return !this.destroyRef.destroyed && this.auth.user() === this.user;
  }

  private focus(selector: string) {
    this.document.querySelector<HTMLElement>(`.stack-page ${selector}`)?.focus();
  }

  private focusAfterRender(selector: string) {
    afterNextRender(() => this.focus(selector), { injector: this.injector });
  }
}
