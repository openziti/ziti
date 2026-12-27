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

package model

import (
	"slices"
	"strings"
	"unicode"

	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/common/pb/edge_cmd_pb"
	"github.com/openziti/ziti/v2/controller/apierror"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/ast"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/pkg/errors"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func NewExternalJwtSignerManager(env Env) *ExternalJwtSignerManager {
	manager := &ExternalJwtSignerManager{
		baseEntityManager: newBaseEntityManager[*ExternalJwtSigner, *db.ExternalJwtSigner](env, env.GetStores().ExternalJwtSigner),
		jwksFetchPolicy:   NewJwksFetchPolicy(JwksFetchConfig(env)),
	}
	manager.impl = manager

	RegisterManagerDecoder[*ExternalJwtSigner](env, manager)

	return manager
}

type ExternalJwtSignerManager struct {
	baseEntityManager[*ExternalJwtSigner, *db.ExternalJwtSigner]

	// jwksFetchPolicy is used to reject a jwksEndpoint at create/update time that could never
	// be fetched. The same policy governs the fetch itself.
	jwksFetchPolicy *JwksFetchPolicy
}

func (self *ExternalJwtSignerManager) NewModelEntity() *ExternalJwtSigner {
	return &ExternalJwtSigner{}
}

func (self *ExternalJwtSignerManager) Create(entity *ExternalJwtSigner, ctx *change.Context) error {
	if err := self.validateJwksEndpoint(entity); err != nil {
		return err
	}

	if err := ValidateAuthorizeParams(entity.AuthorizeParams); err != nil {
		return err
	}

	return DispatchCreate[*ExternalJwtSigner](self, entity, ctx)
}

func (self *ExternalJwtSignerManager) ApplyCreate(cmd *command.CreateEntityCommand[*ExternalJwtSigner], ctx boltz.MutateContext) error {
	_, err := self.createEntity(cmd.Entity, ctx)
	return err
}

func (self *ExternalJwtSignerManager) Update(entity *ExternalJwtSigner, checker fields.UpdatedFields, ctx *change.Context) error {
	if err := self.validateJwksEndpoint(entity); err != nil {
		return err
	}

	if err := ValidateAuthorizeParams(entity.AuthorizeParams); err != nil {
		return err
	}

	return DispatchUpdate[*ExternalJwtSigner](self, entity, checker, ctx)
}

// validateJwksEndpoint rejects a jwksEndpoint that the configured jwks fetch policy could
// never fetch, so the operator finds out on create/update rather than on a failed fetch. An
// endpoint that passes here can still be refused at fetch time, which is where the
// authoritative check lives.
func (self *ExternalJwtSignerManager) validateJwksEndpoint(entity *ExternalJwtSigner) error {
	if entity.JwksEndpoint == nil || strings.TrimSpace(*entity.JwksEndpoint) == "" {
		return nil
	}

	if err := self.jwksFetchPolicy.ValidateEndpoint(*entity.JwksEndpoint); err != nil {
		return apierror.NewBadRequestFieldError(*errorz.NewFieldError(err.Error(), db.FieldExternalJwtSignerJwksEndpoint, *entity.JwksEndpoint))
	}

	return nil
}

// allowedAuthorizeParams are the authorize request parameters that authorizeParams may set. Both only
// control whether the provider issues a refresh token and how it prompts the user.
var allowedAuthorizeParams = []string{"access_type", "prompt"}

// ValidateAuthorizeParams rejects keys that are not in allowedAuthorizeParams and values with control characters.
func ValidateAuthorizeParams(params map[string]string) error {
	for key, value := range params {
		if !slices.Contains(allowedAuthorizeParams, key) {
			return apierror.NewBadRequestFieldError(*errorz.NewFieldError("authorizeParams keys must be one of: "+strings.Join(allowedAuthorizeParams, ", "), db.FieldExternalJwtSignerAuthorizeParams, key))
		}

		if strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return apierror.NewBadRequestFieldError(*errorz.NewFieldError("authorizeParams values must not contain control characters", db.FieldExternalJwtSignerAuthorizeParams, key))
		}
	}

	return nil
}

func (self *ExternalJwtSignerManager) ApplyUpdate(cmd *command.UpdateEntityCommand[*ExternalJwtSigner], ctx boltz.MutateContext) error {
	return self.updateEntity(cmd.Entity, cmd.UpdatedFields, ctx)
}

