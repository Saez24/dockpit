import { HttpClient } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { catchError, EMPTY, firstValueFrom, from, map, mergeMap } from 'rxjs';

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
  /**
   * Start/Stopp/Neustart; Fehler kommen als HttpErrorResponse (Erhöhung erledigt der Interceptor).
   * `'unverified'`: geprüfter Start eines Dockpit-Containers (image-pull §10.2 Schritt 10) – gestartet,
   * aber sofort beendet, Mounts ungeprüft. Sonst `null` (`204`/`304`).
   */
  containerAction = async (id: string, action: ContainerAction): Promise<'unverified' | null> => {
    const body = await firstValueFrom(this.http.post<unknown>(`/api/docker/containers/${encodeURIComponent(id)}/${action}`, null));
    return (body as Record<string, unknown> | null)?.['result'] === 'unverified' ? 'unverified' : null;
  };
  /** Liefert jede erfolgreiche Messung, sobald sie verfügbar ist. */
  containerStatsFor(ids: readonly string[]) {
    return from(ids).pipe(
      mergeMap((id) => this.containerStats(id).pipe(
        map((stats) => [id, stats] as const),
        catchError(() => EMPTY),
      ), 4),
    );
  }
}
