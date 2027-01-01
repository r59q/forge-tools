package contextmap_test

import (
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
)

func TestNodeIDURIRoundTripAllKinds(t *testing.T) {
	const repo = "github/r59q/forge-tools"
	const commit40 = "bf8732d252c7dcc9f824b13865623c46f8b22d72"
	const commit64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	tests := []struct {
		name    string
		id      contextmap.NodeID
		wantURI string
	}{
		{
			name:    "concept",
			id:      contextmap.NodeID{Kind: contextmap.KindConcept, Concept: "heading:billing refunds"},
			wantURI: "forge://concept/heading:billing%20refunds",
		},
		{
			name:    "repository",
			id:      contextmap.NodeID{Kind: contextmap.KindRepository, Repository: repo},
			wantURI: "forge://repository/github%2Fr59q%2Fforge-tools",
		},
		{
			name:    "folder",
			id:      contextmap.NodeID{Kind: contextmap.KindFolder, Repository: repo, Path: "docs/guides"},
			wantURI: "forge://folder/github%2Fr59q%2Fforge-tools/docs/guides",
		},
		{
			name:    "file with special characters",
			id:      contextmap.NodeID{Kind: contextmap.KindFile, Repository: repo, Path: "docs/guide (v2).md"},
			wantURI: "forge://file/github%2Fr59q%2Fforge-tools/docs/guide%20%28v2%29.md",
		},
		{
			name: "single line range",
			id: contextmap.NodeID{
				Kind: contextmap.KindLineRange, Repository: repo, Path: "docs/guide.md",
				Lines: contextmap.LineRange{Start: 10, End: 10},
			},
			wantURI: "forge://line-range/github%2Fr59q%2Fforge-tools/docs/guide.md#L10",
		},
		{
			name: "multi line range",
			id: contextmap.NodeID{
				Kind: contextmap.KindLineRange, Repository: repo, Path: "docs/guide.md",
				Lines: contextmap.LineRange{Start: 10, End: 25},
			},
			wantURI: "forge://line-range/github%2Fr59q%2Fforge-tools/docs/guide.md#L10-L25",
		},
		{
			name:    "branch with slash",
			id:      contextmap.NodeID{Kind: contextmap.KindBranch, Repository: repo, Ref: "feat/forge-linker"},
			wantURI: "forge://branch/github%2Fr59q%2Fforge-tools/feat%2Fforge-linker",
		},
		{
			name:    "tag",
			id:      contextmap.NodeID{Kind: contextmap.KindTag, Repository: repo, Ref: "v1.2.3"},
			wantURI: "forge://tag/github%2Fr59q%2Fforge-tools/v1.2.3",
		},
		{
			name:    "issue",
			id:      contextmap.NodeID{Kind: contextmap.KindIssue, Repository: repo, Ref: "338"},
			wantURI: "forge://issue/github%2Fr59q%2Fforge-tools/338",
		},
		{
			name:    "change",
			id:      contextmap.NodeID{Kind: contextmap.KindChange, Repository: repo, Ref: "42"},
			wantURI: "forge://change/github%2Fr59q%2Fforge-tools/42",
		},
		{
			name:    "commit short",
			id:      contextmap.NodeID{Kind: contextmap.KindCommit, Repository: repo, Ref: "bf8732d"},
			wantURI: "forge://commit/github%2Fr59q%2Fforge-tools/bf8732d",
		},
		{
			name:    "commit full sha1",
			id:      contextmap.NodeID{Kind: contextmap.KindCommit, Repository: repo, Ref: commit40},
			wantURI: "forge://commit/github%2Fr59q%2Fforge-tools/" + commit40,
		},
		{
			name: "symbol without lines",
			id: contextmap.NodeID{
				Kind: contextmap.KindSymbol, Repository: repo, Path: "store.go", Ref: "(*Store).Open",
			},
			wantURI: "forge://symbol/github%2Fr59q%2Fforge-tools/store.go#%28%2AStore%29.Open",
		},
		{
			name: "symbol with lines",
			id: contextmap.NodeID{
				Kind: contextmap.KindSymbol, Repository: repo, Path: "discovery.go",
				Lines: contextmap.LineRange{Start: 21, End: 56}, Ref: "DiscoverConcepts",
			},
			wantURI: "forge://symbol/github%2Fr59q%2Fforge-tools/discovery.go?lines=21-56#DiscoverConcepts",
		},
		{
			name:    "pipeline",
			id:      contextmap.NodeID{Kind: contextmap.KindPipeline, Repository: repo, Ref: "987654"},
			wantURI: "forge://pipeline/github%2Fr59q%2Fforge-tools/987654",
		},
		{
			name:    "evidence sha256",
			id:      contextmap.NodeID{Kind: contextmap.KindEvidence, Repository: repo, Ref: commit64 + "/unit-tests"},
			wantURI: "forge://evidence/github%2Fr59q%2Fforge-tools/" + commit64 + "/unit-tests",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.id.Validate(); err != nil {
				t.Fatalf("Validate() unexpected error: %v", err)
			}
			gotURI, err := tt.id.URI()
			if err != nil {
				t.Fatalf("URI() unexpected error: %v", err)
			}
			if gotURI != tt.wantURI {
				t.Fatalf("URI() = %q, want %q", gotURI, tt.wantURI)
			}
			if strings.ContainsAny(gotURI, "() \t\r\n") {
				t.Fatalf("URI() %q contains unsafe Markdown/whitespace characters", gotURI)
			}
			parsed, err := contextmap.ParseURI(gotURI)
			if err != nil {
				t.Fatalf("ParseURI(%q) unexpected error: %v", gotURI, err)
			}
			if parsed != tt.id {
				t.Fatalf("ParseURI(%q) = %+v, want %+v", gotURI, parsed, tt.id)
			}
		})
	}
}

