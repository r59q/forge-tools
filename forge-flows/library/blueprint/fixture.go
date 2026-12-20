package blueprint

import (
	"embed"
	"fmt"
)

//go:embed testdata/deployment-failure-fix.yaml
var embeddedFixtures embed.FS

const deploymentFailureFixPath = "testdata/deployment-failure-fix.yaml"

// DeploymentFailureFixYAML returns the canonical YAML bytes for the reusable
// default-branch deployment failure autofix blueprint fixture.
func DeploymentFailureFixYAML() ([]byte, error) {
	raw, err := embeddedFixtures.ReadFile(deploymentFailureFixPath)
	if err != nil {
		return nil, fmt.Errorf("blueprint: read embedded deployment-failure-fix fixture: %w", err)
	}

	return raw, nil
}

// DeploymentFailureFix loads and validates a fresh copy of the reusable
// default-branch deployment failure autofix blueprint fixture.
func DeploymentFailureFix() (*Blueprint, error) {
	raw, err := DeploymentFailureFixYAML()
	if err != nil {
		return nil, err
	}

	return Parse(raw)
}
