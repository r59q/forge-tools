package blueprint

import (
	"fmt"
	"strings"
)

func (v *validator) nodePorts(path string, n Node) {
	if n.Kind == KindTrigger && len(n.Inputs) > 0 {
		v.add(path+".inputs", "trigger nodes cannot declare input ports")
	}

	if n.Kind == KindCustom && len(n.Inputs) == 0 && len(n.Outputs) == 0 {
		v.add(path, "custom nodes must declare at least one input or output port")
	}

	inMap := v.portList(path+".inputs", n.Inputs, true)
	outMap := v.portList(path+".outputs", n.Outputs, false)

	if len(n.Inputs) > 0 {
		v.checkCanonicalPorts(path+".inputs", n.Kind.CanonicalInputs(), inMap, true)
	}

	if len(n.Outputs) > 0 {
		v.checkCanonicalPorts(path+".outputs", n.Kind.CanonicalOutputs(), outMap, false)
	}
}

func (v *validator) portList(path string, ports []Port, allowRequired bool) map[string]Port {
	seen := make(map[string]Port, len(ports))
	for i, p := range ports {
		pPath := fmt.Sprintf("%s[%d]", path, i)
		if p.Name != "" {
			pPath = path + "." + p.Name
		}

		switch {
		case p.Name == "":
			v.add(pPath+".name", "is required")
		case !isValidID(p.Name):
			v.addf(pPath+".name", "invalid port name %q", p.Name)
		case hasPort(seen, p.Name):
			v.addf(pPath+".name", "duplicate port name %q", p.Name)
		default:
			seen[p.Name] = p
		}

		if !isKnownPortKind(p.Kind) {
			v.addf(pPath+".kind", "unknown port kind %q", p.Kind)
		}

		if !allowRequired && p.Required {
			v.add(pPath+".required", "output ports cannot be marked required")
		}
	}

	return seen
}

func (v *validator) checkCanonicalPorts(path string, canonical []Port, declared map[string]Port, inputs bool) {
	for _, want := range canonical {
		got, ok := declared[want.Name]
		if !ok {
			if !inputs || want.Required {
				v.addf(path, "missing canonical port %q of kind %q", want.Name, want.Kind)
			}
			continue
		}

		if got.Kind != want.Kind {
			v.addf(path+"."+want.Name+".kind", "canonical port %q must have kind %q, got %q", want.Name, want.Kind, got.Kind)
		}
	}
}

func hasPort(ports map[string]Port, name string) bool {
	_, ok := ports[name]
	return ok
}

type nodePortIndex struct {
	inputs  map[string]Port
	outputs map[string]Port
}

func buildPortIndex(nodes []Node) map[string]nodePortIndex {
	idx := make(map[string]nodePortIndex, len(nodes))
	for _, n := range nodes {
		if n.ID == "" {
			continue
		}
		if _, exists := idx[n.ID]; exists {
			continue
		}

		ins := make(map[string]Port)
		for _, p := range n.EffectiveInputs() {
			if _, dup := ins[p.Name]; !dup {
				ins[p.Name] = p
			}
		}

		outs := make(map[string]Port)
		for _, p := range n.EffectiveOutputs() {
			if _, dup := outs[p.Name]; !dup {
				outs[p.Name] = p
			}
		}

		idx[n.ID] = nodePortIndex{inputs: ins, outputs: outs}
	}

	return idx
}

func (v *validator) connections(nodes []Node, conns []Connection, nodeIndex map[string]Node) {
	ports := buildPortIndex(nodes)
	connIDs := make(map[string]bool, len(conns))
	connectedInputs := make(map[Endpoint]bool, len(conns))
	adj := make(map[string][]string, len(nodes))

	for i, c := range conns {
		path := fmt.Sprintf("connections[%d]", i)
		if c.ID != "" {
			path = "connections." + c.ID
		}

		v.connectionID(path, c.ID, connIDs)

		fromPort, fromOK := v.resolveEndpoint(path+".from", c.From, nodeIndex, ports, true)
		toPort, toOK := v.resolveEndpoint(path+".to", c.To, nodeIndex, ports, false)

		if c.From.Node != "" && c.From.Node == c.To.Node {
			v.addf(path, "node %q cannot connect to itself (cycle)", c.From.Node)
			continue
		}

		if !fromOK || !toOK {
			continue
		}

		if fromPort.Kind != toPort.Kind {
			v.addf(
				path,
				"incompatible port kinds: output %s.%s (%s) cannot connect to input %s.%s (%s)",
				c.From.Node, c.From.Port, fromPort.Kind,
				c.To.Node, c.To.Port, toPort.Kind,
			)
			continue
		}

		if connectedInputs[c.To] {
			v.addf(path+".to", "input port %s.%s is already connected", c.To.Node, c.To.Port)
			continue
		}

		connectedInputs[c.To] = true
		adj[c.From.Node] = append(adj[c.From.Node], c.To.Node)
	}

	v.requiredInputs(nodes, connectedInputs)

	if cycle := findCycle(nodes, adj); len(cycle) > 0 {
		v.addf("connections", "connections form a cycle: %s", strings.Join(cycle, " -> "))
	}
}

