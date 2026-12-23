package dockeredit

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
)

// Confirmation of the warnings of an update
// (docs/specs/updates-registry-settings.md §6.2).

// ErrCodeAckRequired: a warning of the plan is not in acknowledged.
const ErrCodeAckRequired = "ack_required"

const (
	// MaxUpdateApplyBody bounds the apply body of an update.
	MaxUpdateApplyBody = 2 << 10
	maxAcknowledged    = 32
)

var reWarningCode = regexp.MustCompile(`^[a-z_]{1,64}$`)

// UpdateApplyRequest is the apply body of a container and a stack update.
type UpdateApplyRequest struct {
	ConfirmNonce string   `json:"confirmNonce"`
	Acknowledged []string `json:"acknowledged,omitempty"`
	// ConfirmName is accepted and ignored until the web UI stops sending it
	// (step R6b).
	ConfirmName string `json:"confirmName,omitempty"`
}

// DecodeUpdateApply reads the apply body of an update strictly.
func DecodeUpdateApply(r io.Reader) (*UpdateApplyRequest, error) {
	var a UpdateApplyRequest
	if err := decodeStrict(r, MaxUpdateApplyBody, &a); err != nil {
		return nil, err
	}
	if !reJobID.MatchString(a.ConfirmNonce) || len(a.ConfirmName) > 128 || len(a.Acknowledged) > maxAcknowledged ||
		slices.ContainsFunc(a.Acknowledged, func(c string) bool { return !reWarningCode.MatchString(c) }) {
		return nil, fmt.Errorf("%w: apply fields", ErrSpec)
	}
	return &a, nil
}

// requireAck refuses a request that leaves a warning code of the plan out.
func requireAck(codes, acknowledged []string) *Error {
	for _, c := range codes {
		if !slices.Contains(acknowledged, c) {
			return editErr(ErrCodeAckRequired, errors.New("warning not acknowledged"))
		}
	}
	return nil
}

// newWarning reports whether now holds a warning that was not planned.
func newWarning(planned, now []string) bool {
	return slices.ContainsFunc(now, func(w string) bool { return !slices.Contains(planned, w) })
}
