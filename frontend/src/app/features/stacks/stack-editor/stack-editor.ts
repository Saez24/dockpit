import { DatePipe, DOCUMENT } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import {
  afterNextRender, Component, computed, DestroyRef, effect, ElementRef, inject, Injector, OnInit, signal, untracked, viewChild,
} from '@angular/core';
import { FormField, form, validate } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { Title } from '@angular/platform-browser';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import { createCountdown } from '../../../core/api/retry-after';
import {
  isStackName, MissingImage, parseFindings, SERVICE_NAME, STACK_YAML_MAX_BYTES, StackDetail, StackFinding, utf8Length,
} from '../../../core/api/stack';
import { StackService } from '../../../core/api/stack.service';
import { AuthService } from '../../../core/auth/auth.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { showFieldErrors } from '../../../shared/field-errors/field-errors';
import type { LeaveGuarded } from '../../../shared/leave-dialog/leave.guard';
import { KnownNames, stackNameIssue } from './stack-name';
import { findServiceLine, indentEdit, lineRange, Position, positionAt, scaffoldYaml } from './yaml-text';

/** Seitenzustand: Laden, bereit oder einer der Fehlerzustände ohne Formular. */
type Phase = 'loading' | 'ready' | 'notFound' | 'elevation' | 'loadError';
/** Herkunft der angezeigten Befunde (stack-ui.md §5.5). */
type FindingSource = 'save' | 'check' | 'error';

/** Befunde, die nur Hinweise sind (stack-ui-copy.md §8, Spec §14). */
const NOTE_CODES: ReadonlySet<string> = new Set(['version_obsolete']);
/** Fehlercodes, deren Befunde den Entwurf blockieren (Rahmen `--bad`, Fokus auf die Überschrift). */
const FINDING_ERRORS: ReadonlySet<string> = new Set(['yaml_invalid', 'stack_invalid', 'policy_violation']);
/** Zuerst angezeigte Befunde, danach „Alle n anzeigen“. */
export const FINDINGS_PAGE = 50;
/** Obergrenze für `Retry-After` bei `busy`/`rate_limited` (stack-ui.md §5.9). */
const RETRY_MAX_SECONDS = 30;
const RETRY_DEFAULT_SECONDS = 2;
const MODIFIERS: ReadonlySet<string> = new Set(['Shift', 'Control', 'Alt', 'Meta', 'AltGraph', 'CapsLock']);

/** Metadaten des Entwurfs **ohne** YAML (der Text liegt nur in `text`). */
interface DraftMeta {
  revision: string;
  savedAt: string;
  savedBy: string;
  deployed: StackDetail['deployed'];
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

/** Texte der Befund-Codes aus `violation.go`: Katalog der Bearbeiten-Seite, erst bei Bedarf geladen. */
type ViolationMessage = (v: { code: string; path: string }) => { key: string; params?: Record<string, string | number> };

/**
 * Stack-Editor `/stacks/:name` und Neuanlage `/stacks/new` (Routendaten `mode: 'create'`),
 * docs/specs/stack-ui.md §4–§5. Natives Textfeld mit Tab-Einrückung, Esc-dann-Tab-Ausweg, Zeile:Spalte,
 * Speichern (`baseRevision`, Konflikt), Prüfen und Befundliste.
 *
 * **E5:** Der YAML-Text lebt nur in Signalen dieser Komponente. Kein Storage, keine URL, kein
 * `history.state`, kein Titel, kein Root-Service. Beim Zerstören werden Signal und Textfeld geleert.
 *
 * D6b ergänzt Vorschau/Bereitstellen, fehlende Images, Fortschritt, Wartezeit und „Entwurf verwerfen“.
 */
@Component({
  imports: [DatePipe, FormField, MatButton, RouterLink],
  host: { class: 'stack-page', '(window:beforeunload)': 'onBeforeUnload($event)' },
  templateUrl: './stack-editor.html',
  styleUrls: ['./stack-editor.scss', './stack-editor-text.scss'],
})
export class StackEditor implements OnInit, LeaveGuarded {
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly api = inject(StackService);
  private readonly auth = inject(AuthService);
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
  private readonly nameValid = computed(() => this.f.name().valid());

  // ── Befunde ──
  protected readonly findings = signal<StackFinding[]>([]);
  protected readonly findingsBlocking = signal(false);
  protected readonly findingsSource = signal<FindingSource | null>(null);
  /** Text zum Zeitpunkt der Befunde: weicht er ab, können Zeilen verschoben sein. */
  private readonly findingsBase = signal<string | null>(null);
  protected readonly findingsStale = computed(() => this.findingsBase() !== null && this.findingsBase() !== this.text());
  protected readonly showAllFindings = signal(false);
  protected readonly visibleFindings = computed(() =>
    this.showAllFindings() ? this.findings() : this.findings().slice(0, FINDINGS_PAGE));
  protected readonly findingErrors = computed(() => this.findings().filter((f) => !NOTE_CODES.has(f.code)).length);
  private readonly violationMessage = signal<ViolationMessage | null>(null);
  protected readonly missingImages = signal<MissingImage[]>([]);

