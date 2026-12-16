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
	"encoding/base32"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/dgryski/dgoogauth"
	"github.com/openziti/foundation/v2/errorz"
	"github.com/openziti/ziti/v2/controller/change"
	"github.com/openziti/ziti/v2/controller/models"
	cmap "github.com/orcaman/concurrent-map/v2"
	"github.com/stretchr/testify/require"
)

const testMfaId = "test-mfa"

// newMfaManagerForAttemptTest builds a manager with only the failed attempt state. Code
// checking and the attempt limit never touch the store, so nothing else is needed.
func newMfaManagerForAttemptTest() *MfaManager {
	return &MfaManager{
		failedAttempts: cmap.New[*totpFailedAttempts](),
	}
}

func newTestMfa() *Mfa {
	return &Mfa{
		BaseEntity:    models.BaseEntity{Id: testMfaId},
		Secret:        base32.StdEncoding.EncodeToString([]byte("0123456789")),
		RecoveryCodes: []string{"11111111"},
	}
}

// currentTotpCode returns a code the manager accepts right now.
func currentTotpCode(mfa *Mfa) string {
	return fmt.Sprintf("%06d", dgoogauth.ComputeCode(mfa.Secret, time.Now().UTC().Unix()/30))
}

// wrongTotpCode returns a well-formed code that VerifyTOTP rejects for mfa right now.
func wrongTotpCode(mfa *Mfa) string {
	return wrongTotpCodeAt(mfa, time.Now())
}

// wrongTotpCodeAt returns a six-digit code that mfa's secret doesn't produce for any time step
// VerifyTOTP accepts at the given time, with one step of margin either side, so a test that crosses a
// step boundary still holds a wrong code.
func wrongTotpCodeAt(mfa *Mfa, at time.Time) string {
	step := at.UTC().Unix() / 30
	reach := int64(WindowSizeTOTP/2) + 1

	accepted := map[int]struct{}{}
	for s := step - reach; s <= step+reach; s++ {
		accepted[dgoogauth.ComputeCode(mfa.Secret, s)] = struct{}{}
	}

	for code := 0; ; code++ {
		if _, found := accepted[code]; !found {
			return fmt.Sprintf("%06d", code)
		}
	}
}

func requireTooManyAttempts(req *require.Assertions, err error) {
	req.Error(err)

	apiErr := &errorz.ApiError{}
	req.True(errors.As(err, &apiErr))
	req.Equal(http.StatusTooManyRequests, apiErr.Status)
}

func Test_VerifyTOTP_RefusesAfterTooManyFailures(t *testing.T) {
	req := require.New(t)

	mgr := newMfaManagerForAttemptTest()
	mfa := newTestMfa()

	for i := 0; i < TotpMaxFailedAttempts; i++ {
		ok, err := mgr.VerifyTOTP(mfa, wrongTotpCode(mfa))
		req.NoError(err, "attempt %d must be answered as a plain failure", i+1)
		req.False(ok)
	}

	ok, err := mgr.VerifyTOTP(mfa, wrongTotpCode(mfa))
	req.False(ok)
	requireTooManyAttempts(req, err)
}

func Test_VerifyTOTP_MalformedCodesCountAsFailures(t *testing.T) {
	req := require.New(t)

	mgr := newMfaManagerForAttemptTest()
	mfa := newTestMfa()

	for i := 0; i < TotpMaxFailedAttempts; i++ {
		ok, err := mgr.VerifyTOTP(mfa, "nope")
		req.NoError(err)
		req.False(ok)
	}

	ok, err := mgr.VerifyTOTP(mfa, wrongTotpCode(mfa))
	req.False(ok)
	requireTooManyAttempts(req, err)
}

func Test_Verify_RefusesRecoveryCodesOnceLimitIsReached(t *testing.T) {
	req := require.New(t)

	mgr := newMfaManagerForAttemptTest()
	mfa := newTestMfa()

	for i := 0; i < TotpMaxFailedAttempts; i++ {
		_, err := mgr.VerifyTOTP(mfa, wrongTotpCode(mfa))
		req.NoError(err)
	}

	// The valid recovery code must not get through either, otherwise the limit only covers
	// one of the two ways to answer the challenge.
	ok, err := mgr.Verify(mfa, "11111111", nil)
	req.False(ok)
	requireTooManyAttempts(req, err)
}

func Test_VerifyTOTP_CorrectCodeClearsTheCount(t *testing.T) {
	req := require.New(t)

	mgr := newMfaManagerForAttemptTest()
	mfa := newTestMfa()

	for i := 0; i < TotpMaxFailedAttempts-1; i++ {
		_, err := mgr.VerifyTOTP(mfa, wrongTotpCode(mfa))
		req.NoError(err)
	}

	ok, err := mgr.VerifyTOTP(mfa, currentTotpCode(mfa))
	req.NoError(err)
	req.True(ok)

	req.False(mgr.failedAttempts.Has(testMfaId))

	// A user who mistyped and then got it right starts from a clean count.
	ok, err = mgr.VerifyTOTP(mfa, wrongTotpCode(mfa))
	req.NoError(err)
	req.False(ok)
}

