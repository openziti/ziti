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

package routes

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

func Test_publishedTrustDomains(t *testing.T) {
	t.Run("lists the controller's trust domain first, then the additional trust domains in order", func(t *testing.T) {
		own := &url.URL{Scheme: "spiffe", Host: "network.example.com"}
		additional := []*url.URL{
			{Scheme: "spiffe", Host: "second.example.com"},
			{Scheme: "spiffe", Host: "first.example.com"},
		}

		trustDomains := publishedTrustDomains(own, additional)

		require.Equal(t, []string{"network.example.com", "second.example.com", "first.example.com"}, trustDomains)
	})

	t.Run("lists a trust domain once", func(t *testing.T) {
		own := &url.URL{Scheme: "spiffe", Host: "network.example.com"}
		additional := []*url.URL{
			{Scheme: "spiffe", Host: "network.example.com"},
			{Scheme: "spiffe", Host: "earlier.example.com"},
			{Scheme: "spiffe", Host: "earlier.example.com"},
		}

		trustDomains := publishedTrustDomains(own, additional)

		require.Equal(t, []string{"network.example.com", "earlier.example.com"}, trustDomains)
	})

	t.Run("lists only the controller's trust domain when there are no additional trust domains", func(t *testing.T) {
		own := &url.URL{Scheme: "spiffe", Host: "network.example.com"}

		trustDomains := publishedTrustDomains(own, nil)

		require.Equal(t, []string{"network.example.com"}, trustDomains)
	})

	t.Run("skips a missing or empty trust domain", func(t *testing.T) {
		additional := []*url.URL{nil, {Scheme: "spiffe"}, {Scheme: "spiffe", Host: "earlier.example.com"}}

		trustDomains := publishedTrustDomains(nil, additional)

		require.Equal(t, []string{"earlier.example.com"}, trustDomains)
	})
}
