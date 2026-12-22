import { HttpClient } from '@angular/common/http';
import { Service, inject, signal } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { RegistrySaved, parseRegistrySaved, registryIssue } from './registry';

export const REGISTRIES_URL = '/api/registries';

/**
 * Ändern der Registry-Anmeldungen. Speichert nichts: kein Feld, kein Signal, kein Log. Das Token
 * geht als Parameter durch in den Body (S-17). CSRF und Erhöhung erledigt der Auth-Interceptor.
 */
@Service()
export class RegistryService {
  private readonly http = inject(HttpClient);
  private readonly saved = signal(0);
  /** Zählt erfolgreiche Speichervorgänge, auch wenn das Formular dann schon fort ist. */
  readonly saves = this.saved.asReadonly();

  async set(registry: string, username: string, token: string): Promise<RegistrySaved> {
    const answer = await firstValueFrom(this.http.put<unknown>(this.path(registry), { username, token }));
    this.saved.update((n) => n + 1);
    return parseRegistrySaved(answer);
  }

  async remove(registry: string): Promise<void> {
    await firstValueFrom(this.http.delete<unknown>(this.path(registry), { body: { confirmName: registry } }));
  }

  private path(registry: string): string {
    if (registryIssue(registry)) throw new Error('invalid registry name');
    return `${REGISTRIES_URL}/${registry}`;
  }
}
