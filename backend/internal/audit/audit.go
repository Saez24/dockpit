// Package audit schreibt sicherheitsrelevante Ereignisse als JSON-Zeilen
// (stdout -> journald, optional zusätzlich in eine Datei).
package audit

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/imagepull"
	"github.com/Saez24/dockpit/internal/registryauth"
	"github.com/Saez24/dockpit/internal/reqinfo"
	"github.com/Saez24/dockpit/internal/secretfolder"
	"github.com/Saez24/dockpit/internal/updateall"
	"github.com/Saez24/dockpit/internal/updatecheck"
)

// Logger writes audit events. It is safe for concurrent use.
type Logger struct{ l *slog.Logger }

// New returns a Logger writing JSON lines to w.
func New(w io.Writer) *Logger {
	return &Logger{l: slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			// The level only appears on lines above Info (warn events,
			// Elena E-3); ordinary audit lines stay as they were.
			if a.Key == slog.MessageKey || (a.Key == slog.LevelKey && a.Value.Any() == slog.LevelInfo) {
				return slog.Attr{}
			}
			return a
		},
	}))}
}

// OpenFile hängt an eine Datei an (Rechte 0600).
func OpenFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
}

// Event records an event with client IP and request ID of r (may be nil).
// JSON encoding prevents log injection. detail must never contain secrets.
func (a *Logger) Event(r *http.Request, user, event, detail string) {
	ip, id := "", ""
	if r != nil {
		if addr := reqinfo.ClientIP(r); addr.IsValid() {
			ip = addr.String()
		}
		id = reqinfo.ID(r.Context())
	}
	a.l.Info("", "audit", event, "user", user, "ip", ip, "detail", detail, "request_id", id)
}

// Attrs records an event with structured attributes (key/value pairs). The
// caller must never pass secrets; edit events carry only paths and
// non-confidential values (container-edit spec M3).
func (a *Logger) Attrs(user, event string, attrs ...any) {
	a.l.Info("", append([]any{"audit", event, "user", user}, attrs...)...)
}

// edit writes an edit event at Warn level when its Severity is "warn"
// (e.g. an unverified checked start, IP-7), otherwise at Info.
func (a *Logger) edit(ev dockeredit.AuditEvent, event string, attrs ...any) {
	level := slog.LevelInfo
	if ev.Severity == "warn" {
		level = slog.LevelWarn
	}
	a.l.Log(context.Background(), level, "", append([]any{"audit", event, "user", ev.User}, attrs...)...)
}

// Edit records whitelisted fields of an edit event with request correlation.
// The event is bounded first ([dockeredit.AuditEvent.Bound]): the web audit
// log keeps its own limits, whatever the helper or a handler put in.
func (a *Logger) Edit(r *http.Request, ev dockeredit.AuditEvent) {
	ev.Bound() // ev is a copy; Bound never touches the caller's slices or maps
	a.edit(ev, "docker_"+editEventName(ev), append([]any{"request_id", reqinfo.ID(r.Context()),
		"outcome", ev.Outcome, "container", ev.ContainerID, "name", ev.Name,
		"job", ev.JobID, "new_id", ev.NewID, "image_old", ev.ImageOld, "image_new", ev.ImageNew,
		"image_id_old", ev.ImageIDOld, "image_id_new", ev.ImageIDNew,
		"paths", ev.Paths, "paths_dropped", ev.PathsDropped, "values", ev.Values},
		append(editTail(ev), append(editNote(ev), stackStep(ev)...)...)...)...)
}

// stackStep returns the failed step of a dockpitd stack event (apply_end,
// stack spec §16), only when set; other lines stay as they were.
func stackStep(ev dockeredit.AuditEvent) []any {
	if !isStack(ev) || ev.Step == "" {
		return nil
	}
	return []any{"step", ev.Step}
}

// isStack reports whether ev belongs to a stack deployment, update or removal.
func isStack(ev dockeredit.AuditEvent) bool {
	return ev.Kind == dockeredit.KindStack || ev.Kind == dockeredit.KindStackUpdate || ev.Kind == dockeredit.KindStackRemove
}

