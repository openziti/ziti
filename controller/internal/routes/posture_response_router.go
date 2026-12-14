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
	"time"

	"github.com/go-openapi/runtime/middleware"
	"github.com/openziti/edge-api/rest_client_api_server/operations/posture_checks"
	"github.com/openziti/edge-api/rest_model"
	"github.com/openziti/ziti/v2/controller/env"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/permissions"
	"github.com/openziti/ziti/v2/controller/response"
)

func init() {
	r := NewPostureResponseRouter()
	env.AddRouter(r)
}

type PostureResponseRouter struct {
	BasePath string
}

func NewPostureResponseRouter() *PostureResponseRouter {
	return &PostureResponseRouter{
		BasePath: "/" + EntityNamePostureResponse,
	}
}

func (r *PostureResponseRouter) Register(ae *env.AppEnv) {
	ae.ClientApi.PostureChecksCreatePostureResponseHandler = posture_checks.CreatePostureResponseHandlerFunc(func(params posture_checks.CreatePostureResponseParams, _ interface{}) middleware.Responder {
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.Create(ae, rc, params) }, params.HTTPRequest, "", "", permissions.IsAuthenticated())
	})

	ae.ClientApi.PostureChecksCreatePostureResponseBulkHandler = posture_checks.CreatePostureResponseBulkHandlerFunc(func(params posture_checks.CreatePostureResponseBulkParams, _ interface{}) middleware.Responder {
		return ae.IsAllowed(func(ae *env.AppEnv, rc *response.RequestContext) { r.CreateBulk(ae, rc, params) }, params.HTTPRequest, "", "", permissions.IsAuthenticated())
	})
}

func (r *PostureResponseRouter) Create(ae *env.AppEnv, rc *response.RequestContext, params posture_checks.CreatePostureResponseParams) {
	bulkParams := posture_checks.CreatePostureResponseBulkParams{
		HTTPRequest:     params.HTTPRequest,
		PostureResponse: []rest_model.PostureResponseCreate{params.PostureResponse},
	}
	r.CreateBulk(ae, rc, bulkParams)
}

func (r *PostureResponseRouter) CreateBulk(ae *env.AppEnv, rc *response.RequestContext, params posture_checks.CreatePostureResponseBulkParams) {
	apiSession, err := rc.SecurityCtx.GetApiSession()

	if err != nil {
		rc.RespondWithError(err)
		return
	}

	identity, err := rc.SecurityCtx.GetIdentity()

	if err != nil {
		rc.RespondWithError(err)
		return
	}

	responder := &PostureResponseResponder{
		Responder: rc,
		ae:        ae,
		services:  []*rest_model.PostureResponseService{},
	}

	onWake := false
	onUnlock := false

	for _, apiPostureResponse := range params.PostureResponse {
		if state, ok := apiPostureResponse.(*rest_model.PostureResponseEndpointStateCreate); ok {
			if state.Woken {
				onWake = true
			}

			if state.Unlocked {
				onUnlock = true
			}
		}
		r.handlePostureResponse(ae, rc, apiPostureResponse)
	}

	if onWake || onUnlock {
		mfaType := string(rest_model.PostureCheckTypeMFA)
		gracePeriod := model.MfaPromptGracePeriod * -1
		gracePeriodSeconds := int64(gracePeriod.Seconds())

		postureData := ae.Managers.PostureResponse.PostureData(identity.Id)

		if postureData != nil && postureData.ApiSessions != nil {
			apiPostureData := postureData.ApiSessions[apiSession.Id]
			if passedMfaAt := apiPostureData.GetPassedMfaAt(); passedMfaAt != nil {
				//if the last time Mfa was passed at is outside of the grace period, send timeout update
				durationSinceLastMfa := time.Since(*passedMfaAt)

				modelServicesWithTimeouts := ae.Managers.PostureResponse.GetEndpointStateChangeAffectedServices(identity.Id, durationSinceLastMfa, gracePeriod, onWake, onUnlock)

				for _, modelServiceWithTimeout := range modelServicesWithTimeouts {

					responder.services = append(responder.services, &rest_model.PostureResponseService{
						ID:               &modelServiceWithTimeout.Service.Id,
						Name:             &modelServiceWithTimeout.Service.Name,
						PostureQueryType: &mfaType,
						TimeoutRemaining: &gracePeriodSeconds,
						Timeout:          &modelServiceWithTimeout.Timeout,
					})
				}

			}
		}
	}

	CreateWithResponder(rc, responder, PostureResponseLinkFactory, func() (string, error) {
		return "", nil
	})
}

