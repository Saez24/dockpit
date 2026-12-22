import { HttpErrorResponse } from '@angular/common/http';
import { Component, computed, inject, input, output, signal } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { CheckResult, Finding, NetworkRequest } from '../../../../core/api/compose';
import { ComposeService } from '../../../../core/api/compose.service';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { composeErrorText, findingText } from '../shared/compose-texts';

interface NetworkInput {
  driver: 'bridge' | 'macvlan';
  parent: string;
  subnet: string;
  gateway: string;
  ipRange: string;
}

const EMPTY: NetworkInput = { driver: 'bridge', parent: '', subnet: '', gateway: '', ipRange: '' };

/**
 * Fehlende externe Netzwerke und Volumes (stack-compose-ui.md §7). Ein Klick „Anlegen“ mit der Nonce
 * der Prüfung; danach prüft die Seite neu. Eingaben bleiben erhalten.
 */
@Component({
  selector: 'app-compose-missing',
  imports: [MatButton],
  styleUrl: './missing.scss',
  templateUrl: './missing.html',
})
export class ComposeMissing {
  protected readonly locale = inject(LocaleService);
  private readonly api = inject(ComposeService);

  readonly name = input.required<string>();
  readonly check = input.required<CheckResult>();
  /** Angelegt: neu prüfen. */
  readonly created = output<string>();
  /** Nonce abgelaufen: neu prüfen. */
  readonly expired = output<void>();

  protected readonly items = computed(() => this.check().findings.filter(
    (f): f is Finding & { name: string } => (f.code === 'network_missing' || f.code === 'volume_missing') && !!f.name));
  private readonly inputs = signal<ReadonlyMap<string, NetworkInput>>(new Map());
  protected readonly busy = signal('');
  protected readonly error = signal<{ name: string; text: string } | null>(null);

  protected text(f: Finding): string {
    return findingText(this.locale, f);
  }

  protected value(name: string): NetworkInput {
    return this.inputs().get(name) ?? EMPTY;
  }

  protected set(name: string, patch: Partial<NetworkInput>) {
    this.inputs.update((map) => new Map(map).set(name, { ...this.value(name), ...patch }));
  }

  protected async create(f: Finding & { name: string }) {
    const nonce = this.check().confirmNonce;
    this.error.set(null);
    let request: NetworkRequest | null = null;
    if (f.code === 'network_missing') {
      const v = this.value(f.name);
      if (v.driver === 'macvlan') {
        if (!v.parent || !v.subnet.trim() || !v.gateway.trim()) {
          this.error.set({ name: f.name, text: this.locale.t('compose.create.parentRequired') });
          return;
        }
        request = {
          network: f.name, driver: 'macvlan', parent: v.parent, subnet: v.subnet.trim(), gateway: v.gateway.trim(),
          ipRange: v.ipRange.trim() || undefined, confirmNonce: nonce,
        };
      } else {
        request = { network: f.name, driver: 'bridge', confirmNonce: nonce };
      }
    }
    this.busy.set(f.name);
    try {
      if (request) await this.api.createNetwork(this.name(), request);
      else await this.api.createVolume(this.name(), f.name, nonce);
      this.created.emit(f.name);
    } catch (error) {
      if (error instanceof HttpErrorResponse && error.error?.error === 'denied') this.expired.emit();
      else this.error.set({ name: f.name, text: composeErrorText(this.locale, error) });
    } finally {
      this.busy.set('');
    }
  }
}
