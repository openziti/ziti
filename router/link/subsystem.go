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

package link

import (
	"fmt"
	"reflect"
	"sync"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/foundation/v2/concurrenz"
	"github.com/openziti/identity"
	"github.com/openziti/transport/v2"
	"github.com/openziti/ziti/v2/common/config/routerlink"
	"github.com/openziti/ziti/v2/router/xlink"
)

// Aliases for the heartbeat fallbacks, which routerlink owns as part of the
// config contract.
const (
	defaultCloseUnresponsiveTimeout = routerlink.DefaultCloseUnresponsiveTimeout
	defaultHeartbeatSendInterval    = routerlink.DefaultHeartbeatSendInterval
	defaultHeartbeatCheckInterval   = routerlink.DefaultHeartbeatCheckInterval
)

// Link sender queue size fallbacks, matching the router env defaults
// (DefaultLinkPayloadSenderQueueSize / DefaultLinkAckSenderQueueSize), used
// when no link config supplies them.
const (
	defaultPayloadSenderQueueSize = 128
	defaultAckSenderQueueSize     = 64
)

// Subsystem owns the router's configurable link surface: the set of
// xlink.Factory implementations registered for each binding name, the
// currently-applied router.link.v1 config, and the listener / dialer
// instances built from it.
//
// Implements managedconfig.ConfigHandler. Registered with the router's
// configRegistry before Seal; thereafter Apply / Remove drive the link
// subsystem entirely.
//
// Concurrency model:
//   - factories is set once (during pre-Seal registration) and read-only
//     thereafter; protected by mu for the registration phase only.
//   - config, listeners, and dialers are read/written under mu. Apply /
//     Remove serialize via the managedconfig.Registry's per-handler lock,
//     so they don't race with each other; accessor methods (Listeners,
//     Dialers, GetConfig) take RLock and return slice copies for safe
//     iteration by callers outside the handler.
type Subsystem struct {
	routerId *identity.TokenId

	mu        sync.RWMutex
	factories map[string]xlink.Factory
	config    *Config
	// appliedData is the raw JSON of the currently-applied config, kept so
	// Apply can detect a redundant re-apply (notably rollback, which replays
	// the previous data verbatim) by comparing the incoming data against it.
	appliedData string
	listeners   []xlink.Listener
	dialers     []xlink.Dialer

	// heartbeats is the heartbeat timing in force, swapped whole on Apply and
	// Remove so a reader never pairs one generation's interval with another's
	// timeout.
	heartbeats concurrenz.AtomicValue[xlink.HeartbeatSettings]
	// generation identifies the applied config. Bumped under mu with the listener
	// and dialer swap, so a reader holding mu sees a generation and the state it
	// describes together.
	generation uint64

	changeHandler ConfigurationChangeHandler
}

// Heartbeats returns the heartbeat timing currently in force as one snapshot.
// Lock-free. Until a config has been applied it returns the defaults at
// generation zero.
func (self *Subsystem) Heartbeats() xlink.HeartbeatSettings {
	settings := self.heartbeats.Load()
	if settings.Generation == 0 {
		return xlink.HeartbeatSettings{
			SendInterval:             defaultHeartbeatSendInterval,
			CheckInterval:            defaultHeartbeatCheckInterval,
			CloseUnresponsiveTimeout: defaultCloseUnresponsiveTimeout,
		}
	}
	return settings
}

// applyHeartbeats resolves cfg's heartbeat timing and publishes it as the next
// generation; a nil cfg, on Remove, publishes the defaults. Validate has already
// accepted cfg, so a resolution failure falls back to the defaults.
func (self *Subsystem) applyHeartbeats(cfg *Config, generation uint64) {
	timings := HeartbeatDurations{
		SendInterval:             defaultHeartbeatSendInterval,
		CheckInterval:            defaultHeartbeatCheckInterval,
		CloseUnresponsiveTimeout: defaultCloseUnresponsiveTimeout,
	}
	if cfg != nil {
		if resolved, err := cfg.EffectiveHeartbeats(); err == nil {
			timings = resolved
		} else {
			pfxlog.Logger().WithError(err).
				Error("applied link config has unresolvable heartbeat timing; using defaults")
		}
	}

	self.heartbeats.Store(xlink.HeartbeatSettings{
		Generation:               generation,
		SendInterval:             timings.SendInterval,
		CheckInterval:            timings.CheckInterval,
		CloseUnresponsiveTimeout: timings.CloseUnresponsiveTimeout,
	})
}

