/**
 * Einstellungen (docs/specs/updates-registry-settings.md §8, backend/internal/updatecheck/settings.go):
 * Typen und Antwortprüfung. Falsche Form → `StackResponseError`.
 */
import { StackResponseError } from './stack';

export const SETTINGS_URL = '/api/settings';

/** Auswahl der Oberfläche; die Richtlinie des Servers darf jeden Wert von 6 bis 168 setzen. */
export const INTERVAL_CHOICES = [6, 12, 24, 48, 168] as const;

const SOURCES = ['ui', 'policy', 'default'] as const;
const REGISTRY_SOURCES = ['policy', 'credential'] as const;

export interface SettingsRegistry {
  name: string;
  source: (typeof REGISTRY_SOURCES)[number];
}

export interface Settings {
  updateIntervalHours: number;
  source: (typeof SOURCES)[number];
  registries: SettingsRegistry[];
  enabled: boolean;
  /** `''`, `registries_not_set` oder `unavailable`. */
  reason: string;
  lastRunAt?: string;
  nextRunAt?: string;
}

const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);
const oneOf = (list: readonly string[], v: unknown) => typeof v === 'string' && list.includes(v);
const optionalString = (v: unknown) => v === undefined || typeof v === 'string';

export function parseSettings(v: unknown): Settings {
  if (!isRecord(v) || !Number.isInteger(v['updateIntervalHours']) || !oneOf(SOURCES, v['source'])
    || typeof v['enabled'] !== 'boolean' || typeof v['reason'] !== 'string'
    || !optionalString(v['lastRunAt']) || !optionalString(v['nextRunAt'])
    || !Array.isArray(v['registries'])
    || !v['registries'].every((r) => isRecord(r) && typeof r['name'] === 'string' && oneOf(REGISTRY_SOURCES, r['source']))) {
    throw new StackResponseError();
  }
  return v as unknown as Settings;
}
