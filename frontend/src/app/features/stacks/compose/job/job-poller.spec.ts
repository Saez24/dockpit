import { HttpErrorResponse } from '@angular/common/http';
import { TestBed } from '@angular/core/testing';
import { JOB, composeJob } from '../../../../core/api/compose.fixtures';
import { ComposeService } from '../../../../core/api/compose.service';
import { COMPOSE_JOB_POLL_MS, ComposeJobPoller } from './job-poller';

describe('ComposeJobPoller', () => {
  let job: ReturnType<typeof vi.fn>;
  beforeEach(() => {
    vi.useFakeTimers();
    job = vi.fn();
    TestBed.configureTestingModule({ providers: [{ provide: ComposeService, useValue: { job } }] });
  });
  afterEach(() => {
    TestBed.resetTestingModule();
    vi.useRealTimers();
  });
  const start = () => TestBed.runInInjectionContext(() => new ComposeJobPoller(JOB));

  it('endet an outcome, nicht an phase, und fragt ab next weiter', async () => {
    job.mockResolvedValueOnce(composeJob({ phase: 'done', lines: ['a', 'b'], next: 2 }))
      .mockResolvedValueOnce(composeJob({ phase: 'done', outcome: 'applied', lines: ['c'], from: 5, next: 6 }));
    const poller = start();
    await vi.advanceTimersByTimeAsync(0);
    expect(poller.state()).toBe('polling');
    await vi.advanceTimersByTimeAsync(COMPOSE_JOB_POLL_MS);
    expect(job).toHaveBeenLastCalledWith(JOB, 2);
    expect(poller.state()).toBe('done');
    expect(poller.lines()).toEqual([{ n: 0, text: 'a' }, { n: 1, text: 'b' }, { n: 5, text: 'c' }]);
    expect(poller.gap()).toBe(true);
    await vi.advanceTimersByTimeAsync(10 * COMPOSE_JOB_POLL_MS);
    expect(job).toHaveBeenCalledTimes(2);
  });

  it.each([[403, 'elevation'], [404, 'lost']] as const)('%i beendet das Polling als %s', async (status, state) => {
    job.mockRejectedValue(new HttpErrorResponse({ status }));
    const poller = start();
    await vi.advanceTimersByTimeAsync(10 * COMPOSE_JOB_POLL_MS);
    expect(poller.state()).toBe(state);
    expect(job).toHaveBeenCalledTimes(1);
  });
});
