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

package util

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// testClientOpts are ClientOpts that write everything to out.
type testClientOpts struct {
	out          *bytes.Buffer
	requestJson  bool
	responseJson bool
}

func (self *testClientOpts) OutputRequestJson() bool    { return self.requestJson }
func (self *testClientOpts) OutputResponseJson() bool   { return self.responseJson }
func (self *testClientOpts) OutputWriter() io.Writer    { return self.out }
func (self *testClientOpts) ErrOutputWriter() io.Writer { return self.out }

// newTestEdgeTransportClient returns an HTTP client whose transport prints JSON as opts ask.
func newTestEdgeTransportClient(opts *testClientOpts) *http.Client {
	return &http.Client{Transport: &edgeTransport{
		Transport:    &http.Transport{},
		RequestFunc:  newRestClientRequestF(opts, false),
		ResponseFunc: newRestClientResponseF(opts),
	}}
}

func TestEdgeTransportJsonOutput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"received":` + string(body) + `}}`))
	}))
	defer server.Close()

	t.Run("the request and response are printed and the response body is still read in full", func(t *testing.T) {
		req := require.New(t)
		opts := &testClientOpts{out: &bytes.Buffer{}, requestJson: true, responseJson: true}

		resp, err := newTestEdgeTransportClient(opts).Post(server.URL, "application/json", strings.NewReader(`{"name":"x"}`))
		req.NoError(err)
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		req.NoError(err)

		req.Equal(`{"data":{"received":{"name":"x"}}}`, string(body), "the caller should read the whole response body")
		req.Equal("{\"name\":\"x\"}\n{\"data\":{\"received\":{\"name\":\"x\"}}}\n", opts.out.String())
	})

	t.Run("a response body cut short still fails the caller's read", func(t *testing.T) {
		req := require.New(t)
		truncating := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte(`{"data":`))
		}))
		defer truncating.Close()
		opts := &testClientOpts{out: &bytes.Buffer{}, responseJson: true}

		resp, err := newTestEdgeTransportClient(opts).Get(truncating.URL)
		req.NoError(err)
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)

		req.ErrorIs(err, io.ErrUnexpectedEOF, "printing the body shouldn't hide that it was cut short")
		req.Equal(`{"data":`, string(body), "the caller should still read what arrived")
		req.Contains(opts.out.String(), "could not read response body")
	})

	t.Run("a request whose body can't be copied isn't printed", func(t *testing.T) {
		req := require.New(t)
		opts := &testClientOpts{out: &bytes.Buffer{}, requestJson: true}
		request, err := http.NewRequest(http.MethodPost, server.URL, io.NopCloser(strings.NewReader(`{"name":"x"}`)))
		req.NoError(err)
		req.Nil(request.GetBody, "a body of an unknown reader type can't be copied")

		resp, err := newTestEdgeTransportClient(opts).Do(request)

		req.NoError(err)
		_ = resp.Body.Close()
		req.Contains(opts.out.String(), "<request body not printed: it can't be copied>")
	})
}
