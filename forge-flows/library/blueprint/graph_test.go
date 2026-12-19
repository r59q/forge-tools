package blueprint_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
)

func TestGraphOrderAndAncestors(t *testing.T) {
	bp, _ := loadFixture(t)

	order, err := bp.Order()
	if err != nil {
		t.Fatalf("Order() error: %v", err)
	}
	wantOrder := []string{
		"deploy-failure",
		"fix-sandbox",
		"investigate-and-fix",
		"open-fix-pr",
	}
	if !reflect.DeepEqual(order, wantOrder) {
		t.Fatalf("Order() = %v, want %v", order, wantOrder)
	}

	// Downstream prompt and PR nodes inherit the trigger node as an ancestor.
	promptAncestors := bp.Ancestors("investigate-and-fix")
	wantPromptAncestors := []string{"deploy-failure", "fix-sandbox"}
	if !reflect.DeepEqual(promptAncestors, wantPromptAncestors) {
		t.Fatalf("Ancestors(investigate-and-fix) = %v, want %v", promptAncestors, wantPromptAncestors)
	}

	prAncestors := bp.Ancestors("open-fix-pr")
	wantPRAncestors := []string{"deploy-failure", "fix-sandbox", "investigate-and-fix"}
	if !reflect.DeepEqual(prAncestors, wantPRAncestors) {
		t.Fatalf("Ancestors(open-fix-pr) = %v, want %v", prAncestors, wantPRAncestors)
	}

	if got := bp.Outgoing("deploy-failure"); len(got) != 1 || got[0].To.Node != "fix-sandbox" {
		t.Fatalf("Outgoing(deploy-failure) = %+v", got)
	}
}

func TestOrderRejectsCycle(t *testing.T) {
	bp := &blueprint.Blueprint{
		Version: blueprint.Version,
		ID:      "cycle",
		Nodes: []blueprint.Node{
			{ID: "a", Kind: blueprint.KindCustom, Custom: &blueprint.CustomConfig{Type: "script"}},
			{ID: "b", Kind: blueprint.KindCustom, Custom: &blueprint.CustomConfig{Type: "script"}},
		},
		Connections: []blueprint.Connection{
			{From: blueprint.Endpoint{Node: "a", Port: "out"}, To: blueprint.Endpoint{Node: "b", Port: "in"}},
			{From: blueprint.Endpoint{Node: "b", Port: "out"}, To: blueprint.Endpoint{Node: "a", Port: "in"}},
		},
	}

	if _, err := bp.Order(); !errors.Is(err, blueprint.ErrInvalid) {
		t.Fatalf("Order() = %v, want ErrInvalid", err)
	}
}