// PayloadSenderQueueSize returns the effective link payload sender queue size
// from the applied config, falling back to the default when unset. Read when a
// link channel is built, so a change takes effect on links established after
// it; existing links keep the size they were built with.
func (self *Subsystem) PayloadSenderQueueSize() int {
	self.mu.RLock()
	defer self.mu.RUnlock()
	if self.config != nil && self.config.PayloadSenderQueueSize > 0 {
		return self.config.PayloadSenderQueueSize
	}
	return defaultPayloadSenderQueueSize
}

// AckSenderQueueSize returns the effective link ack sender queue size from the
// applied config, falling back to the default when unset. Like
// PayloadSenderQueueSize, it applies to links established after a change.
func (self *Subsystem) AckSenderQueueSize() int {
	self.mu.RLock()
	defer self.mu.RUnlock()
	if self.config != nil && self.config.AckSenderQueueSize > 0 {
		return self.config.AckSenderQueueSize
	}
	return defaultAckSenderQueueSize
}

// ConfigurationChange describes which parts of the link configuration
// changed during an Apply / Remove. Any flag may be true; consumers
// inspect them to decide what work to do.
type ConfigurationChange struct {
	// ListenersChanged is true when the listener set differs from the
	// previous state (membership and/or any listener field that affects
	// what peers should know — bind address, advertise, groups, etc.).
	ListenersChanged bool
	// DialersChanged is true when the dialer set differs from the
	// previous state, including dialer groups and effective local
	// binding. The effective local binding includes the single
	// listener/single dialer default adoption rule.
	DialersChanged bool
	// GcModeChanged is true when the gcMode field transitioned.
	GcModeChanged bool
	// GcMode is the auto-GC policy this change should be swept under. Carried
	// on the change rather than read back from the subsystem so a removal is
	// still swept: Remove clears the config before notifying, leaving nothing
	// to read. A removal uses the policy of the config being removed, which is
	// the last one the operator set.
	GcMode GcMode
	// HeartbeatsChanged is true when any heartbeat field differs from the
	// previous state; the handler pushes the new generation to established links.
	HeartbeatsChanged bool
}

// ConfigurationChangeHandler is invoked asynchronously after a successful
// Apply or Remove when the listener and/or dialer set actually changed.
// Consumers inspect the change flags to decide what to do (e.g., publish
// new listeners to the controller, re-evaluate dial opportunities).
type ConfigurationChangeHandler func(change ConfigurationChange)

// SetConfigurationChangeHandler installs a callback that fires after each successful
// Apply or Remove with non-trivial state changes. Pass nil to unset.
// Safe to call concurrent with Apply / Remove; the handler is invoked
// off the apply path so handler work doesn't block reconcile.
func (self *Subsystem) SetConfigurationChangeHandler(h ConfigurationChangeHandler) {
	self.mu.Lock()
	defer self.mu.Unlock()
	self.changeHandler = h
}

// NewSubsystem constructs an empty link Subsystem. Caller registers
// factories before the managedconfig registry is sealed.
func NewSubsystem(routerId *identity.TokenId) *Subsystem {
	return &Subsystem{
		routerId:  routerId,
		factories: map[string]xlink.Factory{},
	}
}

// Register binds an xlink.Factory to a binding name. Called during router
// init for the built-in transport factory and any plugin factories.
// Returns an error if a different factory is already registered for that
// binding; same-factory re-register is a no-op.
func (self *Subsystem) Register(binding string, factory xlink.Factory) error {
	self.mu.Lock()
	defer self.mu.Unlock()

	if existing, ok := self.factories[binding]; ok && existing != factory {
		return fmt.Errorf("factory already registered for binding %q", binding)
	}
	self.factories[binding] = factory
	return nil
}

// Factory looks up the registered factory for a binding name.
func (self *Subsystem) Factory(binding string) (xlink.Factory, bool) {
	self.mu.RLock()
	defer self.mu.RUnlock()
	f, ok := self.factories[binding]
	return f, ok
}

// BaseType implements managedconfig.ConfigHandler.
func (self *Subsystem) BaseType() string { return ConfigBaseType }

// SupportedVersions implements managedconfig.ConfigHandler.
func (self *Subsystem) SupportedVersions() []int { return []int{1} }

