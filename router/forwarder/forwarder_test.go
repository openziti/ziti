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
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/openziti/foundation/v2/uuidz"
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/ziti/v2/common/logging"
	"github.com/openziti/ziti/v2/router/env"
	"github.com/stretchr/testify/require"
)

// recordingHandler keeps the attrs of every record it handles.
type recordingHandler struct {
	mu      sync.Mutex
	records []map[string]slog.Value
}

func (h *recordingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordingHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := map[string]slog.Value{"msg": slog.StringValue(r.Message)}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value
		return true
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, attrs)
	return nil
}

func (h *recordingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingHandler) WithGroup(string) slog.Handler      { return h }

func (h *recordingHandler) find(msg string) map[string]slog.Value {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, attrs := range h.records {
		if attrs["msg"].String() == msg {
			return attrs
		}
	}
	return nil
}

// mutatingDestination modifies each payload it is sent, as an xgress does
// once the payload is handed to it.
type mutatingDestination struct{}

func (mutatingDestination) SendPayload(payload *xgress.Payload, _ time.Duration, _ xgress.PayloadType) error {
	delete(payload.Headers, xgress.HeaderKeyUUID)
	payload.Sequence = -1
	return nil
}

func (mutatingDestination) SendAcknowledgement(*xgress.Acknowledgement) error { return nil }
func (mutatingDestination) SendControl(*xgress.Control) error                 { return nil }
func (mutatingDestination) InspectCircuit(*xgress.CircuitInspectDetail)       {}
func (mutatingDestination) GetDestinationType() string                        { return "test" }

func TestForwardPayloadDoesNotReadPayloadAfterSend(t *testing.T) {
	req := require.New(t)

	recorder := &recordingHandler{}
	prevRoot := logging.RootHandler()
	logging.Configure(recorder)
	logging.SetNamedLevel("router.forwarder.route", logging.LevelTrace)
	t.Cleanup(func() {
		logging.ClearNamedLevel("router.forwarder.route")
		logging.Configure(prevRoot)
	})

	closeNotify := make(chan struct{})
	defer close(closeNotify)

	fwd := NewForwarder(nil, nil, &env.ForwarderOptions{}, closeNotify)

	circuitId := "test-circuit"
	ft := newForwardTable("ctrl")
	ft.setForwardAddress("src", "dst")
	fwd.circuits.setForwardTable(circuitId, ft)
	fwd.RegisterDestination(circuitId, "dst", mutatingDestination{})

	uuid := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	payload := &xgress.Payload{
		CircuitId: circuitId,
		Sequence:  7,
		Headers:   map[uint8][]byte{xgress.HeaderKeyUUID: uuid},
		Data:      []byte("hello"),
	}

	req.NoError(fwd.ForwardPayload("src", payload, 0))

	attrs := recorder.find("forwarded payload")
	req.NotNil(attrs, "expected a trace record for the forwarded payload")
	req.Equal(int64(7), attrs["seq"].Int64())
	req.Contains(attrs, "uuid")
	req.Equal(uuidz.ToString(uuid), attrs["uuid"].String())
}
