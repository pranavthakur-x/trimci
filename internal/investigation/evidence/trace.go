package evidence

import (
	"cmp"
	"slices"
	"time"
)

const probeSeconds int64 = 30

// Each family is a fan-in barrier. All legs see the same parents but retain
// their own observed start delay. There are no pairwise matrix edges.
type barrier struct {
	id           string
	parents      []int
	legs         []observation
	end, release int64
}
type timeline struct {
	nodes    []barrier
	endpoint int
	order    []int
}

func trace(a accounted) *timeline {
	if !a.valid || a.Result != "success" || a.Definition == nil || len(a.rows) == 0 || a.Origin != Same {
		return nil
	}
	t := &timeline{endpoint: -1}
	index := map[string]int{}
	for i, f := range a.Definition.Families {
		if _, exists := index[f.ID]; exists {
			return nil
		}
		index[f.ID] = i
		t.nodes = append(t.nodes, barrier{id: f.ID})
	}
	children := make([][]int, len(t.nodes))
	pending := make([]int, len(t.nodes))
	for i, f := range a.Definition.Families {
		parents := make(map[int]bool, len(f.Needs))
		for _, parent := range f.Needs {
			p, ok := index[parent]
			if !ok || parents[p] {
				return nil
			}
			parents[p] = true
			children[p] = append(children[p], i)
			t.nodes[i].parents = append(t.nodes[i].parents, p)
			pending[i]++
		}
		if pending[i] == 0 {
			t.order = append(t.order, i)
		}
	}
	for _, j := range a.rows {
		i, ok := index[j.role]
		if !ok || j.Class != Observed || j.Result != "success" {
			return nil
		}
		n := &t.nodes[i]
		n.legs = append(n.legs, j)
		n.end = max(n.end, j.End.UnixNano())
	}
	for pos := 0; pos < len(t.order); pos++ {
		i := t.order[pos]
		n := &t.nodes[i]
		if len(n.legs) == 0 {
			return nil
		}
		for _, p := range n.parents {
			n.release = max(n.release, t.nodes[p].end)
		}
		for _, j := range n.legs {
			if j.Start.UnixNano() < n.release {
				return nil
			}
		}
		for _, child := range children[i] {
			pending[child]--
			if pending[child] == 0 {
				t.order = append(t.order, child)
			}
		}
		// A terminal fan-in is an observed endpoint only. Prefer the one with
		// most direct inputs, breaking ties by immutable job ID.
		if len(children[i]) == 0 && len(n.parents) > 0 && len(n.legs) == 1 {
			if t.endpoint < 0 || len(n.parents) > len(t.nodes[t.endpoint].parents) ||
				(len(n.parents) == len(t.nodes[t.endpoint].parents) && n.id < t.nodes[t.endpoint].id) {
				t.endpoint = i
			}
		}
	}
	if len(t.order) != len(t.nodes) || t.endpoint < 0 {
		return nil
	}
	if effect, ok := t.replay(0, 0); !ok || effect != 0 {
		return nil
	}
	return t
}

// replay changes just one execution. Recompute every maximum, including
// siblings that become the slowest after the intervention.
func (t *timeline) replay(jobID, seconds int64) (int64, bool) {
	if seconds < 0 {
		return 0, false
	}
	ends := make([]int64, len(t.nodes))
	found := seconds == 0
	for _, i := range t.order {
		n := t.nodes[i]
		var release int64
		for _, p := range n.parents {
			release = max(release, ends[p])
		}
		for _, j := range n.legs {
			start := j.Start.UnixNano()
			if len(n.parents) > 0 {
				start = release + (start - n.release)
			}
			finish := start + j.End.Sub(j.Start).Nanoseconds()
			if j.ID == jobID {
				if seconds > j.Seconds {
					return 0, false
				}
				finish -= seconds * int64(time.Second)
				found = true
			}
			ends[i] = max(ends[i], finish)
		}
		if seconds == 0 && ends[i] != n.end {
			return 0, false
		}
	}
	diff := t.nodes[t.endpoint].end - ends[t.endpoint]
	return diff / int64(time.Second), found && diff >= 0 && diff <= seconds*int64(time.Second)
}

func (n barrier) longest() observation {
	return slices.MinFunc(n.legs, func(a, b observation) int {
		return cmp.Or(cmp.Compare(b.Seconds, a.Seconds), cmp.Compare(a.ID, b.ID))
	})
}
