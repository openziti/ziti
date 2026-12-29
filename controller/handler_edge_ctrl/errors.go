/*
	Copyright NetFoundry Inc.

	Licensed under the Apache License, Version 2.0 (the "License");
	you may not use this file except in compliance with the License.
	You may obtain a copy of the License at

	https://www.apache.org/licenses/LICENSE-2.0

	Unless required by applicable law or agreed to in writing, software
	distributed under the License is distributed on an "AS IS" BASIS,
	WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
	See the License for the specific language governing permissions and
	limitations under the License.
*/

package handler_edge_ctrl

import (
	"errors"
	"fmt"

	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/openziti/ziti/v2/common/netsettings"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
)

type controllerError interface {
	error
	ErrorCode() uint32
	GetRetryHint() edge.RetryHint
}

func retryHintToResult(hint edge.RetryHint) edge_ctrl_pb.CreateTerminatorResult {
	switch hint {
	case edge.RetryTooBusy:
		return edge_ctrl_pb.CreateTerminatorResult_FailedBusy
	default:
		return edge_ctrl_pb.CreateTerminatorResult_FailedOther
	}
}

func internalError(err error) controllerError {
	if err == nil {
		return nil
	}
	var ctrlErr controllerError
	if errors.As(err, &ctrlErr) {
		return ctrlErr
	}
	return internalErrorWrapper{error: err}
}

func nonRetriableError(err error) controllerError {
	if err == nil {
		return nil
	}
	return nonRetriableErrorWrapper{error: err}
}

type internalErrorWrapper struct {
	error
}

func (internalErrorWrapper) ErrorCode() uint32 {
	return edge.ErrorCodeInternal
}

func (internalErrorWrapper) GetRetryHint() edge.RetryHint {
	return edge.RetryDefault
}

func busyError(err error) controllerError {
	if err == nil {
		return nil
	}
	return &genericControllerError{
		Message:   err.Error(),
		Code:      edge.ErrorCodeInternal,
		RetryHint: edge.RetryTooBusy,
	}
}

type nonRetriableErrorWrapper struct {
	error
}

func (nonRetriableErrorWrapper) ErrorCode() uint32 {
	return edge.ErrorCodeInternal
}

func (nonRetriableErrorWrapper) GetRetryHint() edge.RetryHint {
	return edge.RetryNotRetriable
}

type InvalidApiSessionError struct{}

func (InvalidApiSessionError) Error() string {
	return "invalid api session"
}

func (self InvalidApiSessionError) ErrorCode() uint32 {
	return edge.ErrorCodeInvalidApiSession
}

func (InvalidApiSessionError) GetRetryHint() edge.RetryHint {
	return edge.RetryStartOver
}

type InvalidSessionError struct{}

func (InvalidSessionError) Error() string {
	return "invalid session"
}

func (self InvalidSessionError) ErrorCode() uint32 {
	return edge.ErrorCodeInvalidSession
}

func (InvalidSessionError) GetRetryHint() edge.RetryHint {
	return edge.RetryStartOver
}

type WrongSessionTypeError struct{}

func (WrongSessionTypeError) Error() string {
	return "incorrect session type"
}

func (self WrongSessionTypeError) ErrorCode() uint32 {
	return edge.ErrorCodeWrongSessionType
}

func (WrongSessionTypeError) GetRetryHint() edge.RetryHint {
	return edge.RetryStartOver
}

type InvalidEdgeRouterForSessionError struct{}

func (InvalidEdgeRouterForSessionError) Error() string {
	return "invalid edge router for session"
}

func (self InvalidEdgeRouterForSessionError) ErrorCode() uint32 {
	return edge.ErrorCodeInvalidEdgeRouterForSession
}

func (InvalidEdgeRouterForSessionError) GetRetryHint() edge.RetryHint {
	return edge.RetryStartOver
}

// edgeRouterAccessDenied reports that an edge router is not linked by policy to the identity
// and/or the service it is trying to act on. It is used where no edge session is involved,
// such as an edge router tunneler hosting or dialing a service on its own behalf.
func edgeRouterAccessDenied(msg string) controllerError {
	return &genericControllerError{
		Message:   msg,
		Code:      edge.ErrorCodeAccessDenied,
		RetryHint: edge.RetryDefault,
	}
}

type InvalidServiceError struct{}

func (InvalidServiceError) Error() string {
	return "invalid service"
}

func (self InvalidServiceError) ErrorCode() uint32 {
	return edge.ErrorCodeInvalidService
}

func (InvalidServiceError) GetRetryHint() edge.RetryHint {
	return edge.RetryNotRetriable
}

type TunnelingNotEnabledError struct{}

