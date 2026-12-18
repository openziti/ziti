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

package raft

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/raft"
	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/event"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/sirupsen/logrus"
	"go.etcd.io/bbolt"
	bbolterrors "go.etcd.io/bbolt/errors"
)

const (
	ServersBucket      = "servers"
	ServerAddressField = "address"
	ServerIsVoterField = "isVoter"
)

func NewFsm(dataDir string, restartSelf bool, decoders command.Decoders, indexTracker IndexTracker, eventDispatcher event.Dispatcher) *BoltDbFsm {
	return &BoltDbFsm{
		decoders:        decoders,
		dbPath:          filepath.Join(dataDir, "ctrl-ha.db"),
		indexTracker:    indexTracker,
		eventDispatcher: eventDispatcher,
		restartSelf:     restartSelf,
		halt:            haltOnUnappliableEntry,
	}
}

// ServersWithIndex is a cluster member list. Index is its raft configuration index, as raft records it
// in its log and snapshot stores, or 0 if that isn't known.
type ServersWithIndex struct {
	Servers []raft.Server
	Index   uint64
}

func (self *ServersWithIndex) String() string {
	buf := bytes.NewBuffer(nil)
	buf.WriteString("ServersWithIndex[")
	_, _ = fmt.Fprintf(buf, "Index: %d, ", self.Index)
	buf.WriteString("Servers: ")
	for i, server := range self.Servers {
		if i > 0 {
			buf.WriteString(", ")
		}
		buf.WriteString(string(server.ID))
		buf.WriteString("->")
		buf.WriteString(string(server.Address))
	}
	buf.WriteString("]")
	return buf.String()
}

type BoltDbFsm struct {
	db               boltz.Db
	dbPath           string
	decoders         command.Decoders
	indexTracker     IndexTracker
	eventDispatcher  event.Dispatcher
	currentState     atomic.Pointer[ServersWithIndex]
	startIndex       uint64
	index            uint64
	dbReferenced     atomic.Bool
	restartSelf      bool
	stateInitialized atomic.Bool
	halt             func(err error)

	// configLock serializes changes to currentState, so each is checked against the state it replaces.
	configLock sync.Mutex
}

// haltOnUnappliableEntry ends the process. Reached only from BoltDbFsm.Apply, on the raft FSM
// goroutine, for a committed entry this member cannot apply. The condition is deterministic, so
// continuing would diverge from the cluster, and a restart replays the entry.
func haltOnUnappliableEntry(err error) {
	pfxlog.Logger().WithError(err).Fatal("cannot apply committed raft entry; halting rather than advancing past it")
}

func (self *BoltDbFsm) Init() error {
	log := pfxlog.Logger()
	log.WithField("dbPath", self.dbPath).Info("initializing fsm")

	var err error
	self.db, err = db.Open(self.dbPath)
	if err != nil {
		return err
	}

	startIndex, err := self.loadCurrentIndex()
	if err != nil {
		return err
	}

	self.startIndex = startIndex
	self.index = startIndex
	self.indexTracker.NotifyOfIndex(startIndex)

	if err = self.loadServers(); err != nil {
		return err
	}

	return nil
}

func (self *BoltDbFsm) Close() error {
	return self.db.Close()
}

// GetCachedServers returns the FSM-tracked cluster member list cached from
// ctrl-ha.db. Unlike GetCurrentState it does not consult a live raft instance,
// so it is safe to call from offline tooling (e.g. the recover CLI) and
// returns nil if Init has not yet populated the cache.
func (self *BoltDbFsm) GetCachedServers() *ServersWithIndex {
	return self.currentState.Load()
}

// OverwriteServers saves servers as the cluster member list in ctrl-ha.db and caches them without a
// configuration index. It is for offline tooling, such as ziti ops cluster recover, that changes raft's
// configuration without applying a configuration entry, so StoreConfiguration never sees the change.
func (self *BoltDbFsm) OverwriteServers(servers []raft.Server) error {
	self.configLock.Lock()
	defer self.configLock.Unlock()

	if err := self.db.Update(nil, func(ctx boltz.MutateContext) error {
		return self.storeServers(ctx.Tx(), servers)
	}); err != nil {
		return err
	}
	self.currentState.Store(&ServersWithIndex{Servers: servers})
	return nil
}

