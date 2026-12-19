import { HttpClient } from '@angular/common/http';
import { Service, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import {
  isSecretFolderPath, parseSecretFolderApplied, parseSecretFolderPreview, parseSecretFolderRevokePreview, SECRET_FOLDER_ID,
  SecretFolderApplied, SecretFolderConfirm, SecretFolderFix, SecretFolderPreview, SecretFolderRevokePreview,
} from './secret-folder';
import { StackInputError } from './stack';

export const SECRET_FOLDERS_URL = '/api/docker/stack-folders';

/**
 * Ändernde Zugriffe auf die Secrets-Ordner (stack-folders.md §10); die Liste lädt
 * `secretFoldersResource`. Speichert nichts, Pfade stehen nie in der URL.
 */
@Service()
export class SecretFolderService {
  private readonly http = inject(HttpClient);

  /** `create` und `fix` werden immer ausdrücklich gesendet: ohne `fix` gälte `minimal`. */
  async preview(path: string, create: boolean, fix: SecretFolderFix): Promise<SecretFolderPreview> {
    if (!isSecretFolderPath(path)) throw new StackInputError();
    const body = { path, create, fix };
    return parseSecretFolderPreview(await firstValueFrom(this.http.post<unknown>(`${SECRET_FOLDERS_URL}/preview`, body)), path);
  }

  async apply(confirm: SecretFolderConfirm): Promise<SecretFolderApplied> {
    const body = { confirmNonce: confirm.confirmNonce, confirmName: confirm.confirmName };
    return parseSecretFolderApplied(await firstValueFrom(this.http.post<unknown>(`${SECRET_FOLDERS_URL}/apply`, body)));
  }

  /** Ohne Body (ein Body ergäbe `400`). */
  async revokePreview(id: string): Promise<SecretFolderRevokePreview> {
    return parseSecretFolderRevokePreview(await firstValueFrom(this.http.post<unknown>(`${this.path(id)}/revoke/preview`, null)), id);
  }

  async revoke(id: string, confirm: SecretFolderConfirm): Promise<void> {
    const body = { confirmNonce: confirm.confirmNonce, confirmName: confirm.confirmName };
    await firstValueFrom(this.http.post<null>(`${this.path(id)}/revoke`, body));
  }

  private path(id: string): string {
    if (!SECRET_FOLDER_ID.test(id)) throw new StackInputError();
    return `${SECRET_FOLDERS_URL}/${id}`;
  }
}
