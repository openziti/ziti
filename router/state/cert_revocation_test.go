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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/url"
	"testing"
	"time"

	"github.com/openziti/ziti/v2/common"
	"github.com/openziti/ziti/v2/common/cert"
	"github.com/openziti/ziti/v2/common/pb/edge_ctrl_pb"
	"github.com/stretchr/testify/require"
)

// issueApiSessionCert issues a client leaf certificate from this CA that carries the SPIFFE id of
// an API session certificate for the given identity and API session.
func (ca *testCa) issueApiSessionCert(identityId string, apiSessionId string) (*x509.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	serial, err := rand.Int(rand.Reader, big.NewInt(int64(1)<<62))
	if err != nil {
		return nil, err
	}

	spiffeId, err := url.Parse("spiffe://test-trust-domain/identity/" + identityId + "/apiSession/" + apiSessionId + "/apiSessionCertificate/cert1")
	if err != nil {
		return nil, err
	}

	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "api session cert"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(1, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		URIs:                  []*url.URL{spiffeId},
	}

	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		return nil, err
	}

	return x509.ParseCertificate(der)
}

// revokeCert adds a CERTFP revocation for the given certificate to rdm.
func revokeCert(rdm *common.RouterDataModel, revoked *x509.Certificate) {
	fingerprint := cert.NewFingerprintGenerator().FromCert(revoked)
	rdm.Revocations.Set(fingerprint, &edge_ctrl_pb.DataState_Revocation{
		Id:   fingerprint,
		Type: common.RevocationTypeCertFp,
	})
}

