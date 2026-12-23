package api

import (
	"net/http"
	"slices"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/httpjson"
)

// Fixed vocabularies of the stack routes (stack spec §14, §15). dockpitd
// cannot import the parser (package stackspec, YAML), so the finding codes
// are listed here; TestStackFindingCodesCoverHelper keeps them in step
// with the helper sources.

// stackAllowed is the whitelist of status and code of the stack routes.
// Every other combination becomes 502 docker_error.
var stackAllowed = map[int][]string{
	http.StatusBadRequest: {"invalid_input"},
	http.StatusForbidden:  {"elevation_required", "denied"},
	http.StatusNotFound:   {"stack_not_found", "not_found"},
	http.StatusConflict: {"stack_exists", "stack_revision_conflict", "stack_name_foreign", "stack_state_ambiguous",
		"stack_service_state", "stack_storage_invalid", "stack_deployed", "busy", "conflict", "port_in_use", "edit_in_progress",
		dockeredit.ErrCodeCheckStale, dockeredit.ErrCodeStackOutOfSync, dockeredit.ErrCodeAckRequired},
	http.StatusUnprocessableEntity: {"yaml_invalid", "stack_invalid", "stack_limit", "stack_unsupported",
		"stack_budget_exceeded", "policy_violation", "invalid_input", "image_missing", "no_changes",
		dockeredit.ErrCodeCheckDisabled, dockeredit.ErrCodeUpdateUnsupported, dockeredit.ErrCodeNoUpdate},
	http.StatusTooManyRequests:     {"rate_limited", "too_many_confirmations"},
	http.StatusInternalServerError: {"internal"},
	http.StatusServiceUnavailable:  {"stack_unavailable", "docker_unavailable"},
}

// stackOutcomes are the web audit outcomes of the public codes (§16).
var stackOutcomes = map[string]string{
	"invalid_input": "invalid", "bad_request": "invalid", "yaml_invalid": "invalid", "stack_invalid": "invalid",
	"stack_limit": "invalid", "image_missing": "invalid", "no_changes": "invalid", "stack_not_found": "invalid",
	"not_found": "invalid", "elevation_required": "denied", "denied": "denied", dockeredit.ErrCodeAckRequired: "denied", "policy_violation": "policy_violation",
	"stack_exists": "conflict", "stack_revision_conflict": "conflict", "stack_name_foreign": "conflict",
	"stack_state_ambiguous": "conflict", "stack_service_state": "conflict", "stack_storage_invalid": "conflict",
	"stack_deployed": "conflict", "conflict": "conflict", "port_in_use": "conflict", "edit_in_progress": "conflict",
	"busy": "busy", "rate_limited": "rate_limited", "too_many_confirmations": "rate_limited",
	"stack_unsupported": "unavailable", "stack_unavailable": "unavailable", "docker_unavailable": "unavailable",
	"internal": "unavailable", "docker_error": "unavailable", "helper_unavailable": "unavailable",
	"stack_budget_exceeded": "budget_exceeded",
	"update_check_disabled": "invalid", "update_unsupported": "invalid", "no_update": "invalid",
	"check_stale": "conflict", "stack_out_of_sync": "conflict",
}

// stackServiceBlockingStates are the states of stack_service_state (§10.1).
var stackServiceBlockingStates = []string{"paused", "restarting", "removing", "dead"}