func Test_VerifyTOTP_ReleasedAfterWindowPasses(t *testing.T) {
	req := require.New(t)

	mgr := newMfaManagerForAttemptTest()
	mfa := newTestMfa()

	for i := 0; i < TotpMaxFailedAttempts; i++ {
		_, err := mgr.VerifyTOTP(mfa, wrongTotpCode(mfa))
		req.NoError(err)
	}

	_, err := mgr.VerifyTOTP(mfa, wrongTotpCode(mfa))
	requireTooManyAttempts(req, err)

	attempts, found := mgr.failedAttempts.Get(testMfaId)
	req.True(found)
	attempts.windowEnd = time.Now().Add(-time.Second)

	ok, err := mgr.VerifyTOTP(mfa, currentTotpCode(mfa))
	req.NoError(err)
	req.True(ok)
}

func Test_VerifyTOTP_LimitIsPerMfaRecord(t *testing.T) {
	req := require.New(t)

	mgr := newMfaManagerForAttemptTest()
	mfa := newTestMfa()

	other := newTestMfa()
	other.Id = "other-mfa"

	for i := 0; i < TotpMaxFailedAttempts; i++ {
		_, err := mgr.VerifyTOTP(mfa, wrongTotpCode(mfa))
		req.NoError(err)
	}

	_, err := mgr.VerifyTOTP(other, wrongTotpCode(other))
	req.NoError(err, "one identity's failures must not hold another identity")
}

// Test_AdmitAttempt_CountsAttemptsInFlight admits attempts without verifying any, which is how
// concurrent requests look while their codes are being checked. They count against the limit as
// they are admitted, so the attempt after the limit is refused before any of them has failed.
func Test_AdmitAttempt_CountsAttemptsInFlight(t *testing.T) {
	req := require.New(t)

	mgr := newMfaManagerForAttemptTest()

	for i := 0; i < TotpMaxFailedAttempts; i++ {
		req.True(mgr.admitAttempt(testMfaId), "attempt %d should be admitted", i+1)
	}

	req.False(mgr.admitAttempt(testMfaId), "the attempt after the limit should be refused")
}

// Test_WrongTotpCode_IsNeverAccepted checks the tests' wrong code against the times when a fixed
// one fails. For the test secret, 000000 is the code at 2027-05-17 07:28 UTC.
func Test_WrongTotpCode_IsNeverAccepted(t *testing.T) {
	req := require.New(t)

	mfa := newTestMfa()
	zeroAt := time.Date(2027, 5, 17, 7, 28, 0, 0, time.UTC)
	req.Equal(0, dgoogauth.ComputeCode(mfa.Secret, zeroAt.Unix()/30), "000000 should be the code at %v", zeroAt)

	for offset := -10 * time.Minute; offset <= 10*time.Minute; offset += 15 * time.Second {
		at := zeroAt.Add(offset)
		code := wrongTotpCodeAt(mfa, at)
		step := at.Unix() / 30

		for s := step - int64(WindowSizeTOTP/2); s <= step+int64(WindowSizeTOTP/2); s++ {
			req.NotEqual(fmt.Sprintf("%06d", dgoogauth.ComputeCode(mfa.Secret, s)), code,
				"the code returned for %v is accepted at that time", at)
		}
	}
}

// Test_MfaDelete_ClearsAttemptCounts counts attempts against an MFA record, deletes the record
// through each path that removes MFA, and requires the count is gone afterwards.
func Test_MfaDelete_ClearsAttemptCounts(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Cleanup()

	for _, path := range []struct {
		name   string
		delete func(identity *Identity, mfaId string) error
	}{
		{"deleting the MFA record", func(_ *Identity, mfaId string) error {
			return ctx.managers.Mfa.Delete(mfaId, change.New())
		}},
		{"removing the identity's MFA", func(identity *Identity, _ string) error {
			return ctx.managers.Mfa.DeleteAllForIdentity(identity.Id, change.New())
		}},
		{"deleting the identity", func(identity *Identity, _ string) error {
			return ctx.managers.Identity.Delete(identity.Id, change.New())
		}},
	} {
		t.Run(path.name+" clears its attempt count", func(t *testing.T) {
			req := require.New(t)
			identity := ctx.requireNewIdentity(false)
			mfaId, err := ctx.managers.Mfa.CreateForIdentity(identity, change.New())
			req.NoError(err)
			req.True(ctx.managers.Mfa.admitAttempt(mfaId))
			req.True(ctx.managers.Mfa.failedAttempts.Has(mfaId))

			err = path.delete(identity, mfaId)

			req.NoError(err)
			req.False(ctx.managers.Mfa.failedAttempts.Has(mfaId), "the deleted record's attempt count should be dropped")
		})
	}
}

// Test_PurgeExpiredAttempts_RemovesOnlyExpiredWindows sweeps counts whose window has passed and
// keeps the ones still counting.
func Test_PurgeExpiredAttempts_RemovesOnlyExpiredWindows(t *testing.T) {
	req := require.New(t)

	mgr := newMfaManagerForAttemptTest()
	now := time.Now()
	mgr.failedAttempts.Set("expired", &totpFailedAttempts{count: 3, windowEnd: now.Add(-time.Second)})
	mgr.failedAttempts.Set("ending-now", &totpFailedAttempts{count: 3, windowEnd: now})
	mgr.failedAttempts.Set("live", &totpFailedAttempts{count: 3, windowEnd: now.Add(time.Minute)})

	mgr.purgeExpiredAttempts(now)

	req.False(mgr.failedAttempts.Has("expired"))
	req.False(mgr.failedAttempts.Has("ending-now"))
	req.True(mgr.failedAttempts.Has("live"))
}
