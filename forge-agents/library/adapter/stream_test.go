package adapter_test

import (
	"testing"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/transcript"
)

func TestStreamUsageAccumulates(t *testing.T) {
	var s adapter.Stream
	if _, ok := s.Usage(); ok {
		t.Fatal("fresh stream reported usage")
	}
	s.AddUsage(transcript.Usage{InputTokens: 100, OutputTokens: 20, CachedTokens: 40, CostUSD: 0.01})
	s.AddUsage(transcript.Usage{InputTokens: 50, OutputTokens: 10, CachedTokens: 15, CostUSD: 0.02})
	got, ok := s.Usage()
	if !ok {
		t.Fatal("missing usage")
	}
	want := transcript.Usage{InputTokens: 150, OutputTokens: 30, CachedTokens: 55, CostUSD: 0.03}
	if got != want {
		t.Errorf("usage = %+v, want %+v", got, want)
	}
}
