package prompt

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/workspace"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

// Stage implements stage.PromptStage by running prepared prompts through
// forge-agents inside a supplied sandbox workspace and waiting for the full
// agent tree to settle before verifying and returning a stage.FixResult.
type Stage struct {
	agents            AgentManager
	binder            SandboxBinder
	inspector         FixInspector
	defaultClient     string
	defaultModel      string
	defaultEffort     string
	defaultPolicyMode string
	policyAsk         bool
	allowedModels     []agent.Model
	credSource        credential.Source
	turnTimeout       time.Duration
	defaultTimeout    time.Duration
	pollInterval      time.Duration
	stopTimeout       time.Duration
	maxPromptBytes    int
	branchPrefix      string
	now               func() time.Time
	wait              func(ctx context.Context, d time.Duration) error
}

var _ stage.PromptStage = (*Stage)(nil)

// New constructs a prompt Stage from opts.
func New(opts Options) (*Stage, error) {
	if err := validateOptions(opts); err != nil {
		return nil, err
	}

	timeout := opts.DefaultTimeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	pollInterval := opts.PollInterval
	if pollInterval == 0 {
		pollInterval = DefaultPollInterval
	}
	stopTimeout := opts.StopTimeout
	if stopTimeout == 0 {
		stopTimeout = DefaultStopTimeout
	}
	maxPromptBytes := opts.MaxPromptBytes
	if maxPromptBytes == 0 {
		maxPromptBytes = DefaultMaxPromptBytes
	}
	branchPrefix := opts.BranchPrefix
	if branchPrefix == "" {
		branchPrefix = DefaultBranchPrefix
	}
	inspector := opts.Inspector
	if inspector == nil {
		inspector = NewLocalGitInspector(branchPrefix)
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	waitFn := opts.Wait
	if waitFn == nil {
		waitFn = defaultWait
	}

	return &Stage{
		agents:            opts.Agents,
		binder:            opts.Binder,
		inspector:         inspector,
		defaultClient:     opts.DefaultClient,
		defaultModel:      opts.DefaultModel,
		defaultEffort:     opts.DefaultEffort,
		defaultPolicyMode: opts.DefaultPolicyMode,
		policyAsk:         opts.PolicyAsk,
		allowedModels:     slices.Clone(opts.AllowedModels),
		credSource:        opts.CredentialSource,
		turnTimeout:       opts.TurnTimeout,
		defaultTimeout:    timeout,
		pollInterval:      pollInterval,
		stopTimeout:       stopTimeout,
		maxPromptBytes:    maxPromptBytes,
		branchPrefix:      branchPrefix,
		now:               nowFn,
		wait:              waitFn,
	}, nil
}

// Execute starts the root agent for req, waits for the entire agent tree
// (including input waits, child sessions and automatic parent continuation) to
// finish, verifies the resulting workspace fix, and returns the FixResult.
func (s *Stage) Execute(ctx context.Context, req stage.PromptRequest) (stage.FixResult, error) {
	exec, err := s.Start(ctx, req)
	if err != nil {
		return stage.FixResult{}, err
	}

	return exec.Wait(ctx)
}

// Start validates req, binds the sandbox workspace, creates the root agent in
// forge-agents, sends the rendered prompt with untrusted trigger evidence, and
// returns an Execution handle that tracks the whole agent tree.
func (s *Stage) Start(ctx context.Context, req stage.PromptRequest) (*Execution, error) {
	if err := ctx.Err(); err != nil {
		return nil, classifyContextErr(err, "before starting agent")
	}

	spec, err := s.validateRequest(req)
	if err != nil {
		return nil, err
	}

	binding, err := s.resolveBinding(ctx, req, spec)
	if err != nil {
		return nil, err
	}

	rendered, err := RenderPrompt(req, s.maxPromptBytes)
	if err != nil {
		return nil, err
	}

	root, err := binding.Agents.Create(ctx, agent.Spec{
		Source:        s.credSource,
		Client:        spec.client,
		Model:         spec.model,
		Effort:        spec.effort,
		Workspace:     binding.Workspace,
		Policy:        spec.policy,
		Limits:        agent.Limits{TurnTimeout: s.turnTimeout},
		AllowedModels: spec.allowedModels,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: create root agent: %w", ErrAgentFailed, err)
	}

	if _, err := binding.Agents.Send(ctx, root.ID, rendered); err != nil {
		s.stopTree(ctx, binding.Agents, root.ID)
		return nil, fmt.Errorf("%w: send prompt to root agent %q: %w", ErrAgentFailed, root.ID, err)
	}

	var deadline time.Time
	if spec.timeout > 0 {
		deadline = s.now().Add(spec.timeout)
	}

	return &Execution{
		stage:            s,
		req:              req,
		binding:          binding,
		rootID:           root.ID,
		baseCommit:       spec.baseCommit,
		waitForSubagents: spec.waitForSubagents,
		deadline:         deadline,
	}, nil
}

func (s *Stage) resolveBinding(ctx context.Context, req stage.PromptRequest, spec resolvedSpec) (Binding, error) {
	var binding Binding
	if s.binder != nil {
		var err error
		binding, err = s.binder.Bind(ctx, req)
		if err != nil {
			return Binding{}, fmt.Errorf("prompt: bind sandbox %q: %w", req.Sandbox.ID, err)
		}
	} else {
		binding.Agents = s.agents
	}

	if binding.Agents == nil {
		return Binding{}, fmt.Errorf("%w: sandbox binding did not supply an AgentManager", ErrInvalid)
	}
	if binding.Workspace == (workspace.Spec{}) {
		binding.Workspace = workspace.Spec{
			Kind: workspace.KindPath,
			Path: spec.workDir,
		}
	}
	if binding.Inspector == nil {
		binding.Inspector = s.inspector
	}

	return binding, nil
}

func (s *Stage) stopTree(ctx context.Context, agents AgentManager, rootID string) {
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.stopTimeout)
	defer cancel()
	_, _ = agents.Stop(stopCtx, rootID)
}

func defaultWait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func classifyContextErr(err error, detail string) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w (%s)", ErrTimeout, context.DeadlineExceeded, detail)
	}
	return fmt.Errorf("%w: %w (%s)", ErrCancelled, context.Canceled, detail)
}
