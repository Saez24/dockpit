package dockeredit

import "strconv"

// stackRemoveAuditObject is one object of a removal event: Detail is the
// class or the planned action, or the result at the end.
type stackRemoveAuditObject struct {
	Kind, Name, ID, Detail string
}

// stackRemoveEventBytes bounds the object entries of one event, well below
// what [AuditEvent.Bound] would cut.
const stackRemoveEventBytes = 16 << 10

// stackRemoveEvents splits the objects of a removal over as many events of
// the same job as needed, so that none is cut (stack-remove spec §9). Every
// event carries the scalar fields of base; the first also deleteVolumes.
func stackRemoveEvents(base AuditEvent, deleteVolumes bool, objects []stackRemoveAuditObject) []AuditEvent {
	var events []AuditEvent
	ev := base
	ev.Paths = []string{"deleteVolumes"}
	ev.Values = map[string][2]string{"deleteVolumes": {"", strconv.FormatBool(deleteVolumes)}}
	size := 0
	for _, o := range objects {
		key := o.Kind + "s." + o.Name
		value := [2]string{o.ID, o.Detail}
		n := jsonStringLen(key) + valueEntryLen(key, value)
		if size > 0 && (size+n > stackRemoveEventBytes || len(ev.Paths) >= MaxAuditPaths) {
			events = append(events, ev)
			ev = base
			ev.Paths, ev.Values, size = nil, map[string][2]string{}, 0
		}
		// Unrelated containers may share the empty or a foreign name.
		for plain, i := key, 2; ; i++ {
			if _, dup := ev.Values[key]; !dup {
				break
			}
			key = plain + "." + strconv.Itoa(i)
		}
		ev.Paths = append(ev.Paths, key)
		ev.Values[key] = value
		size += n
	}
	return append(events, ev)
}

func (p *stackRemovePlan) auditObjects() []stackRemoveAuditObject {
	var out []stackRemoveAuditObject
	for _, c := range p.Containers {
		out = append(out, stackRemoveAuditObject{StackObjectContainer, c.Name, c.ID, c.Class})
	}
	for _, c := range p.unrelated {
		out = append(out, stackRemoveAuditObject{StackObjectContainer, c.Name, c.ID, c.Class})
	}
	action := func(kind string, list []removeResource) {
		for _, r := range list {
			detail := "remove"
			if !r.Remove {
				detail = "keep:" + r.Reason
			}
			out = append(out, stackRemoveAuditObject{kind, r.Name, r.ID, detail})
		}
	}
	action(StackObjectNetwork, p.Networks)
	action(StackObjectVolume, p.Volumes)
	return out
}

// auditResults lists every object of the journal and the kept ones with what
// happened to it.
func (j *removeJob) auditResults() []stackRemoveAuditObject {
	var out []stackRemoveAuditObject
	seen := map[string]bool{}
	add := func(kind, name, id string) {
		result := j.results[objectKey(kind, name)]
		if result == "" {
			result = StackObjectKept
		}
		seen[objectKey(kind, name)] = true
		out = append(out, stackRemoveAuditObject{kind, name, id, result})
	}
	for _, c := range j.rec.Removal.Containers {
		add(StackObjectContainer, c.Name, c.ID)
	}
	for _, n := range j.rec.Removal.Networks {
		add(StackObjectNetwork, n.Name, n.ID)
	}
	for _, v := range j.rec.Removal.Volumes {
		add(StackObjectVolume, v.Name, "")
	}
	if j.plan != nil {
		for _, o := range j.plan.auditObjects() {
			if o.Kind != StackObjectContainer && !seen[objectKey(o.Kind, o.Name)] {
				add(o.Kind, o.Name, o.ID)
			}
		}
	}
	return out
}

// StackRemovePreviewEvents adds the planned objects of a preview result to
// base, split like every removal event.
func StackRemovePreviewEvents(base AuditEvent, result *StackRemovePreview) []AuditEvent {
	var objects []stackRemoveAuditObject
	for _, c := range result.Containers {
		objects = append(objects, stackRemoveAuditObject{Kind: StackObjectContainer, Name: c.Name, Detail: c.Class})
	}
	add := func(kind string, list []StackRemoveResource) {
		for _, r := range list {
			detail := "remove"
			if !r.Remove {
				detail = "keep:" + r.Reason
			}
			objects = append(objects, stackRemoveAuditObject{Kind: kind, Name: r.Name, Detail: detail})
		}
	}
	add(StackObjectNetwork, result.Networks)
	add(StackObjectVolume, result.Volumes)
	base.Warnings = result.Warnings
	return stackRemoveEvents(base, result.DeleteVolumes, objects)
}

// StackRemoveEndEvents is the end of a removal job as dockpitd saw it. The
// job status does not carry deleteVolumes, so the events leave it out.
func StackRemoveEndEvents(base AuditEvent, objects []StackJobObject) []AuditEvent {
	list := make([]stackRemoveAuditObject, 0, len(objects))
	for _, o := range objects {
		list = append(list, stackRemoveAuditObject{Kind: o.Kind, Name: o.Name, Detail: o.Result})
	}
	return withoutDeleteVolumes(stackRemoveEvents(base, false, list))
}

// withoutDeleteVolumes drops the choice from events whose source does not
// know it.
func withoutDeleteVolumes(events []AuditEvent) []AuditEvent {
	events[0].Paths = events[0].Paths[1:]
	delete(events[0].Values, "deleteVolumes")
	return events
}
