package mgmt_pb

func (request *InspectRequest) GetContentType() int32 {
	return int32(ContentType_InspectRequestType)
}

func (request *InspectResponse) GetContentType() int32 {
	return int32(ContentType_InspectResponseType)
}

func (request *RaftMemberListResponse) GetContentType() int32 {
	return int32(ContentType_RaftListMembersResponseType)
}

func (request *ValidateTerminatorsRequest) GetContentType() int32 {
	return int32(ContentType_ValidateTerminatorsRequestType)
}

func (request *ValidateTerminatorsResponse) GetContentType() int32 {
	return int32(ContentType_ValidateTerminatorResponseType)
}

func (request *TerminatorDetail) GetContentType() int32 {
	return int32(ContentType_ValidateTerminatorResultType)
}

func (request *InvalidTerminatorHostState) GetContentType() int32 {
	return int32(ContentType_ValidateTerminatorHostResultType)
}

func (request *ValidateRouterLinksRequest) GetContentType() int32 {
	return int32(ContentType_ValidateRouterLinksRequestType)
}

func (request *ValidateRouterLinksResponse) GetContentType() int32 {
	return int32(ContentType_ValidateRouterLinksResponseType)
}

func (request *RouterLinkDetails) GetContentType() int32 {
	return int32(ContentType_ValidateRouterLinksResultType)
}

func (request *ValidateStaleLinksRequest) GetContentType() int32 {
	return int32(ContentType_ValidateStaleLinksRequestType)
}

func (request *ValidateStaleLinksResponse) GetContentType() int32 {
	return int32(ContentType_ValidateStaleLinksResponseType)
}

func (request *StaleLinkResult) GetContentType() int32 {
	return int32(ContentType_ValidateStaleLinksResultType)
}

func (request *ValidateRouterSdkTerminatorsRequest) GetContentType() int32 {
	return int32(ContentType_ValidateRouterSdkTerminatorsRequestType)
}

func (request *ValidateRouterSdkTerminatorsResponse) GetContentType() int32 {
	return int32(ContentType_ValidateRouterSdkTerminatorsResponseType)
}

func (request *RouterSdkTerminatorsDetails) GetContentType() int32 {
	return int32(ContentType_ValidateRouterSdkTerminatorsResultType)
}

func (request *ValidateRouterErtTerminatorsRequest) GetContentType() int32 {
	return int32(ContentType_ValidateRouterErtTerminatorsRequestType)
}

func (request *ValidateRouterErtTerminatorsResponse) GetContentType() int32 {
	return int32(ContentType_ValidateRouterErtTerminatorsResponseType)
}

func (request *RouterErtTerminatorsDetails) GetContentType() int32 {
	return int32(ContentType_ValidateRouterErtTerminatorsResultType)
}

func (request *ValidateRouterDataModelRequest) GetContentType() int32 {
	return int32(ContentType_ValidateRouterDataModelRequestType)
}

func (request *ValidateRouterDataModelResponse) GetContentType() int32 {
	return int32(ContentType_ValidateRouterDataModelResponseType)
}

func (request *RouterDataModelDetails) GetContentType() int32 {
	return int32(ContentType_ValidateRouterDataModelResultType)
}

func (request *ValidateIdentityConnectionStatusesRequest) GetContentType() int32 {
	return int32(ContentType_ValidateIdentityConnectionStatusesRequestType)
}

func (request *ValidateIdentityConnectionStatusesResponse) GetContentType() int32 {
	return int32(ContentType_ValidateIdentityConnectionStatusesResponseType)
}

func (request *RouterIdentityConnectionStatusesDetails) GetContentType() int32 {
	return int32(ContentType_ValidateIdentityConnectionStatusesResultType)
}

func (x *InitRequest) GetContentType() int32 {
	return int32(ContentType_RaftInit)
}

func (request *ValidateCircuitsRequest) GetContentType() int32 {
	return int32(ContentType_ValidateCircuitsRequestType)
}

func (request *ValidateCircuitsResponse) GetContentType() int32 {
	return int32(ContentType_ValidateCircuitsResponseType)
}

func (request *RouterCircuitDetails) GetContentType() int32 {
	return int32(ContentType_ValidateCircuitsResultType)
}

func (msg *RouterCircuitDetail) IsInErrorState() bool {
	return msg.MissingInCtrl || msg.MissingInForwarder || msg.MissingInEdge || msg.MissingInSdk
}

func (request *ValidateControllerDialersRequest) GetContentType() int32 {
	return int32(ContentType_ValidateControllerDialersRequestType)
}

func (request *ValidateControllerDialersResponse) GetContentType() int32 {
	return int32(ContentType_ValidateControllerDialersResponseType)
}

func (request *ControllerDialerDetails) GetContentType() int32 {
	return int32(ContentType_ValidateControllerDialersResultType)
}

func (request *UpdateTokenRequest) GetContentType() int32 {
	return int32(ContentType_UpdateTokenRequestType)
}

func (request *UpdateTokenResponse) GetContentType() int32 {
	return int32(ContentType_UpdateTokenResponseType)
}

func (request *StartChangeSetRequest) GetContentType() int32 {
	return int32(ContentType_StartChangeSetRequestType)
}

func (request *StartChangeSetResponse) GetContentType() int32 {
	return int32(ContentType_StartChangeSetResponseType)
}

func (request *ChangeSetChange) GetContentType() int32 {
	return int32(ContentType_ChangeSetChangeType)
}

func (request *ChangeSetAborted) GetContentType() int32 {
	return int32(ContentType_ChangeSetAbortedType)
}

func (request *CompleteChangeSetRequest) GetContentType() int32 {
	return int32(ContentType_CompleteChangeSetRequestType)
}

func (request *CompleteChangeSetResponse) GetContentType() int32 {
	return int32(ContentType_CompleteChangeSetResponseType)
}

func (request *AbortChangeSetRequest) GetContentType() int32 {
	return int32(ContentType_AbortChangeSetRequestType)
}