func TestParseURIAcceptsExplicitEqualLineRange(t *testing.T) {
	id, err := contextmap.ParseURI("forge://line-range/repo/a.go#L7-L7")
	if err != nil {
		t.Fatalf("ParseURI error: %v", err)
	}
	want := contextmap.NodeID{
		Kind: contextmap.KindLineRange, Repository: "repo", Path: "a.go",
		Lines: contextmap.LineRange{Start: 7, End: 7},
	}
	if id != want {
		t.Fatalf("got %+v, want %+v", id, want)
	}
	sym, err := contextmap.ParseURI("forge://symbol/repo/a.go?lines=9#Foo")
	if err != nil {
		t.Fatalf("ParseURI symbol error: %v", err)
	}
	if sym.Lines != (contextmap.LineRange{Start: 9, End: 9}) {
		t.Fatalf("symbol lines = %+v, want 9-9", sym.Lines)
	}
}

func TestValidateRejectsInvalidTypedNodeIDs(t *testing.T) {
	const repo = "repo"
	tests := []struct {
		name string
		id   contextmap.NodeID
	}{
		{"repository with ref", contextmap.NodeID{Kind: contextmap.KindRepository, Repository: repo, Ref: "main"}},
		{"file with ref", contextmap.NodeID{Kind: contextmap.KindFile, Repository: repo, Path: "a.go", Ref: "x"}},
		{"concept with ref", contextmap.NodeID{Kind: contextmap.KindConcept, Concept: "c", Ref: "x"}},
		{"branch empty ref", contextmap.NodeID{Kind: contextmap.KindBranch, Repository: repo}},
		{"branch with path", contextmap.NodeID{Kind: contextmap.KindBranch, Repository: repo, Path: "a", Ref: "main"}},
		{"tag dot ref", contextmap.NodeID{Kind: contextmap.KindTag, Repository: repo, Ref: ".."}},
		{"issue zero", contextmap.NodeID{Kind: contextmap.KindIssue, Repository: repo, Ref: "0"}},
		{"issue leading zero", contextmap.NodeID{Kind: contextmap.KindIssue, Repository: repo, Ref: "01"}},
		{"issue non-numeric", contextmap.NodeID{Kind: contextmap.KindIssue, Repository: repo, Ref: "abc"}},
		{"change negative", contextmap.NodeID{Kind: contextmap.KindChange, Repository: repo, Ref: "-5"}},
		{"commit too short", contextmap.NodeID{Kind: contextmap.KindCommit, Repository: repo, Ref: "abc"}},
		{"commit uppercase", contextmap.NodeID{Kind: contextmap.KindCommit, Repository: repo, Ref: "ABCDEF1"}},
		{"commit non-hex", contextmap.NodeID{Kind: contextmap.KindCommit, Repository: repo, Ref: "123456g"}},
		{"symbol missing path", contextmap.NodeID{Kind: contextmap.KindSymbol, Repository: repo, Ref: "Foo"}},
		{"symbol missing ref", contextmap.NodeID{Kind: contextmap.KindSymbol, Repository: repo, Path: "a.go"}},
		{"symbol reversed lines", contextmap.NodeID{
			Kind: contextmap.KindSymbol, Repository: repo, Path: "a.go", Ref: "Foo",
			Lines: contextmap.LineRange{Start: 10, End: 5},
		}},
		{"pipeline whitespace", contextmap.NodeID{Kind: contextmap.KindPipeline, Repository: repo, Ref: "run 1"}},
		{"evidence missing slash", contextmap.NodeID{Kind: contextmap.KindEvidence, Repository: repo, Ref: "deadbeef"}},
		{"evidence bad commit", contextmap.NodeID{Kind: contextmap.KindEvidence, Repository: repo, Ref: "ZZZZ/report"}},
		{"evidence traversal", contextmap.NodeID{Kind: contextmap.KindEvidence, Repository: repo, Ref: "deadbeef/.."}},
		{"issue with lines", contextmap.NodeID{
			Kind: contextmap.KindIssue, Repository: repo, Ref: "1", Lines: contextmap.LineRange{Start: 1, End: 1},
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.id.Validate(); err == nil {
				t.Fatalf("Validate() accepted invalid ID %+v", tt.id)
			}
			if _, err := tt.id.URI(); err == nil {
				t.Fatalf("URI() accepted invalid ID %+v", tt.id)
			}
		})
	}
}