func (v *validator) connectionID(path, id string, seen map[string]bool) {
	if id == "" {
		return
	}
	if !isValidID(id) {
		v.addf(path+".id", "invalid connection id %q", id)
		return
	}
	if seen[id] {
		v.addf(path+".id", "duplicate connection id %q", id)
		return
	}
	seen[id] = true
}

func (v *validator) resolveEndpoint(
	path string,
	ep Endpoint,
	nodeIndex map[string]Node,
	ports map[string]nodePortIndex,
	wantOutput bool,
) (Port, bool) {
	if ep.Node == "" {
		v.add(path+".node", "is required")
		return Port{}, false
	}
	if !hasNode(nodeIndex, ep.Node) {
		v.addf(path+".node", "unknown node %q", ep.Node)
		return Port{}, false
	}
	if ep.Port == "" {
		v.add(path+".port", "is required")
		return Port{}, false
	}

	np := ports[ep.Node]
	expected, opposite := np.inputs, np.outputs
	expectedLabel, oppositeLabel := "input", "output"
	if wantOutput {
		expected, opposite = np.outputs, np.inputs
		expectedLabel, oppositeLabel = "output", "input"
	}

	if p, ok := expected[ep.Port]; ok {
		return p, true
	}
	if _, wrongSide := opposite[ep.Port]; wrongSide {
		v.addf(path+".port", "port %q on node %q is an %s port, not an %s port", ep.Port, ep.Node, oppositeLabel, expectedLabel)
		return Port{}, false
	}

	v.addf(path+".port", "unknown %s port %q on node %q", expectedLabel, ep.Port, ep.Node)
	return Port{}, false
}

func (v *validator) requiredInputs(nodes []Node, connected map[Endpoint]bool) {
	seen := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if n.ID == "" || seen[n.ID] {
			continue
		}
		seen[n.ID] = true

		for _, in := range n.EffectiveInputs() {
			if !in.Required {
				continue
			}
			ep := Endpoint{Node: n.ID, Port: in.Name}
			if !connected[ep] {
				v.addf("nodes."+n.ID+".inputs."+in.Name, "required input port is not connected")
			}
		}
	}
}

// findCycle returns the node IDs along the first directed cycle found,
// starting and ending with the repeated node, or nil if the graph is acyclic.
func findCycle(nodes []Node, adj map[string][]string) []string {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)

	state := make(map[string]int, len(nodes))
	stack := make([]string, 0, len(nodes))
	stackPos := make(map[string]int, len(nodes))

	var dfs func(id string) []string
	dfs = func(id string) []string {
		state[id] = visiting
		stackPos[id] = len(stack)
		stack = append(stack, id)

		for _, next := range adj[id] {
			switch state[next] {
			case visiting:
				start := stackPos[next]
				cycle := make([]string, 0, len(stack)-start+1)
				cycle = append(cycle, stack[start:]...)
				cycle = append(cycle, next)
				return cycle
			case unvisited:
				if cycle := dfs(next); len(cycle) > 0 {
					return cycle
				}
			}
		}

		stack = stack[:len(stack)-1]
		delete(stackPos, id)
		state[id] = visited
		return nil
	}

	for _, n := range nodes {
		if n.ID == "" || state[n.ID] != unvisited {
			continue
		}
		if cycle := dfs(n.ID); len(cycle) > 0 {
			return cycle
		}
	}

	return nil
}
