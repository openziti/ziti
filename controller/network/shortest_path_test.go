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

package network

import (
	"fmt"
	"math"
	"math/rand"
	"testing"

	"github.com/openziti/transport/v2"
	"github.com/openziti/transport/v2/tcp"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/require"
)

// TestShortestPathMatchesReference compares shortestPath with referenceShortestPath, the original
// linear-scan search, on random graphs with router costs, MinRouterCost, NoTraversal routers, unusable
// links, parallel links, unreachable routers and tied costs. Costs must match for every router pair, and
// each returned path must cost what was reported; paths themselves may differ where costs tie. This is a
// regression guard: it passes against either implementation by design.
func TestShortestPathMatchesReference(t *testing.T) {
	for seed := int64(1); seed <= 30; seed++ {
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			req := require.New(t)
			r := rand.New(rand.NewSource(seed))

			ctx := model.NewTestContext(t)
			defer ctx.Cleanup()

			config := newTestConfig(ctx)
			defer close(config.closeNotify)
			if r.Intn(2) == 0 {
				config.options.MinRouterCost = uint16(r.Intn(20))
			}

			network, err := NewNetwork(config, ctx)
			req.NoError(err)

			transportAddr, err := tcp.AddressParser{}.Parse("tcp:0.0.0.0:0")
			req.NoError(err)

			// A small cost range makes equal-cost paths common.
			maxCost := 1000
			if seed%3 == 0 {
				maxCost = 4
			}

			routers := make([]*model.Router, 20+r.Intn(40))
			for i := range routers {
				cost := uint16(r.Intn(maxCost/4 + 1))
				routers[i] = model.NewRouterForTest(fmt.Sprintf("r%02d", i), "", transportAddr, nil, cost, r.Intn(7) == 0)
				network.Router.MarkConnected(routers[i])
			}

			// The last two routers get no links, so some destinations are unreachable.
			linked := routers[:len(routers)-2]
			density := 0.05 + r.Float64()*0.2
			linkIdx := 0
			for _, src := range linked {
				for _, dst := range linked {
					if src == dst || r.Float64() >= density {
						continue
					}
					for range 1 + r.Intn(2) {
						link := model.NewTestLink(fmt.Sprintf("l%04d", linkIdx), src, dst)
						link.SetStaticCost(int32(r.Intn(maxCost)))
						link.SetSrcLatency(int64(r.Intn(maxCost)) * 1_000_000)
						link.SetDstLatency(0)
						link.SetState(model.Connected)
						switch r.Intn(10) {
						case 0:
							link.SetState(model.Failed)
						case 1:
							link.SetDown(true)
						}
						network.Link.Add(link)
						linkIdx++
					}
				}
			}

			var routed, unroutable int
			for _, src := range routers {
				for _, dst := range routers {
					_, wantCost, wantErr := referenceShortestPath(network, src, dst)
					path, cost, err := network.shortestPath(src, dst)
					if wantErr != nil {
						req.EqualError(err, wantErr.Error(), "%s -> %s", src.Id, dst.Id)
						unroutable++
						continue
					}
					req.NoError(err, "%s -> %s", src.Id, dst.Id)
					req.Equal(wantCost, cost, "%s -> %s", src.Id, dst.Id)
					req.Same(src, path[0], "%s -> %s", src.Id, dst.Id)
					req.Same(dst, path[len(path)-1], "%s -> %s", src.Id, dst.Id)
					requirePathCost(req, network, path, cost)
					if src != dst {
						routed++
					}
				}
			}
			req.Positive(routed)
			req.Positive(unroutable)
		})
	}
}

