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
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRouterDataModel_ModelFeaturesPersist(t *testing.T) {
	req := require.New(t)
	closeNotify := make(chan struct{})
	defer close(closeNotify)

	path := filepath.Join(t.TempDir(), "rdm.gz")

	rdm := NewReceiverRouterDataModel("r1", closeNotify)
	rdm.SetModelFeatures(RouterDataModelFeatures)
	rdm.SetCurrentIndex(5)
	rdm.Save(path)

	loaded, err := NewReceiverRouterDataModelFromFile("r1", path, closeNotify)
	req.NoError(err)
	req.True(ModelFeaturesMatch(loaded.ModelFeatures()))

	// a model saved without features, as by a build that predates them, does not match
	old := NewReceiverRouterDataModel("r1", closeNotify)
	old.SetCurrentIndex(5)
	oldPath := filepath.Join(t.TempDir(), "old.gz")
	old.Save(oldPath)
	loaded, err = NewReceiverRouterDataModelFromFile("r1", oldPath, closeNotify)
	req.NoError(err)
	req.False(ModelFeaturesMatch(loaded.ModelFeatures()))
}

func TestModelFeaturesMatch(t *testing.T) {
	req := require.New(t)
	req.True(ModelFeaturesMatch(RouterDataModelFeatures))
	req.False(ModelFeaturesMatch(nil))
	req.False(ModelFeaturesMatch(append([]string{"from-another-build"}, RouterDataModelFeatures...)))

	declared := RouterDataModelFeatures
	defer func() { RouterDataModelFeatures = declared }()
	RouterDataModelFeatures = []string{"z-feature", "a-feature"}
	req.True(ModelFeaturesMatch([]string{"z-feature", "a-feature"}))
	req.True(ModelFeaturesMatch([]string{"a-feature", "z-feature"}))
	req.False(ModelFeaturesMatch([]string{"a-feature"}))
}
