import { ProjectState } from '../../../../core/api/compose';

/** Welche Aktionen beim Projektzustand sinnvoll sind; bei `partial` beide (Seite), `stop` zuerst (Liste). */
export const canStop = (state: ProjectState): boolean => state === 'running' || state === 'partial';
export const canStart = (state: ProjectState): boolean => state === 'stopped' || state === 'partial';
