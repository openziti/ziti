//go:build dataflow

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
	"bytes"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/openziti/ziti/v2/common/eid"
	"github.com/openziti/ziti/v2/controller/xt_smartrouting"
)

func Test_Dataflow(t *testing.T) {
	ctx := NewTestContext(t)
	defer ctx.Teardown()
	ctx.StartServer()
	ctx.RequireAdminManagementApiLogin()

	service := ctx.AdminManagementSession.RequireNewServiceAccessibleToAll(xt_smartrouting.Name)

	ctx.CreateEnrollAndStartEdgeRouter()
	_, hostContext := ctx.AdminManagementSession.RequireCreateSdkContext()
	defer hostContext.Close()

	listener, err := hostContext.Listen(service.Name)
	ctx.Req.NoError(err)
	defer listener.Close()

	testServer := newTestServer(listener, greetUntilQuit)
	testServer.start()

	_, clientContext := ctx.AdminManagementSession.RequireCreateSdkContext()
	defer clientContext.Close()

	conn := ctx.WrapConn(clientContext.Dial(service.Name))
	defer conn.Close()

	name := eid.New()
	conn.WriteString(name+"\n", time.Second)
	conn.ReadFullExpected("hello, "+name, 5*time.Second)

	longStr := &bytes.Buffer{}
	for longStr.Len() < math.MaxUint16*2 {
		longStr.WriteString(uuid.NewString())
	}
	conn.WriteString(longStr.String()+"\n", time.Second)
	conn.ReadFullExpected("hello, "+longStr.String(), 5*time.Second)
	conn.WriteString("quit\n", time.Second)
	conn.ReadFullExpected("ok", 5*time.Second)

	testServer.waitForDone(ctx, 5*time.Second)
}

// greetUntilQuit answers each name that conn receives with "hello, " and the name. A name ends
// with a newline and may arrive over several reads. The name "quit" is answered with "ok" and
// closes the server.
func greetUntilQuit(conn *testServerConn) error {
	received := ""
	for {
		chunk, eof := conn.ReadString(math.MaxUint16*4, 1*time.Minute)
		if eof {
			return conn.server.close()
		}
		received += chunk

		for {
			name, rest, found := strings.Cut(received, "\n")
			if !found {
				break
			}
			received = rest

			if name == "quit" {
				conn.WriteString("ok", time.Second)
				return conn.server.close()
			}
			conn.WriteString("hello, "+name, time.Second)
		}
	}
}
