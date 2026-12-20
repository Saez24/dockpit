package dockeredit

import "slices"

// Catalogues of the stack job status (stack spec §11.6). dockpitd checks
// every status field against them before it answers (§15); an unknown
// value is a 502 there. Each function returns a fresh slice.

// Steps a failed job reports besides its journal intents (§11.6, D4-6).
const (
	StackStepNetworkCheck  = "network_check"
	StackStepNetworkVerify = "network_verify"
	StackStepCheckBinds    = "check_binds"
	StackStepCreateFolders = "create_folders"
	StackStepUnknown       = "unknown"
)

// StackJobPhases returns the job phases of the status.
func StackJobPhases() []string {
	return append(slices.Clone(stackJobPhases), StackPhaseStopping, StackPhaseRemoving)
}

// StackServicePhases returns the service phases of the status.
func StackServicePhases() []string { return slices.Clone(stackSvcPhases) }

// StackActions returns the service actions of preview and status.
func StackActions() []string { return slices.Clone(stackActions) }

// StackJobOutcomes returns the final outcomes of a stack job.
func StackJobOutcomes() []string {
	return []string{OutcomeApplied, OutcomeRolledBack, OutcomeRollbackFailed, OutcomeInterrupted, OutcomeRemoved, OutcomeRemovePartial}
}

// StackJobCodes returns the codes of the status, including "" (no error).
func StackJobCodes() []string { return slices.Clone(stackJobCodes) }

// StackJobSteps returns the step catalogue: every job and service
// journal intent, the extra steps of §11.6 and the phase names the job
// reports when writing the journal at a phase change fails.
func StackJobSteps() []string {
	var out []string
	for _, l := range [][]string{stackJobIntents, stackSvcIntents, {
		StackStepNetworkCheck, StackStepNetworkVerify, StackStepCheckBinds, StackStepCreateFolders, StackStepUnknown,
		StackPhaseNetworks, StackPhaseVolumes, StackPhaseServices,
	}, stackRemoveIntents} {
		for _, s := range l {
			if s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}

// StackJobNotes returns the notes of the status (§11.6).
func StackJobNotes() []string {
	return []string{noteNotRemoved, noteNotListed, noteNetworkKept, noteVolumesKept, noteImageChanged, noteVolumeKept, noteRestartFailed, noteFolderKept}
}

// StackJobMessages returns the fixed messages of the status.
func StackJobMessages() []string {
	return []string{msgStackRunning, msgStackApplied, msgStackAppliedLeftover, msgStackRolledBack,
		msgStackRolledBackData, msgStackRollbackFailed, msgStackInterrupted,
		msgUpdateRunning, msgUpdateApplied, msgUpdateAppliedLeftover, msgUpdateRolledBack, msgUpdateRolledBackData,
		msgUpdateTagNotRestored, msgUpdateInterrupted,
		msgRemoveRunning, msgRemoveDone, msgRemoveDoneKept, msgRemovePartial, msgRemoveRolledBack, msgRemoveInterrupted, msgRemoveUncommitted}
}

// StackJobLastStates returns the runtime states of a failed service,
// including "" (none).
func StackJobLastStates() []string {
	return []string{"", lastStateCreated, lastStateExited, lastStateRestarting, lastStateUnhealthy}
}
