/**
 * Registry-Anmeldungen (docs/API.md „Registry-Anmeldungen“, backend/internal/registryauth): Typen,
 * Antwortprüfung und Eingaberegeln. Kein Typ hier trägt ein Token: keine Antwort enthält eines, und
 * die Anfrage nimmt es nur als Parameter (S-17).
 */
import { Infer, arr, bool, num, obj, str } from './compose-schema';

const entry = obj({
  registry: str, username: str, updatedAt: str, updatedBy: str,
  /** `''`, `registry_auth_failed` oder `registry_auth_mirror`. */
  lastError: str,
  usedBy: obj({ count: num, names: arr(str), complete: bool }),
});
export type RegistryEntry = Infer<typeof entry>;
export const parseRegistryList: (v: unknown) => RegistryEntry[] = arr(entry);

export const parseRegistrySaved = obj({ registry: str, result: str, unverified: bool, registryAllowed: bool });
export type RegistrySaved = Infer<typeof parseRegistrySaved>;

// Dieselbe Form wie `dockeredit.ValidRegistry`: kleiner DNS-Name mit Punkt, ohne Port und IP-Literal.
const REGISTRY = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$/;
const HUB_ALIASES: readonly string[] = ['index.docker.io', 'registry-1.docker.io'];
const TOKEN_PREFIXES = ['ghp_', 'github_pat_', 'gho_', 'ghu_', 'ghs_', 'ghr_', 'glpat-', 'dckr_pat_', 'dckr_oat_'];

export type RegistryIssue = '' | 'format' | 'hub';
export function registryIssue(name: string): RegistryIssue {
  if (HUB_ALIASES.includes(name)) return 'hub';
  const last = name.slice(name.lastIndexOf('.') + 1);
  return name.length <= 253 && REGISTRY.test(name) && !/^\d+$/.test(last) ? '' : 'format';
}

export type UsernameIssue = '' | 'format' | 'token';
export function usernameIssue(name: string): UsernameIssue {
  if (TOKEN_PREFIXES.some((p) => name.startsWith(p))) return 'token';
  return name && new TextEncoder().encode(name).length <= 255 && !/[:\s\p{Cc}\p{Cf}]/u.test(name) ? '' : 'format';
}

/** 8 bis 2048 druckbare ASCII-Zeichen ohne Leerzeichen. */
export const isRegistryToken = (token: string): boolean => /^[\x21-\x7e]{8,2048}$/.test(token);
