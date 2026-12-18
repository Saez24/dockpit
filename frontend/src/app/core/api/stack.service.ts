import { HttpClient, HttpContext } from '@angular/common/http';
import { Service, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { NO_ELEVATION_PROMPT } from '../auth/auth.interceptor';
import {
  isStackName, parseApplyStarted, parseDiscardPreview, parseImportResult, parsePreparedCompose, parseSaveResult, parseStackDetail, parseStackJobStatus,
  parseStackList, parseStackPreview, parseStackSummary, parseValidateResult, STACK_JOB_ID, StackConfirm,
  StackDetail, StackDiscardPreview, StackImportResult, StackInputError, StackJobStatus, StackList, StackPreview, StackPreviewRequest, StackPreparedCompose, StackPrepareRequest,
  StackSaveResult, StackSummary, StackValidateResult,
} from './stack';

const BASE = '/api/docker/stacks';

/**
 * HTTP-Zugriff auf Stacks (docs/API.md „Stacks“). Gibt Promises zurück und **speichert nichts**:
 * kein Cache, kein Signal-Zustand (E5, stack-ui.md §1). Der Entwurf lebt nur in der Editor-Komponente.
 *
 * - Name bzw. Job-ID werden vor jeder Anfrage geprüft; ungültig → `StackInputError`, keine Anfrage.
 * - Jede Antwort wird geprüft; falsche Form → `StackResponseError`.
 * - CSRF-Header und Erhöhung (`403 elevation_required`) erledigt der Auth-Interceptor; Fehler kommen
 *   als HttpErrorResponse beim Aufrufer an.
 */
@Service()
export class StackService {
  private readonly http = inject(HttpClient);

  /** `GET /api/docker/stacks` (Sitzung). Die Liste der Seite lädt über `stacksResource`. */
  async list(): Promise<StackList> {
    return parseStackList(await firstValueFrom(this.http.get<unknown>(BASE)));
  }

  /** `GET …/{name}/status` (Sitzung): ein Listeneintrag. */
  async status(name: string): Promise<StackSummary> {
    return parseStackSummary(await firstValueFrom(this.http.get<unknown>(`${this.path(name)}/status`)));
  }

  /** `GET …/{name}` (Verwaltungszugriff): Entwurf mit YAML. */
  async get(name: string): Promise<StackDetail> {
    return parseStackDetail(await firstValueFrom(this.http.get<unknown>(this.path(name))), name);
  }

  /** `PUT …/{name}`; `baseRevision: ''` legt an (`409 stack_exists`, wenn es den Namen gibt). */
  async save(name: string, yaml: string, baseRevision: string): Promise<StackSaveResult> {
    return parseSaveResult(await firstValueFrom(this.http.put<unknown>(this.path(name), { yaml, baseRevision })));
  }

  /** Löst die vom Benutzer mitgelieferten Compose-Eingaben serverseitig auf. */
  async prepare(name: string, request: StackPrepareRequest): Promise<StackPreparedCompose> {
    return parsePreparedCompose(await firstValueFrom(this.http.post<unknown>(`${this.path(name)}/prepare`, request)));
  }

  /** Übernimmt ein bestehendes Compose-Projekt mit seiner Datei. */
  async importCompose(name: string, yaml: string): Promise<StackImportResult> {
    return parseImportResult(await firstValueFrom(this.http.post<unknown>(`${this.path(name)}/import`, { yaml })));
  }

  /** `POST …/{name}/validate`: prüft den ungespeicherten Text. */
  async validate(name: string, yaml: string): Promise<StackValidateResult> {
    return parseValidateResult(await firstValueFrom(this.http.post<unknown>(`${this.path(name)}/validate`, { yaml })));
  }

  /** `POST …/{name}/preview`: Vorschau mit Nonce (2 min, einmalig). */
  async preview(name: string, request: StackPreviewRequest): Promise<StackPreview> {
    const body = {
      revision: request.revision, waitSeconds: request.waitSeconds, keepBackup: request.keepBackup,
      ...(request.profiles?.length ? { profiles: request.profiles } : {}),
    };
    return parseStackPreview(await firstValueFrom(this.http.post<unknown>(`${this.path(name)}/preview`, body)), name);
  }

  /** `POST …/{name}/apply` → `202 {jobId}`. */
  async apply(name: string, confirm: StackConfirm): Promise<{ jobId: string }> {
    const body = { confirmNonce: confirm.confirmNonce, confirmName: confirm.confirmName };
    return parseApplyStarted(await firstValueFrom(this.http.post<unknown>(`${this.path(name)}/apply`, body)));
  }

  /** `POST …/{name}/discard/preview` ohne Body (ein Body ergäbe `400`). */
  async discardPreview(name: string): Promise<StackDiscardPreview> {
    return parseDiscardPreview(await firstValueFrom(this.http.post<unknown>(`${this.path(name)}/discard/preview`, null)), name);
  }

  /** `POST …/{name}/discard` → `204`. JSON-Antworttyp, damit Fehlerkörper geparst ankommen. */
  async discard(name: string, confirm: StackConfirm): Promise<void> {
    const body = { confirmNonce: confirm.confirmNonce, confirmName: confirm.confirmName };
    await firstValueFrom(this.http.post<null>(`${this.path(name)}/discard`, body));
  }

  /**
   * `GET /api/docker/stack-jobs/{jobId}` (Verwaltungszugriff ohne Verlängerung). Ohne Erhöhungsdialog:
   * ein `403` beendet das Polling beim Aufrufer (D4-3, stack-ui.md D-12).
   */
  async job(jobId: string): Promise<StackJobStatus> {
    if (!STACK_JOB_ID.test(jobId)) throw new StackInputError();
    const value = await firstValueFrom(this.http.get<unknown>(`/api/docker/stack-jobs/${encodeURIComponent(jobId)}`, {
      context: new HttpContext().set(NO_ELEVATION_PROMPT, true),
    }));
    return parseStackJobStatus(value, jobId);
  }

  private path(name: string): string {
    if (!isStackName(name)) throw new StackInputError();
    return `${BASE}/${encodeURIComponent(name)}`;
  }
}
