/** Testdaten für die Compose-API (nur in Specs eingebunden). */
import { CheckResult, ComposeDetail, ComposeJob, ComposeList, ComposeProject } from './compose';

export const composeProject = (name: string, patch: Partial<ComposeProject> = {}): ComposeProject => ({
  name, registered: true, adoptable: false, dir: `/home/alex/compose/${name}`, file: 'compose.yaml', owner: 'alex',
  state: 'running', containers: { total: 2, running: 2 }, foreignContainers: 0, fileState: 'ok', lastOutcome: '', ...patch,
});

export const composeList = (patch: Partial<ComposeList> = {}): ComposeList => ({
  availability: { ok: true, reason: '', version: '2.40.0', minVersion: '2.30.2' },
  dockerUnavailable: false, home: '/home/alex', projects: [composeProject('media')], ...patch,
});

export const composeDetail = (patch: Partial<ComposeDetail> = {}): ComposeDetail => ({
  name: 'web', dir: '/home/alex/compose/web', file: 'compose.yaml', owner: 'alex', yaml: 'services:\n', revision: 'r1',
  changedOutside: false, fileState: 'ok', writable: true, readonlyReason: '', acl: false, profiles: [], variables: [],
  varsRevision: '', lastOutcome: '', lastJobId: '', deployed: null, ...patch,
});

export const composeCheck = (patch: Partial<CheckResult> = {}): CheckResult => ({
  source: 'file', revision: 'r1', varsRevision: '', modelHash: 'h', profiles: [], availableProfiles: [], pull: 'missing',
  waitSeconds: 60, variables: [], findings: [], warnings: [], needsAck: [],
  plan: { services: [{ name: 'app', image: 'nginx:1' }], networks: [], volumes: [], folders: [], orphans: [], forceRecreate: false },
  inputs: [], binds: [], takeover: null, draft: null, selection: null, parentInterfaces: [], confirmNonce: 'n'.repeat(22),
  registryLogins: { used: [], skipped: [], storeUnreadable: false },
  expiresAt: new Date(Date.now() + 120_000).toISOString(), ...patch,
});

export const JOB = 'j'.repeat(22);

export const composeJob = (patch: Partial<ComposeJob> = {}): ComposeJob => ({
  jobId: JOB, stack: 'web', kind: 'deploy', phase: 'up', outcome: '', reason: '', objects: [], notes: [],
  forceRecreate: false, services: [], createdFolders: [], lines: [], from: 0, next: 0,
  startedAt: '2026-12-22T10:00:00Z', finishedAt: null, ...patch,
});
