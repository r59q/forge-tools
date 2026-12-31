package web

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	hostSpecsCacheTTL = 15 * time.Second
	hostSpecsTimeout  = 1500 * time.Millisecond
	maxHostSpecsBytes = 16 << 10
	maxGPUNameLen     = 120
)

type hostSpecsEntry struct {
	specs   *pb.MachineSpecs
	expires time.Time
}

type hostSpecsCache struct {
	mu      sync.Mutex
	entries map[string]hostSpecsEntry
}

func (c *hostSpecsCache) get(id string, now time.Time) (*pb.MachineSpecs, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[id]
	if !ok || !now.Before(entry.expires) {
		return nil, false
	}
	return cloneSpecs(entry.specs), true
}

func (c *hostSpecsCache) set(id string, specs *pb.MachineSpecs, expires time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]hostSpecsEntry)
	}
	c.entries[id] = hostSpecsEntry{specs: cloneSpecs(specs), expires: expires}
}

func cloneSpecs(s *pb.MachineSpecs) *pb.MachineSpecs {
	if s == nil {
		return nil
	}
	cloned, _ := proto.Clone(s).(*pb.MachineSpecs)
	return cloned
}

// HostSpecs fetches live hardware specifications for machineID via its Agents
// service, caching valid responses briefly and failing open with nil on errors.
func (p *AgentProxy) HostSpecs(ctx context.Context, machineID string) *pb.MachineSpecs {
	if p == nil {
		return nil
	}
	now := time.Now()
	if cached, ok := p.hostSpecs.get(machineID, now); ok {
		return cached
	}
	probeCtx, cancel := context.WithTimeout(ctx, hostSpecsTimeout)
	defer cancel()
	req := (&http.Request{
		Method: http.MethodGet,
		URL:    &url.URL{Path: "/v1/host"},
		Header: http.Header{"Accept": {"application/json"}},
	}).WithContext(probeCtx)
	resp, err := p.transport(machineID, p.Delegation.Token != nil).RoundTrip(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHostSpecsBytes+1))
	if err != nil || len(body) > maxHostSpecsBytes {
		return nil
	}
	specs := parseHostSpecs(body)
	if specs == nil {
		return nil
	}
	p.hostSpecs.set(machineID, specs, now.Add(hostSpecsCacheTTL))
	return cloneSpecs(specs)
}

func parseHostSpecs(raw []byte) *pb.MachineSpecs {
	var envelope pb.Machine
	// Reuse protojson by decoding the nested "specs" field on Machine directly.
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, &envelope); err != nil {
		return nil
	}
	s := envelope.GetSpecs()
	if s == nil {
		return nil
	}
	if s.CpuCores < 0 || s.CpuCores > 4096 || s.RamBytes < 0 || s.RamAvailableBytes < 0 {
		return nil
	}
	if s.CpuCores == 0 && s.RamBytes == 0 && !s.GpuAvailable {
		return nil
	}
	s.GpuName = sanitizeSpecText(s.GpuName, maxGPUNameLen)
	return s
}

func sanitizeSpecText(raw string, maxLen int) string {
	clean := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, raw)), " ")
	if len(clean) > maxLen {
		return strings.TrimSpace(clean[:maxLen])
	}
	return clean
}
