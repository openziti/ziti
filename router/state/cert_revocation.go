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

package state

import (
	"crypto/x509"
	"errors"

	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/cert"
)

// ErrAuthCertRevoked reports that the certificate that authenticated an API session is revoked.
// The API session and its API session certificates can no longer be used.
var ErrAuthCertRevoked = errors.New("the certificate that authenticated the API session is revoked")

// ErrClientCertRevoked reports that the client certificate presented on a connection is revoked.
var ErrClientCertRevoked = errors.New("the presented client certificate is revoked")

// VerifyCertsNotRevoked returns ErrAuthCertRevoked when the certificate that authenticated
// apiSession is revoked in rdm, and ErrClientCertRevoked when only leafCert is. An API session
// that names no authenticating certificate is checked against leafCert alone.
func VerifyCertsNotRevoked(rdm *common.RouterDataModel, apiSession *ApiSessionToken, leafCert *x509.Certificate) error {
	if rdm == nil || apiSession == nil {
		return nil
	}

	authFingerprint := ""

	if apiSession.Claims != nil {
		authFingerprint = apiSession.Claims.AuthCertFingerprint
	} else if apiSession.ApiSession != nil {
		authFingerprint = apiSession.ApiSession.AuthCertFingerprint
	}

	if authFingerprint != "" && rdm.IsCertRevoked(authFingerprint) {
		return ErrAuthCertRevoked
	}

	if leafCert != nil && rdm.IsCertRevoked(cert.NewFingerprintGenerator().FromCert(leafCert)) {
		return ErrClientCertRevoked
	}

	return nil
}
