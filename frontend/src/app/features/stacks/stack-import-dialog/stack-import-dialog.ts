import {
  afterNextRender, Component, computed, DestroyRef, effect, ElementRef, inject, Injector, signal, untracked, viewChild,
} from '@angular/core';
import { FormField, form } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import {
  MAT_DIALOG_DATA, MatDialog, MatDialogActions, MatDialogContent, MatDialogRef, MatDialogTitle,
} from '@angular/material/dialog';
import { firstValueFrom } from 'rxjs';
import { MissingImage, parseFindings, parseMissingImages, STACK_YAML_MAX_BYTES, StackEnvSource, StackFinding, StackImportResult, StackPreparedCompose, utf8Length } from '../../../core/api/stack';
import { StackService } from '../../../core/api/stack.service';
import { AuthService } from '../../../core/auth/auth.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { EnvFileHint } from '../shared/env-file-hint';
import { stackErrorBody, stackErrorCode } from '../shared/stack-errors';

const ENV_FILE_MAX_BYTES = 64 * 1024;
const ENV_FILES_MAX_BYTES = 256 * 1024;
const ENV_FILES_MAX = 32;

interface ComposeDialogData {
  project: string;
  initialYaml?: string;
}

/** `folders`: der Benutzer will zum Bereich „Secrets-Ordner“. */
type ComposeDialogResult = true | 'folders' | StackPreparedCompose;

async function openComposeDialog(
  injector: Injector, data: ComposeDialogData, owner?: AbortSignal,
): Promise<ComposeDialogResult | undefined> {
  if (owner?.aborted) return;
  const ref = injector.get(MatDialog).open<StackImportDialog, ComposeDialogData, ComposeDialogResult>(StackImportDialog, {
    data, ariaLabelledBy: 'stack-import-title', autoFocus: 'first-heading',
    restoreFocus: true, width: 'min(640px, 94vw)', maxHeight: '92vh', panelClass: 'app-dialog',
  });
  // Vor dem Schließen merken: CDK leert `componentInstance` beim Schließen.
  const dialog = ref.componentInstance;
  const close = () => ref.close();
  const unregister = injector.get(DestroyRef).onDestroy(close);
  owner?.addEventListener('abort', close, { once: true });
  try {
    const result = await firstValueFrom(ref.afterClosed());
    // Ist der Import gespeichert, führt jeder Schließweg (auch Escape und Backdrop) zum Erfolgsweg.
    return dialog.imported() ? true : result;
  } finally {
    unregister();
    owner?.removeEventListener('abort', close);
  }
}

export async function openStackImport(injector: Injector, project: string): Promise<boolean | 'folders'> {
  const result = await openComposeDialog(injector, { project });
  return result === 'folders' ? result : result === true;
}

export async function openStackPreparation(injector: Injector, project: string, initialYaml: string, owner: AbortSignal) {
  const result = await openComposeDialog(injector, { project, initialYaml }, owner);
  return result === true ? undefined : result;
}

@Component({
  imports: [EnvFileHint, FormField, MatButton, MatDialogActions, MatDialogContent, MatDialogTitle],
  templateUrl: './stack-import-dialog.html',
  styleUrl: './stack-import-dialog.scss',
})
export class StackImportDialog {
  private readonly ref = inject<MatDialogRef<StackImportDialog, ComposeDialogResult>>(MatDialogRef);
  private readonly stack = inject(StackService);
  private readonly auth = inject(AuthService);
  private readonly destroyRef = inject(DestroyRef);
  protected readonly data = inject<ComposeDialogData>(MAT_DIALOG_DATA);
  protected readonly isImport = this.data.initialYaml === undefined;
  protected readonly showContext = signal(!this.isImport);
  protected readonly model = signal({ projectDirectory: '', refs: [] as { id: number; path: string }[] });
  protected readonly fields = form(this.model);
  protected readonly envFilesMax = ENV_FILES_MAX;
  private nextId = 0;
  private readonly envFiles = new Map<number, File>();
  protected readonly locale = inject(LocaleService);
  protected readonly file = signal<File | null>(null);
  private readonly rejectedFile = signal(false);
  protected readonly busy = signal(false);
  protected readonly hasSource = computed(() => !this.rejectedFile()
    && (this.file() !== null || (!this.isImport && !!this.data.initialYaml?.trim())));
  protected readonly error = signal('');
  protected readonly findings = signal<StackFinding[]>([]);
  protected readonly missingImages = signal<MissingImage[]>([]);
  /** Gesetzt, sobald der Import gespeichert ist. */
  readonly imported = signal(false);
  /** Ergebnisschritt: nur, wenn der Import Env-Dateien vom Host gelesen hat. */
  protected readonly report = signal<Pick<StackImportResult, 'envFiles' | 'envFilesTruncated'> | null>(null);
  private readonly title = viewChild.required<ElementRef<HTMLElement>>('heading');
  private readonly injector = inject(Injector);
  /** Die Dateinamen wurden verworfen; der Dialog schließt und zeigt auch kein Formular mehr. */
  protected readonly discarded = signal(false);
  /** Benutzer, dem der gespeicherte Import gehört. */
  private owner: string | null = null;
  private wasElevated = false;

