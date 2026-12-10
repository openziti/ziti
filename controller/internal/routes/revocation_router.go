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
	"crypto/sha1"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-openapi/runtime/middleware"
	"github.com/google/uuid"
	"github.com/openziti/edge-api/rest_management_api_server/operations/revocation"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/errorz"
	nfpem "github.com/openziti/foundation/v2/pem"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/response"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
)

func init() {
	r := NewRevocationRouter()
	env.AddRouter(r)
}

// RevocationRouter handles Management API routes for revocation management.
type RevocationRouter struct {
	BasePath string
}

// NewRevocationRouter creates a new RevocationRouter.
func NewRevocationRouter() *RevocationRouter {
	return &RevocationRouter{
		BasePath: "/" + EntityNameRevocations,
	}
}

func (r *RevocationRouter) Register(ae *env.AppEnv) {
	ae.ManagementApi.RevocationListRevocationsHandler = revocation.ListRevocationsHandlerFunc(func(params revocation.ListRevocationsParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "revocation", permissions.Read)
		return ae.IsAllowed(r.List, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.RevocationDetailRevocationHandler = revocation.DetailRevocationHandlerFunc(func(params revocation.DetailRevocationParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "revocation", permissions.Read)
		return ae.IsAllowed(r.Detail, params.HTTPRequest, params.ID, "", permissions.DefaultManagementAccess())
	})

	ae.ManagementApi.RevocationCreateRevocationHandler = revocation.CreateRevocationHandlerFunc(func(params revocation.CreateRevocationParams, _ interface{}) middleware.Responder {
		ae.InitPermissionsContext(params.HTTPRequest, permissions.Management, "revocation", permissions.Create)
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Create(ae, rc, params) }, params.HTTPRequest, "", "", permissions.DefaultManagementAccess())
	})
}

func (r *RevocationRouter) List(ae *env.AppEnv, rc *response.RequestContext) {
	ListWithHandler[*model.Revocation](ae, rc, ae.Managers.Revocation, MapRevocationToRestEntity)
}

func (r *RevocationRouter) Detail(ae *env.AppEnv, rc *response.RequestContext) {
	DetailWithHandler[*model.Revocation](ae, rc, ae.Managers.Revocation, MapRevocationToRestEntity)
}

// Create handles POST /revocations. It validates the request against the revocation type,
// computes the expiry, and persists the revocation entry. It rejects a CERTFP revocation of a
// certificate the request's API session is using. A CERTFP revocation expires at the
// certificate's NotAfter or the requested expiresAt time. Every other type expires after the maximum
// configured token duration.
func (r *RevocationRouter) Create(ae *env.AppEnv, rc *response.RequestContext, params revocation.CreateRevocationParams) {
	Create(rc, rc, RevocationLinkFactory, func() (string, error) {
		entity, err := mapCreateRevocationToModel(ae, rc.Request, params.Revocation)
		if err != nil {
			return "", err
		}
		if entity.Type == string(rest_model.RevocationTypeEnumCERTFP) {
			isUsed, err := isCertUsedByApiSession(ae, rc, entity.Id)
			if err != nil {
				return "", err
			}
			if isUsed {
				if params.Revocation.CertPem != "" {
					return "", errorz.NewFieldError("must not be a certificate this API session is using", "certPem", params.Revocation.CertPem)
				}
				return "", errorz.NewFieldError("must not be a certificate this API session is using", "id", entity.Id)
			}
		}
		if err = ae.Managers.Revocation.CreateOrReplace(entity, rc.NewChangeContext()); err != nil {
			return "", err
		}
		return entity.Id, nil
	})
}

// isCertUsedByApiSession reports whether fingerprint is the client certificate presented on the
// request or the certificate that authenticated the request's API session.
func isCertUsedByApiSession(ae *env.AppEnv, rc *response.RequestContext, fingerprint string) (bool, error) {
	if rc.Request.TLS != nil && len(rc.Request.TLS.PeerCertificates) > 0 {
		if ae.GetFingerprintGenerator().FromCert(rc.Request.TLS.PeerCertificates[0]) == fingerprint {
			return true, nil
		}
	}

	if rc.GetSecurityTokenCtx() == nil {
		return false, nil
	}

	securityToken, err := rc.GetSecurityTokenCtx().GetVerifiedApiSessionToken()
	if err != nil {
		return false, err
	}
	if securityToken == nil {
		return false, nil
	}

	if !securityToken.IsLegacy {
		if securityToken.OidcToken == nil || securityToken.OidcToken.AccessClaims == nil {
			return false, nil
		}
		return securityToken.OidcToken.AccessClaims.AuthCertFingerprint == fingerprint, nil
	}

	apiSession, err := rc.SecurityCtx.GetApiSession()
	if err != nil {
		return false, err
	}
	if apiSession == nil {
		return false, nil
	}

	authCertFingerprint := ""
	err = ae.GetDb().View(func(tx *bbolt.Tx) error {
		var err error
		authCertFingerprint, err = ae.Managers.ApiSession.ReadAuthCertFingerprint(tx, apiSession.IdentityId, apiSession.Id)
		return err
	})
	if err != nil {
		return false, err
	}

	return authCertFingerprint == fingerprint, nil
}