// editNote returns the note of a dockpitd edit event, only when set (the
// remove operations, container-remove spec §11); other lines stay as they
// were.
func editNote(ev dockeredit.AuditEvent) []any {
	if ev.Note == "" {
		return nil
	}
	return []any{"note", ev.Note}
}

// editEventName selects the operation name after the "docker_" prefix.
// Edit names are kept for legacy operations (RM-13).
func editEventName(ev dockeredit.AuditEvent) string {
	switch {
	case ev.Kind == dockeredit.KindStackRemove:
		// stack_remove_preview, _start, _end, _recover, _denied. Before the
		// container remove operations, whose prefix it would match.
		name := strings.TrimPrefix(strings.TrimPrefix(ev.Operation, "stack_"), "remove_")
		return "stack_remove_" + name
	case ev.Kind == dockeredit.KindStackUpdate:
		// stack_update_preview, _apply_start, _apply_end, _recover, _denied.
		name := strings.TrimPrefix(strings.TrimPrefix(ev.Operation, "stack_update_"), "update_")
		return "stack_update_" + strings.TrimPrefix(name, "stack_")
	case ev.Kind == dockeredit.KindUpdate:
		// update_preview, update_apply_start, update_apply_end, update_recover.
		return "update_" + strings.TrimPrefix(ev.Operation, "update_")
	case strings.HasPrefix(ev.Operation, "create_"), ev.Operation == "checked_start",
		ev.Operation == "remove", strings.HasPrefix(ev.Operation, "remove_"):
		return ev.Operation
	case ev.Kind == dockeredit.KindStack:
		return "stack_" + strings.TrimPrefix(ev.Operation, "stack_")
	}
	return "edit_" + ev.Operation
}

// editTail returns the attributes from values_dropped to truncated shared
// by both edit sinks. values_dropped is left out when zero (A3-2); kind,
// mounts and the claimed duplicate template only when set, so edit lines
// stay as they were. A claimed template is never verified (S-1).
func editTail(ev dockeredit.AuditEvent) []any {
	var attrs []any
	if ev.ValuesDropped > 0 {
		attrs = append(attrs, "values_dropped", ev.ValuesDropped)
	}
	if ev.Kind != "" {
		attrs = append(attrs, "kind", ev.Kind)
	}
	if isStack(ev) {
		if ev.Revision != "" {
			attrs = append(attrs, "revision", ev.Revision)
		}
		if ev.DeployedRevision != "" {
			attrs = append(attrs, "deployed_revision", ev.DeployedRevision)
		}
	}
	// Stack project directory and foreign draft author (EF-7a, EF-9).
	if ev.ProjectDirectory != "" || ev.ProjectDirectoryOld != "" {
		attrs = append(attrs, "project_directory", ev.ProjectDirectory)
	}
	if ev.ProjectDirectoryOld != "" && ev.ProjectDirectoryOld != ev.ProjectDirectory {
		attrs = append(attrs, "project_directory_old", ev.ProjectDirectoryOld)
	}
	if ev.DraftSavedBy != "" {
		attrs = append(attrs, "draft_saved_by", ev.DraftSavedBy)
	}
	if ev.Action != "" {
		attrs = append(attrs, "action", ev.Action)
	}
	if ev.Severity != "" {
		attrs = append(attrs, "severity", ev.Severity)
	}
	if ev.DuplicateOfClaimed != "" {
		attrs = append(attrs, "duplicate_of_claimed", ev.DuplicateOfClaimed, "duplicate_of_verified", false)
	}
	// Mounts of the remove operations (RM-17): structured {kind, source,
	// target}, bounded by Bound; left out when empty.
	if len(ev.Mounts) > 0 || ev.MountsDropped > 0 {
		attrs = append(attrs, "mounts", ev.Mounts, "mounts_dropped", ev.MountsDropped)
	}
	// Env files an import read from the host: relative paths only (E4).
	if len(ev.EnvFiles) > 0 || ev.EnvFilesDropped > 0 || ev.EnvFilesRejected > 0 || ev.EnvFilesSecret > 0 {
		attrs = append(attrs, "env_files", ev.EnvFiles, "env_files_dropped", ev.EnvFilesDropped,
			"env_files_rejected", ev.EnvFilesRejected, "env_files_secret", ev.EnvFilesSecret)
	}
	if len(ev.Folders) > 0 {
		attrs = append(attrs, "folders", ev.Folders, "folders_mode", "0700")
	}
	if ev.EnvFilesUI > 0 {
		attrs = append(attrs, "env_files_ui", ev.EnvFilesUI, "env_folder_ids", ev.EnvFolderIDs)
	}
	if ev.Kind == dockeredit.KindStackUpdate {
		// The tags per reference are in values.
		attrs = append(attrs, "tag_write_attempted", ev.TagWriteAttempted, "tag_restored", ev.TagRestored,
			"warnings", ev.Warnings, "hints", ev.Hints)
	}
	if ev.ChangedFiles > 0 {
		attrs = append(attrs, "changed_files", ev.ChangedFiles)
	}
	if ev.Kind == dockeredit.KindStackRemove && len(ev.Warnings) > 0 {
		attrs = append(attrs, "warnings", ev.Warnings)
	}
	if ev.Kind == dockeredit.KindUpdate {
		// Every setting and resetting of the tag is part of the job's record
		// (container-update spec §11).
		attrs = append(attrs, "ref", ev.Ref, "remote_digest", ev.RemoteDigest, "image_id_tag", ev.ImageIDTag,
			"tag_write_attempted", ev.TagWriteAttempted, "tag_restored", ev.TagRestored,
			"warnings", ev.Warnings, "hints", ev.Hints, "image_fields", ev.ImageFields,
			"label_keys", ev.LabelKeys, "env_names", ev.EnvNames)
	}
	return append(attrs, "codes", ev.Codes, "codes_dropped", ev.CodesDropped,
		"adjustment_paths", ev.AdjustmentPaths, "adjustments_dropped", ev.AdjustmentsDropped,
		"truncated", ev.Truncated)
}

