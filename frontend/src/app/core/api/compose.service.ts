import { HttpClient, HttpContext } from '@angular/common/http';
import { Service, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { NO_ELEVATION_PROMPT } from '../auth/auth.interceptor';
import {
  CheckRequest, CheckResult, ComposeDetail, ComposeJob, ComposeList, ComposeRemovePreview, RemoveRequest, parseRemovePreview, DeployRequest, ImportResult, JOB_ID, NetworkRequest,
  RegisterRequest, VarsRequest, isComposeName, parseCheck, parseComposeDetail, parseComposeList, parseImport, parseJob, parseJobStarted,
  parseReveal, parseRevision, parseVarsResult,
} from './compose';

export const COMPOSE_URL = '/api/docker/compose';
const JOBS_URL = '/api/docker/compose-jobs';

/** Ungültiger Name bzw. ungültige Job-ID: es geht keine Anfrage raus. */
export class ComposeInputError extends Error {}

/**
 * HTTP-Zugriff auf Compose-Stacks. Gibt Promises zurück und speichert nichts: kein Cache, kein
 * Signal-Zustand. YAML und Variablenwerte leben nur in der Komponente. CSRF und Erhöhung erledigt
 * der Auth-Interceptor.
 */
@Service()
export class ComposeService {
  private readonly http = inject(HttpClient);

  /** Seiten laden die Liste über `composeListResource`; dies ist für einmalige Abfragen. */
  async list(): Promise<ComposeList> {
    return parseComposeList(await firstValueFrom(this.http.get<unknown>(COMPOSE_URL)));
  }

  async get(name: string): Promise<ComposeDetail> {
    return parseComposeDetail(await firstValueFrom(this.http.get<unknown>(this.path(name))));
  }

  async register(name: string, request: RegisterRequest): Promise<string> {
    return parseRevision(await this.post(this.path(name), request)).revision;
  }

  async save(name: string, yaml: string, baseRevision: string): Promise<string> {
    return parseRevision(await firstValueFrom(this.http.put<unknown>(this.path(name), { yaml, baseRevision }))).revision;
  }

  async saveVars(name: string, request: VarsRequest) {
    return parseVarsResult(await firstValueFrom(this.http.put<unknown>(`${this.path(name)}/vars`, request)));
  }

  async reveal(name: string, key: string): Promise<string> {
    return parseReveal(await this.post(`${this.path(name)}/vars/reveal`, { key })).value;
  }

  async importVars(name: string, overwrite: boolean): Promise<ImportResult> {
    return parseImport(await this.post(`${this.path(name)}/vars/import`, { overwrite }));
  }

  async check(name: string, request: CheckRequest): Promise<CheckResult> {
    return parseCheck(await this.post(`${this.path(name)}/check`, request));
  }

  async deploy(name: string, request: DeployRequest): Promise<string> {
    return parseJobStarted(await this.post(`${this.path(name)}/deploy`, request)).jobId;
  }

  async createNetwork(name: string, request: NetworkRequest): Promise<void> {
    await this.post(`${this.path(name)}/networks`, request);
  }

  async createVolume(name: string, volume: string, confirmNonce: string): Promise<void> {
    await this.post(`${this.path(name)}/volumes`, { volume, confirmNonce });
  }

  async stop(name: string): Promise<string> {
    return parseJobStarted(await this.post(`${this.path(name)}/stop`, {})).jobId;
  }

  async start(name: string): Promise<string> {
    return parseJobStarted(await this.post(`${this.path(name)}/start`, {})).jobId;
  }

  async removePreview(name: string, deleteVolumes: boolean): Promise<ComposeRemovePreview> {
    return parseRemovePreview(await this.post(`${this.path(name)}/remove/preview`, { deleteVolumes }));
  }

  async remove(name: string, request: RemoveRequest): Promise<string> {
    return parseJobStarted(await this.post(`${this.path(name)}/remove`, request)).jobId;
  }

  async unregister(name: string): Promise<void> {
    await firstValueFrom(this.http.delete<unknown>(this.path(name), { body: { confirmName: name } }));
  }

  /** Stand eines Jobs; öffnet nie den Passwort-Dialog (sonst jede Sekunde einer). */
  async job(jobId: string, from: number): Promise<ComposeJob> {
    const context = new HttpContext().set(NO_ELEVATION_PROMPT, true);
    return parseJob(await firstValueFrom(
      this.http.get<unknown>(`${this.jobPath(jobId)}`, { context, params: { from } }),
    ));
  }

  async cancel(jobId: string): Promise<void> {
    await this.post(`${this.jobPath(jobId)}/cancel`, {});
  }

  private post(url: string, body: unknown): Promise<unknown> {
    return firstValueFrom(this.http.post<unknown>(url, body));
  }

  private path(name: string): string {
    if (!isComposeName(name)) throw new ComposeInputError();
    return `${COMPOSE_URL}/${name}`;
  }

  private jobPath(jobId: string): string {
    if (!JOB_ID.test(jobId)) throw new ComposeInputError();
    return `${JOBS_URL}/${jobId}`;
  }
}