func (self *BoltDbFsm) GetDb() boltz.Db {
	self.dbReferenced.Store(true)
	return self.db
}

func (self *BoltDbFsm) GetStartIndex() uint64 {
	return self.startIndex
}

func (self *BoltDbFsm) loadCurrentIndex() (uint64, error) {
	return self.loadDbIndex(self.db)
}

func (self *BoltDbFsm) loadDbIndex(zitiDb boltz.Db) (uint64, error) {
	var result uint64
	err := zitiDb.View(func(tx *bbolt.Tx) error {
		result = db.LoadCurrentRaftIndex(tx)
		return nil
	})
	return result, err
}

// loadServers caches the member list saved in ctrl-ha.db, without a configuration index: the db doesn't
// record which configuration the list came from.
func (self *BoltDbFsm) loadServers() error {
	var result []raft.Server
	err := self.db.View(func(tx *bbolt.Tx) error {
		serversBucket := boltz.Path(tx, db.RootBucket, db.MetadataBucket, ServersBucket)
		if serversBucket == nil {
			return nil
		}
		return serversBucket.ForEachTypedBucket(func(serverId string, serverBucket *boltz.TypedBucket) error {
			serverAddr := serverBucket.GetStringWithDefault(ServerAddressField, "")
			isVoter := serverBucket.GetBoolWithDefault(ServerIsVoterField, false)
			result = append(result, raft.Server{
				Suffrage: func() raft.ServerSuffrage {
					if isVoter {
						return raft.Voter
					}
					return raft.Nonvoter
				}(),
				ID:      raft.ServerID(serverId),
				Address: raft.ServerAddress(serverAddr),
			})
			return nil
		})
	})
	if len(result) > 0 {
		self.currentState.Store(&ServersWithIndex{Servers: result})
	}
	return err
}

// storeConfigurationInRaft saves servers, and index as the db's raft index if saveRaftIndex is set. It
// reports whether the save committed; a failure is logged.
func (self *BoltDbFsm) storeConfigurationInRaft(index uint64, servers []raft.Server, saveRaftIndex bool) bool {
	err := self.db.Update(nil, func(ctx boltz.MutateContext) error {
		if saveRaftIndex {
			if err := self.updateIndexInTx(ctx.Tx(), index); err != nil {
				return err
			}
		}
		return self.storeServers(ctx.Tx(), servers)
	})
	if err != nil {
		pfxlog.Logger().WithField("index", index).WithField("servers", servers).
			WithError(err).Error("failed to store current raft configuration")
		return false
	}
	return true
}
func (self *BoltDbFsm) storeServers(tx *bbolt.Tx, servers []raft.Server) error {
	raftBucket := boltz.GetOrCreatePath(tx, db.RootBucket, db.MetadataBucket)
	if err := raftBucket.DeleteBucket([]byte(ServersBucket)); err != nil {
		if !errors.Is(err, bbolterrors.ErrBucketNotFound) {
			return err
		}
	}

	for _, server := range servers {
		serverBucket := boltz.GetOrCreatePath(tx, db.RootBucket, db.MetadataBucket, ServersBucket, string(server.ID))
		serverBucket.SetString(ServerAddressField, string(server.Address), nil)
		serverBucket.SetBool(ServerIsVoterField, server.Suffrage == raft.Voter, nil)
		if serverBucket.HasError() {
			return serverBucket.GetError()
		}
	}

	return nil
}

func (self *BoltDbFsm) updateIndexInTx(tx *bbolt.Tx, index uint64) error {
	raftBucket := boltz.GetOrCreatePath(tx, db.RootBucket, db.MetadataBucket)
	raftBucket.SetInt64(db.FieldRaftIndex, int64(index), nil)
	return raftBucket.GetError()
}