// Apply implements managedconfig.ConfigHandler. Parses the JSON payload and
// adopts it as the current config. Only a listener or dialer change rebuilds
// the link surface: current listeners are closed (safe mid-run: accepted
// Xlinks survive as independent channels), the dialer slice is replaced with
// fresh instances, and the new listeners are started. Other fields (gcMode)
// take effect without disturbing what's running.
//
// On error, the registry's transition matrix may roll back by calling
// Apply with the previously-applied data; that's a separate Apply call so
// no special "are we rolling back?" handling is needed here.
func (self *Subsystem) Apply(version int, data string) error {
	if version != 1 {
		return fmt.Errorf("unsupported %s version %d", ConfigBaseType, version)
	}

	cfg, err := ParseConfig(data)
	if err != nil {
		return fmt.Errorf("parse %s.v%d: %w", ConfigBaseType, version, err)
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("validate %s.v%d: %w", ConfigBaseType, version, err)
	}

	self.mu.Lock()
	prevConfig := self.config
	prevApplied := self.appliedData
	self.mu.Unlock()

	// Rollback replays the previous data verbatim, so a byte-identical re-apply
	// must not disturb anything.
	if prevConfig != nil && data == prevApplied {
		return nil
	}

	// Both comparisons are whole-struct, so a rebuild is skipped only when
	// nothing a listener or dialer carries has moved. Decided before build so a
	// skipped rebuild doesn't leak listeners that reserve resources in
	// CreateListener.
	rebuild := !listenerSlicesEqual(getListeners(prevConfig), getListeners(cfg)) ||
		!dialerSlicesEqual(getEffectiveDialers(prevConfig), getEffectiveDialers(cfg))

	var newListeners []xlink.Listener
	var newDialers []xlink.Dialer
	if rebuild {
		if newListeners, newDialers, err = self.build(cfg); err != nil {
			return err
		}
		// Adopt the default binding before the dialer slice is published, so
		// readers never see an unbound dialer (wrong link key) and
		// adoptedBinding isn't written while others read it lock-free.
		setDefaultDialerBinding(newListeners, newDialers)
	}

	self.mu.Lock()
	var oldListeners []xlink.Listener
	if rebuild {
		oldListeners = self.listeners
		self.listeners = newListeners
		self.dialers = newDialers
	}
	self.config = cfg
	self.appliedData = data
	self.generation++
	generation := self.generation
	handler := self.changeHandler
	self.mu.Unlock()

	// Published whether or not the listener and dialer set moved, since it applies
	// to established links too.
	self.applyHeartbeats(cfg, generation)

	// A thin margin is warned about rather than rejected: the config works until a
	// response is lost, and on the local path a rejection stops startup.
	if timings, err := cfg.EffectiveHeartbeats(); err == nil && timings.HasThinMargin() {
		pfxlog.Logger().
			WithField("sendInterval", timings.SendInterval).
			WithField("checkInterval", timings.CheckInterval).
			WithField("closeUnresponsiveTimeout", timings.CloseUnresponsiveTimeout).
			Warn("link heartbeat timeout leaves less than one heartbeat cycle of margin; a single lost response may close a healthy link")
	}

	if rebuild {
		closeListeners(oldListeners)
		if err := startListeners(newListeners); err != nil {
			return err
		}
	}

	change := newConfigurationChange(prevConfig, cfg)

	// Logged on every apply, including one that dispatches nothing, so there is
	// always a record that the router received the config.
	pfxlog.Logger().
		WithField("generation", generation).
		WithField("listenersChanged", change.ListenersChanged).
		WithField("dialersChanged", change.DialersChanged).
		WithField("gcModeChanged", change.GcModeChanged).
		WithField("heartbeatsChanged", change.HeartbeatsChanged).
		WithField("payloadSenderQueueSize", cfg.PayloadSenderQueueSize).
		WithField("ackSenderQueueSize", cfg.AckSenderQueueSize).
		Info("applied link configuration")

	notifyChange(handler, change)
	return nil
}

