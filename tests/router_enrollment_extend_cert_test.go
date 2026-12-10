//go:build apitests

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

package tests

import (
	cryptoTls "crypto/tls"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/openziti/edge-api/rest_management_api_client/edge_router"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/foundation/v2/util"
	"github.com/openziti/ziti/v2/common/eid"
)

// Test_RouterEnrollment_Extend_ClientCert locks in that router enrollment extension identifies the
// router by the leaf certificate the client proved possession of in the TLS handshake, and never
// by another certificate in the presented chain.
func Test_RouterEnrollment_Extend_ClientCert(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()

	mgmtClient := ctx.NewEdgeManagementApi(nil)
	_, err := mgmtClient.Authenticate(ctx.NewAdminCredentials(), nil)
	ctx.Req.NoError(err)

	t.Run("a chain that appends a router's certificate to an unrelated leaf is rejected", func(t *testing.T) {
		ctx.NextTest(t)

		createResp, err := mgmtClient.API.EdgeRouter.CreateEdgeRouter(&edge_router.CreateEdgeRouterParams{
			EdgeRouter: &rest_model.EdgeRouterCreate{Name: util.Ptr(eid.New())},
		}, nil)
		ctx.Req.NoError(err)
		routerId := createResp.Payload.Data.ID
		routerDetail, err := mgmtClient.GetEdgeRouter(routerId)
		ctx.Req.NoError(err)
		ctx.Req.NotNil(routerDetail.EnrollmentToken)
		routerKey := generateEcKey()
		clientCsr, err := routerCsrPem(routerKey, routerId, nil, nil)
		ctx.Req.NoError(err)
		serverCsr, err := routerCsrPem(routerKey, routerId, nil, nil)
		ctx.Req.NoError(err)
		enrollResp, err := ctx.newAnonymousClientApiRequest().
			SetBody(map[string]string{"certCsr": clientCsr, "serverCertCsr": serverCsr}).
			Post("/enroll?method=erott&token=" + *routerDetail.EnrollmentToken)
		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusOK, enrollResp.StatusCode(), string(enrollResp.Body()))
		var envelope struct {
			Data rest_model.EnrollmentCerts `json:"data"`
		}
		ctx.Req.NoError(json.Unmarshal(enrollResp.Body(), &envelope))
		routerCerts, err := parsePEMBundle([]byte(envelope.Data.Cert))
		ctx.Req.NoError(err)
		ctx.Req.NotEmpty(routerCerts)

		otherTlsCerts, err := generateSelfSignedCertAndKey()
		ctx.Req.NoError(err)
		forgedChain := []cryptoTls.Certificate{{
			Certificate: [][]byte{otherTlsCerts[0].Certificate[0], routerCerts[0].Raw},
			PrivateKey:  otherTlsCerts[0].PrivateKey,
		}}
		otherKey := generateEcKey()
		otherClientCsr, err := routerCsrPem(otherKey, routerId, nil, nil)
		ctx.Req.NoError(err)
		otherServerCsr, err := routerCsrPem(otherKey, routerId, nil, nil)
		ctx.Req.NoError(err)

		resp, err := ctx.newRequestWithTlsCerts(forgedChain).
			SetBody(map[string]string{"certCsr": otherClientCsr, "serverCertCsr": otherServerCsr}).
			Post("/enroll/extend/router")

		ctx.Req.NoError(err)
		ctx.Req.Equal(http.StatusUnauthorized, resp.StatusCode(), "only the leaf certificate may identify the router: %s", string(resp.Body()))

		t.Run("the router can still extend with its own certificate", func(t *testing.T) {
			ctx.NextTest(t)

			renewKey := generateEcKey()
			renewClientCsr, err := routerCsrPem(renewKey, routerId, nil, nil)
			ctx.Req.NoError(err)
			renewServerCsr, err := routerCsrPem(renewKey, routerId, nil, nil)
			ctx.Req.NoError(err)

			resp, err := ctx.newRequestWithClientCert(routerCerts, routerKey).
				SetBody(map[string]string{"certCsr": renewClientCsr, "serverCertCsr": renewServerCsr}).
				Post("/enroll/extend/router")

			ctx.Req.NoError(err)
			ctx.Req.Equal(http.StatusOK, resp.StatusCode(), string(resp.Body()))
		})
	})
}
