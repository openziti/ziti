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
	"crypto/x509"
	"time"

	"github.com/openziti/foundation/v2/errorz"
	nfpem "github.com/openziti/foundation/v2/pem"
	"github.com/openziti/ziti/v2/common/spiffehlp"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
)

type ApiSessionCertificate struct {
	models.BaseEntity
	ApiSession   *ApiSession
	ApiSessionId string
	Subject      string
	Fingerprint  string
	ValidAfter   *time.Time
	ValidBefore  *time.Time
	PEM          string
}

func NewApiSessionCertificate(cert *x509.Certificate) *ApiSessionCertificate {
	ret := &ApiSessionCertificate{
		Subject:     cert.Subject.String(),
		ValidAfter:  &cert.NotBefore,
		ValidBefore: &cert.NotAfter,
	}

	ret.Fingerprint = nfpem.FingerprintFromCertificate(cert)
	ret.PEM = nfpem.EncodeToString(cert)

	return ret
}

// isIssuedFor reports whether the certificate was issued by the controller as an API session
// certificate for the API session apiSessionId of identity identityId. It is false for the client
// certificate stored at authentication.
func (entity *ApiSessionCertificate) isIssuedFor(identityId, apiSessionId string) bool {
	certs := nfpem.PemStringToCertificates(entity.PEM)
	if len(certs) == 0 {
		return false
	}

	spiffeId, err := spiffehlp.GetSpiffeIdFromCert(certs[0])
	if err != nil || spiffeId == nil {
		return false
	}

	return spiffehlp.VerifySpiffeId(spiffeId, identityId, apiSessionId) == spiffehlp.SpiffeMatchApiSession
}

func (entity *ApiSessionCertificate) toBoltEntity(tx *bbolt.Tx, env Env) (*db.ApiSessionCertificate, error) {
	if !env.GetStores().ApiSession.IsEntityPresent(tx, entity.ApiSessionId) {
		return nil, errorz.NewFieldError("api session not found", "ApiSessionId", entity.ApiSessionId)
	}

	boltEntity := &db.ApiSessionCertificate{
		BaseExtEntity: *boltz.NewExtEntity(entity.Id, entity.Tags),
		ApiSessionId:  entity.ApiSessionId,
		Subject:       entity.Subject,
		Fingerprint:   entity.Fingerprint,
		ValidAfter:    entity.ValidAfter,
		ValidBefore:   entity.ValidBefore,
		PEM:           entity.PEM,
	}

	return boltEntity, nil
}

func (entity *ApiSessionCertificate) toBoltEntityForCreate(tx *bbolt.Tx, env Env) (*db.ApiSessionCertificate, error) {
	return entity.toBoltEntity(tx, env)
}

func (entity *ApiSessionCertificate) toBoltEntityForUpdate(tx *bbolt.Tx, env Env, _ boltz.FieldChecker) (*db.ApiSessionCertificate, error) {
	return entity.toBoltEntity(tx, env)
}

func (entity *ApiSessionCertificate) fillFrom(env Env, tx *bbolt.Tx, boltApiSessionCertificate *db.ApiSessionCertificate) error {
	entity.FillCommon(boltApiSessionCertificate)
	entity.Subject = boltApiSessionCertificate.Subject
	entity.Fingerprint = boltApiSessionCertificate.Fingerprint
	entity.ValidAfter = boltApiSessionCertificate.ValidAfter
	entity.ValidBefore = boltApiSessionCertificate.ValidBefore
	entity.PEM = boltApiSessionCertificate.PEM
	entity.ApiSessionId = boltApiSessionCertificate.ApiSessionId

	boltApiSession, err := env.GetStores().ApiSession.LoadById(tx, boltApiSessionCertificate.ApiSessionId)
	if err != nil {
		return err
	}
	modelApiSession := &ApiSession{}
	if err := modelApiSession.fillFrom(env, tx, boltApiSession); err != nil {
		return err
	}
	entity.ApiSession = modelApiSession
	return nil
}