// Remove implements managedconfig.ConfigHandler. Tears down listeners and
// clears dialers; the router has no link surface until a subsequent
// Apply. Established Xlinks are not touched.
func (self *Subsystem) Remove() error {
	self.mu.Lock()
	prevConfig := self.config
	oldListeners := self.listeners
	self.listeners = nil
	self.dialers = nil
	self.config = nil
	self.appliedData = ""
	self.generation++
	generation := self.generation
	handler := self.changeHandler
	self.mu.Unlock()

	// A removed config's heartbeat settings revert to the defaults, published as a
	// new generation so established links are re-tuned off the removed values.
	self.applyHeartbeats(nil, generation)

	closeListeners(oldListeners)
	notifyChange(handler, newConfigurationChange(prevConfig, nil))
	return nil
}

// newConfigurationChange describes how next differs from prev. Listeners and
// dialers are compared by deep equality. Queue sizes are not represented, since
// they only affect links created later, so a change confined to them reports no
// work.
func newConfigurationChange(prev, next *Config) ConfigurationChange {
	return ConfigurationChange{
		ListenersChanged:  !listenerSlicesEqual(getListeners(prev), getListeners(next)),
		DialersChanged:    !dialerSlicesEqual(getEffectiveDialers(prev), getEffectiveDialers(next)),
		GcModeChanged:     getGcMode(prev) != getGcMode(next),
		GcMode:            effectiveGcMode(next),
		HeartbeatsChanged: getHeartbeats(prev) != getHeartbeats(next),
	}
}

// hasWork reports whether the change asks anything of the handler. A change
// that asks nothing is not dispatched.
func (self ConfigurationChange) hasWork() bool {
	return self.ListenersChanged || self.DialersChanged || self.GcModeChanged || self.HeartbeatsChanged
}

// notifyChange invokes handler asynchronously when change asks for work. A nil
// handler is a no-op.
func notifyChange(handler ConfigurationChangeHandler, change ConfigurationChange) {
	if handler == nil || !change.hasWork() {
		return
	}
	go handler(change)
}

// getHeartbeats returns a comparable value of the config's heartbeat settings
// (zero value when unset), so notifyChange can detect heartbeat changes.
func getHeartbeats(c *Config) HeartbeatsConfig {
	if c == nil || c.Heartbeats == nil {
		return HeartbeatsConfig{}
	}
	return *c.Heartbeats
}

func getGcMode(c *Config) string {
	if c == nil {
		return ""
	}
	return c.GcMode
}

// effectiveGcMode resolves the policy a change is swept under.
//
// An apply uses the mode its config carries, and an unparseable value falls back
// to preserve so a bad mode never widens what gets closed.
//
// A removal always sweeps, whatever the removed config said. gcMode governs
// links the router's own configuration made stale, and after a removal there is
// no configuration: Remove closes every listener and drops every dialer, so the
// links that remain can carry traffic until they break and can never be
// re-established. Orphaned is enough to collect them, since with nothing left to
// dial or listen on they are stale under even the milder criterion.
func effectiveGcMode(next *Config) GcMode {
	if next == nil {
		return GcModeOrphaned
	}
	mode, err := ParseGcMode(getGcMode(next))
	if err != nil {
		pfxlog.Logger().WithError(err).Warn("auto-GC: ignoring invalid gcMode, treating as preserve")
		return GcModePreserve
	}
	return mode
}

func getListeners(c *Config) []ListenerConfig {
	if c == nil {
		return nil
	}
	return c.Listeners
}

func getEffectiveDialers(c *Config) []DialerConfig {
	if c == nil {
		return nil
	}
	out := make([]DialerConfig, len(c.Dialers))
	copy(out, c.Dialers)
	if len(c.Listeners) == 1 && len(out) == 1 && out[0].BindInterface == "" {
		// The sole dialer adopts the sole listener's binding. Use the listener's
		// explicit bindInterface when set; otherwise the transport resolves the
		// interface from the bind address's host at runtime, so use that host as
		// the effective-binding proxy (the port doesn't affect the interface).
		// Without this, moving the listener bind to an address on a different
		// interface wouldn't register as a dialer change and known peers wouldn't
		// be redialed on it.
		effective := c.Listeners[0].BindInterface
		if effective == "" {
			effective = c.Listeners[0].Bind
			if addr, err := transport.ParseAddress(c.Listeners[0].Bind); err == nil {
				if hpa, ok := addr.(transport.HostPortAddress); ok {
					effective = hpa.Hostname()
				}
			}
		}
		out[0].BindInterface = effective
	}
	return out
}

// listenerSlicesEqual compares listener configs by every field that
// affects what the controller (and through it, peer routers) should
// see — binding, bind, advertise, bindInterface, groups, options.
func listenerSlicesEqual(a, b []ListenerConfig) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !reflect.DeepEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

