import { DOCUMENT } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import { TestBed } from '@angular/core/testing';
import { StackJobStatus } from '../../../core/api/stack';
import { JOB_ID } from '../../../core/api/stack.fixtures';
import { StackService } from '../../../core/api/stack.service';
import { StackJobPoller } from './stack-job-poller';

describe('StackJobPoller', () => {
  const running: StackJobStatus = {
    jobId: JOB_ID, kind: 'stack', stack: 'media', phase: 'prepared', outcome: null,
    services: [], currentService: '', code: '', step: '', notes: [],
  };

  let job: ReturnType<typeof vi.fn<StackService['job']>>;
  let document: Document;
  let visibility: DocumentVisibilityState;
  let poller: StackJobPoller;

  beforeEach(() => {
    vi.useFakeTimers();
    job = vi.fn<StackService['job']>();
    TestBed.configureTestingModule({ providers: [{ provide: StackService, useValue: { job } }] });
    document = TestBed.inject(DOCUMENT);
    visibility = 'visible';
    vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility);
  });

  afterEach(() => {
    poller?.stop();
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  function start() {
    poller = TestBed.runInInjectionContext(() => new StackJobPoller(JOB_ID));
  }

  function show(state: DocumentVisibilityState) {
    visibility = state;
    document.dispatchEvent(new Event('visibilitychange'));
  }

  it('stoppt bei 403 bis zum ausdrücklichen Neustart und behält den letzten Stand', async () => {
    job.mockResolvedValueOnce(running)
      .mockRejectedValueOnce(new HttpErrorResponse({ status: 403, error: { error: 'elevation_required' } }))
      .mockResolvedValueOnce({ ...running, outcome: 'applied' });
    start();
    await vi.advanceTimersByTimeAsync(1000);
    expect(poller.state()).toBe('elevation');
    expect(poller.status()).toBe(running);
    expect(poller.updatedAt()).not.toBeNull();

    await vi.advanceTimersByTimeAsync(10000);
    expect(job).toHaveBeenCalledTimes(2);
    poller.resume();
    expect(job).toHaveBeenCalledTimes(3);
    await vi.advanceTimersByTimeAsync(10000);
    expect(poller.state()).toBe('done');
    expect(job).toHaveBeenCalledTimes(3);
  });

  it('stellt nach Zerstören des Besitzers keine neue Statusanfrage', async () => {
    job.mockRejectedValue(new HttpErrorResponse({ status: 403, error: { error: 'elevation_required' } }));
    start();
    await vi.advanceTimersByTimeAsync(0);
    expect(poller.state()).toBe('elevation');

    TestBed.resetTestingModule();
    poller.resume();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(job).toHaveBeenCalledOnce();
  });

  it('fragt bei Rückkehr zum Tab sofort ab und startet keine parallele Abfrage', async () => {
    let finish!: (status: StackJobStatus) => void;
    job.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }))
      .mockResolvedValue(running);
    start();

    await vi.advanceTimersByTimeAsync(5000);
    expect(job).toHaveBeenCalledTimes(1);
    finish(running);
    await vi.advanceTimersByTimeAsync(0);

    show('hidden');
    show('visible');
    expect(job).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(500);
    show('hidden');
    await vi.advanceTimersByTimeAsync(5000);
    expect(job).toHaveBeenCalledTimes(2);
    show('visible');
    expect(job).toHaveBeenCalledTimes(3);
  });
});
