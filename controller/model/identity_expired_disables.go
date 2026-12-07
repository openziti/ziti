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
	"fmt"
	"time"

	"github.com/openziti/ziti/v2/common/pb/cmd_pb"
	"github.com/openziti/ziti/v2/common/pb/edge_cmd_pb"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/fields"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"go.etcd.io/bbolt"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ListExpiredDisables returns the ids of up to limit identities whose timed disable ended at or before
// asOf, earliest first.
func (self *IdentityManager) ListExpiredDisables(asOf time.Time, limit int) ([]string, error) {
	index := self.env.GetStores().Identity.GetDisabledUntilIndex()
	var ids []string
	err := self.GetDb().View(func(tx *bbolt.Tx) error {
		for cursor := index.OpenKeyCursor(tx, true); cursor.IsValid() && len(ids) < limit; cursor.Next() {
			disabledUntil := boltz.BytesToDatetime(cursor.Current(), db.FieldIdentityDisabledUntil)
			if disabledUntil == nil {
				continue
			}
			if disabledUntil.After(asOf) {
				break
			}
			index.Read(tx, cursor.Current(), func(id []byte) {
				if len(ids) < limit {
					ids = append(ids, string(id))
				}
			})
		}
		return nil
	})
	return ids, err
}

// EnableExpired clears the timed disable of each identity whose disabledUntil is at or before asOf when
// the command applies. An identity disabled again since asOf was judged, permanently or until a later
// time, keeps its disable.
func (self *IdentityManager) EnableExpired(identityIds []string, asOf time.Time, ctx *change.Context) error {
	return self.Dispatch(&EnableExpiredIdentitiesCmd{
		manager:     self,
		identityIds: identityIds,
		asOf:        asOf,
		ctx:         ctx,
	})
}

// ApplyEnableExpired applies an EnableExpiredIdentitiesCmd. It judges expiry against the command's asOf,
// never the local clock, so every replica clears the same identities.
func (self *IdentityManager) ApplyEnableExpired(cmd *EnableExpiredIdentitiesCmd, ctx boltz.MutateContext) error {
	disableFields := fields.UpdatedFieldsMap{
		db.FieldIdentityDisabledAt:    struct{}{},
		db.FieldIdentityDisabledUntil: struct{}{},
	}

	return self.GetDb().Update(ctx, func(ctx boltz.MutateContext) error {
		store := self.env.GetStores().Identity
		for _, identityId := range cmd.identityIds {
			identity, found, err := store.FindById(ctx.Tx(), identityId)
			if err != nil {
				return err
			}
			if !found || identity.DisabledUntil == nil || identity.DisabledUntil.After(cmd.asOf) {
				continue
			}
			identity.DisabledAt = nil
			identity.DisabledUntil = nil
			if err = store.Update(ctx, identity, disableFields); err != nil {
				return err
			}
		}
		return nil
	})
}

// EnableExpiredIdentitiesCmd clears the timed disables that had ended by asOf. See
// IdentityManager.EnableExpired.
type EnableExpiredIdentitiesCmd struct {
	manager     *IdentityManager
	identityIds []string
	asOf        time.Time
	ctx         *change.Context
}

func (self *EnableExpiredIdentitiesCmd) Apply(ctx boltz.MutateContext) error {
	return self.manager.ApplyEnableExpired(self, ctx)
}

func (self *EnableExpiredIdentitiesCmd) Encode() ([]byte, error) {
	return cmd_pb.EncodeProtobuf(&edge_cmd_pb.EnableExpiredIdentitiesCmd{
		IdentityIds: self.identityIds,
		AsOf:        timestamppb.New(self.asOf),
		Ctx:         ContextToProtobuf(self.ctx),
	})
}

func (self *EnableExpiredIdentitiesCmd) Decode(env Env, msg *edge_cmd_pb.EnableExpiredIdentitiesCmd) error {
	if msg.AsOf == nil {
		return fmt.Errorf("enable expired identities command has no asOf time")
	}
	self.manager = env.GetManagers().Identity
	self.identityIds = msg.IdentityIds
	self.asOf = msg.AsOf.AsTime()
	self.ctx = ProtobufToContext(msg.Ctx)
	return nil
}

func (self *EnableExpiredIdentitiesCmd) GetChangeContext() *change.Context {
	return self.ctx
}