func (r *PostureResponseRouter) handlePostureResponse(ae *env.AppEnv, rc *response.RequestContext, apiPostureResponse rest_model.PostureResponseCreate) {
	apiSession, err := rc.SecurityCtx.GetApiSession()

	if err != nil {
		rc.RespondWithError(err)
		return
	}

	identity, err := rc.SecurityCtx.GetIdentity()

	if err != nil {
		rc.RespondWithError(err)
		return
	}

	switch apiPostureResponse := apiPostureResponse.(type) {
	case *rest_model.PostureResponseDomainCreate:
		postureResponse := &model.PostureResponse{
			PostureCheckId: *apiPostureResponse.ID(),
			TypeId:         string(apiPostureResponse.TypeID()),
			LastUpdatedAt:  time.Now(),
			TimedOut:       false,
		}

		subType := &model.PostureResponseDomain{
			Name: *apiPostureResponse.Domain,
		}

		subType.PostureResponse = postureResponse
		postureResponse.SubType = subType

		ae.Managers.PostureResponse.Create(identity.Id, []*model.PostureResponse{postureResponse})

	case *rest_model.PostureResponseMacAddressCreate:
		postureResponse := &model.PostureResponse{
			PostureCheckId: *apiPostureResponse.ID(),
			TypeId:         string(apiPostureResponse.TypeID()),
			LastUpdatedAt:  time.Now(),
			TimedOut:       false,
		}

		subType := &model.PostureResponseMac{
			Addresses: apiPostureResponse.MacAddresses,
		}

		subType.PostureResponse = postureResponse
		postureResponse.SubType = subType

		ae.Managers.PostureResponse.Create(identity.Id, []*model.PostureResponse{postureResponse})

	case *rest_model.PostureResponseProcessCreate:
		postureResponse := &model.PostureResponse{
			PostureCheckId: *apiPostureResponse.ID(),
			TypeId:         string(apiPostureResponse.TypeID()),
			LastUpdatedAt:  time.Now(),
			TimedOut:       false,
		}

		subType := &model.PostureResponseProcess{
			Path:               apiPostureResponse.Path,
			IsRunning:          apiPostureResponse.IsRunning,
			BinaryHash:         apiPostureResponse.Hash,
			SignerFingerprints: apiPostureResponse.SignerFingerprints,
		}

		subType.PostureResponse = postureResponse
		postureResponse.SubType = subType

		ae.Managers.PostureResponse.Create(identity.Id, []*model.PostureResponse{postureResponse})
	case *rest_model.PostureResponseOperatingSystemCreate:
		postureResponse := &model.PostureResponse{
			PostureCheckId: *apiPostureResponse.ID(),
			TypeId:         string(apiPostureResponse.TypeID()),
			LastUpdatedAt:  time.Now(),
			TimedOut:       false,
		}

		subType := &model.PostureResponseOs{
			Type:    *apiPostureResponse.Type,
			Version: *apiPostureResponse.Version,
			Build:   apiPostureResponse.Build,
		}

		subType.PostureResponse = postureResponse
		postureResponse.SubType = subType

		ae.Managers.PostureResponse.Create(identity.Id, []*model.PostureResponse{postureResponse})
	case *rest_model.PostureResponseEndpointStateCreate:
		postureResponse := &model.PostureResponse{
			PostureCheckId: *apiPostureResponse.ID(),
			TypeId:         string(apiPostureResponse.TypeID()),
			LastUpdatedAt:  time.Now(),
			TimedOut:       false,
		}

		subType := &model.PostureResponseEndpointState{
			ApiSessionId: apiSession.Id,
		}
		now := time.Now().UTC()

		if apiPostureResponse.Woken {
			subType.WokenAt = &now
		}

		if apiPostureResponse.Unlocked {
			subType.UnlockedAt = &now
		}

		subType.PostureResponse = postureResponse
		postureResponse.SubType = subType

		ae.Managers.PostureResponse.Create(identity.Id, []*model.PostureResponse{postureResponse})
	}
}
