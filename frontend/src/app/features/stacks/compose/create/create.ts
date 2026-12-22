import { Component, ElementRef, Injector, computed, effect, inject, signal, untracked, viewChild } from '@angular/core';
import { FormField, form, max, min, required, validate } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import {
  COMPOSE_FILES, COMPOSE_WAIT_DEFAULT, COMPOSE_WAIT_MAX, COMPOSE_WAIT_MIN, COMPOSE_YAML_MAX_BYTES, ComposeFile,
  isComposeName,
} from '../../../../core/api/compose';
import { ComposeService } from '../../../../core/api/compose.service';
import { composeListResource } from '../../../../core/api/resources';
import { AuthService } from '../../../../core/auth/auth.service';
import { LocaleService } from '../../../../core/i18n/locale.service';
import type { LeaveGuarded } from '../../../../shared/leave-dialog/leave.guard';
import { composeErrorBody, composeErrorText } from '../shared/compose-texts';
import { confirmDiscard } from '../shared/leave';
import { YamlEditor } from '../shared/yaml-editor';
import { ComposeVars } from '../vars/vars';
import { VarsDraft } from '../vars/vars-draft';
import type { PageStartState } from '../page/start-state';

interface NewStack {
  name: string;
  mode: 'paste' | 'existing';
  dir: string;
  file: ComposeFile;
  pull: 'missing' | 'always';
  wait: number | null;
}

/** Vorschlag `<home>/compose/<name>`; ohne Home oder gültigen Namen keiner. */
export const suggestDir = (home: string, name: string): string =>
  home && isComposeName(name) ? `${home}/compose/${name}` : '';

/**
 * Anlegen `/stacks/new` (stack-compose-ui.md §3). Registrieren, Variablen speichern, dann auf die
 * Stack-Seite wechseln; dort laufen Prüfen und Bereitstellen weiter. YAML und Werte stehen nie in URL,
 * Router-State oder Speicher.
 */
@Component({
  imports: [ComposeVars, FormField, MatButton, RouterLink, YamlEditor],
  host: { '(window:beforeunload)': 'onBeforeUnload($event)' },
  styleUrl: './create.scss',
  templateUrl: './create.html',
})
export class ComposeStackCreate implements LeaveGuarded {
  protected readonly locale = inject(LocaleService);
  private readonly api = inject(ComposeService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly injector = inject(Injector);
  private readonly preset = inject(ActivatedRoute).snapshot.queryParamMap.get('name');

  protected readonly files = COMPOSE_FILES;
  private readonly list = composeListResource();
  private readonly home = computed(() => (this.list.hasValue() ? this.list.value()!.home : ''));
  protected readonly model = signal<NewStack>({
    name: isComposeName(this.preset) ? this.preset : '',
    mode: isComposeName(this.preset) ? 'existing' : 'paste',
    dir: '', file: 'compose.yaml', pull: 'missing', wait: COMPOSE_WAIT_DEFAULT,
  });
  private readonly dirTouched = signal(false);
  /** Vom Server abgelehnter Name, bis er geändert wird. */
  private readonly takenName = signal('');
  protected readonly f = form(this.model, (p) => {
    required(p.name, { message: 'compose.new.name.invalid' });
    validate(p.name, ({ value }) => {
      const name = value();
      if (!name) return undefined;
      if (name === this.takenName()) return { kind: 'server', message: 'compose.new.name.taken' };
      if (/-dockpit-bak-[0-9a-f]{8}/.test(name)) return { kind: 'backup', message: 'compose.new.name.backup' };
      return isComposeName(name) ? undefined : { kind: 'pattern', message: 'compose.new.name.invalid' };
    });
    required(p.dir, { message: 'compose.new.folder.required' });
    const wait = 'compose.page.waitInvalid';
    required(p.wait, { message: wait });
    min(p.wait, COMPOSE_WAIT_MIN, { message: wait });
    max(p.wait, COMPOSE_WAIT_MAX, { message: wait });
    validate(p.wait, ({ value }) => (value() !== null && !Number.isInteger(value()) ? { kind: 'integer', message: wait } : undefined));
  });
  protected readonly yaml = signal('');
  protected readonly vars = new VarsDraft();
  protected readonly tooLarge = computed(() => new TextEncoder().encode(this.yaml()).length > COMPOSE_YAML_MAX_BYTES);
  /** Registriert: ein erneuter Versuch speichert nur noch die Variablen. */
  protected readonly registered = signal('');
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly dirError = signal('');
  protected readonly exists = signal(false);
  private leaving = false;
  private readonly heading = viewChild<ElementRef<HTMLElement>>('heading');

  protected readonly blocked = computed(() =>
    this.busy() || this.f().invalid() || !this.vars.valid() || (this.model().mode === 'paste' && this.tooLarge()));

  constructor() {
    // Ordner folgt dem Namen, bis er selbst geändert wird.
    effect(() => {
      const dir = suggestDir(this.home(), this.model().name);
      if (this.dirTouched()) return;
      untracked(() => {
        if (dir !== this.model().dir) this.model.update((m) => ({ ...m, dir }));
      });
    });
    const user = this.auth.user();
    effect(() => {
      if (this.auth.user() === user) return;
      untracked(() => {
        this.yaml.set('');
        this.vars.clear();
        this.leaving = true;
      });
    });
  }

  protected onDirInput() {
    this.dirTouched.set(true);
    this.exists.set(false);
    this.dirError.set('');
  }

  protected adoptExisting() {
    this.exists.set(false);
    this.dirError.set('');
    this.model.update((m) => ({ ...m, mode: 'existing' }));
  }

  protected async submit(deploy: boolean) {
    if (this.blocked()) return;
    const { name, mode, dir, file, pull, wait } = this.model();
    this.error.set('');
    this.dirError.set('');
    this.exists.set(false);
    this.busy.set(true);
    try {
      if (!this.registered()) {
        await this.api.register(name, { dir: dir.trim(), file, ...(mode === 'paste' ? { yaml: this.yaml() } : {}) });
        this.registered.set(name);
      }
      if (mode === 'paste' && this.vars.dirty()) {
        const saved = await this.api.saveVars(name, this.vars.request());
        this.vars.load(saved.variables, saved.varsRevision);
      }
      this.leaving = true;
      const state: PageStartState = { deploy: deploy && mode === 'paste', pull, wait: wait ?? COMPOSE_WAIT_DEFAULT };
      await this.router.navigate(['/stacks', name], { replaceUrl: true, state: { compose: state } });
    } catch (error) {
      this.fail(error);
    } finally {
      this.busy.set(false);
    }
  }

  private fail(error: unknown) {
    const code = composeErrorBody(error).error;
    const text = composeErrorText(this.locale, error);
    if (this.registered()) this.error.set(`${this.locale.t('compose.new.varsFailed')} ${text}`);
    else if (code === 'stack_exists') this.takenName.set(this.model().name);
    else if (code === 'compose_file_exists') this.exists.set(true);
    else if (code === 'compose_dir_invalid') this.dirError.set(text);
    else this.error.set(text);
  }

  canLeave(nextUrl: string): boolean | Promise<boolean> {
    const dirty = this.yaml() !== '' || this.vars.dirty();
    if (this.leaving || !dirty || !this.auth.user() || nextUrl.startsWith('/login')) return true;
    return confirmDiscard(this.injector, this.locale);
  }

  protected onBeforeUnload(event: BeforeUnloadEvent) {
    if (!this.leaving && (this.yaml() !== '' || this.vars.dirty())) event.preventDefault();
  }
}