  // ── Vorgang und Meldungen ──
  protected readonly pending = signal(false);
  protected readonly pendingAction = signal<'save' | 'check' | null>(null);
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
    if (this.create) return this.model().name !== '' || this.text() !== this.scaffold;
    return this.text() !== this.savedText();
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
  /**
   * „Vorschau und bereitstellen“: in D6a noch ohne Dialog (folgt mit D6b), daher immer gesperrt.
   * Sichtbarer Grund nach Spec nur bei ungespeicherten Änderungen.
   */
  protected readonly previewReason = computed(() => {
    if (this.meta()?.broken) return this.locale.t('stacks.editor.broken');
    if (this.tooLarge()) return this.locale.t('stackFindings.yaml_too_large');
    if (this.dirty()) return this.locale.t('stacks.editor.previewDisabled');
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
        this.clearText();
        this.findings.set([]);
        this.meta.set(null);
        if (this.auth.user()) void this.router.navigateByUrl('/stacks');
      });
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
      const code = errorCode(e);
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
    this.meta.set({
      revision: detail.draft?.revision ?? '',
      savedAt: detail.draft?.savedAt ?? '',
      savedBy: detail.draft?.savedBy ?? '',
      deployed: detail.deployed,
      draftDiffersFromDeployed: detail.draftDiffersFromDeployed,
      broken: detail.state === 'broken',
      hasDraft: !!detail.draft,
      lastOutcome: detail.lastOutcome,
    });
    this.setText(yaml);
    this.savedText.set(yaml);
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
    if (this.pending()) return;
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
    this.retryAction = () => void this.save();
    await this.run('save', async () => {
      const result = await this.api.save(name, yaml, base);
      if (!this.current()) return;
      if (this.create) {
        this.leaving = true;
        // Nur Befunde (ohne Werte, ST-27) im Router-State – der YAML-Text nie (D-11).
        await this.router.navigate(['/stacks', name], { replaceUrl: true, state: { created: true, findings: result.findings } });
        return;
      }
      this.savedText.set(yaml);
      this.meta.update((m) => m && { ...m, revision: result.revision, savedAt: new Date().toISOString(), savedBy: this.auth.user() ?? '' });
      this.yamlInvalid.set(false);
      this.setFindings(result.findings, 'save', false, yaml);
      const n = result.findings.length;
      this.live.announce(n
        ? this.locale.format(`stacks.editor.savedWithFindings.${n === 1 ? 'one' : 'other'}`, { n })
        : this.locale.t('stacks.editor.saved'));
    });
  }

  protected async check() {
    if (this.pending()) return;
    if (this.checkReason()) {
      this.live.announce(this.checkReason());
      return;
    }
    const yaml = this.text();
    this.retryAction = () => void this.check();
    await this.run('check', async () => {
      const result = await this.api.validate(this.stackName(), yaml);
      if (!this.current()) return;
      this.setFindings(result.findings, 'check', !result.valid, yaml);
      this.missingImages.set(result.missingImages);
      if (result.valid && !result.findings.length) {
        this.statusText.set(this.locale.t('stacks.editor.validOk'));
        this.live.announce(this.locale.t('stacks.editor.validOk'));
      } else if (!result.valid) {
        this.focusAfterRender('#stack-findings-title');
      }
    });
  }

  protected retryNow() {
    if (this.retry.seconds() > 0) return;
    this.retryAction?.();
  }

  private async run(action: 'save' | 'check', task: () => Promise<void>) {
    this.pending.set(true);
    this.pendingAction.set(action);
    this.error.set('');
    this.conflict.set(false);
    this.canRetry.set(false);
    this.statusText.set('');
    this.missingImages.set([]);
    try {
      await task();
    } catch (e) {
      if (this.current()) this.showError(e, action);
    } finally {
      this.pending.set(false);
      this.pendingAction.set(null);
    }
  }