func Test_VerifyCertsNotRevoked(t *testing.T) {
	const identityId = "identity1"
	const apiSessionId = "apiSession1"

	fpg := cert.NewFingerprintGenerator()

	t.Run("OIDC API session", func(t *testing.T) {
		t.Run("passes when nothing is revoked", func(t *testing.T) {
			ca, err := newTestRootCa("root")
			require.NoError(t, err)
			authCert, err := ca.issueClientCert("auth")
			require.NoError(t, err)
			rdm := common.NewBareRouterDataModel("")
			apiSession := &ApiSessionToken{
				ApiSession: &edge_ctrl_pb.ApiSession{Id: apiSessionId, IdentityId: identityId, CertFingerprints: []string{fpg.FromCert(authCert)}},
				Claims:     &common.AccessClaims{CustomClaims: common.CustomClaims{AuthCertFingerprint: fpg.FromCert(authCert)}},
				Type:       ApiSessionTokenJwt,
			}

			err = VerifyCertsNotRevoked(rdm, apiSession, authCert)

			require.NoError(t, err)
		})

		t.Run("reports the authenticating certificate when it is revoked and presented", func(t *testing.T) {
			ca, err := newTestRootCa("root")
			require.NoError(t, err)
			authCert, err := ca.issueClientCert("auth")
			require.NoError(t, err)
			rdm := common.NewBareRouterDataModel("")
			revokeCert(rdm, authCert)
			apiSession := &ApiSessionToken{
				ApiSession: &edge_ctrl_pb.ApiSession{Id: apiSessionId, IdentityId: identityId, CertFingerprints: []string{fpg.FromCert(authCert)}},
				Claims:     &common.AccessClaims{CustomClaims: common.CustomClaims{AuthCertFingerprint: fpg.FromCert(authCert)}},
				Type:       ApiSessionTokenJwt,
			}

			err = VerifyCertsNotRevoked(rdm, apiSession, authCert)

			require.ErrorIs(t, err, ErrAuthCertRevoked)
		})

		t.Run("reports the authenticating certificate when it is revoked and an API session certificate is presented", func(t *testing.T) {
			ca, err := newTestRootCa("root")
			require.NoError(t, err)
			authCert, err := ca.issueClientCert("auth")
			require.NoError(t, err)
			apiSessionCert, err := ca.issueApiSessionCert(identityId, apiSessionId)
			require.NoError(t, err)
			rdm := common.NewBareRouterDataModel("")
			revokeCert(rdm, authCert)
			apiSession := &ApiSessionToken{
				ApiSession: &edge_ctrl_pb.ApiSession{Id: apiSessionId, IdentityId: identityId, CertFingerprints: []string{fpg.FromCert(authCert), fpg.FromCert(apiSessionCert)}},
				Claims:     &common.AccessClaims{CustomClaims: common.CustomClaims{AuthCertFingerprint: fpg.FromCert(authCert)}},
				Type:       ApiSessionTokenJwt,
			}

			err = VerifyCertsNotRevoked(rdm, apiSession, apiSessionCert)

			require.ErrorIs(t, err, ErrAuthCertRevoked, "the error must name the authenticating certificate, not the API session certificate")
		})

		t.Run("reports the presented certificate when only it is revoked", func(t *testing.T) {
			ca, err := newTestRootCa("root")
			require.NoError(t, err)
			authCert, err := ca.issueClientCert("auth")
			require.NoError(t, err)
			apiSessionCert, err := ca.issueApiSessionCert(identityId, apiSessionId)
			require.NoError(t, err)
			rdm := common.NewBareRouterDataModel("")
			revokeCert(rdm, apiSessionCert)
			apiSession := &ApiSessionToken{
				ApiSession: &edge_ctrl_pb.ApiSession{Id: apiSessionId, IdentityId: identityId, CertFingerprints: []string{fpg.FromCert(authCert), fpg.FromCert(apiSessionCert)}},
				Claims:     &common.AccessClaims{CustomClaims: common.CustomClaims{AuthCertFingerprint: fpg.FromCert(authCert)}},
				Type:       ApiSessionTokenJwt,
			}

			err = VerifyCertsNotRevoked(rdm, apiSession, apiSessionCert)

			require.ErrorIs(t, err, ErrClientCertRevoked)
		})

		t.Run("passes when only an API session certificate that is not presented is revoked", func(t *testing.T) {
			ca, err := newTestRootCa("root")
			require.NoError(t, err)
			authCert, err := ca.issueClientCert("auth")
			require.NoError(t, err)
			apiSessionCert, err := ca.issueApiSessionCert(identityId, apiSessionId)
			require.NoError(t, err)
			rdm := common.NewBareRouterDataModel("")
			revokeCert(rdm, apiSessionCert)
			apiSession := &ApiSessionToken{
				ApiSession: &edge_ctrl_pb.ApiSession{Id: apiSessionId, IdentityId: identityId, CertFingerprints: []string{fpg.FromCert(authCert), fpg.FromCert(apiSessionCert)}},
				Claims:     &common.AccessClaims{CustomClaims: common.CustomClaims{AuthCertFingerprint: fpg.FromCert(authCert)}},
				Type:       ApiSessionTokenJwt,
			}

			err = VerifyCertsNotRevoked(rdm, apiSession, authCert)

			require.NoError(t, err)
		})

		t.Run("passes when a revocation of another type has the fingerprint as its id", func(t *testing.T) {
			ca, err := newTestRootCa("root")
			require.NoError(t, err)
			authCert, err := ca.issueClientCert("auth")
			require.NoError(t, err)
			rdm := common.NewBareRouterDataModel("")
			rdm.Revocations.Set(fpg.FromCert(authCert), &edge_ctrl_pb.DataState_Revocation{
				Id:   fpg.FromCert(authCert),
				Type: common.RevocationTypeApiSession,
			})
			apiSession := &ApiSessionToken{
				ApiSession: &edge_ctrl_pb.ApiSession{Id: apiSessionId, IdentityId: identityId, CertFingerprints: []string{fpg.FromCert(authCert)}},
				Claims:     &common.AccessClaims{CustomClaims: common.CustomClaims{AuthCertFingerprint: fpg.FromCert(authCert)}},
				Type:       ApiSessionTokenJwt,
			}

			err = VerifyCertsNotRevoked(rdm, apiSession, authCert)

			require.NoError(t, err)
		})
	})

	t.Run("legacy API session", func(t *testing.T) {
		t.Run("reports the authenticating certificate when it is revoked and presented", func(t *testing.T) {
			ca, err := newTestRootCa("root")
			require.NoError(t, err)
			authCert, err := ca.issueClientCert("auth")
			require.NoError(t, err)
			rdm := common.NewBareRouterDataModel("")
			revokeCert(rdm, authCert)
			apiSession := &ApiSessionToken{
				ApiSession: &edge_ctrl_pb.ApiSession{Id: apiSessionId, IdentityId: identityId, CertFingerprints: []string{fpg.FromCert(authCert)}, AuthCertFingerprint: fpg.FromCert(authCert)},
				Type:       ApiSessionTokenLegacyProtobuf,
			}

			err = VerifyCertsNotRevoked(rdm, apiSession, authCert)

			require.ErrorIs(t, err, ErrAuthCertRevoked)
		})

		t.Run("reports the authenticating certificate when it is revoked and an API session certificate is presented", func(t *testing.T) {
			ca, err := newTestRootCa("root")
			require.NoError(t, err)
			authCert, err := ca.issueClientCert("auth")
			require.NoError(t, err)
			apiSessionCert, err := ca.issueApiSessionCert(identityId, apiSessionId)
			require.NoError(t, err)
			rdm := common.NewBareRouterDataModel("")
			revokeCert(rdm, authCert)
			apiSession := &ApiSessionToken{
				ApiSession: &edge_ctrl_pb.ApiSession{Id: apiSessionId, IdentityId: identityId, CertFingerprints: []string{fpg.FromCert(authCert), fpg.FromCert(apiSessionCert)}, AuthCertFingerprint: fpg.FromCert(authCert)},
				Type:       ApiSessionTokenLegacyProtobuf,
			}

			err = VerifyCertsNotRevoked(rdm, apiSession, apiSessionCert)

			require.ErrorIs(t, err, ErrAuthCertRevoked, "the error must name the authenticating certificate, not the API session certificate")
		})

		t.Run("reports the presented certificate when only the presented API session certificate is revoked", func(t *testing.T) {
			ca, err := newTestRootCa("root")
			require.NoError(t, err)
			authCert, err := ca.issueClientCert("auth")
			require.NoError(t, err)
			apiSessionCert, err := ca.issueApiSessionCert(identityId, apiSessionId)
			require.NoError(t, err)
			rdm := common.NewBareRouterDataModel("")
			revokeCert(rdm, apiSessionCert)
			apiSession := &ApiSessionToken{
				ApiSession: &edge_ctrl_pb.ApiSession{Id: apiSessionId, IdentityId: identityId, CertFingerprints: []string{fpg.FromCert(authCert), fpg.FromCert(apiSessionCert)}, AuthCertFingerprint: fpg.FromCert(authCert)},
				Type:       ApiSessionTokenLegacyProtobuf,
			}

			err = VerifyCertsNotRevoked(rdm, apiSession, apiSessionCert)

			require.ErrorIs(t, err, ErrClientCertRevoked)
		})

		t.Run("passes when the authenticating certificate is presented and only an API session certificate is revoked", func(t *testing.T) {
			ca, err := newTestRootCa("root")
			require.NoError(t, err)
			authCert, err := ca.issueClientCert("auth")
			require.NoError(t, err)
			apiSessionCert, err := ca.issueApiSessionCert(identityId, apiSessionId)
			require.NoError(t, err)
			rdm := common.NewBareRouterDataModel("")
			revokeCert(rdm, apiSessionCert)
			apiSession := &ApiSessionToken{
				ApiSession: &edge_ctrl_pb.ApiSession{Id: apiSessionId, IdentityId: identityId, CertFingerprints: []string{fpg.FromCert(authCert), fpg.FromCert(apiSessionCert)}, AuthCertFingerprint: fpg.FromCert(authCert)},
				Type:       ApiSessionTokenLegacyProtobuf,
			}

			err = VerifyCertsNotRevoked(rdm, apiSession, authCert)

			require.NoError(t, err)
		})

		t.Run("passes when an API session certificate is presented and only another certificate authenticator of the identity is revoked", func(t *testing.T) {
			ca, err := newTestRootCa("root")
			require.NoError(t, err)
			authCert, err := ca.issueClientCert("auth")
			require.NoError(t, err)
			otherAuthenticatorCert, err := ca.issueClientCert("other authenticator")
			require.NoError(t, err)
			apiSessionCert, err := ca.issueApiSessionCert(identityId, apiSessionId)
			require.NoError(t, err)
			rdm := common.NewBareRouterDataModel("")
			revokeCert(rdm, otherAuthenticatorCert)
			apiSession := &ApiSessionToken{
				ApiSession: &edge_ctrl_pb.ApiSession{
					Id:                  apiSessionId,
					IdentityId:          identityId,
					CertFingerprints:    []string{fpg.FromCert(authCert), fpg.FromCert(otherAuthenticatorCert), fpg.FromCert(apiSessionCert)},
					AuthCertFingerprint: fpg.FromCert(authCert),
				},
				Type: ApiSessionTokenLegacyProtobuf,
			}

			err = VerifyCertsNotRevoked(rdm, apiSession, apiSessionCert)

			require.NoError(t, err, "a revoked certificate that did not authenticate the API session must not end it")
		})

		t.Run("reports the presented certificate when it is revoked and no authenticating certificate is recorded", func(t *testing.T) {
			ca, err := newTestRootCa("root")
			require.NoError(t, err)
			clientCert, err := ca.issueClientCert("client")
			require.NoError(t, err)
			rdm := common.NewBareRouterDataModel("")
			revokeCert(rdm, clientCert)
			apiSession := &ApiSessionToken{
				ApiSession: &edge_ctrl_pb.ApiSession{Id: apiSessionId, IdentityId: identityId, CertFingerprints: []string{fpg.FromCert(clientCert)}},
				Type:       ApiSessionTokenLegacyProtobuf,
			}

			err = VerifyCertsNotRevoked(rdm, apiSession, clientCert)

			require.ErrorIs(t, err, ErrClientCertRevoked)
		})

		t.Run("passes when no authenticating certificate is recorded and only a certificate that is not presented is revoked", func(t *testing.T) {
			ca, err := newTestRootCa("root")
			require.NoError(t, err)
			clientCert, err := ca.issueClientCert("client")
			require.NoError(t, err)
			otherCert, err := ca.issueClientCert("other")
			require.NoError(t, err)
			rdm := common.NewBareRouterDataModel("")
			revokeCert(rdm, otherCert)
			apiSession := &ApiSessionToken{
				ApiSession: &edge_ctrl_pb.ApiSession{Id: apiSessionId, IdentityId: identityId, CertFingerprints: []string{fpg.FromCert(clientCert), fpg.FromCert(otherCert)}},
				Type:       ApiSessionTokenLegacyProtobuf,
			}

			err = VerifyCertsNotRevoked(rdm, apiSession, clientCert)

			require.NoError(t, err)
		})
	})
}

