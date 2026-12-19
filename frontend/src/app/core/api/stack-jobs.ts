import { effect, inject, Service, signal, untracked } from '@angular/core';
import { AuthService } from '../auth/auth.service';
import { isStackName, STACK_JOB_ID } from './stack';

/**
 * Zuletzt gestarteter Bereitstellungs-Job je Stack (stack-ui.md §8.1 „Wiederaufnahme“), nur im
 * Speicher. Enthält **nur** Stack-Name und Job-ID – kein YAML, keine Vorschau, keine Werte (E5).
 * Bei Benutzerwechsel bzw. Abmeldung geleert.
 */
@Service()
export class StackJobs {
  private readonly jobs = signal<ReadonlyMap<string, string>>(new Map());

  /** Jobs, die ein Stack-Update sind. */
  private readonly updates = new Set<string>();

  constructor() {
    const auth = inject(AuthService);
    let previous: string | null | undefined;
    effect(() => {
      const user = auth.user();
      if (previous !== undefined && user !== previous) untracked(() => this.jobs.set(new Map()));
      previous = user;
    });
  }

  get(stack: string): string | null {
    return this.jobs().get(stack) ?? null;
  }

  isUpdate(jobId: string): boolean {
    return this.updates.has(jobId);
  }

  set(stack: string, jobId: string, update = false): void {
    if (!isStackName(stack) || !STACK_JOB_ID.test(jobId)) return;
    if (update) this.updates.add(jobId);
    this.jobs.update((m) => new Map(m).set(stack, jobId));
  }

  clear(stack: string): void {
    if (!this.jobs().has(stack)) return;
    this.jobs.update((m) => {
      const next = new Map(m);
      next.delete(stack);
      return next;
    });
  }
}
