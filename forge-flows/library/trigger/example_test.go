package trigger_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/trigger"
	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
)

func ExampleEvaluator_Evaluate() {
	ff := newGitHubFake("acme/app", "trunk")
	ff.defsJSON = `{"total_count":1,"workflows":[{"id":42,"name":"deploy","path":".github/workflows/deploy.yml","state":"active"}]}`
	ff.pipelinesByID["9001"] = `{"id":9001,"display_title":"release: v1.4.0","head_sha":"c0ffee123456","head_branch":"trunk","workflow_id":42,"status":"completed","conclusion":"failure","run_attempt":1,"html_url":"https://github.com/acme/app/actions/runs/9001"}`
	ff.jobsByPipeline["9001"] = `{"total_count":2,"jobs":[{"id":1,"run_id":9001,"name":"build","status":"completed","conclusion":"success"},{"id":2,"run_id":9001,"name":"deploy-prod","status":"completed","conclusion":"failure"}]}`
	ff.logsByJob["2"] = fakeLogResp{status: http.StatusOK, body: "helm upgrade failed: image pull backoff\n"}

	srv := httptest.NewServer(ff)
	defer srv.Close()

	eval, err := trigger.New(trigger.Options{
		Sources: trigger.StaticSources(trigger.Source{
			ID:      "gh-prod",
			Session: &forgeauth.Session{Kind: forgeauth.GitHub, BaseURL: srv.URL, Client: srv.Client()},
		}),
		TrustedSources: []trigger.TrustedSource{
			{ID: "ci-publisher", Connection: "gh-prod", Forge: forgeauth.GitHub},
		},
	})
	if err != nil {
		panic(err)
	}

	payload, _ := json.Marshal(trigger.PipelineEventData{PipelineID: "9001"})
	event := reactor.Event{
		ID:         "evt-deploy-fail-9001",
		Type:       trigger.EventPipelineCompleted,
		Origin:     reactor.OriginPublished,
		Source:     "ci-publisher",
		Connection: "gh-prod",
		Repository: "acme/app",
		Data:       payload,
	}

	res, err := eval.Evaluate(context.Background(), blueprint.TriggerConfig{
		Event: trigger.EventPipelineCompleted,
		Filter: blueprint.EventFilter{
			Repositories:      []string{"acme/*"},
			DefaultBranchOnly: true,
			Pipelines:         []string{"deploy"},
			Results:           []string{"failure"},
			Origins:           []string{string(reactor.OriginPublished)},
		},
		Collect: blueprint.TriggerCollect{JobsOverview: true, PipelineLogs: true},
	}, event)
	if err != nil {
		panic(err)
	}

	fmt.Printf("matched=%v repo=%s branch=%s default=%v commit=%s jobs=%d logs=%s\n",
		res.Matched, res.Context.Repository, res.Context.Branch, res.Context.DefaultBranch,
		res.Context.Commit, len(res.Context.Pipeline.Jobs), res.Evidence.LogsStatus)
	// Output:
	// matched=true repo=acme/app branch=trunk default=true commit=c0ffee123456 jobs=2 logs=complete
}

func ExampleEvaluator_Discover() {
	ff := newGitHubFake("acme/app", "trunk")
	ff.pipelinePages[1] = `{"total_count":1,"workflow_runs":[{"id":9002,"name":"deploy","head_sha":"beef4567","head_branch":"trunk","run_attempt":1,"status":"completed","conclusion":"failure"}]}`
	ff.jobsByPipeline["9002"] = `{"total_count":1,"jobs":[{"id":20,"run_id":9002,"name":"deploy-prod","status":"completed","conclusion":"failure"}]}`
	ff.logsByJob["20"] = fakeLogResp{status: http.StatusOK, body: "migration failed\n"}

	srv := httptest.NewServer(ff)
	defer srv.Close()

	eval, err := trigger.New(trigger.Options{
		Sources: trigger.StaticSources(trigger.Source{
			ID:      "gh-prod",
			Session: &forgeauth.Session{Kind: forgeauth.GitHub, BaseURL: srv.URL, Client: srv.Client()},
		}),
	})
	if err != nil {
		panic(err)
	}

	matches, err := eval.Discover(context.Background(), blueprint.TriggerConfig{
		Event: trigger.EventPipelineCompleted,
		Filter: blueprint.EventFilter{
			DefaultBranchOnly: true,
			Pipelines:         []string{"deploy"},
			Results:           []string{"failure"},
			Origins:           []string{string(reactor.OriginPoll)},
		},
		Collect: blueprint.TriggerCollect{JobsOverview: true, PipelineLogs: true},
	}, trigger.DiscoveryTarget{Connection: "gh-prod", Repository: "acme/app"})
	if err != nil {
		panic(err)
	}

	fmt.Printf("count=%d event_id=%s branch=%s default=%v\n",
		len(matches), matches[0].Identity.EventID, matches[0].Context.Branch, matches[0].Context.DefaultBranch)
	// Output:
	// count=1 event_id=forge-actions:gh-prod:acme/app:pipeline:9002:attempt:1 branch=trunk default=true
}