func (TunnelingNotEnabledError) Error() string {
	return "tunneling not enabled"
}

func (self TunnelingNotEnabledError) ErrorCode() uint32 {
	return edge.ErrorCodeTunnelingNotEnabled
}

func (TunnelingNotEnabledError) GetRetryHint() edge.RetryHint {
	return edge.RetryNotRetriable
}

func identityDisabled(identityId string) controllerError {
	return &genericControllerError{
		Message:   fmt.Sprintf("identity %s is disabled", identityId),
		Code:      edge.ErrorCodeAccessDenied,
		RetryHint: edge.RetryNotRetriable,
	}
}

func invalidTerminator(msg string) controllerError {
	return &genericControllerError{
		Message:   msg,
		Code:      edge.ErrorCodeInvalidTerminator,
		RetryHint: edge.RetryNotRetriable,
	}
}

func invalidCost(msg string) controllerError {
	return &genericControllerError{
		Message:   msg,
		Code:      edge.ErrorCodeInvalidCost,
		RetryHint: edge.RetryNotRetriable,
	}
}

func invalidPrecedence(msg string) controllerError {
	return &genericControllerError{
		Message:   msg,
		Code:      edge.ErrorCodeInvalidPrecedence,
		RetryHint: edge.RetryNotRetriable,
	}
}

func encryptionDataMissing(msg string) controllerError {
	return &genericControllerError{
		Message:   msg,
		Code:      edge.ErrorCodeEncryptionDataMissing,
		RetryHint: edge.RetryStartOver,
	}
}

// E2eeNoSupportedModeError denies a circuit because the E2EE Supported Modes header of one side
// could not be parsed or does not have a mode the network allows. Side is "dialer" or "host".
type E2eeNoSupportedModeError struct {
	Side    string
	Allowed []netsettings.E2EEMode
}

func (self E2eeNoSupportedModeError) Error() string {
	return fmt.Sprintf("the %s supports no end-to-end encryption mode this network allows, allowed modes: %v", self.Side, self.Allowed)
}

func (E2eeNoSupportedModeError) ErrorCode() uint32 {
	return edge.ErrorCodeE2eeNoSupportedMode
}

func (E2eeNoSupportedModeError) GetRetryHint() edge.RetryHint {
	return edge.RetryNotRetriable
}

// E2eeNoCommonModeError denies a circuit because the dialer and the host do not share a mode the
// network allows. Dialer and Host are the allowed modes each side supports.
type E2eeNoCommonModeError struct {
	Dialer []netsettings.E2EEMode
	Host   []netsettings.E2EEMode
}

func (self E2eeNoCommonModeError) Error() string {
	return fmt.Sprintf("the dialer and the host share no end-to-end encryption mode this network allows, the dialer supports %v, the host supports %v", self.Dialer, self.Host)
}

func (E2eeNoCommonModeError) ErrorCode() uint32 {
	return edge.ErrorCodeE2eeNoCommonMode
}

func (E2eeNoCommonModeError) GetRetryHint() edge.RetryHint {
	return edge.RetryNotRetriable
}

// E2eeLegacyNotAllowedError denies a circuit because one side did not send an E2EE Supported
// Modes header and the network does not allow Legacy E2EE. Side is "dialer" or "host".
type E2eeLegacyNotAllowedError struct {
	Side string
}

func (self E2eeLegacyNotAllowedError) Error() string {
	return fmt.Sprintf("the %s sent no end-to-end encryption modes and this network does not allow Legacy E2EE", self.Side)
}

func (E2eeLegacyNotAllowedError) ErrorCode() uint32 {
	return edge.ErrorCodeE2eeLegacyNotAllowed
}

func (E2eeLegacyNotAllowedError) GetRetryHint() edge.RetryHint {
	return edge.RetryNotRetriable
}

// E2eeInvalidDialNonceError denies a circuit because the dialer's dial nonce is missing or fails
// the length or character rules.
type E2eeInvalidDialNonceError struct {
	Reason string
}

func (self E2eeInvalidDialNonceError) Error() string {
	return "invalid dial nonce: " + self.Reason
}

func (E2eeInvalidDialNonceError) ErrorCode() uint32 {
	return edge.ErrorCodeE2eeInvalidDialNonce
}

func (E2eeInvalidDialNonceError) GetRetryHint() edge.RetryHint {
	return edge.RetryNotRetriable
}

type genericControllerError struct {
	Message   string
	Code      uint32
	RetryHint edge.RetryHint
}

func (self *genericControllerError) Error() string {
	return self.Message
}

func (self *genericControllerError) ErrorCode() uint32 {
	return self.Code
}

func (self *genericControllerError) GetRetryHint() edge.RetryHint {
	return self.RetryHint
}
