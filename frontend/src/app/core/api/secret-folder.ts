/**
 * Secrets-Ordner (docs/specs/stack-folders.md §10, backend/internal/secretfolder/types.go):
 * Typen, Antwortprüfung und Pfadform. Falsche Form → `StackResponseError`.
 */
import { StackResponseError } from './stack';

export interface SecretFolder {
  id: string;
  owner: string;
  ownerUid: number;
  own: boolean;
  /** Relativ zum Home des Owners (Policy: zum eigenen Home), ggf. escaped. */
  path: string;
  source: 'ui' | 'policy';
  state: 'active' | 'blocked' | 'missing';
  codes: string[];
}

/** Korrektur der Rechte (stack-folders.md §5). */
export type SecretFolderFix = 'none' | 'minimal' | 'strict';

export interface SecretFolderChange {
  op: 'mkdir' | 'chmod';
  /** Wie `SecretFolderFinding.entry`. */
  entry: string;
  /** Alter Modus, bei `mkdir` leer. */
  from: string;
  to: string;
}

/** Eigener abgebrochener Lauf (§7.5): Änderungen in der Reihenfolge des Zurücksetzens. */
export interface SecretFolderInterrupted {
  path: string;
  since: string;
  /** `command` stellt den alten Zustand her; bei nicht passenden Namen leer. */
  changes: (SecretFolderChange & { command: string })[];
  truncated: boolean;
}

export interface SecretFolderList {
  enabled: boolean;
  changesUnavailable: boolean;
  /** Leer, wenn das eigene Konto nicht zulässig ist. */
  home: string;
  interrupted: SecretFolderInterrupted[];
  folders: SecretFolder[];
}

export interface SecretFolderFinding {
  code: string;
  /** Relativ zum Home; `.` ist das Home selbst, `''` steht für `/` und `/home`. */
  entry: string;
  mode: string;
  manualCommand: string;
}

export interface SecretFolderPreview {
  path: string;
  changesUnavailable: boolean;
  findings: SecretFolderFinding[];
  /** Ohne `releasable` nur Information, ebenso `commands`. */
  changes: SecretFolderChange[];
  commands: string[];
  warnings: string[];
  releasable: boolean;
  confirmNonce: string;
  expiresAt: string;
}

export interface SecretFolderApplied {
  folder: SecretFolder;
  applied: SecretFolderChange[];
  undoCommands: string[];
  warnings: string[];
}

export interface SecretFolderRevokePreview {
  id: string;
  owner: string;
  ownerUid: number;
  own: boolean;
  path: string;
  createdAt: string;
  confirmName: string;
  confirmNonce: string;
  expiresAt: string;
}

export interface SecretFolderConfirm {
  confirmNonce: string;
  confirmName: string;
}

export const SECRET_FOLDER_ID = /^[0-9a-f]{16}$/;
const SEGMENT = /^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$/;

/** SF-10: 1 bis 8 Segmente, höchstens 255 Zeichen, ohne führenden oder abschließenden Schrägstrich. */
export function isSecretFolderPath(path: string): boolean {
  const parts = path.split('/');
  return path.length <= 255 && parts.length <= 8 && parts.every((part) => SEGMENT.test(part));
}

type Obj = Record<string, unknown>;

function obj(value: unknown): Obj {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) throw new StackResponseError();
  return value as Obj;
}
function str(value: unknown): string {
  if (typeof value !== 'string') throw new StackResponseError();
  return value;
}
function optStr(value: unknown): string {
  return value === undefined ? '' : str(value);
}
function bool(value: unknown): boolean {
  if (typeof value !== 'boolean') throw new StackResponseError();
  return value;
}
function num(value: unknown): number {
  if (typeof value !== 'number') throw new StackResponseError();
  return value;
}
function arr(value: unknown): unknown[] {
  if (!Array.isArray(value)) throw new StackResponseError();
  return value;
}
function oneOf<T extends string>(value: unknown, allowed: readonly T[]): T {
  if (!allowed.includes(value as T)) throw new StackResponseError();
  return value as T;
}

function folder(value: unknown): SecretFolder {
  const o = obj(value);
  return {
    id: str(o['id']), owner: str(o['owner']), ownerUid: num(o['ownerUid']), own: bool(o['own']), path: str(o['path']),
    source: oneOf(o['source'], ['ui', 'policy']), state: oneOf(o['state'], ['active', 'blocked', 'missing']),
    codes: arr(o['codes']).map(str),
  };
}

export function parseSecretFolderFindings(value: unknown): SecretFolderFinding[] {
  return arr(value).map((item) => {
    const o = obj(item);
    return { code: str(o['code']), entry: str(o['entry']), mode: optStr(o['mode']), manualCommand: optStr(o['manualCommand']) };
  });
}

function change(value: unknown): SecretFolderChange {
  const o = obj(value);
  return { op: oneOf(o['op'], ['mkdir', 'chmod']), entry: str(o['entry']), from: optStr(o['from']), to: str(o['to']) };
}

function interrupted(value: unknown): SecretFolderInterrupted {
  const o = obj(value);
  return {
    path: str(o['path']), since: str(o['since']), truncated: bool(o['truncated']),
    changes: arr(o['changes']).map((item) => ({ ...change(item), command: optStr(obj(item)['command']) })),
  };
}

export function parseSecretFolderList(value: unknown): SecretFolderList {
  const o = obj(value);
  return {
    enabled: bool(o['enabled']), changesUnavailable: bool(o['changesUnavailable']), home: str(o['home']),
    interrupted: arr(o['interrupted']).map(interrupted), folders: arr(o['folders']).map(folder),
  };
}

export function parseSecretFolderPreview(value: unknown, path: string): SecretFolderPreview {
  const o = obj(value);
  const preview: SecretFolderPreview = {
    path: str(o['path']), changesUnavailable: bool(o['changesUnavailable']),
    findings: parseSecretFolderFindings(o['findings']), changes: arr(o['changes']).map(change), commands: arr(o['commands']).map(str),
    warnings: arr(o['warnings']).map(str), releasable: bool(o['releasable']),
    confirmNonce: optStr(o['confirmNonce']), expiresAt: optStr(o['expiresAt']),
  };
  if (preview.path !== path || preview.releasable !== (preview.confirmNonce !== '')) throw new StackResponseError();
  return preview;
}

export function parseSecretFolderApplied(value: unknown): SecretFolderApplied {
  const o = obj(value);
  return {
    folder: folder(o['folder']), applied: arr(o['applied']).map(change), undoCommands: arr(o['undoCommands']).map(str),
    warnings: arr(o['warnings']).map(str),
  };
}

export function parseSecretFolderRevokePreview(value: unknown, id: string): SecretFolderRevokePreview {
  const o = obj(value);
  const preview: SecretFolderRevokePreview = {
    id: str(o['id']), owner: str(o['owner']), ownerUid: num(o['ownerUid']), own: bool(o['own']), path: str(o['path']),
    createdAt: str(o['createdAt']), confirmName: str(o['confirmName']), confirmNonce: str(o['confirmNonce']),
    expiresAt: str(o['expiresAt']),
  };
  if (preview.id !== id || preview.confirmName !== preview.path) throw new StackResponseError();
  return preview;
}