// dialerSlicesEqual compares effective dialer configs by every field
// that affects local dial decisions — binding, groups, bindInterface,
// options, backoffs.
func dialerSlicesEqual(a, b []DialerConfig) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !reflect.DeepEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

// Listeners returns a snapshot of the current listener slice. Safe to
// iterate by callers concurrent with Apply / Remove.
func (self *Subsystem) Listeners() []xlink.Listener {
	self.mu.RLock()
	defer self.mu.RUnlock()
	out := make([]xlink.Listener, len(self.listeners))
	copy(out, self.listeners)
	return out
}

// ListenerSnapshot returns the current listener set and the config generation it
// belongs to, read under one lock so the pair is consistent.
func (self *Subsystem) ListenerSnapshot() (uint64, []xlink.Listener) {
	self.mu.RLock()
	defer self.mu.RUnlock()
	out := make([]xlink.Listener, len(self.listeners))
	copy(out, self.listeners)
	return self.generation, out
}

// Dialers returns a snapshot of the current dialer slice.
func (self *Subsystem) Dialers() []xlink.Dialer {
	self.mu.RLock()
	defer self.mu.RUnlock()
	out := make([]xlink.Dialer, len(self.dialers))
	copy(out, self.dialers)
	return out
}

// GetConfig returns the currently-applied config or nil if nothing is applied.
func (self *Subsystem) GetConfig() *Config {
	self.mu.RLock()
	defer self.mu.RUnlock()
	return self.config
}

// build constructs new listeners and dialers from cfg without taking the
// lock; the caller swaps them in. If any construction fails, all
// successfully-built listeners are closed and an error is returned —
// caller's state is left unchanged.
func (self *Subsystem) build(cfg *Config) ([]xlink.Listener, []xlink.Dialer, error) {
	self.mu.RLock()
	factories := make(map[string]xlink.Factory, len(self.factories))
	for k, v := range self.factories {
		factories[k] = v
	}
	self.mu.RUnlock()

	var listeners []xlink.Listener
	var dialers []xlink.Dialer

	for i, l := range cfg.Listeners {
		binding := defaultBinding(l.Binding)
		factory, ok := factories[binding]
		if !ok {
			closeListeners(listeners)
			return nil, nil, fmt.Errorf("listener[%d]: no factory registered for binding %q", i, binding)
		}
		tcfg := listenerConfigToMap(&l)
		tcfg[transport.KeyProtocol] = "ziti-link"
		listener, err := factory.CreateListener(self.routerId, tcfg)
		if err != nil {
			closeListeners(listeners)
			return nil, nil, fmt.Errorf("listener[%d]: create: %w", i, err)
		}
		listeners = append(listeners, listener)
	}

	for i, d := range cfg.Dialers {
		binding := defaultBinding(d.Binding)
		factory, ok := factories[binding]
		if !ok {
			closeListeners(listeners)
			return nil, nil, fmt.Errorf("dialer[%d]: no factory registered for binding %q", i, binding)
		}
		dialer, err := factory.CreateDialer(self.routerId, dialerConfigToMap(&d))
		if err != nil {
			closeListeners(listeners)
			return nil, nil, fmt.Errorf("dialer[%d]: create: %w", i, err)
		}
		dialers = append(dialers, dialer)
	}

	return listeners, dialers, nil
}

// startListeners calls Listen on each. On failure, listeners successfully
// started so far are closed and an error is returned.
func startListeners(listeners []xlink.Listener) error {
	for i, l := range listeners {
		if err := l.Listen(); err != nil {
			closeListeners(listeners[:i+1])
			return fmt.Errorf("listener[%d]: listen: %w", i, err)
		}
		pfxlog.Logger().WithField("advertise", l.GetAdvertisement()).
			WithField("binding", l.GetLinkProtocol()).
			Info("started Xlink listener")
	}
	return nil
}

// closeListeners closes each in order, logging but not aborting on error.
// Used both during shutdown and during error-path cleanup in build /
// startListeners.
func closeListeners(listeners []xlink.Listener) {
	for _, l := range listeners {
		if err := l.Close(); err != nil {
			pfxlog.Logger().WithError(err).Warn("error closing xlink listener")
		}
	}
}

