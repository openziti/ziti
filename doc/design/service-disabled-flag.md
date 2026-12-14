# Service Disabled Flag

Tracking issue: [openziti/ziti#4945](https://github.com/openziti/ziti/issues/4945)

## The Problem

Teams that manage Ziti through infrastructure-as-code often create services, configs and policies well
ahead of go-live, so the overlay is reviewed and correct before the application behind it exists. Until
the backend is up, every client with dial access keeps trying to dial it. The hosting identity may be
enrolled but unable to reach the backend. The result is a steady stream of failed dials and log entries
for a state everyone already knows about.

Today the only way to stop that is to change something that is otherwise correct: drop identities from
the dial policy, remove the intercept config, or delete the service. Each of those expresses
*availability* by changing *authorization* or *topology*. That's why they're awkward to undo, and why
they leave the IaC describing something other than the intended end state.

Planned maintenance and decommissioning windows have the same shape: the overlay is right, the backend
is deliberately absent, and the noise is expected.

What we want is a way to take a service out of use as its own fact, without touching anything else.

## What Disabled Means

A service gets a `disabled` boolean. The rule is:

> Wherever access comes from policy, a disabled service behaves as though no policy grants dial or bind
> on it.

Concretely:

- Identities don't see it in their service list. Tunnelers stop intercepting and hosting it, and SDKs
  stop dialing it, with no SDK changes.
- No new circuits or terminators can be created for it.
- Existing circuits and terminators are closed, the same way they are when an identity loses policy
  access. This holds for legacy sessions too; [Legacy Sessions](#legacy-sessions) covers what differs.
- Management views, where access comes from admin or `service.read` permission rather than policy,
  still show the service, with the flag set.
- Nothing else changes. Policies, configs, role attributes and identity associations are untouched, so
  re-enabling restores exactly what was there.

Bind is covered as well as dial, so hosts drop their terminators while the service is disabled. For
the go-live and maintenance cases that's what we want: no terminators to health-check and nothing to
dial. A state that keeps the service visible and intercepted but refuses dials with an explicit reason
is a different feature, out of service, tracked in
[openziti/ziti#4256](https://github.com/openziti/ziti/issues/4256).

## Decisions at a Glance

| Question                                      | Decision                                                                                           |
|-----------------------------------------------|----------------------------------------------------------------------------------------------------|
| Property or endpoint?                         | A property on the service, settable on create, update and patch.                                   |
| Remove from the router data model, or mark?   | Mark. The service stays in the RDM with `disabled = true`.                                         |
| Which lists filter it?                        | Every list derived from policy. Management lists don't.                                            |
| Where does the controller enforce?            | In the shared service loaders used by every circuit and terminator create handler.                 |
| Error reported to SDKs                        | Reuse `InvalidService`, with the same message as an unknown service. The reason is only logged.    |
| Legacy (non-OIDC) sessions                    | No dedicated work. List filter, create guards and router teardown apply; sessions persist.         |
| PUT with `disabled` omitted                   | Resets it to false, like edge routers. No special case.                                            |
| `permissions` in the management view          | Stay policy-derived. The flag says the service is disabled.                                        |

### Why a property and not enable/disable endpoints

Identities use dedicated `/disable` and `/enable` endpoints, mostly because an identity disable can carry
a duration. A service doesn't need that, and a plain property is what IaC wants. It can be declared, or
explicitly ignored (`lifecycle { ignore_changes = [disabled] }`) so it can be flipped by hand or through
the API without the next pipeline run undoing it. Edge routers already have a `disabled` property, so
there's precedent.

### Why mark rather than remove in the RDM

Removing looks simpler but isn't. When the router data model processes a service delete, it also
removes the service from every service policy that references it (the delete branch of
`HandleServiceEvent`). Re-enabling would then need more than a service create: the controller would
have to replay the policy -> service membership for every policy that names the service. That's a
multi-event sync the controller doesn't do today, and keeping a batch like that correctly ordered
against concurrent policy changes is exactly where bugs hide.

Marking keeps the policy graph intact and changes only the derived views. Identities and routers
already carry `disabled` in the RDM, so this is the established pattern, and the existing change
machinery does nearly everything else (see [Router Data Model](#router-data-model)).

The cost is version skew: a router that predates the field ignores it. The controller guards cover
that (see [Mixed Versions](#mixed-versions)).

## Data Model and API

### Store

- `db.Service` gets `Disabled bool`, persisted under `disabled` (`FieldServiceDisabled`) and read with
  `GetBoolWithDefault(..., false)`.
- Register it with `AddSymbol(FieldServiceDisabled, ast.NodeTypeBool)`. That makes it usable in internal
  predicates and filterable from the management API (`filter=disabled=true` is useful on its own).
- No migration. The query engine evaluates a missing bool field as false, so `disabled = false` matches
  every existing service.
- The fabric service model already preserves edge-owned fields on update, by overlaying the fabric
  fields onto the stored entity, so a fabric API update won't reset `disabled`. That needs a test, not a
  code change.

### Model and raft commands

- `EdgeService` gets `Disabled`, wired through `toBoltEntity`, `fillFrom` and `ServiceDetail.fillFrom`.
- `edge_cmd_pb.Service` gets `bool disabled = 9`, wired through `EdgeServiceManager.Marshall` and
  `Unmarshall`.

In a mixed-version cluster, a controller that predates the field applies the command without it, and
its copy of the service won't have the flag. Services shouldn't be disabled until every controller in
the cluster is upgraded. The CHANGELOG entry should say so.

### Edge API (openziti/edge-api)

This follows the edge router precedent:

- `serviceCreate`, `serviceUpdate`, `servicePatch`: `disabled: { type: boolean, x-nullable: true }`.
- `serviceDetail`, which the client and management APIs share: `disabled: boolean`, not required, so
  newer clients can still parse responses from older controllers. On the client API it will always be
  false, since disabled services aren't returned there.

This needs an edge-api release and a `go.mod` bump in ziti before the controller work lands.

### REST mapping

`MapCreateServiceToModel`, `MapUpdateServiceToModel`, `MapPatchServiceToModel` and
`MapServiceToRestModel` in `controller/internal/routes/service_api_model.go`.

PUT gets no special case: an omitted `disabled` is false, the same as for edge routers. That means a
client written before the field existed will re-enable a disabled service on its next full PUT
(IaC providers, ZAC, scripts). Anyone using the feature needs tooling that knows the field. We
considered having PUT keep the stored value when `disabled` is omitted, which would protect older
clients, but it would make services the one entity where PUT doesn't replace. If it turns out to be a
real pain point, we can add that exception later. The CHANGELOG entry should call this out.

### CLI

- `ziti edge create service --disabled`
- `ziti edge update service --disabled`, with `--disabled=false` to re-enable. The value is only sent
  when the flag is given, the same as `ziti edge update edge-router`.
- A `Disabled` column in `ziti edge list services`.
- `ziti ascode` export and import copy service fields generically (export drops a fixed list of fields,
  import maps into `ServiceCreate`), so they should pick up `disabled` with the new edge-api model. That
  needs verifying, not changing.

## Controller: Policy-Derived Views

Everything an identity sees through policy goes through two places in `EdgeServiceManager`:

- `queryServices`, on its non-admin branch, which iterates the identity's denormalized service index.
- `ReadForIdentityInTx`, when `isMgmtAccess` is false.

The changes:

- `queryServices` adds `disabled = false` to the query on the non-admin branch, alongside the existing
  `andNotFabricOnly` helper.
- `ReadForIdentityInTx` returns NotFound for a disabled service when `isMgmtAccess` is false.

That covers, with no further changes:

| Caller                                                                         | Effect                           |
|--------------------------------------------------------------------------------|----------------------------------|
| Client API `GET /services`                                                     | Disabled services omitted        |
| Client API `GET /services/{id}`, `/services/{id}/terminators`, `/edge-routers` | 404                              |
| Service session creation (`SessionManager.Create` and `CreateJwt`)             | Rejected as service not found    |
| ER/T service listing over the control channel (`listTunnelServicesHandler`)    | Disabled services omitted        |

What stays as is:

- The management list and detail (`PublicQueryForMgmtAccess`, `GetDetailLister`, and
  `ReadForIdentityInTx` with `isMgmtAccess`) return disabled services with the flag set. Their
  `permissions` stay policy-derived; the flag is how a caller tells that the service is disabled.
  Reporting `Invalid` for a disabled service instead would leave a reader unable to tell "disabled"
  from "no policy".
- `serviceStore.IsDialableByIdentity` / `IsBindableByIdentity` and the denormalized dial and bind link
  collections keep meaning "a policy grants this". The link collections also drive service event
  fan-out, and the management views read them.

### Change notification

Toggling `disabled` is a service update. `serviceStore.Update` already emits `ServiceUpdated` for every
identity linked by dial or bind, which bumps the identity refresh map. Clients polling
`/current-api-session/service-updates` then refetch their list. Nothing to add.

## Controller: Circuit and Terminator Guards

Filtering the lists stops well-behaved clients from dialing. The controller also has to refuse new
circuits and terminators, both for clients holding a stale list and for routers that predate the flag.

Every create handler in `controller/handler_edge_ctrl` loads the service through one of four loaders:

| Loader                                                 | Used by                                                  |
|--------------------------------------------------------|----------------------------------------------------------|
| `baseSessionRequestContext.loadService`                | create circuit (v1, v2), create terminator v2            |
| `createCircuitV3RequestContext.loadServiceByIdForDial` | create circuit v3 (connect-v2)                           |
| `baseTunnelRequestContext.loadServiceForId`            | create tunnel terminator v2                              |
| `baseTunnelRequestContext.loadServiceForName`          | create tunnel circuit (v1, v2), create tunnel terminator |

Each loader rejects a disabled service with `InvalidServiceError`, the error it already returns for a
missing service. It carries the default retry hint (see [Error Reporting](#error-reporting)).
Every current caller is a create path, so the check can live in the loader. The update and remove
handlers don't use these loaders, and must not reject disabled services or terminator cleanup breaks.
The loaders' godoc should say they are for create paths.

The check belongs in the shared loaders rather than in individual handlers. Sibling handlers for
versioned request types drift, and a check that lives in one handler is a check the next version
forgets.

The check reads `self.service` right after the loader sets it, so its error path doesn't depend on any
other step having run first.

## Router Data Model

### Wire and model

- `edge_ctrl_pb.DataState.Service` gets `bool disabled = 5`.
- `newService` in `controller/sync_strats/sync_instant.go` sets it. That covers both the full sync
  (`BuildServices`) and change events (`handleService`). `ValidateServices` compares it against the
  store.
- `common.Service` gets `Disabled bool`.

`common.Service` is rebuilt field by field in several places, and each one needs the new field. Missing
one silently re-enables the service on the router:

- **The create/update branch of `HandleServiceEvent`**, which builds the service from the protobuf.
- **`NotifyServiceOfConfigChange`**, which rebuilds the service when one of its configs changes. If the
  field is missing here, any config edit re-enables a disabled service on every router.
- **`Service.ToProtobuf`**, which the router uses to persist its data model snapshot, and which RDM
  validation uses. If the field is missing here, a router restart re-enables the service.
- **`RouterDataModel.ToMap`**, the debug dump. Low stakes, but it should show the flag.

Each of the first three gets a regression test (see [Testing](#testing)).

### Derived views

- `buildServiceList` and `buildServiceListUsingDenormalizedData` skip disabled services. These build an
  identity's service list for subscribers.
- `buildServiceSnapshot` and `buildIncrementalServiceChangeSet` (`router/xgress_edge/listener.go`) skip
  them too. These build the service-change push for subscribed SDKs, and the snapshot walks the
  policies itself rather than using the subscriber's list. A pending `Op_Removed` still goes out.
- `posture.HasAccess` returns a sentinel error (`posture.ErrServiceDisabled`) when a policy grants
  access to a disabled service. Every router-side dial and bind check goes through it.
  `GetServiceAccessPolicies` doesn't filter; it reports the policies, and the service with its flag.
- `identity.ServiceAccess`, the denormalized access map, is left alone. It records what policy grants;
  the filter is applied when building the list.

### What falls out

Flipping the flag sends a service update to the routers. The upsert in `HandleServiceEvent` already
calls `NotifyServicePolicyServiceChange` for every policy that references the service, which makes
each identity in those policies re-check its subscription. Since the derived views filter disabled
services out, the subscriber diff sees the service vanish and emits `ServiceAccessLostEvent`.
Re-enabling emits `ServiceAccessGainedEvent`. Existing handlers do the rest:

- `edgeClientConn.NotifyServiceChange` closes the connection's hosted terminators and dial circuits for
  the service. It also queues `Op_Removed` or `Op_Added` for SDKs subscribed to service-change push.
- The router-embedded tunneler (ER/T) removes or re-adds the service, which stops or restarts
  intercepting and hosting.
- The ER/T and xgress SDK fabrics close the router's own dial circuits for the service. Both track
  those circuits per service (#4330), and both re-check access right after publishing a new circuit,
  so a circuit created while the service is being disabled is closed too.
- Router-side access checks (connect-v2 dial, OIDC bind, router-identity dial, posture
  re-evaluation) deny through `posture.HasAccess`.

There are no new event types and no new ordering concerns, because the flag travels with the existing
service event.

A subscription check compares the identity's last service list with one built from the current data
model, so it acts on the state at the time of the check, not on each update. If a service is disabled
and re-enabled between two checks, the check sees no change and its circuits and terminators stay up.
That's intended: the promise is that a service that stays disabled is torn down promptly, not that
every toggle is. Dial and bind checks read the data model directly, so they refuse the service for as
long as the router has it disabled. Policy changes already behave this way.

## Error Reporting

We're not adding a distinct error code. A client that can't use a service shouldn't be able to tell
whether it's disabled, whether the client lacks access, or whether it doesn't exist. The reason goes in
the controller and router logs, and admins see the flag in the management API. Reusing an existing code
also means SDKs don't need to learn a new one: the Go SDK maps `InvalidService` to
`CauseServiceNotAvailable` and anything it doesn't recognize to `CauseUnknown`, and a client should see
the service as unavailable, not as a failure of unknown cause.

So a disabled service looks like an unknown one:

- **Controller:** `InvalidServiceError` ("invalid service", default retry hint), the same error the
  loaders return for a missing service or missing dial access. The log says the service is disabled.
- **Router:** `NewAccessDeniedError` and `NewServiceSessionDenialError` (`router/xgress_edge/error.go`)
  map `posture.ErrServiceDisabled` and `common.ErrServiceNotFound` to the same reply,
  `ErrorCodeInvalidService` with the message "service not found". `GetServiceAccessPolicies` wraps
  `common.ErrServiceNotFound` for a service missing from the data model, so a disabled service and an
  unknown one get that reply wherever a dial or bind is refused. The access check after a bind is
  accepted sends its own bind-access-lost close, the same for both. The cause stays on the `EdgeError`
  for the log and isn't sent. `NewServiceSessionDenialError` needs an explicit
  branch, since an error it doesn't recognize currently falls through to `InvalidSession`.
- **Order of checks:** `HasAccess` checks the flag after the no-policies check and before posture. An
  identity with no granting policy gets the usual no-policies denial whether or not the service is
  disabled, so the flag isn't revealed to it. An identity with a granting policy gets the not-found
  answer rather than posture failures, so it isn't asked to satisfy checks for a service it can't use.
- **Retry:** the default hint on both, never not-retriable. A refusal that a lagging view could get
  wrong isn't final; the final word comes from the authoritative poll or event. Both answers can lag: a
  router's data model trails the controller, and a follower controller trails the leader, so right
  after a re-enable either can still refuse the service. Marked not-retriable, that refusal would make
  a hosting SDK close its listener for good. Instead, a client learns a service is gone when its
  service list drops it (the Go SDK closes a hosting listener once it next needs a session and the
  service isn't listed), and learns it's back from the normal events (`ServiceAccessGainedEvent`,
  `Op_Added`, the REST service list).

The router still answers a missing policy with `AccessDenied`. Neither that nor the disabled answer
reveals the flag, but a missing policy and a missing service can be told apart (see
[Follow-ups](#follow-ups)).

## Mixed Versions

| Component                           | What happens                                                                                                                                                                                                                                                     |
|-------------------------------------|------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| Old router, new controller          | The router ignores `disabled`. Its SDK push lists and its ER/T keep the service, so clients connected through it may still try to dial. Every circuit and terminator create still goes to the controller, and the loaders refuse it: noise until the router upgrades, but no circuits. |
| Old SDK                             | Gets the filtered REST list, so it stops dialing.                                                                                                                                                                                                                |
| Old controller in the cluster       | Applies the raft command without the field. Don't disable services until every controller is upgraded.                                                                                                                                                          |
| Older API clients doing full PUTs   | Reset `disabled` to false, re-enabling the service. Tooling has to be updated before the feature is used (see [REST mapping](#rest-mapping)).                                                                                                                    |

## Legacy Sessions

Legacy (non-OIDC) sessions are deprecated and this is a new feature, so there's no dedicated work for
them. They still get the following, because the code paths are shared:

- The filtered client service list, so legacy SDKs stop seeing and dialing the service.
- Session creation fails for a disabled service.
- The create-circuit and create-terminator loaders refuse disabled services.

Routers close their circuits and terminators too. Each edge connection that dials or binds subscribes
to its identity in the router data model, whatever its session type, and the access-lost event closes
the connection's circuits and terminators for the service.

What they don't get is session revocation. The service policy enforcer only deletes sessions on dial or
bind access-lost events, and a service update doesn't emit those, so existing legacy sessions stay. They
can't be used for the disabled service, since the loaders refuse its circuits and terminators.

## Router-Identity Dials

The controller's tunnel circuit handler checks edge router policies, but not dial policy or posture.
For circuits the router dials as its own identity, from the ER/T or an xgress SDK fabric, the
router-side check is the only dial gate.

That check never denied until #4330 (544dcb815). It tested `err != nil && policy != nil`, and
`HasAccess` returns a policy or an error, never both. #4330 moved it into
`xgress_common.CheckRouterDialAccess`, which denies a disabled router identity and otherwise goes
through `posture.HasAccess`.

This design relies on that check rather than changing it. Once `posture.HasAccess` returns
`ErrServiceDisabled`, the check refuses a disabled service like any other denial. Before that, the
tunneler won't intercept a disabled service and the controller loaders refuse the circuit. #4330 has
no test where the check denies, so this work adds them in `router/xgress_common/router_access_test.go`.

## Implementation Order

1. **edge-api**: spec changes, regenerate, release.
2. **ziti**, one PR, in roughly this commit order:
   1. Store, model, raft command, REST mapping, CLI, edge-api bump.
   2. Controller policy-view filtering and loader guards.
   3. RDM wire field, sync strategy, `common.Service` copy sites, derived views, router error mapping.
   4. Tests and CHANGELOG.

Steps 2.2 and 2.3 are independent. Step 2.2 alone delivers the main goal: clients stop dialing
and the controller refuses new circuits. Step 2.3 adds teardown of existing circuits and terminators,
plus router-side enforcement. Alongside it, a posture check missing from the model fails evaluation
instead of panicking. The sync paths don't produce that state today, so this is hardening rather than
a fix.

## Testing

Each guard gets a test where it denies, asserting that the action didn't happen. A test of the
granted path proves nothing about a gate.

**Store and model**

- Persist and load `disabled`. A service written without the field reads as enabled and matches
  `disabled = false`.
- `Marshall` / `Unmarshall` round trip.
- A fabric API update of a disabled service leaves it disabled.

**Edge API** (`tests/service_disabled_test.go`)

- Create, update and patch toggle the flag. The management list and detail show it, and the
  `disabled = true` filter works.
- A PUT that omits `disabled` re-enables the service; a PATCH that omits it doesn't.
- Client API: the list omits a disabled service for dial-only, bind-only, and dial-and-bind identities.
  Detail and the terminators and edge-routers sub-resources return 404, and session create fails.
- `lastChangeAt` from `service-updates` advances on toggle.

**Controller guards** (`tests/service_disabled_test.go`)

- Send create circuit and create terminator requests straight to the controller for a disabled service
  the identity has policy for. Expect `InvalidService` with the default retry hint, and no terminator.
  One test per loader.

**Router data model** (`common/service_disabled_test.go`, `router/xgress_common/router_access_test.go`,
`tests/service_disabled_test.go`)

- Disable -> `ServiceAccessLostEvent` for a subscribed identity. Enable -> `ServiceAccessGainedEvent`.
- Change a config on a disabled service; it stays disabled.
- Snapshot round trip (`ToProtobuf`, then load) keeps it disabled.
- `posture.HasAccess` refuses a disabled service when a policy grants access, reports no policies when
  none does, and refuses before evaluating posture. `CheckRouterDialAccess` refuses the service.
- RDM validation between controller and router passes with disabled services present, and the
  controller's validation reports a `disabled` flag that doesn't match the store.
- The SDK push snapshot and incremental change sets leave out a disabled service.
- The router sends a disabled service exactly the reply it sends an unknown service (message, code
  and retry hint), from both classifiers.

**Router and SDK** (`tests/service_disabled_dataflow_test.go`)

- Push subscribers get a removal on disable and an addition on enable.
- Existing dial circuits, from OIDC and legacy sessions, and a hosted terminator are closed on disable.
- A connect-v2 dial of a disabled service is refused by the router with `InvalidService` and the
  not-found message.
- After re-enabling, a new listener can host the service and a client can dial it.
- ER/T stops intercepting on disable and resumes on enable, and its open dial circuits for the
  service are closed.

## Follow-ups

- **Uniform denials on the router.** The router answers a missing policy with `AccessDenied` and an
  unknown or disabled service with `InvalidService`, so a caller can tell a missing policy from a
  missing service. All three cases should give one answer, as the controller already does, keeping the
  default retry hint, since the router's data model can lag the controller.
- **Policy advisor.** `ziti edge policy-advisor` should report a disabled service as the reason it
  isn't reachable.
- **Fabric circuits.** The fabric circuit path (`network.CreateCircuit`) doesn't consult edge policy,
  and fabric-only services aren't part of the edge model, so the flag doesn't apply there. If we want
  it to be absolute, a check in the network's circuit creation would do it.
- **Time-based disable.** Something like an identity's `disabledUntil`. Easy to add on top if there's
  demand.
- **ZAC and the Terraform provider** need to expose the field.
