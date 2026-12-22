package compose

import (
	"context"
	"errors"
	"fmt"
)

// The jobs of stop, start and remove: they change Docker through the engine
// only, under the same lock, marker and audit as a deployment.

// opEnd is how such a job ended; change is applied to project.json.
type opEnd struct {
	outcome, reason string
	change          func(p *project)
}

// opRun is what a job does.
type opRun func(ctx context.Context, j *job) opEnd

// startOp writes the marker and the start record and launches the job. release
// frees the job lock; it is the job's once ok.
func (s *Service) startOp(kind, phase, actor, name string, objects []JobObject, ev *AuditEvent,
	record func(AuditEvent) error, release func(), run opRun) (DeployResult, error) {
	var none DeployResult
	j := &job{id: newJobID(), user: actor, stack: name, kind: kind, phase: phase, objects: objects,
		services: []ServiceStatus{}, started: s.now().UTC()}
	marker, err := encodeJSON(jobFile{Version: 1, JobID: j.id, Stack: name, User: actor, StartedAt: j.started, Kind: kind})
	if err == nil {
		err = s.store.write(name, jobFileName, marker)
	}
	if err != nil {
		return none, fail(CodeStorage, "", err)
	}
	drop := func() {
		if err := s.store.remove(name, jobFileName); err != nil {
			s.log.Error("compose job file not removed", "stack", name, "error", err)
		}
	}
	ev.JobID = j.id
	start := *ev
	start.Operation, start.Outcome = ev.Operation+startSuffix, OutcomeSuccess
	start.Objects = auditObjects(objects)
	if record == nil {
		drop()
		return none, fail(CodeInternal, "", errors.New("no audit"))
	}
	if err := record(start); err != nil {
		drop()
		return none, fail(CodeInternal, "", fmt.Errorf("audit: %w", err))
	}
	end := *ev
	if !s.launch(j, release, func(ctx context.Context) { s.finishOp(j, end, run(ctx, j)) }) {
		drop()
		return none, &Error{Code: CodeBusy, RetryAfter: 5}
	}
	return DeployResult{JobID: j.id}, nil
}

// finishOp records the end of a job and publishes it.
func (s *Service) finishOp(j *job, ev AuditEvent, end opEnd) {
	err := s.update(j.stack, func(p *project) {
		p.LastJobID = j.id
		if end.change != nil {
			end.change(p)
		}
	})
	if err != nil {
		s.log.Error("compose job: state not stored", "stack", j.stack, "error", err)
	}
	if j.kind == KindRemove {
		s.pruneDeployed(j.stack)
	}
	if err := s.store.remove(j.stack, jobFileName); err != nil {
		s.log.Error("compose job file not removed", "stack", j.stack, "error", err)
	}
	ev.Outcome, ev.Reason = auditOutcome(end.outcome), end.reason
	ev.Objects = auditObjects(j.status(0).Objects)
	ev.DurationMS = s.now().Sub(j.started).Milliseconds()
	s.audit(ev)
	// The stack can be changed again when the outcome is visible.
	s.setActive("")
	j.set(func() { j.phase, j.outcome, j.reason, j.ending = PhaseDone, end.outcome, end.reason, s.now().UTC() })
}

func auditObjects(objects []JobObject) []string {
	out := []string{}
	for _, o := range objects {
		out = append(out, o.Kind+":"+o.Name+":"+o.Result)
	}
	return out
}

// result records what happened to the object i.
func (j *job) result(i int, result string) { j.set(func() { j.objects[i].Result = result }) }

func (j *job) note(note string) { j.set(func() { j.notes = append(j.notes, note) }) }

// stoppedBy is the outcome of a stop or start whose context ended.
func stoppedBy(ctx context.Context) opEnd {
	if errors.Is(context.Cause(ctx), errInterrupted) {
		return opEnd{outcome: JobInterrupted}
	}
	return opEnd{outcome: JobCancelled}
}