  constructor() {
    // Ergebnisschritt: Endet der Verwaltungszugriff oder wechselt der Benutzer, verschwinden die Namen.
    // Nur der Übergang zählt, `elevated` kann nach langem Import bis zum `refresh()` veraltet sein.
    effect(() => {
      const elevated = this.auth.elevated();
      const user = this.auth.user();
      if (!this.report()) return;
      const lost = this.wasElevated && !elevated;
      this.wasElevated = elevated;
      if (lost || user !== this.owner) untracked(() => this.discardReport());
    });
  }

  private discardReport() {
    this.discarded.set(true);
    this.report.set(null);
    this.ref.close(true);
  }

  protected choose(file: File | null) {
    this.file.set(null);
    this.rejectedFile.set(false);
    this.clearFeedback();
    if (!file) return;
    if (file.size > STACK_YAML_MAX_BYTES) {
      this.rejectedFile.set(true);
      this.error.set(this.locale.t('stackFindings.yaml_too_large'));
      return;
    }
    if (!file.size) {
      this.rejectedFile.set(true);
      this.error.set(this.locale.t('stackFindings.yaml_empty'));
      return;
    }
    this.file.set(file);
  }

  protected readonly outsideProject = computed(() => this.findings().some(f => f.code === 'env_file_outside_project'));

  protected done() {
    this.ref.close(true);
  }

  protected showSecretFolders() {
    this.ref.close('folders');
  }

  protected addEnvFile() {
    this.model.update(model => ({ ...model, refs: [...model.refs, { id: this.nextId++, path: '' }] }));
  }

  protected removeEnvFile(id: number) {
    this.model.update(model => ({ ...model, refs: model.refs.filter(row => row.id !== id) }));
    this.envFiles.delete(id);
    this.clearFeedback();
  }

  protected chooseEnv(id: number, file: File | null) {
    if (file) this.envFiles.set(id, file);
    else this.envFiles.delete(id);
    this.clearFeedback();
  }

  protected cancel() {
    if (!this.busy()) this.ref.close();
  }

  protected async submit(event: Event) {
    event.preventDefault();
    if (!this.hasSource() || this.busy() || this.imported()) return;
    this.clearFeedback();
    this.busy.set(true);
    this.ref.disableClose = true;
    try {
      const file = this.file();
      const yaml = file ? await this.readFile(file) : this.data.initialYaml ?? '';
      if (!yaml || this.destroyRef.destroyed) return;
      let prepared: StackPreparedCompose | undefined;
      let context: { projectDirectory: string; envFiles: Record<string, string> } | undefined;
      if (this.showContext()) {
        const { projectDirectory, refs } = this.model();
        if (projectDirectory && !projectDirectory.startsWith('/')) {
          this.error.set(this.locale.t('stacks.import.absoluteDirectory'));
          return;
        }
        const envFiles = await this.readEnvFiles(refs);
        if (!envFiles || this.destroyRef.destroyed) return;
        context = { projectDirectory, envFiles };
      }
      const elevated = await this.auth.requestElevation();
      if (this.destroyRef.destroyed) return;
      if (!elevated) {
        this.error.set(this.locale.t('errors.elevation_required'));
        return;
      }
      if (context) {
        prepared = await this.stack.prepare(this.data.project, { yaml, ...context });
        if (this.destroyRef.destroyed) return;
      }
      if (this.isImport) {
        this.owner = this.auth.user();
        const { envFiles, envFilesTruncated } = await this.stack.importCompose(this.data.project, prepared?.yaml ?? yaml);
        this.imported.set(true);
        if (this.destroyRef.destroyed) return;
        if (envFiles.length || envFilesTruncated) this.showReport({ envFiles, envFilesTruncated });
        else this.ref.close(true);
      } else {
        this.ref.close(prepared);
      }
    } catch (error) {
      if (this.destroyRef.destroyed) return;
      const body = stackErrorBody(error);
      this.findings.set(parseFindings(body['findings']) ?? []);
      this.missingImages.set(parseMissingImages(body['missingImages']) ?? []);
      this.error.set(this.importError(error));
    } finally {
      if (!this.destroyRef.destroyed) {
        this.busy.set(false);
        this.ref.disableClose = false;
      }
    }
  }

