import { Injectable, signal } from '@angular/core';

/** Die Dashboard-Ansicht stellt der Shell ihren Layoutschalter zur Verfügung. */
@Injectable({ providedIn: 'root' })
export class DashboardLayout {
  private readonly mounted = signal(false);
  private readonly unlocked = signal(false);
  readonly available = this.mounted.asReadonly();
  readonly editing = this.unlocked.asReadonly();

  mount(): void {
    this.mounted.set(true);
  }

  unmount(): void {
    this.mounted.set(false);
    this.unlocked.set(false);
  }

  toggle(): void {
    if (this.mounted()) this.unlocked.update((open) => !open);
  }
}
