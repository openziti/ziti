package network

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/openziti/ziti/v2/common/pb/ctrl_pb"
	"github.com/openziti/ziti/v2/controller/idgen"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/openziti/ziti/v2/controller/xt"
	"github.com/pkg/errors"
)

func (network *Network) CreateRouteMessages(path *model.Path, attempt uint32, circuitId string, terminator xt.Terminator, deadline time.Time) []*ctrl_pb.Route {
	var routeMessages []*ctrl_pb.Route
	remainingTime := time.Until(deadline)
	if len(path.Links) == 0 {
		// single router path
		routeMessage := &ctrl_pb.Route{CircuitId: circuitId, Attempt: attempt, Timeout: uint64(remainingTime)}
		routeMessage.Forwards = append(routeMessage.Forwards, &ctrl_pb.Route_Forward{
			SrcAddress: path.IngressId,
			DstAddress: path.EgressId,
			DstType:    ctrl_pb.DestType_End,
		})
		routeMessage.Forwards = append(routeMessage.Forwards, &ctrl_pb.Route_Forward{
			SrcAddress: path.EgressId,
			DstAddress: path.IngressId,
			DstType:    ctrl_pb.DestType_Start,
		})
		routeMessage.Egress = &ctrl_pb.Route_Egress{
			Binding:     terminator.GetBinding(),
			Address:     path.EgressId,
			Destination: terminator.GetAddress(),
		}
		routeMessages = append(routeMessages, routeMessage)
	}

	for i, link := range path.Links {
		if i == 0 {
			// ingress
			routeMessage := &ctrl_pb.Route{CircuitId: circuitId, Attempt: attempt, Timeout: uint64(remainingTime)}
			routeMessage.Forwards = append(routeMessage.Forwards, &ctrl_pb.Route_Forward{
				SrcAddress: path.IngressId,
				DstAddress: link.Id,
				DstType:    ctrl_pb.DestType_Link,
			})
			routeMessage.Forwards = append(routeMessage.Forwards, &ctrl_pb.Route_Forward{
				SrcAddress: link.Id,
				DstAddress: path.IngressId,
				DstType:    ctrl_pb.DestType_Start,
			})
			routeMessages = append(routeMessages, routeMessage)
		}
		if i >= 0 && i < len(path.Links)-1 {
			// transit
			nextLink := path.Links[i+1]
			routeMessage := &ctrl_pb.Route{CircuitId: circuitId, Attempt: attempt, Timeout: uint64(remainingTime)}
			routeMessage.Forwards = append(routeMessage.Forwards, &ctrl_pb.Route_Forward{
				SrcAddress: link.Id,
				DstAddress: nextLink.Id,
				DstType:    ctrl_pb.DestType_Link,
			})
			routeMessage.Forwards = append(routeMessage.Forwards, &ctrl_pb.Route_Forward{
				SrcAddress: nextLink.Id,
				DstAddress: link.Id,
				DstType:    ctrl_pb.DestType_Link,
			})
			routeMessages = append(routeMessages, routeMessage)
		}
		if i == len(path.Links)-1 {
			// egress
			routeMessage := &ctrl_pb.Route{CircuitId: circuitId, Attempt: attempt, Timeout: uint64(remainingTime)}
			if attempt != SmartRerouteAttempt {
				routeMessage.Egress = &ctrl_pb.Route_Egress{
					Binding:     terminator.GetBinding(),
					Address:     path.EgressId,
					Destination: terminator.GetAddress(),
				}
			}
			routeMessage.Forwards = append(routeMessage.Forwards, &ctrl_pb.Route_Forward{
				SrcAddress: path.EgressId,
				DstAddress: link.Id,
				DstType:    ctrl_pb.DestType_Link,
			})
			routeMessage.Forwards = append(routeMessage.Forwards, &ctrl_pb.Route_Forward{
				SrcAddress: link.Id,
				DstAddress: path.EgressId,
				DstType:    ctrl_pb.DestType_End,
			})
			routeMessages = append(routeMessages, routeMessage)
		}
	}
	return routeMessages
}

func (network *Network) CreatePathWithNodes(nodes []*model.Router) (*model.Path, CircuitError) {
	ingressId, err := idgen.NewUUIDString()
	if err != nil {
		return nil, newCircuitErrWrap(CircuitFailureIdGenerationError, err)
	}

	egressId, err := idgen.NewUUIDString()
	if err != nil {
		return nil, newCircuitErrWrap(CircuitFailureIdGenerationError, err)
	}

	path := &model.Path{
		Nodes:     nodes,
		IngressId: ingressId,
		EgressId:  egressId,
	}
	if err := network.setLinks(path); err != nil {
		return nil, newCircuitErrWrap(CircuitFailurePathMissingLink, err)
	}
	return path, nil
}

func (network *Network) UpdatePath(path *model.Path) (*model.Path, error) {
	srcR := path.Nodes[0]
	dstR := path.Nodes[len(path.Nodes)-1]
	nodes, _, err := network.shortestPath(srcR, dstR)
	if err != nil {
		return nil, err
	}

	path2 := &model.Path{
		Nodes:                nodes,
		IngressId:            path.IngressId,
		EgressId:             path.EgressId,
		InitiatorLocalAddr:   path.InitiatorLocalAddr,
		InitiatorRemoteAddr:  path.InitiatorRemoteAddr,
		TerminatorLocalAddr:  path.TerminatorLocalAddr,
		TerminatorRemoteAddr: path.TerminatorRemoteAddr,
	}
	if err := network.setLinks(path2); err != nil {
		return nil, err
	}
	return path2, nil
}

