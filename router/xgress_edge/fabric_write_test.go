package xgress_edge

import (
	"testing"
	"time"

	"github.com/openziti/channel/v5"
	"github.com/openziti/sdk-golang/v2/ziti/edge"
	"github.com/stretchr/testify/require"
)

// heldTestChannel queues messages and leaves it to the test to say when they are written.
type heldTestChannel struct {
	NoopTestChannel
	queue  chan channel.Sendable
	closed chan struct{}
}

func (self *heldTestChannel) Send(s channel.Sendable) error {
	self.queue <- s
	return nil
}

func (self *heldTestChannel) CloseNotify() <-chan struct{} {
	return self.closed
}

// A connection may have only one message in the shared send queue, so WritePayload returns when the message is
// written or the channel is closed, and not when it is queued.
func Test_WritePayloadWaitsUntilWritten(t *testing.T) {
	for name, tc := range map[string]struct {
		finish  func(ch *heldTestChannel, s channel.Sendable)
		wantErr bool
	}{
		"written": {finish: func(_ *heldTestChannel, s channel.Sendable) { s.SendListener().NotifyAfterWrite() }},
		"closed":  {finish: func(ch *heldTestChannel, _ channel.Sendable) { close(ch.closed) }, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			req := require.New(t)
			ch := &heldTestChannel{queue: make(chan channel.Sendable, 1), closed: make(chan struct{})}
			conn := &edgeXgressConn{MsgChannel: *edge.NewEdgeMsgChannel(edge.NewSingleSdkChannel(ch), 1)}

			result := make(chan error, 1)
			go func() {
				_, err := conn.WritePayload([]byte("data"), nil)
				result <- err
			}()

			queued := <-ch.queue
			select {
			case <-result:
				req.Fail("returned while the message was still in the queue")
			case <-time.After(50 * time.Millisecond):
			}

			tc.finish(ch, queued)
			select {
			case err := <-result:
				req.Equal(tc.wantErr, err != nil)
			case <-time.After(5 * time.Second):
				req.Fail("did not return")
			}
		})
	}
}
