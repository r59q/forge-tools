package blueprint

import "fmt"

// Node looks up a node by ID.
func (b *Blueprint) Node(id string) (Node, bool) {
	if b == nil {
		return Node{}, false
	}
	for _, n := range b.Nodes {
		if n.ID == id {
			return n, true
		}
	}

	return Node{}, false
}

// Incoming returns all connections whose destination is nodeID, in file order.
func (b *Blueprint) Incoming(nodeID string) []Connection {
	if b == nil {
		return nil
	}
	var out []Connection
	for _, c := range b.Connections {
		if c.To.Node == nodeID {
			out = append(out, c)
		}
	}

	return out
}

// Outgoing returns all connections whose source is nodeID, in file order.
func (b *Blueprint) Outgoing(nodeID string) []Connection {
	if b == nil {
		return nil
	}
	var out []Connection
	for _, c := range b.Connections {
		if c.From.Node == nodeID {
			out = append(out, c)
		}
	}

	return out
}

// Order returns all node IDs in a deterministic topological order where every
// upstream node appears before its downstream dependents. Ties follow node
// declaration order. It returns ErrInvalid if the graph contains a cycle.
func (b *Blueprint) Order() ([]string, error) {
	if b == nil {
		return nil, fmt.Errorf("%w: blueprint is nil", ErrInvalid)
	}

	inDegree := make(map[string]int, len(b.Nodes))
	adj := make(map[string][]string, len(b.Nodes))
	nodeIDs := make([]string, 0, len(b.Nodes))

	for _, n := range b.Nodes {
		if _, exists := inDegree[n.ID]; exists {
			continue
		}
		inDegree[n.ID] = 0
		nodeIDs = append(nodeIDs, n.ID)
	}

	seenEdge := make(map[[2]string]bool, len(b.Connections))
	for _, c := range b.Connections {
		if _, ok := inDegree[c.From.Node]; !ok {
			continue
		}
		if _, ok := inDegree[c.To.Node]; !ok {
			continue
		}
		edge := [2]string{c.From.Node, c.To.Node}
		if seenEdge[edge] {
			continue
		}
		seenEdge[edge] = true
		adj[c.From.Node] = append(adj[c.From.Node], c.To.Node)
		inDegree[c.To.Node]++
	}

	order := make([]string, 0, len(nodeIDs))
	emitted := make(map[string]bool, len(nodeIDs))

	for len(order) < len(nodeIDs) {
		next, ok := nextReadyNode(nodeIDs, inDegree, emitted)
		if !ok {
			return nil, fmt.Errorf("%w: blueprint contains a cycle", ErrInvalid)
		}

		emitted[next] = true
		order = append(order, next)
		for _, dst := range adj[next] {
			inDegree[dst]--
		}
	}

	return order, nil
}

func nextReadyNode(nodeIDs []string, inDegree map[string]int, emitted map[string]bool) (string, bool) {
	for _, id := range nodeIDs {
		if !emitted[id] && inDegree[id] == 0 {
			return id, true
		}
	}

	return "", false
}

// Ancestors returns every upstream node ID that reaches nodeID through one or
// more connections, ordered by node declaration order in b.
func (b *Blueprint) Ancestors(nodeID string) []string {
	if b == nil {
		return nil
	}

	parents := make(map[string][]string, len(b.Connections))
	for _, c := range b.Connections {
		parents[c.To.Node] = append(parents[c.To.Node], c.From.Node)
	}

	reached := make(map[string]bool)
	queue := append([]string(nil), parents[nodeID]...)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if reached[cur] || cur == nodeID {
			continue
		}
		reached[cur] = true
		queue = append(queue, parents[cur]...)
	}

	var out []string
	for _, n := range b.Nodes {
		if reached[n.ID] {
			out = append(out, n.ID)
		}
	}

	return out
}