// TestShortestPathEdgeCases pins link states the random graphs don't build. Most subtests compare
// shortestPath with the original implementation and pass against either by design. The stale-instance
// subtest pins the one result where the original differed, and fails against it.
func TestShortestPathEdgeCases(t *testing.T) {
	t.Run("a link published at only one end is not routed over", func(t *testing.T) {
		f := newPathFixture(t)
		d, m, s := f.router("d"), f.router("m"), f.router("s")
		f.link(d, m, 1)
		f.link(m, s, 1)

		// Added while s was unknown, then pointed at s without reaching s's link index: the state a link
		// is in from s's side partway through being added or removed.
		halfPublished := model.NewTestLink("half-published", d, s)
		halfPublished.SetSrcLatency(0)
		halfPublished.SetDstLatency(0)
		halfPublished.SetState(model.Connected)
		halfPublished.Dst.Store(nil)
		f.network.Link.Add(halfPublished)
		halfPublished.Dst.Store(s)

		f.requireMatchesReference(d, s, 2)
	})

	t.Run("an unpaired link prices a hop as the original did", func(t *testing.T) {
		f := newPathFixture(t)
		s, d := f.router("s"), f.router("d")
		f.link(s, d, 100)
		unpaired := f.link(d, s, 1)
		f.req.True(f.network.Link.Remove(unpaired))
		unpaired.Dst.Store(nil)
		f.network.Link.Add(unpaired)

		// Both report 1, from the unpaired link in d's index, though setLinks routes over the paired link
		// in s's index, which costs 100. Making the two agree is separate work.
		wantPath, wantCost, wantErr := referenceShortestPath(f.network, s, d)
		f.req.NoError(wantErr)
		f.req.Equal(int64(1), wantCost)

		path, cost, err := f.network.shortestPath(s, d)
		f.req.NoError(err)
		f.req.Equal(wantCost, cost)
		f.req.Len(path, len(wantPath))
		for i := range wantPath {
			f.req.Same(wantPath[i], path[i])
		}
	})

	t.Run("a link from a stale router instance does not hide a valid link", func(t *testing.T) {
		f := newPathFixture(t)
		s, d := f.router("s"), f.router("d")
		staleD := model.NewRouterForTest("d", "", f.transportAddr, nil, 0, false)
		f.link(s, d, 10)
		f.link(staleD, s, 1)

		// The original reported no path: its neighbor map kept only the last pointer seen for d, the stale
		// instance, which isn't in the connected set. setLinks still picks the stale link, since it looks
		// links up by router id, so this pins the search only.
		path, cost, err := f.network.shortestPath(s, d)
		f.req.NoError(err)
		f.req.Equal(int64(10), cost)
		f.req.Len(path, 2)
		f.req.Same(d, path[1])
	})

	t.Run("a link to a router whose connected flag is clear is not traversed", func(t *testing.T) {
		f := newPathFixture(t)
		s, m, d := f.router("s"), f.router("m"), f.router("d")
		f.link(s, m, 1)
		f.link(m, d, 1)
		f.link(s, d, 100)
		m.Connected.Store(false)

		f.requireMatchesReference(s, d, 100)
	})

	t.Run("a self link is ignored", func(t *testing.T) {
		f := newPathFixture(t)
		s, d := f.router("s"), f.router("d")
		f.link(s, s, 0)
		f.link(s, d, 5)

		f.requireMatchesReference(s, d, 5)
	})

	t.Run("a path costing math.MaxInt32 or more counts as no path", func(t *testing.T) {
		f := newPathFixture(t)
		s, under, at := f.router("s"), f.router("under"), f.router("at")
		f.link(s, under, math.MaxInt32-1)
		f.link(s, at, math.MaxInt32)

		f.requireMatchesReference(s, under, math.MaxInt32-1)
		f.requireMatchesReference(s, at, -1)
	})

	t.Run("an unroutable destination reports which pair can't be routed", func(t *testing.T) {
		f := newPathFixture(t)
		s, d := f.router("s"), f.router("d")
		notConnected := model.NewRouterForTest("offline", "", f.transportAddr, nil, 0, false)

		f.requireMatchesReference(s, d, -1)
		_, _, err := f.network.shortestPath(s, d)
		f.req.EqualError(err, "can't route from s -> d")

		f.requireMatchesReference(s, notConnected, -1)
		_, _, err = f.network.shortestPath(s, notConnected)
		f.req.EqualError(err, "can't route from s -> offline")
	})

	t.Run("a source missing from the connected set can't route, even with a link", func(t *testing.T) {
		f := newPathFixture(t)
		d := f.router("d")
		offlineSrc := model.NewRouterForTest("offline-src", "", f.transportAddr, nil, 0, false)
		f.link(offlineSrc, d, 1)

		f.requireMatchesReference(offlineSrc, d, -1)
		_, _, err := f.network.shortestPath(offlineSrc, d)
		f.req.EqualError(err, "can't route from offline-src -> d")
	})

	t.Run("endpoints held as other instances resolve to the connected routers", func(t *testing.T) {
		f := newPathFixture(t)
		s, m, d := f.router("s"), f.router("m"), f.router("d")
		f.link(s, m, 1)
		f.link(m, d, 1)
		sAlias := model.NewRouterForTest("s", "", f.transportAddr, nil, 0, false)
		dAlias := model.NewRouterForTest("d", "", f.transportAddr, nil, 0, false)

		path := f.requireMatchesReference(sAlias, dAlias, 2)
		f.req.Same(s, path[0])
		f.req.Same(d, path[len(path)-1])
	})
}

// pathFixture is a network with no routers or links, for building small path search graphs by hand.
type pathFixture struct {
	req           *require.Assertions
	network       *Network
	transportAddr transport.Address
	linkIdx       int
}

func newPathFixture(t *testing.T) *pathFixture {
	t.Helper()
	req := require.New(t)
	ctx := model.NewTestContext(t)
	t.Cleanup(ctx.Cleanup)

	config := newTestConfig(ctx)
	t.Cleanup(func() { close(config.closeNotify) })

	network, err := NewNetwork(config, ctx)
	req.NoError(err)

	transportAddr, err := tcp.AddressParser{}.Parse("tcp:0.0.0.0:0")
	req.NoError(err)

	return &pathFixture{req: req, network: network, transportAddr: transportAddr}
}

// router creates and connects a router with no cost.
func (f *pathFixture) router(id string) *model.Router {
	router := model.NewRouterForTest(id, "", f.transportAddr, nil, 0, false)
	f.network.Router.MarkConnected(router)
	return router
}

