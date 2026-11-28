import type { PullStatus } from './image-pull';
import type { PullEventSource } from './image-pull.service';

/* Testhilfen für Image laden (nur von *.spec.ts importiert, nicht im Bundle). */

export const JOB = 'Abcdefghijklmnopqrstuv';

export function pullStatus(patch: Partial<PullStatus> = {}): PullStatus {
  return {
    jobId: JOB, kind: 'pull', ref: 'docker.io/library/nginx:1.27', pinnedByDigest: false, phase: 'downloading', outcome: null,
    code: '', bytes: { current: 1048576, total: 4194304 }, layers: { total: 3, done: 1, cached: 0 }, imageId: null, ...patch,
  };
}

/** Steuerbare EventSource: `emit` für Server-Ereignisse, `fail` für Verbindungsfehler. */
export class FakePullSource implements PullEventSource {
  readyState = 1;
  closed = false;
  private readonly listeners = new Map<string, ((e: Event) => void)[]>();
  constructor(readonly url: string) {}
  addEventListener(type: string, listener: (e: Event) => void) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), listener]);
  }
  close() {
    this.closed = true;
    this.readyState = 2;
  }
  emit(type: string, data: unknown) {
    const e = new MessageEvent(type, { data: typeof data === 'string' ? data : JSON.stringify(data) });
    this.listeners.get(type)?.forEach((l) => l(e));
  }
  fail(readyState: number) {
    this.readyState = readyState;
    this.listeners.get('error')?.forEach((l) => l(new Event('error')));
  }
}