// HelperEdit records an edit event of the root helper in the journal, with
// the job fields dockpitd does not log. Like [Logger.Edit] it bounds the
// event first, so the line stays within
// [dockeredit.MaxAuditEventBytes] (A3).
func (a *Logger) HelperEdit(ev dockeredit.AuditEvent) {
	ev.Bound() // ev is a copy; Bound never touches the caller's slices or maps
	attrs := append([]any{"outcome", ev.Outcome, "container", ev.ContainerID, "name", ev.Name,
		"image_old", ev.ImageOld, "image_new", ev.ImageNew, "image_id_old", ev.ImageIDOld, "image_id_new", ev.ImageIDNew,
		"paths", ev.Paths, "paths_dropped", ev.PathsDropped, "values", ev.Values},
		editTail(ev)...)
	if isStack(ev) && ev.RequestID != "" {
		attrs = append(attrs, "request_id", ev.RequestID)
	}
	a.edit(ev, "helper_docker_"+editEventName(ev), append(attrs,
		"job", ev.JobID, "new_id", ev.NewID, "backup", ev.BackupName, "trigger_user", ev.TriggerUser,
		"step", ev.Step, "note", ev.Note, "duration_ms", ev.DurationMS)...)
}

// HelperFolder records a secret folder event of the root helper as
// helper_docker_stack_folder_<operation> (stack folders spec §11).
func (a *Logger) HelperFolder(ev secretfolder.AuditEvent) {
	a.Attrs(ev.User, "helper_docker_stack_folder_"+ev.Operation,
		append([]any{"request_id", ev.RequestID}, folderAttrs(ev)...)...)
}

// Folder records a secret folder event of dockpitd as
// docker_stack_folder_<operation> with request correlation.
func (a *Logger) Folder(r *http.Request, ev secretfolder.AuditEvent) {
	ip := ""
	if addr := reqinfo.ClientIP(r); addr.IsValid() {
		ip = addr.String()
	}
	a.Attrs(ev.User, "docker_stack_folder_"+ev.Operation,
		append([]any{"request_id", reqinfo.ID(r.Context()), "ip", ip}, folderAttrs(ev)...)...)
}