  private showReport(report: Pick<StackImportResult, 'envFiles' | 'envFilesTruncated'>) {
    this.report.set(report);
    // Das Formular samt fokussiertem Knopf verschwindet; der Fokus geht auf die neue Überschrift.
    afterNextRender(() => this.title().nativeElement.focus(), { injector: this.injector });
  }

  private clearFeedback() {
    this.error.set('');
    this.findings.set([]);
    this.missingImages.set([]);
  }

  private async readEnvFiles(refs: { id: number; path: string }[]): Promise<Record<string, string> | null> {
    const files: [string, string][] = [];
    const paths = new Set<string>();
    let bytes = 0;
    for (const { id, path } of refs) {
      const file = this.envFiles.get(id);
      if (!path.trim() || utf8Length(path) > 1024 || !file || paths.has(path)) {
        this.error.set(this.locale.t('stacks.import.envFileIncomplete'));
        return null;
      }
      bytes += file.size;
      if (file.size > ENV_FILE_MAX_BYTES || bytes > ENV_FILES_MAX_BYTES) {
        this.error.set(this.locale.t('stacks.import.envFilesTooLarge'));
        return null;
      }
      paths.add(path);
      const content = await this.readFile(file);
      if (content === null || this.destroyRef.destroyed) return null;
      files.push([path, content]);
    }
    return Object.fromEntries(files);
  }

  // Schlüssel ausgeschrieben, damit der Schlüsselabgleich (i18n-keys.spec) sie findet.
  protected sourceText(source: StackEnvSource): string {
    switch (source) {
      case 'project': return this.locale.t('stacks.import.read.source.project');
      case 'ui': return this.locale.t('stacks.import.read.source.ui');
      case 'policy': return this.locale.t('stacks.import.read.source.policy');
    }
  }

  protected findingText(finding: StackFinding): string {
    if (finding.code === 'bind_relative') return this.locale.t('stacks.import.projectDirectoryHelp');
    if (finding.code === 'required_missing' && finding.path.includes('.env_file')) {
      return this.locale.t('stacks.import.envFileRequired');
    }
    const key = `stackFindings.${finding.code}`;
    return this.locale.has(key) ? this.locale.t(key) : this.locale.t('form.invalid');
  }

  private importError(error: unknown): string {
    switch (stackErrorCode(error)) {
      case 'invalid_input': return this.locale.t('errors.invalid_input');
      case 'stack_exists': return this.locale.t('stacks.import.alreadyManaged');
      case 'stack_state_ambiguous': return this.locale.t('stacks.import.ambiguous');
      case 'stack_service_state': return this.locale.t('stacks.import.serviceState');
      case 'stack_unsupported': return this.locale.t('stacks.import.unsupported');
      default: return this.locale.errorText(error);
    }
  }

  private async readFile(file: File): Promise<string | null> {
    try {
      const bytes = await file.arrayBuffer();
      return new TextDecoder('utf-8', { fatal: true }).decode(bytes);
    } catch {
      if (!this.destroyRef.destroyed) this.error.set(this.locale.t('stacks.import.readError'));
      return null;
    }
  }
}