func (self *BoltDbFsm) updateIndex(index uint64) {
	err := self.db.Update(nil, func(ctx boltz.MutateContext) error {
		return self.updateIndexInTx(ctx.Tx(), index)
	})
	if err != nil {
		pfxlog.Logger().WithError(err).Error("unable to update raft index in database")
	}
}

func (self *BoltDbFsm) GetCurrentState(r *raft.Raft) *ServersWithIndex {
	if !self.stateInitialized.Load() {
		self.initializeCurrentState(r)
	}
	currentState := self.currentState.Load()
	if currentState == nil {
		cfgFuture := r.GetConfiguration()
		if err := cfgFuture.Error(); err != nil {
			pfxlog.Logger().WithError(err).Error("error getting configuration future")
		} else {
			cfg := cfgFuture.Configuration()
			currentState = &ServersWithIndex{
				Servers: cfg.Servers,
				Index:   cfgFuture.Index(),
			}
			if !self.currentState.CompareAndSwap(nil, currentState) {
				currentState = self.currentState.Load()
				pfxlog.Logger().WithField("configuration", currentState).Info("initialized servers configuration")
			}
		}
	}

	if currentState == nil {
		currentState = &ServersWithIndex{
			Index: 0,
		}
	}

	return currentState
}

func (self *BoltDbFsm) initializeCurrentState(raft *raft.Raft) {
	cfgFuture := raft.GetConfiguration()
	if err := cfgFuture.Error(); err != nil {
		pfxlog.Logger().WithError(err).Error("error getting configuration future")
	} else {
		cfg := cfgFuture.Configuration()
		self.StoreConfiguration(cfgFuture.Index(), cfg)
		self.stateInitialized.Store(true)
	}
}

// StoreConfiguration implements raft.ConfigurationStore. It applies and announces a configuration entry
// newer than the cached member list.
func (self *BoltDbFsm) StoreConfiguration(index uint64, configuration raft.Configuration) {
	if evt := self.applyConfiguration(index, configuration, true); evt != nil {
		self.eventDispatcher.AcceptClusterEvent(evt)
	}
}

// adoptConfiguration applies configuration, from the committed raft log entry at index, if it is newer
// than the cached member list, and announces it if announce is set. It saves the servers but leaves the
// db's raft index and the index tracker alone.
func (self *BoltDbFsm) adoptConfiguration(index uint64, configuration raft.Configuration, announce bool) {
	if evt := self.applyConfiguration(index, configuration, false); evt != nil && announce {
		self.eventDispatcher.AcceptClusterEvent(evt)
	}
}

// applyConfiguration caches configuration and saves its servers if index is newer than the cached member
// list's. If saveRaftIndex is set it also saves index as the db's raft index and, once that commits,
// reports index as applied through the index tracker. It returns the members changed event to announce,
// or nil if it doesn't apply.
func (self *BoltDbFsm) applyConfiguration(index uint64, configuration raft.Configuration, saveRaftIndex bool) *event.ClusterEvent {
	self.configLock.Lock()
	defer self.configLock.Unlock()

	if current := self.currentState.Load(); current != nil && current.Index >= index {
		return nil
	}

	if self.storeConfigurationInRaft(index, configuration.Servers, saveRaftIndex) && saveRaftIndex {
		self.indexTracker.NotifyOfIndex(index)
	}
	serversWithIndex := &ServersWithIndex{
		Servers: configuration.Servers,
		Index:   index,
	}
	self.currentState.Store(serversWithIndex)
	pfxlog.Logger().WithField("configuration", serversWithIndex).Info("updated servers configuration")

	evt := event.NewClusterEvent(event.ClusterMembersChanged)
	evt.Index = index
	for _, srv := range configuration.Servers {
		evt.Peers = append(evt.Peers, &event.ClusterPeer{
			Id:   string(srv.ID),
			Addr: string(srv.Address),
		})
	}
	return evt
}