func (self *ExternalJwtSignerManager) Marshall(entity *ExternalJwtSigner) ([]byte, error) {
	tags, err := edge_cmd_pb.EncodeTags(entity.Tags)
	if err != nil {
		return nil, err
	}

	msg := &edge_cmd_pb.ExternalJwtSigner{
		Id:                            entity.Id,
		Name:                          entity.Name,
		Tags:                          tags,
		CertPem:                       entity.CertPem,
		JwksEndpoint:                  entity.JwksEndpoint,
		Kid:                           entity.Kid,
		Enabled:                       entity.Enabled,
		ExternalAuthUrl:               entity.ExternalAuthUrl,
		UseExternalId:                 entity.UseExternalId,
		ClaimsProperty:                entity.ClaimsProperty,
		Issuer:                        entity.Issuer,
		Audience:                      entity.Audience,
		CommonName:                    entity.CommonName,
		Fingerprint:                   entity.Fingerprint,
		NotAfter:                      timestamppb.New(entity.NotAfter),
		NotBefore:                     timestamppb.New(entity.NotBefore),
		Scopes:                        entity.Scopes,
		AuthorizeParams:               entity.AuthorizeParams,
		ClientId:                      entity.ClientId,
		TargetToken:                   entity.TargetToken,
		EnrollNameClaimSelector:       entity.EnrollNameClaimselector,
		EnrollAttributeClaimsSelector: entity.EnrollAttributeClaimsSelector,
		EnrollToCertEnabled:           entity.EnrollToCertEnabled,
		EnrollToTokenEnabled:          entity.EnrollToTokenEnabled,
		EnrollAuthPolicyId:            entity.EnrollAuthPolicyId,
	}

	return proto.Marshal(msg)
}

func (self *ExternalJwtSignerManager) Unmarshall(bytes []byte) (*ExternalJwtSigner, error) {
	msg := &edge_cmd_pb.ExternalJwtSigner{}
	if err := proto.Unmarshal(bytes, msg); err != nil {
		return nil, err
	}

	if msg.NotAfter == nil || msg.NotBefore == nil {
		return nil, errors.New("invalid msg, NotAfter or NotBefore is nil")
	}

	return &ExternalJwtSigner{
		BaseEntity: models.BaseEntity{
			Id:   msg.Id,
			Tags: edge_cmd_pb.DecodeTags(msg.Tags),
		},
		Name:                          msg.Name,
		CertPem:                       msg.CertPem,
		JwksEndpoint:                  msg.JwksEndpoint,
		Kid:                           msg.Kid,
		Enabled:                       msg.Enabled,
		ExternalAuthUrl:               msg.ExternalAuthUrl,
		UseExternalId:                 msg.UseExternalId,
		ClaimsProperty:                msg.ClaimsProperty,
		Issuer:                        msg.Issuer,
		Audience:                      msg.Audience,
		CommonName:                    msg.CommonName,
		Fingerprint:                   msg.Fingerprint,
		NotAfter:                      msg.NotAfter.AsTime(),
		NotBefore:                     msg.NotBefore.AsTime(),
		ClientId:                      msg.ClientId,
		Scopes:                        msg.Scopes,
		AuthorizeParams:               msg.AuthorizeParams,
		TargetToken:                   msg.TargetToken,
		EnrollNameClaimselector:       msg.EnrollNameClaimSelector,
		EnrollAttributeClaimsSelector: msg.EnrollAttributeClaimsSelector,
		EnrollToCertEnabled:           msg.EnrollToCertEnabled,
		EnrollToTokenEnabled:          msg.EnrollToTokenEnabled,
		EnrollAuthPolicyId:            msg.EnrollAuthPolicyId,
	}, nil
}

type ListExtJwtSignerResult struct {
	manager       *ExternalJwtSignerManager
	QueryMetaData models.QueryMetaData
	ExtJwtSigners []*ExternalJwtSigner
}

func (self *ExternalJwtSignerManager) PublicQuery(query ast.Query) (*ListExtJwtSignerResult, error) {
	queryStr := "enabled = true"
	enabledQuery, err := ast.Parse(self.Store, queryStr)
	if err != nil {
		return nil, err
	}

	query.SetPredicate(ast.NewAndExprNode(query.GetPredicate(), enabledQuery.GetPredicate()))

	entityResult, err := self.BasePreparedList(query)

	if err != nil {
		return nil, err
	}

	result := &ListExtJwtSignerResult{
		manager:       self,
		QueryMetaData: entityResult.QueryMetaData,
		ExtJwtSigners: entityResult.Entities,
	}

	return result, nil
}

// Query executes an arbitrary query string against the external JWT signer store and returns
// the matching signers along with pagination metadata. It accepts the same query syntax as
// PublicQuery but without the visibility restriction applied to public-facing API calls.
func (self *ExternalJwtSignerManager) Query(queryStr string) (*ListExtJwtSignerResult, error) {
	query, err := ast.Parse(self.Store, queryStr)

	if err != nil {
		return nil, err
	}

	entityResult, err := self.BasePreparedList(query)

	if err != nil {
		return nil, err
	}

	result := &ListExtJwtSignerResult{
		manager:       self,
		QueryMetaData: entityResult.QueryMetaData,
		ExtJwtSigners: entityResult.Entities,
	}

	return result, nil
}