// link adds a usable link from src to dst whose cost is staticCost.
func (f *pathFixture) link(src, dst *model.Router, staticCost int32) *model.Link {
	link := model.NewTestLink(fmt.Sprintf("l%03d", f.linkIdx), src, dst)
	f.linkIdx++
	link.SetStaticCost(staticCost)
	link.SetSrcLatency(0)
	link.SetDstLatency(0)
	link.SetState(model.Connected)
	f.network.Link.Add(link)
	return link
}

// requireMatchesReference requires shortestPath and referenceShortestPath to return the same path,
// router for router, the same cost and the same error, and returns the path. A wantCost of -1 expects no
// path, and returns nil.
func (f *pathFixture) requireMatchesReference(src, dst *model.Router, wantCost int64) []*model.Router {
	wantPath, refCost, wantErr := referenceShortestPath(f.network, src, dst)
	path, cost, err := f.network.shortestPath(src, dst)

	if wantCost < 0 {
		f.req.Error(wantErr, "%s -> %s: reference should find no path", src.Id, dst.Id)
		f.req.EqualError(err, wantErr.Error())
		return nil
	}

	f.req.NoError(wantErr, "%s -> %s: reference should find a path", src.Id, dst.Id)
	f.req.Equal(wantCost, refCost, "%s -> %s: reference cost", src.Id, dst.Id)
	f.req.NoError(err)
	f.req.Equal(wantCost, cost)
	f.req.Len(path, len(wantPath))
	for i := range wantPath {
		f.req.Same(wantPath[i], path[i])
	}
	requirePathCost(f.req, f.network, path, cost)
	return path
}

// requirePathCost requires want to equal the cost of the links setLinks would route path over, plus the
// cost of each router entered. No router between the endpoints may be NoTraversal.
func requirePathCost(req *require.Assertions, network *Network, path []*model.Router, want int64) {
	routed := &model.Path{Nodes: path}
	req.NoError(network.setLinks(routed))

	var cost int64
	for i, link := range routed.Links {
		to := path[i+1]
		if i+1 < len(path)-1 {
			req.False(to.NoTraversal, "path passes through NoTraversal router %s", to.Id)
		}
		cost += link.GetCost() + int64(max(to.Cost, network.options.MinRouterCost))
	}
	req.Equal(want, cost, "cost of the links setLinks routes over")
}

// referenceShortestPath is the original implementation of shortestPath: Dijkstra with a linear scan
// for the next router. It is kept as the oracle for TestShortestPathMatchesReference.
func referenceShortestPath(network *Network, srcR *model.Router, dstR *model.Router) ([]*model.Router, int64, error) {
	if srcR == nil || dstR == nil {
		return nil, 0, errors.New("not routable (!srcR||!dstR)")
	}

	if connected := network.Router.GetConnected(srcR.Id); connected != nil {
		srcR = connected
	}
	if connected := network.Router.GetConnected(dstR.Id); connected != nil {
		dstR = connected
	}

	if srcR == dstR {
		return []*model.Router{srcR}, 0, nil
	}

	dist := make(map[*model.Router]int64)
	prev := make(map[*model.Router]*model.Router)
	unvisited := make(map[*model.Router]bool)

	for _, r := range network.Router.AllConnected() {
		dist[r] = math.MaxInt32
		unvisited[r] = true
	}
	dist[srcR] = 0

	minRouterCost := network.options.MinRouterCost

	for len(unvisited) > 0 {
		u := referenceMinCost(unvisited, dist)
		if u == dstR {
			break
		}
		delete(unvisited, u)

		neighbors := network.Link.ConnectedNeighborsOfRouter(u)
		for _, r := range neighbors {
			if _, found := unvisited[r]; found {
				var cost int64 = math.MaxInt32 + 1
				if l, found := network.Link.LeastExpensiveLink(r, u); found {
					if !r.NoTraversal || r == srcR || r == dstR {
						cost = l.GetCost() + int64(max(r.Cost, minRouterCost))
					}
				}

				alt := dist[u] + cost
				if alt < dist[r] {
					dist[r] = alt
					prev[r] = u
				}
			}
		}
	}

	routerPath := make([]*model.Router, 0)
	p := prev[dstR]
	for p != nil {
		routerPath = append([]*model.Router{p}, routerPath...)
		p = prev[p]
	}
	routerPath = append(routerPath, dstR)

	if routerPath[0] != srcR {
		return nil, 0, fmt.Errorf("can't route from %v -> %v", srcR.Id, dstR.Id)
	}

	return routerPath, dist[dstR], nil
}

func referenceMinCost(q map[*model.Router]bool, dist map[*model.Router]int64) *model.Router {
	if len(dist) < 1 {
		return nil
	}

	currentMin := int64(math.MaxInt64)
	var selected *model.Router
	for r := range q {
		d := dist[r]
		if d <= currentMin {
			selected = r
			currentMin = d
		}
	}
	return selected
}
