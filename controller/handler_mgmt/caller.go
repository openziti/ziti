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

package handler_mgmt

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/controller/api"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/response"
)

// messageAllowance is the room a management channel message needs beyond the change set change it
// carries: the channel framing, the message headers and the proto fields around the change.
const messageAllowance = 64 * 1024

// admission is who may hold a management channel: an admin, or an identity granted ops access.
var admission = permissions.HasOneOf(permissions.IsAdmin(), permissions.HasEntityAccess())

// IsAdmitted reports whether rc may hold a management channel: its identity isn't disabled, and is
// an admin or has ops access. It sets rc's permission context.
func IsAdmitted(rc *response.RequestContext) bool {
	rc.InitPermissionsContext(permissions.Management, permissions.Ops, "")
	// The REST APIs refuse disabled identities in their authorizer, which the websocket bypasses.
	identity, err := rc.SecurityCtx.GetIdentity()
	if err != nil || identity == nil || identity.Disabled {
		return false
	}
	return admission.IsAllowed(rc)
}

// MaxMessageSize is the largest message a management channel connection reads: a body of the
// larger of the configured maximum change set body size and the HTTP request body limit, plus its
// framing. The connection carries every management message, so a small change set limit does not
// narrow the rest; a change set change over its own limit is read and refused by the change set
// handler. The underlay buffers a whole message before any handler runs, so this bounds that
// buffer; a larger message closes the connection without a reply.
func MaxMessageSize(ae *env.AppEnv) int64 {
	return max(ae.GetChangeSetConfig().MaxBodySize, api.MaxRequestBodySize) + messageAllowance
}

// Caller is the identity behind a management channel connection as resolved at one moment: who
// they are, their API session, the permissions they held then, and the addresses of the
// connection.
type Caller struct {
	Identity    *model.Identity
	ApiSession  *model.ApiSession
	permissions map[string]struct{}
	LocalAddr   string
	RemoteAddr  string
}

// HasPermission implements changeset.Principal.
func (c *Caller) HasPermission(permission string) bool {
	_, ok := c.permissions[permission]
	return ok
}

// newChangeContext attributes a change set to the caller over the websocket source.
func (c *Caller) newChangeContext(traceId string) *change.Context {
	changeCtx := change.New().SetSourceType(change.SourceTypeWebSocket).
		SetSourceAuth("edge").
		SetSourceLocal(c.LocalAddr).
		SetSourceRemote(c.RemoteAddr)
	if c.Identity != nil {
		changeCtx.SetChangeAuthorType(change.AuthorTypeIdentity).
			SetChangeAuthorId(c.Identity.Id).
			SetChangeAuthorName(c.Identity.Name)
	} else {
		changeCtx.SetChangeAuthorType(change.AuthorTypeUnattributed)
	}
	if traceId != "" {
		changeCtx.SetTraceId(traceId)
	}
	return changeCtx
}

// CallerSource resolves the caller of a management channel connection from the request that was
// upgraded, carrying the connection's current tokens, so each resolution reflects the session,
// identity and permissions as they stand then. It is safe for concurrent use and holds no lock of
// its own while resolving.
type CallerSource struct {
	ae           *env.AppEnv
	legacy       bool
	identityId   string
	apiSessionId string

	mu        sync.Mutex
	request   *http.Request
	expiresAt time.Time
}

// NewCallerSource captures the request rc is being upgraded for. rc has passed IsAdmitted.
func NewCallerSource(ae *env.AppEnv, rc *response.RequestContext) (*CallerSource, error) {
	apiSession, err := rc.SecurityCtx.GetApiSession()
	if err != nil {
		return nil, err
	}
	if apiSession == nil {
		return nil, errorz.NewUnauthorized()
	}
	source := &CallerSource{
		ae:           ae,
		legacy:       rc.SecurityCtx.GetSecurityTokenCtx().IsZtSession(),
		identityId:   apiSession.IdentityId,
		apiSessionId: apiSession.Id,
		request:      rc.GetRequest().Clone(context.Background()),
	}
	if !source.legacy {
		source.expiresAt = apiSession.ExpiresAt
	}
	return source, nil
}

// ExpiresAt returns when the connection's access token expires. It is the zero time for a
// connection authorized with a legacy session, whose expiry the controller extends with use.
func (s *CallerSource) ExpiresAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.expiresAt
}

// Resolve resolves the caller as they stand now, with the checks an HTTP request makes: the
// session is valid and fully authenticated, the token is neither expired nor revoked, and the
// connection is still admitted. It fails once ExpiresAt has passed. The error is the unauthorized
// error an HTTP request would get. If an Update replaces the tokens while their resolution fails,
// Resolve resolves the new ones instead. An Update still in progress doesn't count.
func (s *CallerSource) Resolve() (*Caller, error) {
	for {
		request, expiresAt := s.current()
		var caller *Caller
		var err error
		if !expiresAt.IsZero() && !time.Now().Before(expiresAt) {
			err = errorz.NewUnauthorizedOidcExpired()
		} else {
			caller, err = s.resolve(request)
		}
		if current, _ := s.current(); err == nil || current == request {
			return caller, err
		}
	}
}

// Update replaces the connection's bearer tokens with tokens, given as an HTTP request would carry
// them in its Authorization headers. The new tokens must resolve as Resolve requires, to the
// connection's identity and API session. A connection authorized with a legacy session can't be
// updated. On error the connection keeps its tokens.
func (s *CallerSource) Update(tokens []string) error {
	if s.legacy {
		return errors.New("a connection authorized with a legacy session cannot update its tokens")
	}

	current, _ := s.current()
	request := current.Clone(context.Background())
	request.Header.Del("Authorization")
	for _, token := range tokens {
		request.Header.Add("Authorization", "Bearer "+token)
	}

	caller, err := s.resolve(request)
	if err != nil {
		return err
	}
	if caller.ApiSession.IdentityId != s.identityId || caller.ApiSession.Id != s.apiSessionId {
		return errors.New("the access token is not for the connection's identity and API session")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.request = request
	s.expiresAt = caller.ApiSession.ExpiresAt
	return nil
}

// current returns the request carrying the connection's current tokens, and when they expire. A
// new request replaces it on each update, so comparing requests tells whether the tokens changed.
func (s *CallerSource) current() (*http.Request, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.request, s.expiresAt
}

// resolve resolves the caller authorized by request.
func (s *CallerSource) resolve(request *http.Request) (*Caller, error) {
	tokenCtx, err := common.NewSecurityTokenCtx(request, s.ae.TokenIssuerCache)
	if err != nil {
		return nil, err
	}
	rc := &response.RequestContext{Request: request, SecurityCtx: env.NewSecurityCtx(tokenCtx, s.ae)}
	identity, err := rc.SecurityCtx.GetIdentity()
	if err != nil {
		return nil, err
	}
	apiSession, err := rc.SecurityCtx.GetApiSession()
	if err != nil {
		return nil, err
	}
	if !IsAdmitted(rc) {
		return nil, errorz.NewUnauthorized()
	}
	return &Caller{
		Identity:    identity,
		ApiSession:  apiSession,
		permissions: rc.SecurityCtx.GetPermissions(),
		LocalAddr:   request.Host,
		RemoteAddr:  request.RemoteAddr,
	}, nil
}