func Test_certValidatingIdentity_verifyConnection_revokedCert(t *testing.T) {
	t.Run("rejects a revoked client certificate issued by a trusted CA", func(t *testing.T) {
		ca, err := newTestRootCa("root")
		require.NoError(t, err)
		clientCert, err := ca.issueClientCert("client")
		require.NoError(t, err)
		mgr := newCertOriginTestManager(nil)
		publishPublicKey(mgr, "root", ca.cert, []edge_ctrl_pb.DataState_PublicKey_Usage{edge_ctrl_pb.DataState_PublicKey_FirstPartyX509CertValidation})
		revokeCert(mgr.routerDataModel.Load(), clientCert)
		validating := &certValidatingIdentity{Identity: &stubServerIdentity{}, stateManager: mgr}

		err = validating.verifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{clientCert}})

		require.ErrorIs(t, err, ErrClientCertRevoked)
	})

	t.Run("accepts a client certificate that is not revoked", func(t *testing.T) {
		ca, err := newTestRootCa("root")
		require.NoError(t, err)
		clientCert, err := ca.issueClientCert("client")
		require.NoError(t, err)
		otherCert, err := ca.issueClientCert("other")
		require.NoError(t, err)
		mgr := newCertOriginTestManager(nil)
		publishPublicKey(mgr, "root", ca.cert, []edge_ctrl_pb.DataState_PublicKey_Usage{edge_ctrl_pb.DataState_PublicKey_FirstPartyX509CertValidation})
		revokeCert(mgr.routerDataModel.Load(), otherCert)
		validating := &certValidatingIdentity{Identity: &stubServerIdentity{}, stateManager: mgr}

		err = validating.verifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{clientCert}})

		require.NoError(t, err)
	})
}