func TestParseURIRejectsMalformedURIs(t *testing.T) {
	bad := []string{
		"",
		"http://issue/repo/1",
		"FORGE://issue/repo/1",
		"forge://unknown/repo/1",
		"forge://user@issue/repo/1",
		"forge://issue:80/repo/1",
		"forge://issue/",
		"forge://issue/repo//1",
		"forge://concept/a/b",
		"forge://repository/a/b",
		"forge://file/repo",
		"forge://file/repo/a%2Fb",
		"forge://issue/repo/1?foo=bar",
		"forge://issue/repo/1?",
		"forge://issue/repo/1#frag",
		"forge://issue/repo/1#",
		"forge://line-range/repo/a.go",
		"forge://line-range/repo/a.go#10",
		"forge://line-range/repo/a.go#L10-L5",
		"forge://symbol/repo/a.go",
		"forge://symbol/repo/a.go?other=1#Foo",
		"forge://symbol/repo/a.go?#Foo",
		"forge://evidence/repo/deadbeef",
		"forge://issue/repo/%ZZ",
	}

	for _, raw := range bad {
		t.Run(raw, func(t *testing.T) {
			if id, err := contextmap.ParseURI(raw); err == nil {
				t.Fatalf("ParseURI(%q) accepted malformed URI as %+v", raw, id)
			}
		})
	}
}

func TestLinkReferencesAndOccurrenceValidation(t *testing.T) {
	repo := contextmap.Node{ID: contextmap.NodeID{Kind: contextmap.KindRepository, Repository: "acme/app"}}
	issue := contextmap.Node{ID: contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "acme/app", Ref: "42"}}
	file := contextmap.Node{ID: contextmap.NodeID{Kind: contextmap.KindFile, Repository: "acme/app", Path: "main.go"}}
	sym := contextmap.Node{ID: contextmap.NodeID{Kind: contextmap.KindSymbol, Repository: "acme/app", Path: "main.go", Ref: "Run"}}

	occ := contextmap.Occurrence{
		ByteStart:   10,
		ByteEnd:     13,
		StartLine:   2,
		StartColumn: 4,
		EndLine:     2,
		EndColumn:   7,
		Excerpt:     "See Run for details.",
	}
	links := []contextmap.Link{
		{Kind: contextmap.LinkContains, From: repo.ID, To: issue.ID},
		{Kind: contextmap.LinkContains, From: repo.ID, To: file.ID},
		{Kind: contextmap.LinkContains, From: file.ID, To: sym.ID},
		{Kind: contextmap.LinkReferences, From: issue.ID, To: sym.ID, Occurrence: occ},
		{Kind: contextmap.LinkReferences, From: issue.ID, To: file.ID, Occurrence: contextmap.Occurrence{Excerpt: "excerpt only"}},
	}

	graph, err := contextmap.NewGraph([]contextmap.Node{repo, issue, file, sym}, links)
	if err != nil {
		t.Fatalf("NewGraph failed: %v", err)
	}
	if len(graph.Links()) != len(links) || graph.Links()[3].Occurrence != occ {
		t.Fatalf("unexpected links: %+v", graph.Links())
	}

	badLinks := []contextmap.Link{
		{Kind: contextmap.LinkChanges, From: issue.ID, To: sym.ID, Occurrence: occ},
		{Kind: contextmap.LinkReferences, From: issue.ID, To: sym.ID, Occurrence: contextmap.Occurrence{ByteStart: 5, ByteEnd: 2, StartLine: 1, EndLine: 1}},
		{Kind: contextmap.LinkReferences, From: issue.ID, To: sym.ID, Occurrence: contextmap.Occurrence{ByteStart: 0, ByteEnd: 2, StartLine: 0, EndLine: 1}},
		{Kind: contextmap.LinkReferences, From: issue.ID, To: sym.ID, Occurrence: contextmap.Occurrence{ByteStart: 0, ByteEnd: 2, StartLine: 2, EndLine: 2, StartColumn: 5, EndColumn: 3}},
		{Kind: contextmap.LinkReferences, From: issue.ID, To: sym.ID, Occurrence: contextmap.Occurrence{Excerpt: strings.Repeat("x", contextmap.MaxExcerptBytes+1)}},
		{Kind: contextmap.LinkReferences, From: issue.ID, To: sym.ID, Occurrence: contextmap.Occurrence{Excerpt: "bad\x00byte"}},
	}
	for i, badLink := range badLinks {
		if err := badLink.Validate(); err == nil {
			t.Errorf("badLink %d unexpectedly validated", i)
		}
		if _, err := contextmap.NewGraph([]contextmap.Node{repo, issue, file, sym}, []contextmap.Link{badLink}); err == nil {
			t.Errorf("badLink %d unexpectedly accepted by NewGraph", i)
		}
	}
}
