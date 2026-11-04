/*
	(c) Copyright NetFoundry Inc.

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

package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSupportsErtValidation(t *testing.T) {
	require.False(t, supportsErtValidation("v1.1.18"))
	require.False(t, supportsErtValidation("v1.3.9"))
	require.True(t, supportsErtValidation("v1.4.0"))
	require.True(t, supportsErtValidation("v1.6.22"))
	require.True(t, supportsErtValidation("v2.0.8"))
	// unknown versions (local builds) keep the validation on
	require.True(t, supportsErtValidation(""))
	require.True(t, supportsErtValidation("not-a-version"))
}

func TestIsApiSessionNamespace(t *testing.T) {
	require.True(t, isApiSessionNamespace("apiSession"))
	require.True(t, isApiSessionNamespace("edge.apiSessions"))
	require.False(t, isApiSessionNamespace("session"))
}