// stackFindingCodes are the codes a finding may carry: the parser codes of
// §14 and the policy and network codes of the shared container checks.
var stackFindingCodes = setOf(
	// YAML hardening and structure (§5, §14).
	"yaml_too_large", "yaml_encoding", "yaml_empty", "yaml_too_deep", "yaml_syntax", "yaml_multi_document",
	"yaml_too_many_nodes", "yaml_anchor", "yaml_alias", "yaml_merge_key", "yaml_tag", "yaml_complex_key",
	"yaml_duplicate_key", "findings_truncated",
	// Compose subset (§4, §14).
	"type_invalid", "key_unsupported", "required_missing", "service_limit", "service_name_invalid",
	"project_name_mismatch", "version_obsolete", "container_name_duplicate", "command_string_unsupported",
	"env_passthrough_unsupported", "env_file_outside_project", "env_duplicate", "label_duplicate", "extra_host_duplicate", "invalid_value",
	"interpolation_unsupported", "network_mode_unsupported", "bind_relative", "anonymous_volume_unsupported",
	"volume_unknown", "value_conflict", "privileged_forbidden", "pull_policy_unsupported", "depends_on_unknown",
	"depends_on_cycle", "depends_on_condition_unsupported", "depends_on_requires_healthcheck",
	"stack_profile_unknown", "stack_profile_dependency_inactive",
	// Networks and volumes (§4.4, §4.5, ST-20).
	"network_unknown", "network_external_missing", "network_external_create", "network_driver_unsupported", "network_name_conflict",
	"network_config_changed", "network_subnet_overlap", "network_subnet_host_overlap", "network_subnet_not_private",
	"network_ipv6_requires_subnet", "network_key_invalid", "volume_key_invalid", "volume_external_missing",
	"volume_name_conflict",
	// Shared container checks (violation.go, network.go).
	dockeredit.CodeBindDenied, dockeredit.CodeBindDeniedSubmount, dockeredit.CodeBindHomeDotfile,
	dockeredit.CodeBindHomeForeign, dockeredit.CodeBindHomeOwner, dockeredit.CodeBindHomeTooBroad,
	dockeredit.CodeBindIdentityMismatch, dockeredit.CodeBindNotUnderRoot, dockeredit.CodeBindSourceMissing,
	dockeredit.CodeBindSourceType, dockeredit.CodeBindSymlink, dockeredit.CodeBindUntrustedPath,
	dockeredit.CodeCapForbidden, dockeredit.CodeCapNotAllowed, dockeredit.CodeComposeManaged,
	dockeredit.CodeDeviceNotAllowed, dockeredit.CodeDeviceRequests, dockeredit.CodeDeviceType,
	dockeredit.CodeDuplicate, dockeredit.CodeEditInProgress, dockeredit.CodeEditUnsupported,
	dockeredit.CodeHostNetwork, dockeredit.CodeLabelPrivileged, dockeredit.CodeLabelReserved,
	dockeredit.CodeMaskedPaths, dockeredit.CodeMountType, dockeredit.CodeNameReserved, dockeredit.CodeNamespace,
	dockeredit.CodeNetworkMode, dockeredit.CodePortInUse, dockeredit.CodePrivileged, dockeredit.CodePropagation,
	dockeredit.CodeRuntime, dockeredit.CodeSecurityOpt, dockeredit.CodeSwarmManaged, dockeredit.CodeSysctls,
	dockeredit.CodeTooLong, dockeredit.CodeTooMany, dockeredit.CodeUnsupportedField, dockeredit.CodeVolumeDriver,
	dockeredit.CodeIPConflict, dockeredit.CodeIPOutsideSubnet, dockeredit.CodeIPRequiresSubnet,
	dockeredit.CodeNetworkUnsupported, dockeredit.CodeNameInUse,
)

// stackServiceWarnings are the per-service warnings of the preview: those
// of edit and create plus the stack warnings (§14).
var stackServiceWarnings = setOf(
	dockeredit.WarnHostNetwork, dockeredit.WarnWritableHome, dockeredit.WarnWritableBind, dockeredit.WarnEntrypointCmd,
	dockeredit.WarnSharedVolume, dockeredit.WarnBindsUnchecked, dockeredit.WarnDiffUnavailable,
	dockeredit.WarnRollbackDataCompat, dockeredit.WarnHealthStartPeriod, dockeredit.WarnImageTagMoved,
)

// stackUpdateServiceWarnings are the per-service warnings of the update
// preview: the deployment ones plus those of a new image (§7.4).
var stackUpdateServiceWarnings = setOf(
	dockeredit.WarnHostNetwork, dockeredit.WarnWritableHome, dockeredit.WarnWritableBind, dockeredit.WarnEntrypointCmd,
	dockeredit.WarnSharedVolume, dockeredit.WarnBindsUnchecked, dockeredit.WarnDiffUnavailable,
	dockeredit.WarnRollbackDataCompat, dockeredit.WarnHealthStartPeriod,
	dockeredit.WarnImageUserRoot, dockeredit.WarnImageNewPorts, dockeredit.WarnOriginUnverified,
	dockeredit.WarnWritableLayer,
)

// stackUpdateWarnings are the stack-wide warnings of the update preview.
var stackUpdateWarnings = setOf(dockeredit.WarnOrphanedServices, dockeredit.WarnSharedTag, dockeredit.WarnTagPointsElsewhere)

// stackJobHints are the hints of a stack update job (§7.3).
var stackJobHints = setOf("tag_restore_failed", "tag_moved_externally")

