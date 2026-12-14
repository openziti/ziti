package xgress_edge

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/openziti/channel/v5"
	sdk "github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/ctrl_msg"
	"github.com/openziti/ziti/v2/router/posture"
)

var _ error = (*EdgeError)(nil)

type EdgeError struct {
	Message string `json:"message"`
	Code    uint32 `json:"code"`
	// Cause never rides the wire: a non-nil error marshals as a JSON object the SDK cannot
	// unmarshal into its error-typed field, which would discard the whole structured error.
	// It is for the router's log; constructors put in Message only what the client may see.
	Cause     error         `json:"-"`
	RetryHint sdk.RetryHint `json:"retryHint"`
	// FailingPostureCheckIds carries the ids of the posture checks that denied access when Code
	// is ErrorCodePostureCheckFailed. Field name matches the SDK's edge.Error.
	FailingPostureCheckIds []string `json:"failingPostureCheckIds,omitempty"`
}

func (e EdgeError) Error() string {
	ret := fmt.Errorf("code: %d, message: %s", e.Code, e.Message).Error()

	if e.Cause != nil {
		ret += fmt.Sprintf(", Cause: %v", e.Cause)
	}

	return ret
}

func (e EdgeError) Unwrap() error {
	return e.Cause
}

func (e EdgeError) ApplyToMsg(msg *channel.Message) {
	errAsJson, err := json.Marshal(e)

	if err != nil {
		return
	}
	if len(errAsJson) > 0 {
		msg.Headers.PutStringHeader(sdk.StructuredError, string(errAsJson))
		msg.Headers.PutUint32Header(sdk.ErrorCodeHeader, e.Code)
	}
}

// serviceNotFoundMessage is the whole message of every refusal for an unknown or disabled service,
// so the two can't be told apart.
const serviceNotFoundMessage = "service not found"

// NewAccessDeniedError classifies an access-check failure into a structured EdgeError: a disabled
// service and one not in the data model (common.ErrServiceNotFound) get the same invalid-service
// reply, so the caller learns only that the service isn't available; posture denials (policies grant
// access but checks fail) carry ErrorCodePostureCheckFailed plus the failing check ids; everything
// else, including no granting policies, is a plain access denial. None is marked non-retriable,
// since the router's data model can lag the controller. The cause stays on the EdgeError for logging
// and is never sent.
func NewAccessDeniedError(err error) *EdgeError {
	if errors.Is(err, posture.ErrServiceDisabled) || errors.Is(err, common.ErrServiceNotFound) {
		return &EdgeError{
			Message: serviceNotFoundMessage,
			Code:    sdk.ErrorCodeInvalidService,
			Cause:   err,
		}
	}

	edgeErr := &EdgeError{
		Message: err.Error(),
		Code:    sdk.ErrorCodeAccessDenied,
		Cause:   err,
	}

	var policyErrs *posture.PolicyAccessErrors
	if errors.As(err, &policyErrs) {
		edgeErr.Code = sdk.ErrorCodePostureCheckFailed
		seen := map[string]struct{}{}
		for _, policyErr := range *policyErrs {
			for _, checkId := range policyErr.FailingCheckIds {
				if _, dup := seen[checkId]; !dup {
					seen[checkId] = struct{}{}
					edgeErr.FailingPostureCheckIds = append(edgeErr.FailingPostureCheckIds, checkId)
				}
			}
		}
		sort.Strings(edgeErr.FailingPostureCheckIds)
	}

	return edgeErr
}

// NewServiceSessionDenialError classifies a service-session validation failure: disabled and unknown
// services, policy and posture denials map exactly as NewAccessDeniedError does, and anything else
// (parse failures, expired or mistyped tokens) is an invalid session.
func NewServiceSessionDenialError(err error) *EdgeError {
	var policyErrs *posture.PolicyAccessErrors
	var noPolicies *posture.NoPoliciesError
	if errors.Is(err, posture.ErrServiceDisabled) || errors.Is(err, common.ErrServiceNotFound) ||
		errors.As(err, &policyErrs) || errors.As(err, &noPolicies) {
		return NewAccessDeniedError(err)
	}
	return &EdgeError{Message: err.Error(), Code: sdk.ErrorCodeInvalidSession, Cause: err}
}

// NewInvalidApiSessionTokenError creates a new EdgeError with the code ErrorInvalidApiSessionToken and the provided message.
func NewInvalidApiSessionTokenError(msg string) *EdgeError {
	return &EdgeError{Message: msg, Code: sdk.ErrorCodeInvalidApiSession}
}

// NewInvalidApiSessionType creates an EdgeError with the ErrorInvalidApiSessionType" code and the provided message.
func NewInvalidApiSessionType(msg string) *EdgeError {
	return &EdgeError{Message: msg, Code: sdk.ErrorCodeInvalidApiSessionType}
}

// newEdgeErrorFromCtrlError rebuilds a controller error reply as an EdgeError so the code and
// retry hint reach the SDK, which otherwise sees only the message text and cannot classify the
// failure. Returns a plain error if the reply carries no code, as older controllers may not.
func newEdgeErrorFromCtrlError(msg *channel.Message, errMsg string) error {
	code, found := msg.GetUint32Header(sdk.ErrorCodeHeader)
	if !found {
		return errors.New(errMsg)
	}

	edgeErr := &EdgeError{Message: errMsg, Code: code}
	if retryHint, found := msg.GetUint32Header(ctrl_msg.ErrorRetryHintHeader); found {
		edgeErr.RetryHint = sdk.RetryHint(retryHint)
	}
	return edgeErr
}