// folderAttrs are the fields of a folder event; every value is validated or
// from a fixed catalogue.
func folderAttrs(ev secretfolder.AuditEvent) []any {
	attrs := []any{"outcome", ev.Outcome, "path", ev.Path, "id", ev.ID, "owner", ev.Owner, "owner_uid", ev.OwnerUID,
		"create", ev.Create, "fix", ev.Fix, "created", ev.Created, "changed", ev.Changed,
		"codes", ev.Codes, "rolled_back", ev.RolledBack}
	if ev.UnitStopped != nil {
		attrs = append(attrs, "unit_stopped", *ev.UnitStopped)
	}
	if ev.Reason != "" {
		attrs = append(attrs, "reason", ev.Reason)
	}
	return attrs
}

// HelperPull records an image pull event of the root helper (image-pull
// spec §11) as helper_docker_<operation>. The event is bounded first.
func (a *Logger) HelperPull(ev imagepull.AuditEvent) {
	ev.Bound() // ev is a copy
	a.Attrs(ev.User, "helper_docker_"+ev.Operation, pullAttrs(ev)...)
}

// Pull records an image pull event of dockpitd as docker_<operation> with
// request correlation. The event is bounded first.
func (a *Logger) Pull(r *http.Request, ev imagepull.AuditEvent) {
	ev.Bound() // ev is a copy
	ip := ""
	if addr := reqinfo.ClientIP(r); addr.IsValid() {
		ip = addr.String()
	}
	a.Attrs(ev.User, "docker_"+ev.Operation,
		append([]any{"request_id", reqinfo.ID(r.Context()), "ip", ip}, pullAttrs(ev)...)...)
}

// pullAttrs are the whitelisted attributes of a pull event; registry raw
// text, tokens and raw input never reach them (IP-11).
func pullAttrs(ev imagepull.AuditEvent) []any {
	attrs := []any{"outcome", ev.Outcome, "code", ev.Code, "job", ev.JobID, "ref", ev.Ref, "registry", ev.Registry,
		"pinned_by_digest", ev.PinnedByDigest, "tag", ev.Tag, "digest", ev.Digest, "image_id", ev.ImageID,
		"repo_digest", ev.RepoDigest, "bytes_total", ev.BytesTotal, "layers", ev.Layers, "duration_ms", ev.DurationMS}
	if ev.Credential {
		attrs = append(attrs, "credential", true)
	}
	return attrs
}

// HelperUpdate records an update check event of the root helper as
// helper_docker_<operation> (container-update spec §11). A run record carries
// numbers only, never image names.
func (a *Logger) HelperUpdate(ev updatecheck.AuditEvent) {
	a.Attrs(ev.User, "helper_docker_"+ev.Operation, updateAttrs(ev)...)
}

// Update records an update check event of dockpitd as docker_<operation> with
// request correlation.
func (a *Logger) Update(r *http.Request, ev updatecheck.AuditEvent) {
	ip := ""
	if addr := reqinfo.ClientIP(r); addr.IsValid() {
		ip = addr.String()
	}
	a.Attrs(ev.User, "docker_"+ev.Operation,
		append([]any{"request_id", reqinfo.ID(r.Context()), "ip", ip}, updateAttrs(ev)...)...)
}

// updateAttrs are the whitelisted attributes of an update check event.
func updateAttrs(ev updatecheck.AuditEvent) []any {
	attrs := []any{"outcome", ev.Outcome}
	switch ev.Operation {
	case updatecheck.OpSettingsUpdate:
		if ev.OldHours != 0 {
			attrs = append(attrs, "old_interval_hours", ev.OldHours)
		}
		if ev.NewHours != 0 {
			attrs = append(attrs, "new_interval_hours", ev.NewHours)
		}
	case updatecheck.OpCheckRun:
		attrs = append(attrs, "checked", ev.Checked, "available", ev.Available, "errors", ev.Errors,
			"skipped", ev.Skipped, "duration_ms", ev.DurationMS)
	}
	if len(ev.Registries) > 0 {
		attrs = append(attrs, "credential_registries", ev.Registries)
	}
	return attrs
}

// HelperUpdateAll records an event of the job "Alle aktualisieren" of the
// root helper as helper_docker_<operation>.
func (a *Logger) HelperUpdateAll(ev updateall.AuditEvent) {
	a.Attrs(ev.User, "helper_docker_"+ev.Operation, updateAllAttrs(ev)...)
}

