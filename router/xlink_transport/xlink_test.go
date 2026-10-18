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

package xlink_transport

import (
	"testing"

	"github.com/openziti/channel/v5"
	"github.com/openziti/metrics"
	"github.com/stretchr/testify/require"
)

// closeTestChannel is a channel.Channel whose Close succeeds. The rest panics to surface accidental use.
type closeTestChannel struct {
	channel.Channel
}

func (closeTestChannel) Close() error { return nil }

type closeTestLinkChannel struct {
	LinkChannel
}

func (closeTestLinkChannel) GetChannel() channel.Channel { return closeTestChannel{} }

// newCloseTestSplitLink returns a split link with both channels bound, as a fully built one has.
func newCloseTestSplitLink() *splitImpl {
	link := &splitImpl{id: "l1"}
	link.payloadCh.Store(closeTestChannel{})
	link.ackCh.Store(closeTestChannel{})
	return link
}

// closeTestLinkTypes builds a fully bound link of each type, all with the same id.
var closeTestLinkTypes = []struct {
	name    string
	newLink func() closeTestLink
}{
	{"multi-underlay", func() closeTestLink { return &impl{id: "l1", ch: closeTestLinkChannel{}} }},
	{"split", func() closeTestLink { return newCloseTestSplitLink() }},
}

// closeTestLink is the part of a link these tests drive.
type closeTestLink interface {
	Init(metrics.Registry) error
	Close() error
	CloseOnce(f func())
}

// closeLink closes link the way the link registry does: Close, then the channel close handler's CloseOnce,
// which calls Close again.
func closeLink(t *testing.T, link closeTestLink) {
	t.Helper()
	require.NoError(t, link.Close())
	link.CloseOnce(func() { require.NoError(t, link.Close()) })
}

// registeredMetrics returns the names of every metric in registry.
func registeredMetrics(registry metrics.Registry) []string {
	var names []string
	registry.EachMetric(func(name string, _ metrics.Metric) { names = append(names, name) })
	return names
}

// TestLinkClose_DisposesEveryMetric: a link registers its dropped-message meters in Init and releases them
// when it closes. One it misses stays registered under the closed link's id until the link metric GC finds it.
func TestLinkClose_DisposesEveryMetric(t *testing.T) {
	for _, tc := range closeTestLinkTypes {
		t.Run(tc.name, func(t *testing.T) {
			registry := metrics.NewRegistry("test", nil)
			link := tc.newLink()
			require.NoError(t, link.Init(registry))
			registered := registeredMetrics(registry)
			require.NotEmpty(t, registered)

			closeLink(t, link)

			for _, name := range registered {
				require.False(t, registry.IsValidMetric(name), "%s must be disposed when the link closes", name)
			}
		})
	}
}

// TestLinkClose_LeavesAReplacementsMetrics: a re-dial keeps the link id, so a replacement link registers the
// same meter names and shares them by reference count. Closing the link it replaced, which calls Close more
// than once, must release only that link's references.
func TestLinkClose_LeavesAReplacementsMetrics(t *testing.T) {
	for _, tc := range closeTestLinkTypes {
		t.Run(tc.name, func(t *testing.T) {
			registry := metrics.NewRegistry("test", nil)
			replaced := tc.newLink()
			replacement := tc.newLink()
			require.NoError(t, replaced.Init(registry))
			require.NoError(t, replacement.Init(registry))
			registered := registeredMetrics(registry)
			require.NotEmpty(t, registered)

			closeLink(t, replaced)

			for _, name := range registered {
				require.True(t, registry.IsValidMetric(name), "%s must stay registered while the replacement holds it", name)
			}

			closeLink(t, replacement)

			for _, name := range registered {
				require.False(t, registry.IsValidMetric(name), "%s must be disposed once both links have closed", name)
			}
		})
	}
}

// TestLinkClose_BeforeInit: a link can be closed before Init has registered anything.
func TestLinkClose_BeforeInit(t *testing.T) {
	for _, tc := range closeTestLinkTypes {
		t.Run(tc.name, func(t *testing.T) {
			closeLink(t, tc.newLink())
		})
	}
}
