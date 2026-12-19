package runner

import (
	"context"
	"fmt"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

func (r *Runner) invokeStage(ctx context.Context, rs *runState, nodeID string) (stage.PortValue, error) {
	stageCtx, stageCancel := context.WithCancel(ctx)
	cancelID, alreadyCancelled := rs.registerCancel(stageCancel)
	defer func() {
		rs.unregisterCancel(cancelID)
		stageCancel()
	}()

	if alreadyCancelled {
		return stage.PortValue{}, context.Canceled
	}
	if err := stageCtx.Err(); err != nil {
		return stage.PortValue{}, err
	}

	node := rs.plan.nodes[nodeID]
	switch node.Kind {
	case blueprint.KindTrigger:
		return r.invokeTrigger(stageCtx, rs, node)
	case blueprint.KindSandbox:
		return r.invokeSandbox(stageCtx, rs, node)
	case blueprint.KindPrompt:
		return r.invokePrompt(stageCtx, rs, node)
	case blueprint.KindCreatePR:
		return r.invokeCreatePR(stageCtx, rs, node)
	default:
		return stage.PortValue{}, fmt.Errorf("%w: unsupported stage kind %q", ErrUnsupported, node.Kind)
	}
}

func (r *Runner) invokeTrigger(ctx context.Context, rs *runState, node blueprint.Node) (stage.PortValue, error) {
	out, err := r.handlers.Trigger.Resolve(ctx, buildTriggerRequest(rs, node))
	if err != nil {
		return stage.PortValue{}, err
	}

	pv := stage.PortValue{Kind: blueprint.PortKindTrigger, Trigger: &out}
	return pv, pv.Validate()
}

func (r *Runner) invokeSandbox(ctx context.Context, rs *runState, node blueprint.Node) (stage.PortValue, error) {
	out, err := r.handlers.Sandbox.Prepare(ctx, buildSandboxRequest(rs, node))
	if err != nil {
		return stage.PortValue{}, err
	}

	pv := stage.PortValue{Kind: blueprint.PortKindSandbox, Sandbox: &out}
	return pv, pv.Validate()
}

func (r *Runner) invokePrompt(ctx context.Context, rs *runState, node blueprint.Node) (stage.PortValue, error) {
	out, err := r.handlers.Prompt.Execute(ctx, buildPromptRequest(rs, node))
	if err != nil {
		return stage.PortValue{}, err
	}

	pv := stage.PortValue{Kind: blueprint.PortKindFix, Fix: &out}
	return pv, pv.Validate()
}

func (r *Runner) invokeCreatePR(ctx context.Context, rs *runState, node blueprint.Node) (stage.PortValue, error) {
	out, err := r.handlers.CreatePR.Create(ctx, buildCreatePRRequest(rs, node))
	if err != nil {
		return stage.PortValue{}, err
	}

	pv := stage.PortValue{Kind: blueprint.PortKindProposal, Proposal: &out}
	return pv, pv.Validate()
}

func buildTriggerRequest(rs *runState, node blueprint.Node) stage.TriggerRequest {
	return stage.TriggerRequest{
		Run:    rs.run,
		NodeID: node.ID,
		Config: cloneTriggerConfig(*node.Trigger),
		Event:  cloneTriggerContext(rs.event),
	}
}

func buildSandboxRequest(rs *runState, node blueprint.Node) stage.SandboxRequest {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	conn := rs.plan.incomingByP[node.ID][blueprint.PortTrigger]
	trig := cloneTriggerContext(*rs.stages[conn.From.Node].output.Trigger)

	return stage.SandboxRequest{
		Run:      rs.run,
		NodeID:   node.ID,
		Config:   cloneSandboxConfig(*node.Sandbox),
		Trigger:  trig,
		Evidence: stage.InheritEvidence(&trig),
	}
}

func buildPromptRequest(rs *runState, node blueprint.Node) stage.PromptRequest {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	cfg := clonePromptConfig(*node.Prompt)
	sbxConn := rs.plan.incomingByP[node.ID][blueprint.PortSandbox]
	sbx := cloneSandboxRef(*rs.stages[sbxConn.From.Node].output.Sandbox)

	var trig *stage.TriggerContext
	if trigConn, explicit := rs.plan.incomingByP[node.ID][blueprint.PortTrigger]; explicit {
		trig = cloneTriggerContextPtr(rs.stages[trigConn.From.Node].output.Trigger)
	} else if cfg.InheritsTriggerContext() {
		trig = cloneTriggerContextPtr(rs.stages[rs.plan.triggerID].output.Trigger)
	}

	return stage.PromptRequest{
		Run:      rs.run,
		NodeID:   node.ID,
		Config:   cfg,
		Sandbox:  sbx,
		Trigger:  trig,
		Evidence: stage.InheritEvidence(trig),
	}
}

func buildCreatePRRequest(rs *runState, node blueprint.Node) stage.CreatePRRequest {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	fixConn := rs.plan.incomingByP[node.ID][blueprint.PortFix]
	fix := cloneFixResult(*rs.stages[fixConn.From.Node].output.Fix)

	var trig *stage.TriggerContext
	if trigConn, explicit := rs.plan.incomingByP[node.ID][blueprint.PortTrigger]; explicit {
		trig = cloneTriggerContextPtr(rs.stages[trigConn.From.Node].output.Trigger)
	} else {
		trig = cloneTriggerContextPtr(rs.stages[rs.plan.triggerID].output.Trigger)
	}

	return stage.CreatePRRequest{
		Run:      rs.run,
		NodeID:   node.ID,
		Config:   *node.CreatePR,
		Fix:      fix,
		Trigger:  trig,
		Evidence: stage.InheritEvidence(trig, fix.Evidence),
	}
}