// Catalogues of the job status (§11.6), taken from the helper's package
// so both sides share one definition.
var (
	stackJobPhases     = setOf(dockeredit.StackJobPhases()...)
	stackServicePhases = setOf(dockeredit.StackServicePhases()...)
	stackActions       = setOf(dockeredit.StackActions()...)
	stackJobOutcomes   = setOf(dockeredit.StackJobOutcomes()...)
	stackJobCodes      = setOf(dockeredit.StackJobCodes()...)
	stackJobSteps      = setOf(dockeredit.StackJobSteps()...)
	stackJobNotes      = setOf(dockeredit.StackJobNotes()...)
	stackJobMessages   = setOf(dockeredit.StackJobMessages()...)
	stackLastStates    = setOf(dockeredit.StackJobLastStates()...)
	// stackLastOutcomes are the lastOutcome values of stack.json; timeout
	// is an older spelling the store still accepts.
	stackLastOutcomes = setOf("", dockeredit.OutcomeApplied, dockeredit.OutcomeRolledBack,
		dockeredit.OutcomeRollbackFailed, dockeredit.OutcomeInterrupted, dockeredit.OutcomeRemoved,
		dockeredit.OutcomeRemovePartial, "timeout")

	// Catalogues of the removal (stack-remove spec §4, §7).
	stackRemoveClasses  = setOf(dockeredit.StackRemoveClasses()...)
	stackRemoveStates   = setOf(dockeredit.StackRemoveStates()...)
	stackRemoveReasons  = setOf(dockeredit.StackRemoveReasons()...)
	stackRemoveWarnings = setOf(dockeredit.StackRemoveWarnings()...)
	stackObjectResults  = setOf(dockeredit.StackObjectResults()...)
)

func setOf(values ...string) map[string]bool {
	m := make(map[string]bool, len(values))
	for _, v := range values {
		m[v] = true
	}
	return m
}

// stackErrorBody is the client error body of the stack routes. Every
// detail is checked and only set for the code it belongs to.
type stackErrorBody struct {
	Error         httpjson.Code                  `json:"error"`
	Findings      []dockeredit.StackFinding      `json:"findings,omitempty"`
	MissingImages []dockeredit.StackMissingImage `json:"missingImages,omitempty"`
	Service       string                         `json:"service,omitempty"`
	// Status belongs to update_unsupported, Code to check_stale.
	Status           string `json:"status,omitempty"`
	Code             string `json:"code,omitempty"`
	State            string `json:"state,omitempty"`
	EstimatedSeconds *int   `json:"estimatedSeconds,omitempty"`
	BudgetSeconds    *int   `json:"budgetSeconds,omitempty"`
}

var stackDockerError = stackErrorBody{Error: httpjson.CodeDockerError}

// publicStackError maps a helper failure to the public answer (§14, §15):
// a missing route is 503 stack_unavailable, a pair outside stackAllowed
// or a detail that fails its check is 502 docker_error.
func publicStackError(f *helperapi.StackFailure) (int, stackErrorBody) {
	if f.RouteMissing {
		return http.StatusServiceUnavailable, stackErrorBody{Error: "stack_unavailable"}
	}
	if !slices.Contains(stackAllowed[f.Status], f.Code) {
		return http.StatusBadGateway, stackDockerError
	}
	body := stackErrorBody{Error: httpjson.Code(f.Code)}
	d := f.Detail
	if d == nil {
		d = &dockeredit.StackFailure{}
	}
	if checkStackFindings(d.Findings) != nil {
		return http.StatusBadGateway, stackDockerError
	}
	body.Findings = d.Findings
	switch f.Code {
	case dockeredit.ErrCodeUpdateUnsupported:
		// A platform mismatch has no status.
		if slices.Contains(updateStatuses, d.Status) {
			body.Status = d.Status
		}
	case dockeredit.ErrCodeCheckStale:
		if slices.Contains(checkCodes, d.CheckCode) {
			body.Code = d.CheckCode
		}
	case "image_missing":
		if checkMissingImages(d.MissingImages) != nil {
			return http.StatusBadGateway, stackDockerError
		}
		body.MissingImages = d.MissingImages
	case "stack_service_state":
		if !stackServiceRe.MatchString(d.Service) || !slices.Contains(stackServiceBlockingStates, d.State) {
			return http.StatusBadGateway, stackDockerError
		}
		body.Service, body.State = d.Service, d.State
	case "stack_budget_exceeded":
		if d.EstimatedSeconds < 0 || d.BudgetSeconds <= 0 {
			return http.StatusBadGateway, stackDockerError
		}
		est, budget := d.EstimatedSeconds, d.BudgetSeconds
		body.EstimatedSeconds, body.BudgetSeconds = &est, &budget
	}
	return f.Status, body
}