// shortestPath returns the cheapest path from srcR to dstR through connected routers over usable links,
// and its cost. Entering a router costs the cheapest usable link to it, as that router's link index
// records it, plus the router's cost, raised to MinRouterCost. A NoTraversal router can only be an
// endpoint. A path costing math.MaxInt32 or more counts as no path. Returns an error when dstR can't be
// reached.
func (network *Network) shortestPath(srcR *model.Router, dstR *model.Router) ([]*model.Router, int64, error) {
	if srcR == nil || dstR == nil {
		return nil, 0, errors.New("not routable (!srcR||!dstR)")
	}

	// The graph below is pointer-keyed, so an endpoint held as a different instance of the same router is
	// not a node in it and the search reports the router unroutable from itself. Callers legitimately hold
	// other instances: each connection has its own, and the router cache holds a database-loaded one.
	if connected := network.Router.GetConnected(srcR.Id); connected != nil {
		srcR = connected
	}
	if connected := network.Router.GetConnected(dstR.Id); connected != nil {
		dstR = connected
	}

	if srcR == dstR {
		return []*model.Router{srcR}, 0, nil
	}

	routers := network.Router.AllConnected()
	index := make(map[*model.Router]int, len(routers))
	for i, r := range routers {
		index[r] = i
	}

	srcIdx, srcFound := index[srcR]
	dstIdx, dstFound := index[dstR]
	if !srcFound || !dstFound {
		return nil, 0, fmt.Errorf("can't route from %v -> %v", srcR.Id, dstR.Id)
	}

	dist := make([]int64, len(routers))
	prev := make([]int, len(routers))
	settled := make([]bool, len(routers))
	for i := range routers {
		dist[i] = math.MaxInt32
		prev[i] = -1
	}
	dist[srcIdx] = 0

	minRouterCost := network.options.MinRouterCost
	queue := pathQueue{{idx: srcIdx}}

	for len(queue) > 0 {
		entry := queue.pop()
		// A router is queued again each time its cost drops, so older entries for it are stale.
		if settled[entry.idx] || entry.cost > dist[entry.idx] {
			continue
		}
		if entry.idx == dstIdx {
			break
		}
		settled[entry.idx] = true

		u := routers[entry.idx]
		for _, link := range u.GetLinks() {
			linkDst := link.GetDest()
			if linkDst == nil || !linkDst.Connected.Load() || !link.IsUsable() {
				continue
			}

			var r *model.Router
			if link.Src.Id != u.Id {
				r = link.Src
			} else if link.DstId != u.Id {
				r = linkDst
			} else {
				continue
			}

			rIdx, found := index[r]
			if !found || settled[rIdx] {
				continue
			}
			if r.NoTraversal && r != srcR && r != dstR {
				continue
			}

			// Priced from r's index rather than this link, so a link that r's index doesn't hold yet, or no
			// longer holds, neither makes the hop available nor sets its cost: links are added to and
			// removed from each end in turn.
			hop, found := network.Link.LeastExpensiveLink(r, u)
			if !found {
				continue
			}

			alt := entry.cost + hop.GetCost() + int64(max(r.Cost, minRouterCost))
			if alt < dist[rIdx] {
				dist[rIdx] = alt
				prev[rIdx] = entry.idx
				queue.push(pathQueueEntry{idx: rIdx, cost: alt})
			}
		}
	}

	if prev[dstIdx] == -1 {
		return nil, 0, fmt.Errorf("can't route from %v -> %v", srcR.Id, dstR.Id)
	}

	var routerPath []*model.Router
	for i := dstIdx; i != -1; i = prev[i] {
		routerPath = append(routerPath, routers[i])
	}
	slices.Reverse(routerPath)

	return routerPath, dist[dstIdx], nil
}

// pathQueue is a binary min-heap of routers by path cost, for shortestPath. It is typed rather than built
// on container/heap so that pushes don't box entries into interfaces.
type pathQueue []pathQueueEntry

type pathQueueEntry struct {
	idx  int
	cost int64
}

func (q *pathQueue) push(entry pathQueueEntry) {
	*q = append(*q, entry)
	h := *q
	for i := len(h) - 1; i > 0; {
		parent := (i - 1) / 2
		if h[parent].cost <= h[i].cost {
			break
		}
		h[parent], h[i] = h[i], h[parent]
		i = parent
	}
}

// pop removes and returns the cheapest entry. The queue must not be empty.
func (q *pathQueue) pop() pathQueueEntry {
	h := *q
	top := h[0]
	last := len(h) - 1
	h[0] = h[last]
	h = h[:last]
	for i := 0; ; {
		smallest := i
		if left := 2*i + 1; left < len(h) && h[left].cost < h[smallest].cost {
			smallest = left
		}
		if right := 2*i + 2; right < len(h) && h[right].cost < h[smallest].cost {
			smallest = right
		}
		if smallest == i {
			break
		}
		h[i], h[smallest] = h[smallest], h[i]
		i = smallest
	}
	*q = h
	return top
}
