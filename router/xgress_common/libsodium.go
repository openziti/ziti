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

package xgress_common

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/michaelquigley/pfxlog"
	"github.com/openziti/sdk-golang/v2/xgress"
	"github.com/openziti/sdk-golang/v2/ziti/edge/e2ee"
	"github.com/openziti/secretstream/kx"
)

// libsodiumHandshake is the exchange of peer-signed JWTs that the libsodium E2EE mode runs on an
// XgressConn before any data moves.
type libsodiumHandshake struct {
	circuit *e2ee.Circuit

	// keyPair is the dialer's X25519 key pair. It is nil for a host, which makes its key pair
	// when the dialer's peer-signed JWT arrives.
	keyPair *kx.KeyPair

	start    time.Time
	deadline time.Time

	// done is closed when the handshake succeeds or fails. err is set before done is closed.
	done     chan struct{}
	complete sync.Once
	err      error

	// verified is true once the peer's peer-signed JWT is verified. Only WritePayload uses it.
	verified bool
}

func newLibsodiumHandshake(circuit *e2ee.Circuit, keyPair *kx.KeyPair) *libsodiumHandshake {
	start := time.Now()
	return &libsodiumHandshake{
		circuit:  circuit,
		keyPair:  keyPair,
		start:    start,
		deadline: start.Add(circuit.HandshakeTimeout()),
		done:     make(chan struct{}),
	}
}

// finish ends the handshake with err, nil for success. Only the first call has an effect. It
// returns the error the handshake ended with.
func (self *libsodiumHandshake) finish(err error) error {
	self.complete.Do(func() {
		self.err = err
		close(self.done)
	})
	return self.err
}

// SetupLibsodiumClient starts the dialer's side of the libsodium E2EE mode for circuit. The
// first payload ReadPayload returns is the dialer's peer-signed JWT. ReadPayload does not read
// the conn until WritePayload has verified the host's peer-signed JWT.
func (self *XgressConn) SetupLibsodiumClient(circuit *e2ee.Circuit) error {
	keyPair, err := kx.NewKeyPair()
	if err != nil {
		return e2ee.NewError(e2ee.LocalCryptoProviderError, err)
	}

	token, err := circuit.SignPeerJwt(keyPair.Public(), nil)
	if err != nil {
		return err
	}

	self.handshake = newLibsodiumHandshake(circuit, keyPair)
	self.outOfBandTx <- &outOfBand{data: []byte(token)}

	return nil
}

// SetupLibsodiumServer starts the host's side of the libsodium E2EE mode for circuit.
// WritePayload verifies the dialer's peer-signed JWT, which is the first payload it receives,
// and the host's peer-signed JWT is then the first payload ReadPayload returns. ReadPayload does
// not read the conn before that.
func (self *XgressConn) SetupLibsodiumServer(circuit *e2ee.Circuit) {
	self.handshake = newLibsodiumHandshake(circuit, nil)
}

// awaitLibsodium waits for the libsodium handshake to end. It returns a payload that the
// handshake queued while it waited. It returns nil and no error once the handshake has succeeded.
func (self *XgressConn) awaitLibsodium() (*outOfBand, error) {
	handshake := self.handshake

	select {
	case <-handshake.done:
		return nil, handshake.err
	default:
	}

	timer := time.NewTimer(time.Until(handshake.deadline))
	defer timer.Stop()

	select {
	case oob := <-self.outOfBandTx:
		return oob, nil
	case <-handshake.done:
		return nil, handshake.err
	case <-timer.C:
		timeout := e2ee.NewError(e2ee.PeerTokenTimeout, errors.New("the peer did not send its peer-signed JWT in time"))
		return nil, handshake.finish(timeout)
	}
}

// receivePeerJwt verifies token, the peer-signed JWT in the first payload from the peer, and
// sets up the Secretstream with the key it holds. A host queues its own peer-signed JWT first.
func (self *XgressConn) receivePeerJwt(token []byte) error {
	handshake := self.handshake

	select {
	case <-handshake.done:
		return handshake.err
	default:
	}

	circuit := handshake.circuit
	keyPair := handshake.keyPair
	client := keyPair != nil

	var ownKey []byte
	if client {
		ownKey = keyPair.Public()
	}

	peer, err := circuit.VerifyPeerJwt(string(token), ownKey)
	if err != nil {
		return err
	}

	peerKey, err := peer.DecodePublicKey()
	if err != nil {
		return e2ee.NewError(e2ee.PeerTokenInvalid, err)
	}

	if !client {
		if keyPair, err = kx.NewKeyPair(); err != nil {
			return e2ee.NewError(e2ee.LocalCryptoProviderError, err)
		}

		reply, err := circuit.SignPeerJwt(keyPair.Public(), peerKey)
		if err != nil {
			return err
		}

		self.outOfBandTx <- &outOfBand{data: []byte(reply)}
	}

	if err = self.setupCrypto(keyPair, peerKey, client); err != nil {
		return e2ee.NewError(e2ee.LocalCryptoProviderError, err)
	}

	handshake.verified = true
	if err = handshake.finish(nil); err != nil {
		return err
	}

	fingerprint := sha256.Sum256(peer.Leaf.Raw)
	pfxlog.Logger().
		WithField("circuitId", circuit.Id).
		WithField("peerIdentity", peer.Issuer).
		WithField("peerLeafFingerprint", hex.EncodeToString(fingerprint[:])).
		WithField("peerCertificateExpiry", peer.Leaf.NotAfter).
		WithField("peerJwtAlg", peer.Algorithm).
		WithField("handshakeDuration", time.Since(handshake.start)).
		WithField("dialNonce", circuit.Claims.DialNonce).
		WithField("circuitJwtKid", circuit.Claims.KeyId).
		Debug("libsodium E2EE established")

	return nil
}

// closeLibsodium ends a libsodium handshake that is still running when the conn closes.
func (self *XgressConn) closeLibsodium() {
	if self.handshake != nil {
		_ = self.handshake.finish(xgress.ErrPeerClosed)
	}
}
