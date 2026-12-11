package model

import (
	"testing"
	"time"

	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/storage/ast"
	"github.com/openziti/ziti/v2/controller/storage/boltztest"
)

func TestIdentityManager(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	t.Run("test identity config overrides service delete", ctx.testIdentityConfigOverridesServiceDelete)
	t.Run("test identity config overrides identity delete", ctx.testIdentityConfigOverridesIdentityDelete)
	t.Run("disable revocation takes the command's time", ctx.testIdentityDisableRevocationUsesCommandTime)
}

// changeAt returns a change context stamped with t, as a dispatched command's context is.
func changeAt(t time.Time) *change.Context {
	ctx := change.New()
	ctx.Timestamp = t
	return ctx
}

func (ctx *TestContext) testIdentityDisableRevocationUsesCommandTime(t *testing.T) {
	identity := ctx.requireNewIdentity(false)

	disableAt := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	ctx.NoError(ctx.managers.Identity.Disable(identity.Id, 0, changeAt(disableAt)))

	revocation, err := ctx.managers.Revocation.Read(identity.Id)
	ctx.NoError(err)
	ctx.Equal(disableAt, revocation.IssuedBefore)
	ctx.Equal(disableAt, revocation.CreatedAt)
	ctx.Equal(disableAt.Add(ctx.GetConfig().Edge.Oidc.MaxTokenDuration()), revocation.ExpiresAt)

	loaded, err := ctx.managers.Identity.Read(identity.Id)
	ctx.NoError(err)
	ctx.Equal(disableAt, loaded.UpdatedAt)
}

func (ctx *TestContext) testIdentityConfigOverridesServiceDelete(t *testing.T) {
	ctx.requireNewEdgeRouter()
	identity := ctx.requireNewIdentity(false)

	cfg1 := ctx.requireNewConfig("host.v1", map[string]any{
		"address":  "localhost",
		"port":     8080,
		"protocol": "tcp",
	})

	service := ctx.requireNewService(cfg1.Id)
	service.RoleAttributes = []string{eid.New()}
	ctx.NoError(ctx.managers.EdgeService.Update(service, nil, change.New()))

	ctx.requireNewServicePolicy(db.PolicyTypeDialName, ss("#all"), ss("#all"))
	ctx.requireNewServicePolicy(db.PolicyTypeBindName, ss("#all"), ss("#all"))
	ctx.requireNewEdgeRouterPolicy(ss("#all"), ss("#all"))
	ctx.requireNewServiceNewEdgeRouterPolicy(ss("#all"), ss("#all"))

	cfg2 := ctx.requireNewConfig("host.v1", map[string]any{
		"address":  "localhost",
		"port":     8080,
		"protocol": "tcp",
	})

	err := ctx.managers.Identity.AssignServiceConfigs(identity.Id, []ServiceConfig{
		{
			Service: service.Id,
			Config:  cfg2.Id,
		},
	}, change.New())
	ctx.NoError(err)

	query, err := ast.Parse(ctx.GetStores().Service, "true")
	ctx.NoError(err)

	result, err := ctx.managers.EdgeService.PublicQueryForIdentity(identity, map[string]struct{}{"all": {}}, query)
	ctx.NoError(err)
	ctx.Equal(1, len(result.Services))

	err = ctx.managers.Config.Delete(cfg1.Id, change.New())
	ctx.Nil(err)

	err = ctx.managers.Config.Delete(cfg2.Id, change.New())
	ctx.NotNil(err)

	err = ctx.managers.EdgeService.Delete(service.Id, change.New())
	ctx.NoError(err)

	err = ctx.managers.Config.Delete(cfg2.Id, change.New())
	ctx.NoError(err)

	boltztest.ValidateDeleted(ctx, service.Id)
	boltztest.ValidateDeleted(ctx, cfg1.Id)
	boltztest.ValidateDeleted(ctx, cfg2.Id)
}

func (ctx *TestContext) testIdentityConfigOverridesIdentityDelete(t *testing.T) {
	ctx.requireNewEdgeRouter()
	identity := ctx.requireNewIdentity(false)

	cfg1 := ctx.requireNewConfig("host.v1", map[string]any{
		"address":  "localhost",
		"port":     8080,
		"protocol": "tcp",
	})

	service := ctx.requireNewService(cfg1.Id)
	service.RoleAttributes = []string{eid.New()}
	ctx.NoError(ctx.managers.EdgeService.Update(service, nil, change.New()))

	ctx.requireNewServicePolicy(db.PolicyTypeDialName, ss("#all"), ss("#all"))
	ctx.requireNewServicePolicy(db.PolicyTypeBindName, ss("#all"), ss("#all"))
	ctx.requireNewEdgeRouterPolicy(ss("#all"), ss("#all"))
	ctx.requireNewServiceNewEdgeRouterPolicy(ss("#all"), ss("#all"))

	cfg2 := ctx.requireNewConfig("host.v1", map[string]any{
		"address":  "localhost",
		"port":     8080,
		"protocol": "tcp",
	})

	err := ctx.managers.Identity.AssignServiceConfigs(identity.Id, []ServiceConfig{
		{
			Service: service.Id,
			Config:  cfg2.Id,
		},
	}, change.New())
	ctx.NoError(err)

	query, err := ast.Parse(ctx.GetStores().Service, "true")
	ctx.NoError(err)

	result, err := ctx.managers.EdgeService.PublicQueryForIdentity(identity, map[string]struct{}{"all": {}}, query)
	ctx.NoError(err)
	ctx.Equal(1, len(result.Services))

	err = ctx.managers.Config.Delete(cfg1.Id, change.New())
	ctx.Nil(err)

	err = ctx.managers.Config.Delete(cfg2.Id, change.New())
	ctx.NotNil(err)

	err = ctx.managers.Identity.Delete(identity.Id, change.New())
	ctx.NoError(err)

	err = ctx.managers.Config.Delete(cfg2.Id, change.New())
	ctx.NoError(err)

	err = ctx.managers.EdgeService.Delete(service.Id, change.New())
	ctx.NoError(err)

	boltztest.ValidateDeleted(ctx, service.Id)
	// Deleting an identity creates an identity-scoped revocation keyed by the
	// identity id (to revoke its live OIDC sessions), which legitimately remains
	// under the revocations bucket, so exclude that path from the scan.
	boltztest.ValidateDeleted(ctx, identity.Id, "/"+db.RootBucket+"/"+db.EntityTypeRevocations)
	boltztest.ValidateDeleted(ctx, cfg1.Id)
	boltztest.ValidateDeleted(ctx, cfg2.Id)
}
