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

package common

import (
	"slices"
	"sort"
)

const (
	// RouterDataModelFeaturePostureProviders marks a model built by a router that applies posture
	// provider events.
	RouterDataModelFeaturePostureProviders = "posture-providers"
)

// RouterDataModelFeatures names the RDM features this build understands. A router ignores a
// persisted model built with a different set and starts from a full sync.
var RouterDataModelFeatures = []string{
	RouterDataModelFeaturePostureProviders,
}

// ModelFeaturesMatch reports whether features is exactly RouterDataModelFeatures, ignoring order.
func ModelFeaturesMatch(features []string) bool {
	return slices.Equal(sortedFeatures(features), sortedFeatures(RouterDataModelFeatures))
}

func sortedFeatures(features []string) []string {
	sorted := slices.Clone(features)
	sort.Strings(sorted)
	return sorted
}

// ModelFeatures returns the RDM features the model was built with.
func (rdm *RouterDataModel) ModelFeatures() []string {
	return rdm.modelFeatures
}

// SetModelFeatures records the RDM features the model was built with. Call it when a full sync
// builds the model, before the model is shared.
func (rdm *RouterDataModel) SetModelFeatures(features []string) {
	rdm.modelFeatures = slices.Clone(features)
}