  private showError(e: unknown, action: 'save' | 'check') {
    const body = e instanceof HttpErrorResponse && typeof e.error === 'object' && e.error !== null ? e.error as Record<string, unknown> : {};
    const code = errorCode(e);
    if (FINDING_ERRORS.has(code)) {
      const findings = parseFindings(body['findings'] ?? []) ?? [];
      this.setFindings(findings, 'error', true, this.text());
      this.yamlInvalid.set(code === 'yaml_invalid' && action === 'save');
      this.error.set(code === 'yaml_invalid'
        ? `${this.locale.t('errors.yaml_invalid')} ${this.locale.t('stacks.editor.yamlInvalidHint')}` : this.locale.t(`errors.${code}`));
      this.focusAfterRender(findings.length ? '#stack-findings-title' : '#stack-error');
      return;
    }
    if (this.create && (code === 'stack_exists' || code === 'stack_name_foreign')) {
      this.rejectedName.set({ name: this.model().name, message: `errors.${code}` });
      this.f.name().markAsTouched();
      this.focusAfterRender('#stack-name');
      return;
    }
    if (code === 'stack_revision_conflict') this.conflict.set(true);
    if (code === 'stack_service_state' && typeof body['service'] === 'string' && SERVICE_NAME.test(body['service'])) {
      const state = typeof body['state'] === 'string' && /^[a-z]+$/.test(body['state']) && this.locale.has(`stacks.state.${body['state']}`)
        ? this.locale.t(`stacks.state.${body['state']}`) : this.locale.t('stacks.job.lastState.unknown');
      this.error.set(this.locale.format('errors.stack_service_state', { service: body['service'], state }));
    } else {
      this.error.set(this.locale.errorText(e));
    }
    if (code === 'busy' || code === 'rate_limited') {
      this.retry.start(retrySeconds(e));
      this.canRetry.set(true);
    }
    this.focusAfterRender('#stack-error');
  }

  // ── Befunde ──

  private setFindings(findings: StackFinding[], source: FindingSource, blocking: boolean, base: string | null = this.text()) {
    this.findings.set(findings);
    this.findingsSource.set(findings.length ? source : null);
    this.findingsBlocking.set(blocking && findings.some((f) => !NOTE_CODES.has(f.code)));
    this.findingsBase.set(findings.length ? base : null);
    this.showAllFindings.set(false);
    if (findings.some((f) => !this.locale.has(`stackFindings.${f.code}`)) && !this.violationMessage()) {
      void import('../../containers/edit/edit-spec.validators').then(
        (m) => { if (!this.destroyRef.destroyed) this.violationMessage.set(m.violationMessage); },
        () => undefined,
      );
    }
  }

  /** Text eines Befunds: `stackFindings.<code>`, sonst Katalog aus `violation.go`, sonst generisch. Nie der rohe Code. */
  protected findingText(f: StackFinding): string {
    const key = `stackFindings.${f.code}`;
    if (this.locale.has(key)) return this.locale.t(key);
    const message = this.violationMessage();
    if (message) {
      const m = message({ code: f.code, path: f.path });
      if (this.locale.has(m.key)) return this.locale.format(m.key, m.params);
    }
    return this.locale.t('form.invalid');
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

  // ── Textfeld ──

  protected onInput(event: Event) {
    const value = (event.target as HTMLTextAreaElement).value;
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
    this.findingsBase.set(null);
    const el = this.textarea()?.nativeElement;
    if (el) el.value = '';
  }

  // ── Verlassen ──

  /** CanDeactivate (`confirmLeave`): ungespeicherter Text → Rückfrage; beim Verlassen ist der Text weg (E5). */
  canLeave(nextUrl: string): boolean | Promise<boolean> {
    if (this.leaving || this.auth.user() !== this.user || !this.auth.user() || nextUrl.startsWith('/login')) return true;
    if (!this.dirty()) return true;
    return this.askLeave();
  }

  private askLeave(): Promise<boolean> {
    if (this.asking) return Promise.resolve(false);
    this.asking = (async () => {
      try {
        const { openLeaveDialog } = await import('../../../shared/leave-dialog/leave-dialog');
        return await openLeaveDialog(this.injector, {
          title: this.locale.t('stacks.leave.title'),
          body: this.locale.t('stacks.leave.body'),
          stayLabel: this.locale.t('stacks.leave.stay'),
          leaveLabel: this.locale.t('stacks.leave.discard'),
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
    if (this.dirty() && !this.leaving) event.preventDefault();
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

function errorCode(e: unknown): string {
  if (!(e instanceof HttpErrorResponse)) return '';
  const body: unknown = e.error;
  const code = typeof body === 'object' && body !== null ? (body as { error?: unknown }).error : undefined;
  return typeof code === 'string' && /^[a-z][a-z_]{0,63}$/.test(code) ? code : '';
}

/** `Retry-After` bei `busy` (409) und `rate_limited` (429): Ganzzahl, höchstens 30 s, sonst 2 s. */
function retrySeconds(e: unknown): number {
  const raw = e instanceof HttpErrorResponse ? e.headers?.get('Retry-After')?.trim() : undefined;
  const n = raw && /^\d{1,3}$/.test(raw) ? Number(raw) : 0;
  return n > 0 ? Math.min(n, RETRY_MAX_SECONDS) : RETRY_DEFAULT_SECONDS;
}
