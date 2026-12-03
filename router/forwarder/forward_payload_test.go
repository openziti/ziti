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

package forwarder

import (
	"io"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/foundation/v2/uuidz"
	"github.com/openziti/sdk-golang/xgress"
	"github.com/openziti/ziti/v2/common/pb/ctrl_pb"
	"github.com/openziti/ziti/v2/router/env"
	"github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/require"
)

func Test_ForwardPayload(t *testing.T) {
	t.Run("traces the payload as it was when handed off", func(t *testing.T) {
		req := require.New(t)

		// arrange: a destination that changes the payload as soon as it takes it, as a receiving xgress
		// on this router does
		trace := captureTrace(t)
		closeNotify := make(chan struct{})
		defer close(closeNotify)
		f := NewForwarder(nil, nil, env.DefaultForwarderOptions(), closeNotify)
		f.RegisterDestination("c1", "dst", &payloadChangingDestination{})
		err := f.Route("ctrl", &ctrl_pb.Route{
			CircuitId: "c1",
			Forwards:  []*ctrl_pb.Route_Forward{{SrcAddress: "src", DstAddress: "dst", DstType: ctrl_pb.DestType_End}},
		})
		req.NoError(err)
		payloadId := uuid.New()
		payloadUuid := payloadId[:]
		payload := &xgress.Payload{
			CircuitId: "c1",
			Sequence:  7,
			Headers:   map[uint8][]byte{xgress.HeaderKeyUUID: payloadUuid},
			Data:      []byte("data"),
		}

		// act
		err = f.ForwardPayload("src", payload, time.Second)

		// assert
		req.NoError(err)
		entry, found := entryWithMessage(trace, "=> dst")
		req.True(found, "forwarding must trace the payload")
		req.Equal(uuidz.ToString(payloadUuid), entry.Data["uuid"],
			"the trace must show the payload as handed off; a uuid missing here was read after the destination took the payload")
		req.Equal(int32(7), entry.Data["seq"],
			"the trace must show the payload as handed off; another seq here was read after the destination took the payload")
	})
}

// captureTrace sets the logger the forwarder logs through to trace, discards its output, and returns a
// hook holding its entries, restoring the logger when t ends. Tests using it must not run in parallel,
// since the logger is process-wide.
func captureTrace(t *testing.T) *test.Hook {
	t.Helper()
	logger := pfxlog.Logger().Logger
	previousLevel := logger.GetLevel()
	previousOut := logger.Out
	previousHooks := logger.ReplaceHooks(make(logrus.LevelHooks))
	logger.SetLevel(logrus.TraceLevel)
	logger.SetOutput(io.Discard)
	hook := test.NewLocal(logger)
	t.Cleanup(func() {
		logger.ReplaceHooks(previousHooks)
		logger.SetOutput(previousOut)
		logger.SetLevel(previousLevel)
	})
	return hook
}

// entryWithMessage returns the first entry in hook with msg, and whether there was one.
func entryWithMessage(hook *test.Hook, msg string) (*logrus.Entry, bool) {
	for _, entry := range hook.AllEntries() {
		if entry.Message == msg {
			return entry, true
		}
	}
	return nil, false
}

// payloadChangingDestination is a destination that changes the sequence and removes the uuid header of
// each payload it is sent, before returning.
type payloadChangingDestination struct{}

func (self *payloadChangingDestination) SendPayload(payload *xgress.Payload, _ time.Duration, _ xgress.PayloadType) error {
	payload.Sequence = -1
	delete(payload.Headers, xgress.HeaderKeyUUID)
	return nil
}

func (self *payloadChangingDestination) SendAcknowledgement(*xgress.Acknowledgement) error {
	return nil
}

func (self *payloadChangingDestination) SendControl(*xgress.Control) error {
	return nil
}

func (self *payloadChangingDestination) InspectCircuit(*xgress.CircuitInspectDetail) {}

func (self *payloadChangingDestination) GetDestinationType() string {
	return "test"
}