// mapCreateRevocationToModel converts a RevocationCreate REST model to a model.Revocation,
// validating the id against the revocation type and computing the server-side expiry.
func mapCreateRevocationToModel(ae *env.AppEnv, r *http.Request, create *rest_model.RevocationCreate) (*model.Revocation, error) {
	if create == nil {
		return nil, errorz.NewUnhandled(nil)
	}

	id := ""
	if create.ID != nil {
		id = *create.ID
	}

	revocationType := rest_model.RevocationTypeEnumJTI
	if create.Type != nil {
		revocationType = *create.Type
	}

	if revocationType == rest_model.RevocationTypeEnumCERTFP {
		return mapCreateCertRevocationToModel(create)
	}

	if create.CertPem != "" {
		return nil, errorz.NewFieldError("only valid for the CERTFP type", "certPem", create.CertPem)
	}

	if !time.Time(create.ExpiresAt).IsZero() {
		return nil, errorz.NewFieldError("only valid for the CERTFP type", "expiresAt", create.ExpiresAt)
	}

	switch revocationType {
	case rest_model.RevocationTypeEnumIDENTITY:
		if _, err := ae.Managers.Identity.Read(id); err != nil {
			if boltz.IsErrNotFoundErr(err) {
				return nil, errorz.NewNotFound()
			}
			return nil, err
		}
	case rest_model.RevocationTypeEnumJTI, rest_model.RevocationTypeEnumAPISESSION:
		if _, err := uuid.Parse(id); err != nil {
			return nil, errorz.NewFieldError("must be a valid UUID v4", "id", id)
		}
	}

	now := time.Now()
	expiresAt := now.Add(ae.GetConfig().Edge.Oidc.MaxTokenDuration())

	return &model.Revocation{
		BaseEntity: models.BaseEntity{
			Id:   id,
			Tags: TagsOrDefault(create.Tags),
		},
		ExpiresAt: expiresAt,
		Type:      string(revocationType),
		// IssuedBefore is the cutoff for IDENTITY revocations: sessions issued
		// before now are revoked, while a later re-authentication survives.
		IssuedBefore: now,
	}, nil
}

// mapCreateCertRevocationToModel converts a CERTFP RevocationCreate to a model.Revocation. The
// request carries either certPem, or id and expiresAt. The Revocation id is the certificate's SHA-1
// fingerprint. It expires at expiresAt, or at the certificate's NotAfter when certPem comes without expiresAt.
func mapCreateCertRevocationToModel(create *rest_model.RevocationCreate) (*model.Revocation, error) {
	id := ""
	if create.ID != nil {
		id = *create.ID
	}
	requestedExpiresAt := time.Time(create.ExpiresAt)

	hasPem := create.CertPem != ""

	if hasPem && id != "" {
		return nil, errorz.NewFieldError("must not be combined with id", "certPem", create.CertPem)
	}

	if !hasPem && id == "" && requestedExpiresAt.IsZero() {
		return nil, errorz.NewFieldError("certPem, or id and expiresAt, is required", "certPem", create.CertPem)
	}

	if !requestedExpiresAt.IsZero() && !requestedExpiresAt.After(time.Now()) {
		return nil, errorz.NewFieldError("must be in the future", "expiresAt", create.ExpiresAt)
	}

	var fingerprint string
	var expiresAt time.Time

	if hasPem {
		cert, err := parseSingleCertPem(create.CertPem)
		if err != nil {
			return nil, errorz.NewFieldError(err.Error(), "certPem", create.CertPem)
		}
		fingerprint = nfpem.FingerprintFromCertificate(cert)
		expiresAt = cert.NotAfter
		if !requestedExpiresAt.IsZero() {
			expiresAt = requestedExpiresAt
		}
	} else {
		if id == "" {
			return nil, errorz.NewFieldError("is required with expiresAt", "id", id)
		}
		if requestedExpiresAt.IsZero() {
			return nil, errorz.NewFieldError("is required with id", "expiresAt", create.ExpiresAt)
		}

		fingerprint = strings.ToLower(strings.ReplaceAll(id, ":", ""))
		if raw, err := hex.DecodeString(fingerprint); err != nil || len(raw) != sha1.Size {
			return nil, errorz.NewFieldError("must be a SHA-1 fingerprint of 40 hex characters", "id", id)
		}
		expiresAt = requestedExpiresAt
	}

	return &model.Revocation{
		BaseEntity: models.BaseEntity{
			Id:   fingerprint,
			Tags: TagsOrDefault(create.Tags),
		},
		ExpiresAt: expiresAt,
		Type:      string(rest_model.RevocationTypeEnumCERTFP),
	}, nil
}

// parseSingleCertPem returns the certificate in certPem, which must hold exactly one.
func parseSingleCertPem(certPem string) (*x509.Certificate, error) {
	var cert *x509.Certificate
	rest := []byte(certPem)

	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return nil, errors.New("must hold only a certificate")
		}
		if cert != nil {
			return nil, errors.New("must hold exactly one certificate")
		}

		parsed, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, errors.New("must hold a valid certificate")
		}
		cert = parsed
	}

	if cert == nil {
		return nil, errors.New("must hold exactly one certificate")
	}

	return cert, nil
}