// UpdateAll records an event of dockpitd as docker_<operation> with request
// correlation.
func (a *Logger) UpdateAll(r *http.Request, ev updateall.AuditEvent) {
	ip := ""
	if addr := reqinfo.ClientIP(r); addr.IsValid() {
		ip = addr.String()
	}
	a.Attrs(ev.User, "docker_"+ev.Operation,
		append([]any{"request_id", reqinfo.ID(r.Context()), "ip", ip}, updateAllAttrs(ev)...)...)
}

// updateAllAttrs are the whitelisted attributes of an event of a run.
func updateAllAttrs(ev updateall.AuditEvent) []any {
	attrs := []any{"outcome", ev.Outcome, "job", ev.JobID}
	if ev.Starter != "" {
		attrs = append(attrs, "started_by", ev.Starter)
	}
	if ev.Reason != "" {
		attrs = append(attrs, "reason", ev.Reason)
	}
	if len(ev.Units) > 0 {
		attrs = append(attrs, "units", ev.Units)
	}
	if ev.UnitsDropped > 0 {
		attrs = append(attrs, "units_dropped", ev.UnitsDropped)
	}
	if ev.Operation == updateall.OpEnd {
		attrs = append(attrs, "updated", ev.Updated, "rolled_back", ev.RolledBack, "failed", ev.Failed,
			"skipped", ev.Skipped, "not_run", ev.NotRun)
	}
	return attrs
}

// HelperRegistry records a credential event of the root helper as
// helper_<operation>. The event has no field for a token.
func (a *Logger) HelperRegistry(ev registryauth.AuditEvent) {
	a.Attrs(ev.User, "helper_"+ev.Operation, registryAttrs(ev)...)
}

// HelperRegistrySync is [Logger.HelperRegistry] for the record that must exist
// before a credential changes: it reports a failed write.
func (a *Logger) HelperRegistrySync(ev registryauth.AuditEvent) error {
	return a.sync(ev.User, "helper_"+ev.Operation, registryAttrs(ev))
}

// Registry records a credential event of dockpitd as <operation> with request
// correlation.
func (a *Logger) Registry(r *http.Request, ev registryauth.AuditEvent) {
	ip := ""
	if addr := reqinfo.ClientIP(r); addr.IsValid() {
		ip = addr.String()
	}
	a.Attrs(ev.User, ev.Operation, append([]any{"request_id", reqinfo.ID(r.Context()), "ip", ip}, registryAttrs(ev)...)...)
}

// registryAttrs are the whitelisted attributes of a credential event.
func registryAttrs(ev registryauth.AuditEvent) []any {
	attrs := []any{"outcome", ev.Outcome, "registry", dockeredit.SanitizeRef(ev.Registry)}
	if ev.Operation == registryauth.OpSet || ev.Operation == registryauth.OpDelete {
		attrs = append(attrs, "username", ev.Username)
	}
	if ev.Operation == registryauth.OpSet {
		attrs = append(attrs, "result", ev.Result, "registry_allowed", ev.RegistryAllowed, "unverified", ev.Unverified)
	}
	return attrs
}

// HelperCompose records a compose event of the root helper as
// helper_compose_<operation> (stack-compose spec §12).
func (a *Logger) HelperCompose(ev compose.AuditEvent) {
	a.Attrs(ev.User, "helper_compose_"+ev.Operation, helperComposeAttrs(ev)...)
}

// HelperComposeSync is [Logger.HelperCompose] for a record that must exist
// before the operation goes on: it reports a failed write.
func (a *Logger) HelperComposeSync(ev compose.AuditEvent) error {
	return a.sync(ev.User, "helper_compose_"+ev.Operation, helperComposeAttrs(ev))
}

// Compose records a compose event of dockpitd as compose_<operation> with
// request correlation.
func (a *Logger) Compose(r *http.Request, ev compose.AuditEvent) {
	a.Attrs(ev.User, "compose_"+ev.Operation, webComposeAttrs(r, ev)...)
}

