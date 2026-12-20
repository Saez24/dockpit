import { StackResponseError, parseStackJobStatus, parseStackList } from './stack';
import { JOB_ID, TEST_STACK } from './stack.fixtures';
import { parseStackRemovePreview } from './stack-remove';
import { REMOVE_PREVIEW } from './stack-remove.fixtures';

describe('parseStackRemovePreview', () => {
  it('übernimmt eine gültige Vorschau und ergänzt uncheckedStacks', () => {
    const { uncheckedStacks: _, ...body } = REMOVE_PREVIEW;
    expect(parseStackRemovePreview(body, 'media', false).uncheckedStacks).toEqual([]);
  });

  it.each([
    ['falscher Name', { ...REMOVE_PREVIEW, name: 'other' }],
    ['andere Volume-Wahl', { ...REMOVE_PREVIEW, deleteVolumes: true }],
    ['unbekannte Klasse', { ...REMOVE_PREVIEW, containers: [{ ...REMOVE_PREVIEW.containers[0], class: 'x' }] }],
    ['entfernt mit Grund', { ...REMOVE_PREVIEW, networks: [{ name: 'n', remove: true, reason: 'keep' }] }],
    ['unbekannte Warnung', { ...REMOVE_PREVIEW, warnings: ['x'] }],
  ])('lehnt ab: %s', (_, body) => {
    expect(() => parseStackRemovePreview(body, 'media', false)).toThrow(StackResponseError);
  });
});

describe('Stack-Antworten nach dem Entfernen', () => {
  it.each(['removed', 'remove_partial'])('die Liste akzeptiert lastOutcome %s', (lastOutcome) => {
    const list = parseStackList({ stacks: [{ ...TEST_STACK, lastOutcome }], unmanagedProjects: [] });
    expect(list.stacks[0].lastOutcome).toBe(lastOutcome);
  });

  it('der Jobstatus kennt Phasen, Ergebnisse und Objekte des Entfernens', () => {
    const body = {
      jobId: JOB_ID, kind: 'stack_remove', stack: 'media', phase: 'removing', outcome: 'remove_partial', services: [],
      currentService: '', code: '', step: 'container_remove', notes: ['restart_failed'],
      objects: [{ kind: 'container', name: 'media-app-1', result: 'failed' }],
    };
    expect(parseStackJobStatus(body, JOB_ID).objects).toEqual(body.objects);
    expect(parseStackJobStatus({ ...body, phase: 'stopping', outcome: null }, JOB_ID).phase).toBe('stopping');
    expect(() => parseStackJobStatus({ ...body, objects: [{ kind: 'image', name: 'x', result: '' }] }, JOB_ID))
      .toThrow(StackResponseError);
  });
});
