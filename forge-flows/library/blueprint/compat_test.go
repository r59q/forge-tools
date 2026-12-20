package blueprint_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
)

func TestNodePositionRoundTripAndValidation(t *testing.T) {
	bp, _ := loadFixture(t)
	bp.Nodes[0].Position = &blueprint.Position{X: 40, Y: 120}
	bp.Nodes[1].Position = &blueprint.Position{X: 350, Y: 120}

	rawJSON, err := bp.JSON()
	if err != nil {
		t.Fatalf("encode JSON: %v", err)
	}

	fromJSON, err := blueprint.Parse(rawJSON)
	if err != nil {
		t.Fatalf("parse JSON with positions: %v", err)
	}
	if !reflect.DeepEqual(fromJSON, bp) {
		t.Fatalf("JSON position round-trip mismatch:\ngot:  %#v\nwant: %#v", fromJSON, bp)
	}

	rawYAML, err := bp.YAML()
	if err != nil {
		t.Fatalf("encode YAML: %v", err)
	}

	fromYAML, err := blueprint.Parse(rawYAML)
	if err != nil {
		t.Fatalf("parse YAML with positions: %v", err)
	}
	if !reflect.DeepEqual(fromYAML, bp) {
		t.Fatalf("YAML position round-trip mismatch:\ngot:  %#v\nwant: %#v", fromYAML, bp)
	}

	bp.Nodes[0].Position = &blueprint.Position{X: -1, Y: 10}
	bp.Nodes[1].Position = &blueprint.Position{X: 10, Y: -5}
	problems := bp.Problems()
	var gotPaths []string
	for _, p := range problems {
		gotPaths = append(gotPaths, p.Path)
	}

	wantPaths := []string{
		"nodes.deploy-failure.position.x",
		"nodes.fix-sandbox.position.y",
	}
	if !reflect.DeepEqual(gotPaths, wantPaths) {
		t.Fatalf("problem paths = %v, want %v", gotPaths, wantPaths)
	}
}

func TestSharedFrontendFixtureMatchesCanonicalYAML(t *testing.T) {
	want, _ := loadFixture(t)

	frontendFixturePath := filepath.Join("..", "..", "frontend", "test", "fixtures", "deployment-failure-fix.json")
	raw, err := os.ReadFile(frontendFixturePath)
	if err != nil {
		t.Fatalf("read frontend fixture: %v", err)
	}

	got, err := blueprint.Parse(raw)
	if err != nil {
		t.Fatalf("parse frontend fixture: %v", err)
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("frontend fixture does not match canonical YAML:\ngot:  %#v\nwant: %#v", got, want)
	}

	// Ensure no secrets or live run state slipped into the shared JSON fixture.
	lower := strings.ToLower(string(raw))
	for _, forbidden := range []string{"token", "password", "secret", "api_key", "bearer", "run_id", "session_id"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("frontend fixture should not contain %q", forbidden)
		}
	}
}

func TestEmbeddedDeploymentFailureFixMatchesCanonicalFixture(t *testing.T) {
	want, wantRaw := loadFixture(t)

	gotRaw, err := blueprint.DeploymentFailureFixYAML()
	if err != nil {
		t.Fatalf("DeploymentFailureFixYAML: %v", err)
	}
	if string(gotRaw) != string(wantRaw) {
		t.Fatalf("embedded YAML differs from testdata/deployment-failure-fix.yaml")
	}

	got, err := blueprint.DeploymentFailureFix()
	if err != nil {
		t.Fatalf("DeploymentFailureFix: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DeploymentFailureFix() mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}

	// Mutating one returned copy must not affect subsequent calls.
	got.Name = "mutated"
	fresh, err := blueprint.DeploymentFailureFix()
	if err != nil {
		t.Fatalf("second DeploymentFailureFix: %v", err)
	}
	if fresh.Name != want.Name {
		t.Fatalf("second call saw mutated name %q, want %q", fresh.Name, want.Name)
	}
}