// ComposeSync is [Logger.Compose] reporting a failed write.
func (a *Logger) ComposeSync(r *http.Request, ev compose.AuditEvent) error {
	return a.sync(ev.User, "compose_"+ev.Operation, webComposeAttrs(r, ev))
}

// sync writes an event directly through the handler, which returns the error
// that [slog.Logger] drops.
func (a *Logger) sync(user, event string, attrs []any) error {
	rec := slog.NewRecord(time.Now(), slog.LevelInfo, "", 0)
	rec.Add(append([]any{"audit", event, "user", user}, attrs...)...)
	if err := a.l.Handler().Handle(context.Background(), rec); err != nil {
		return fmt.Errorf("write audit record: %w", err)
	}
	return nil
}

func helperComposeAttrs(ev compose.AuditEvent) []any {
	return append([]any{"request_id", ev.RequestID}, composeAttrs(ev)...)
}

func webComposeAttrs(r *http.Request, ev compose.AuditEvent) []any {
	ip := ""
	if addr := reqinfo.ClientIP(r); addr.IsValid() {
		ip = addr.String()
	}
	return append([]any{"request_id", reqinfo.ID(r.Context()), "ip", ip}, composeAttrs(ev)...)
}

// composeAttrs are the fields of a compose event, without values, YAML or
// lines of a .env file.
func composeAttrs(ev compose.AuditEvent) []any {
	attrs := []any{"outcome", ev.Outcome, "stack", ev.Stack}
	add := func(key string, value any, set bool) {
		if set {
			attrs = append(attrs, key, value)
		}
	}
	add("services", ev.Services, len(ev.Services) > 0)
	add("services_lost", ev.Lost, len(ev.Lost) > 0)
	add("registries", ev.Registries, len(ev.Registries) > 0)
	add("networks", ev.Networks, len(ev.Networks) > 0)
	add("volumes", ev.Volumes, len(ev.Volumes) > 0)
	add("driver", ev.Driver, ev.Driver != "")
	add("parent", ev.Parent, ev.Parent != "")
	add("subnet", ev.Subnet, ev.Subnet != "")
	add("gateway", ev.Gateway, ev.Gateway != "")
	add("ip_range", ev.IPRange, ev.IPRange != "")
	add("dir", ev.Dir, ev.Dir != "")
	add("file", ev.File, ev.File != "")
	add("owner_uid", ev.OwnerUID, ev.OwnerUID != 0)
	add("revision", ev.Revision, ev.Revision != "")
	add("base_revision", ev.BaseRevision, ev.BaseRevision != "")
	add("vars", ev.Vars, len(ev.Vars) > 0)
	add("removed", ev.Removed, len(ev.Removed) > 0)
	add("skipped", ev.Skipped, ev.Skipped > 0)
	add("created_dirs", ev.CreatedDirs, len(ev.CreatedDirs) > 0)
	add("reason", ev.Reason, ev.Reason != "")
	add("source", ev.Source, ev.Source != "")
	add("pull", ev.Pull, ev.Pull != "")
	add("model_hash", ev.ModelHash, ev.ModelHash != "")
	add("profiles", ev.Profiles, len(ev.Profiles) > 0)
	add("warnings", ev.Warnings, len(ev.Warnings) > 0)
	add("needs_ack", ev.NeedsAck, len(ev.NeedsAck) > 0)
	add("findings", ev.Findings, len(ev.Findings) > 0)
	add("containers", ev.Containers, len(ev.Containers) > 0)
	add("force_recreate", ev.ForceRecreate, ev.ForceRecreate)
	add("changed_files", ev.ChangedFiles, ev.ChangedFiles > 0)
	add("duration_ms", ev.DurationMS, ev.DurationMS > 0)
	add("job", ev.JobID, ev.JobID != "")
	add("draft_author", ev.DraftAuthor, ev.DraftAuthor != "")
	add("images", ev.Images, len(ev.Images) > 0)
	add("origin_dirs", ev.OriginDirs, len(ev.OriginDirs) > 0)
	add("delete_volumes", ev.DeleteVolumes, ev.DeleteVolumes)
	add("objects", ev.Objects, len(ev.Objects) > 0)
	add("old_owner", ev.OldOwner, ev.OldOwner != "")
	return attrs
}
