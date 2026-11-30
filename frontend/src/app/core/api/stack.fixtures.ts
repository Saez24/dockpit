import { StackDetail, StackList, StackSummary } from './stack';

/** Testdaten für Stacks (nur in Specs importiert). */
export const REV_A = 'A'.repeat(43);
export const REV_B = 'B'.repeat(43);
export const JOB_ID = 'abcdefghijklmnopqrstuv';

export const MEDIA: StackSummary = {
  name: 'media', state: 'ok', deployed: true, draftDiffersFromDeployed: true, lastOutcome: 'applied', applying: false,
  services: [
    { service: 'app', containerName: 'media-app-1', image: 'ghcr.io/x/app:2.1', state: 'running', health: 'healthy', sync: 'drift' },
    { service: 'db', containerName: 'media-db-1', image: 'postgres:16', state: 'exited', health: 'none', sync: 'in_sync' },
  ],
  orphanedServices: 2,
};

export const TEST_STACK: StackSummary = {
  name: 'test', state: 'ok', deployed: false, draftDiffersFromDeployed: false, lastOutcome: '', applying: false,
  services: [], orphanedServices: 0,
};

export const LIST: StackList = { stacks: [MEDIA, TEST_STACK], unmanagedProjects: ['nextcloud', 'immich'] };

export const MEDIA_YAML = [
  '# Medien',
  'services:',
  '  app:',
  '    image: ghcr.io/x/app:2.1',
  '    environment:',
  '      DB_PASS: geheim-123',
  '  db:',
  '    image: postgres:16',
  '',
].join('\n');

export const MEDIA_DETAIL: StackDetail = {
  name: 'media',
  draft: { yaml: MEDIA_YAML, revision: REV_A, savedAt: '2026-11-30T13:02:00Z', savedBy: 'admin' },
  deployed: { revision: REV_B, deployedAt: '2026-11-29T08:15:00Z', deployedBy: 'admin' },
  draftDiffersFromDeployed: true,
  state: 'ok',
  lastOutcome: 'applied',
};
