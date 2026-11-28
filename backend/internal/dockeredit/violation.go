package dockeredit

// Violation is one reason why a spec or an existing container is rejected.
// Code comes from a fixed catalogue and never contains Docker raw text; Path
// names the offending field (e.g. "env.TZ", "HostConfig.Privileged").
type Violation struct {
	Code    string `json:"code"`
	Path    string `json:"path,omitempty"`
	Project string `json:"project,omitempty"` // only for compose_managed
}

// Violation codes. Clients branch on these; never change their spelling.
const (
	CodeInvalidValue     = "invalid_value"
	CodeTooLong          = "too_long"
	CodeTooMany          = "too_many"
	CodeDuplicate        = "duplicate"
	CodeLabelReserved    = "label_reserved"
	CodeLabelPrivileged  = "label_privileged"
	CodeCapForbidden     = "cap_forbidden"
	CodeCapNotAllowed    = "cap_not_allowed"
	CodeSecurityOpt      = "security_opt_forbidden"
	CodeHostNetwork      = "network_host_not_allowed"
	CodeNetworkMode      = "network_mode_forbidden"
	CodeNamespace        = "namespace_forbidden"
	CodePrivileged       = "privileged"
	CodeSysctls          = "sysctls_forbidden"
	CodeRuntime          = "runtime_forbidden"
	CodeDeviceRequests   = "device_requests_forbidden"
	CodeDeviceNotAllowed = "device_not_allowed"
	CodeDeviceType       = "device_type"
	CodeMaskedPaths      = "masked_paths_modified"
	CodeMountType        = "mount_type_forbidden"
	CodePropagation      = "bind_propagation_forbidden"
	CodeVolumeDriver     = "volume_driver_unsupported"
	CodeUnsupportedField = "unsupported_field"
	CodeComposeManaged   = "compose_managed"
	CodeSwarmManaged     = "swarm_managed"
	CodePortInUse        = "port_in_use"
	CodeEditUnsupported  = "edit_unsupported"
	CodeEditInProgress   = "edit_in_progress"
	// CodeNameReserved marks a name containing "-dockpit-bak-" anywhere,
	// in any case: such names belong to edit backups (S-2, K-1).
	CodeNameReserved = "name_reserved"

	CodeBindSourceMissing    = "bind_source_missing"
	CodeBindSourceType       = "bind_source_type"
	CodeBindSymlink          = "bind_symlink"
	CodeBindUntrustedPath    = "bind_untrusted_path"
	CodeBindNotUnderRoot     = "bind_not_under_root"
	CodeBindDenied           = "bind_denied"
	CodeBindDeniedSubmount   = "bind_denied_submount"
	CodeBindIdentityMismatch = "bind_identity_mismatch"
	CodeBindHomeTooBroad     = "bind_home_too_broad"
	CodeBindHomeOwner        = "bind_home_owner"
	CodeBindHomeForeign      = "bind_home_foreign"
	CodeBindHomeDotfile      = "bind_home_dotfile"
)

// StateCode returns the violation code for a container state that is not
// editable ("state_paused", ...).
func StateCode(state string) string { return "state_" + state }

func violation(code, path string) Violation { return Violation{Code: code, Path: path} }
