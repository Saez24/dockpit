import { HttpClient } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { catchError, EMPTY, firstValueFrom, from, map, mergeMap, toArray } from 'rxjs';

export interface ContainerInfo {
  id: string; names: string[] | null; image: string; state: string; status: string;
  created?: number;
  composeProject?: string;
  networks?: { name: string; ip?: string; mac?: string }[];
  mounts?: { source: string; destination: string }[];
  ports: { ip?: string; privatePort: number; publicPort?: number; type: string }[] | null;
}
export type ContainerAction = 'start' | 'stop' | 'restart';
export interface ContainerStats { cpuPercent: number; memUsageBytes: number; memLimitBytes: number; }

@Injectable({ providedIn: 'root' })
export class ApiService {
  private http = inject(HttpClient);
  containers = () => this.http.get<ContainerInfo[]>('/api/docker/containers');
  containerStats = (id: string) => this.http.get<ContainerStats>(`/api/docker/containers/${encodeURIComponent(id)}/stats`);
  /** Start/Stopp/Neustart; Fehler kommen als HttpErrorResponse (Erhöhung erledigt der Interceptor). */
  containerAction = async (id: string, action: ContainerAction): Promise<void> => {
    await firstValueFrom(this.http.post<void>(`/api/docker/containers/${encodeURIComponent(id)}/${action}`, null));
  };
  /** Stats mehrerer Container; einzelne Fehler (z. B. gerade gestoppt) werden ausgelassen. */
  async containerStatsFor(ids: readonly string[]): Promise<Record<string, ContainerStats>> {
    const entries = await firstValueFrom(from(ids).pipe(
      mergeMap((id) => this.containerStats(id).pipe(
        map((stats) => [id, stats] as const),
        catchError(() => EMPTY),
      ), 4),
      toArray(),
    ));
    return Object.fromEntries(entries);
  }
}