// setDefaultDialerBinding mirrors router.setDefaultDialerBindings — if
// there's exactly one listener and one dialer and the dialer has no
// explicit binding, adopt the listener's. Pre-existing behavior preserved
// for backward compatibility with single-listener single-dialer configs.
func setDefaultDialerBinding(listeners []xlink.Listener, dialers []xlink.Dialer) {
	if len(listeners) == 1 && len(dialers) == 1 && dialers[0].GetBinding() == "" {
		dialers[0].AdoptBinding(listeners[0])
	}
}

func defaultBinding(b string) string {
	if b == "" {
		return "transport"
	}
	return b
}

// listenerConfigToMap converts a typed ListenerConfig back into the
// map[interface{}]interface{} shape that xlink.Factory.CreateListener
// (and the underlying loadListenerConfig) expects. This preserves the
// existing factory contract used by third-party plugins.
func listenerConfigToMap(l *ListenerConfig) map[interface{}]interface{} {
	out := map[interface{}]interface{}{}
	if l.Binding != "" {
		out["binding"] = l.Binding
	}
	if l.Bind != "" {
		out["bind"] = l.Bind
	}
	if l.Advertise != "" {
		out["advertise"] = l.Advertise
	}
	if l.BindInterface != "" {
		out["bindInterface"] = l.BindInterface
	}
	if len(l.Groups) > 0 {
		out["groups"] = stringSliceToIfaceSlice(l.Groups)
	}
	if l.Options != nil {
		out["options"] = channelOptionsToMap(l.Options)
	}
	return out
}

func dialerConfigToMap(d *DialerConfig) map[interface{}]interface{} {
	out := map[interface{}]interface{}{}
	if d.Binding != "" {
		out["binding"] = d.Binding
	}
	if d.MaxDefaultConnections > 0 {
		out["maxDefaultConnections"] = d.MaxDefaultConnections
	}
	if d.MaxAckConnections != nil {
		out["maxAckConnections"] = *d.MaxAckConnections
	}
	if d.Split != nil {
		out["split"] = *d.Split
	}
	if d.StartupDelay != "" {
		out["startupDelay"] = d.StartupDelay
	}
	if d.BindInterface != "" {
		out["bind"] = d.BindInterface
	}
	if len(d.Groups) > 0 {
		out["groups"] = stringSliceToIfaceSlice(d.Groups)
	}
	if d.HealthyDialBackoff != nil {
		out["healthyDialBackoff"] = backoffToMap(d.HealthyDialBackoff)
	}
	if d.UnhealthyDialBackoff != nil {
		out["unhealthyDialBackoff"] = backoffToMap(d.UnhealthyDialBackoff)
	}
	if d.Options != nil {
		out["options"] = channelOptionsToMap(d.Options)
	}
	return out
}

// channelOptionsToMap converts ChannelOptions into the map shape that
// channel.Options.Load consumes, emitting each field in its canonical type.
func channelOptionsToMap(o *ChannelOptions) map[interface{}]interface{} {
	out := map[interface{}]interface{}{}
	// Emitted whenever set, including zero: both size a buffered channel, and
	// zero is a valid unbuffered setting the channel loader accepts.
	if o.OutQueueSize != nil {
		out["outQueueSize"] = *o.OutQueueSize
	}
	if o.MaxQueuedConnects != nil {
		out["maxQueuedConnects"] = *o.MaxQueuedConnects
	}
	if o.MaxOutstandingConnects > 0 {
		out["maxOutstandingConnects"] = o.MaxOutstandingConnects
	}
	if o.ConnectTimeout != "" {
		out["connectTimeout"] = o.ConnectTimeout
	}
	if o.WriteTimeout != "" {
		out["writeTimeout"] = o.WriteTimeout
	}
	if o.Tls != nil {
		out["tls"] = o.Tls.Section()
	}
	return out
}

func backoffToMap(b *BackoffConfig) map[interface{}]interface{} {
	out := map[interface{}]interface{}{}
	if b.RetryBackoffFactor > 0 {
		out["retryBackoffFactor"] = b.RetryBackoffFactor
	}
	if b.MinRetryInterval != "" {
		out["minRetryInterval"] = b.MinRetryInterval
	}
	if b.MaxRetryInterval != "" {
		out["maxRetryInterval"] = b.MaxRetryInterval
	}
	return out
}

func stringSliceToIfaceSlice(in []string) []interface{} {
	out := make([]interface{}, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}