func (self *BoltDbFsm) Apply(log *raft.Log) interface{} {
	logger := pfxlog.Logger().WithField("index", log.Index)
	if log.Type == raft.LogCommand {
		if log.Index <= self.index {
			logger.Debug("skipping replay of command")
			self.indexTracker.NotifyOfIndex(log.Index)
			return nil
		}

		cmd, err := self.decodeEntry(log)
		if err != nil {
			// Neither index nor tracker advances: the entry was not applied, and halting is what keeps
			// this member from reporting itself caught up while missing it.
			self.halt(fmt.Errorf("index %v: %w", log.Index, err))
			return err
		}

		defer self.indexTracker.NotifyOfIndex(log.Index)
		self.index = log.Index

		logger = logger.WithField("cmdType", fmt.Sprintf("%T", cmd))
		logger.Info("applying log")
		changeCtx := cmd.GetChangeContext()
		if changeCtx == nil {
			changeCtx = change.New().SetSourceType("unattributed").SetChangeAuthorType(change.AuthorTypeUnattributed)
		}
		changeCtx.RaftIndex = log.Index

		ctx := changeCtx.NewMutateContext()
		ctx.AddPreCommitAction(func(ctx boltz.MutateContext) error {
			return self.updateIndexInTx(ctx.Tx(), log.Index)
		})

		if err = cmd.Apply(ctx); err != nil {
			if _, critical := cmd.(command.CriticalCommand); critical {
				// The in-tx index update rolled back with the apply, so a restart replays the entry.
				self.halt(fmt.Errorf("critical base-state command %T failed at index %v: %w", cmd, log.Index, err))
				return err
			}
			logger.WithError(err).Error("applying log resulted in error")
			// apply rolled back the in-tx index update; persist it here since raft advances regardless
			self.updateIndex(log.Index)
		}

		return err
	}
	return nil
}

// decodeEntry decodes a command log entry with this member's registry. An error means the entry
// cannot be applied here, not that it is malformed on every member.
func (self *BoltDbFsm) decodeEntry(log *raft.Log) (command.Command, error) {
	if len(log.Data) < 4 {
		return nil, fmt.Errorf("log data contained invalid message type. data: %+v", log.Data)
	}
	cmd, err := self.decoders.Decode(log.Data)
	if err != nil {
		return nil, fmt.Errorf("failed to create command: %w", err)
	}
	return cmd, nil
}

func (self *BoltDbFsm) Snapshot() (raft.FSMSnapshot, error) {
	logrus.Debug("creating snapshot")

	buf := &bytes.Buffer{}
	gzWriter := gzip.NewWriter(buf)
	if err := self.db.StreamToWriter(gzWriter); err != nil {
		return nil, err
	}

	if err := gzWriter.Close(); err != nil {
		return nil, fmt.Errorf("error finishing gz compression of raft snapshot (%w)", err)
	}

	logrus.WithField("index", self.indexTracker.Index()).Info("creating snapshot")

	return &boltSnapshot{
		snapshotData: buf.Bytes(),
	}, nil
}

