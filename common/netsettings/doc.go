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

// Package netsettings is the registry of Network Settings. A Network Setting is a value that
// governs the overlay as a whole. The controller stores it, replicates it to every controller,
// and publishes it to routers and to the version endpoint when the setting is registered for it.
//
// A feature registers a setting once, at package initialization, and keeps the returned Handle.
// The Handle is a typed key. It holds no value. Each controller and each router owns a Values,
// which holds the value in effect of every registered setting for that process member. A read
// names both:
//
//	var SessionTimeout = netsettings.Register(netsettings.Setting[time.Duration]{
//	    Path:    "sessions.timeout",
//	    Type:    netsettings.TypeDuration,
//	    Default: 30 * time.Minute,
//	})
//
//	timeout := SessionTimeout.Load(env.GetNetworkSettings())
//
// A Values holds the registered default for a path until a value is stored for it. On the
// controller the NetworkSettingManager stores values from the database. On the router the state
// manager stores values from the Router Data Model. Both name the path by the Entry that Lookup
// returns. Two controllers, or a controller and a router, that run in one process do not share
// values.
package netsettings