func (self *BoltDbFsm) Restore(snapshot io.ReadCloser) error {
	var currentIndex uint64

	if self.db != nil {
		currentIndex, _ = self.loadCurrentIndex()
	}

	logrus.Info("restoring from snapshot")

	tmpPath := self.dbPath + ".stage"
	if err := self.restoreSnapshotDbFile(tmpPath, snapshot); err != nil {
		return err
	}

	newIndex, err := self.GetSnapshotMetadata(tmpPath)
	if err != nil {
		return err
	}

	log := pfxlog.Logger().
		WithField("currentIndex", currentIndex).
		WithField("newIndex", newIndex)

	if newIndex > currentIndex {
		log.Info("new index is greater than current index, restoring snapshot")
	} else {
		log.Info("snapshot index is <= current index, no need to restore snapshot")
		if err = os.Remove(tmpPath); err != nil {
			pfxlog.Logger().WithError(err).WithField("path", tmpPath).Error("failed to remove temporary snapshot db file")
		}
		return nil
	}

	if self.db != nil {
		if err = self.db.Close(); err != nil {
			return err
		}
	}

	backup := self.dbPath + ".backup"
	if err = os.Rename(self.dbPath, backup); err != nil {
		return fmt.Errorf("failed to copy existing db to backup path (%w)", err)
	}

	if err = os.Rename(tmpPath, self.dbPath); err != nil {
		return fmt.Errorf("failed to copy snapshot db to primary db location (%w)", err)
	}

	// if we're not initializing from a snapshot at startup, restart
	if self.indexTracker.Index() > 0 || self.dbReferenced.Load() {
		if self.restartSelf {
			log.Info("restored snapshot to initialized system, restart required, restarting in 5s")
		} else {
			log.Info("restored snapshot to initialized system, restart required, exiting in 5s")
		}
		time.AfterFunc(5*time.Second, func() {
			if self.restartSelf {
				log.Info("restored snapshot to initialized system, restart required, restarting now")
				if err = RestartController(); err != nil {
					log.WithError(err).Error("failed to restart controller, exiting now")
					os.Exit(0)
				}
			} else {
				log.Info("restored snapshot to initialized system, restart required, exiting now")
				os.Exit(0)
			}
		})
		return nil
	}

	self.db, err = db.Open(self.dbPath)
	if err == nil {
		log.Info("restored snapshot to uninitialized system, ok to continue")
	}
	return err
}

// RestartController starts a new controller process with the same parameters and exits the current process.
// This is useful when the controller needs to be restarted after applying a snapshot or other configuration changes.
func RestartController() error {
	log := pfxlog.Logger()

	// Get the current executable path
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get current executable path: %w", err)
	}

	// Get the current process arguments (excluding the executable itself)
	args := os.Args[1:]

	log.WithField("executable", executable).
		WithField("args", args).
		Info("restarting controller with same parameters")

	// Create the new process with the same arguments
	cmd := exec.Command(executable, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin

	if err = os.Setenv("DELAY_START_SECONDS", "5"); err != nil {
		log.WithError(err).Error("failed to set DELAY_START_SECONDS in env for child controller process")
	}

	cmd.Env = os.Environ()

	// Start the new process
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("failed to start new controller process: %w", err)
	}

	log.WithField("newPid", cmd.Process.Pid).Info("new controller process started, exiting current process")

	// Give the new process a moment to start
	time.Sleep(1 * time.Second)

	// Exit the current process
	os.Exit(0)

	return nil
}

func (self *BoltDbFsm) restoreSnapshotDbFile(path string, snapshot io.ReadCloser) error {
	dbFile, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}

	success := false

	defer func() {
		if err = dbFile.Close(); err != nil {
			pfxlog.Logger().WithError(err).WithField("path", path).Error("failed to close temporary snapshot db file")
		}

		if !success {
			if err = os.Remove(path); err != nil {
				pfxlog.Logger().WithError(err).WithField("path", path).Error("failed to remove temporary snapshot db file")
			}
		}
	}()

	gzReader, err := gzip.NewReader(snapshot)
	if err != nil {
		return fmt.Errorf("unable to create gz reader for reading raft snapshot during restore (%w)", err)
	}

	if _, err = io.Copy(dbFile, gzReader); err != nil {
		return err
	}

	success = true
	return nil
}

func (self *BoltDbFsm) GetSnapshotMetadata(path string) (uint64, error) {
	newDb, err := db.Open(path)
	if err != nil {
		return 0, err
	}

	defer func() {
		if err = newDb.Close(); err != nil {
			pfxlog.Logger().WithError(err).WithField("path", path).Error("error closing snapshot db")
		}
	}()

	idx, err := self.loadDbIndex(newDb)
	if err != nil {
		return 0, err
	}

	return idx, nil
}

type boltSnapshot struct {
	snapshotData []byte
}

func (self *boltSnapshot) Persist(sink raft.SnapshotSink) error {
	_, err := sink.Write(self.snapshotData)
	return err
}

func (self *boltSnapshot) Release() {
	self.snapshotData = nil
}
