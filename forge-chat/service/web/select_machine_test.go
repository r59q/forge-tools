package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/r59q/forge-tools/forge-chat/service/web"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

const gpuWorkerID = "0123456789abcdef0123456789abcdef"

type fakeRouterAgent struct {
	mu           sync.Mutex
	hostCalls    int
	createdBody  map[string]any
	promptText   string
	deleted      bool
	stopped      bool
	authHeader   string
	subHeader    string
	replyContent string
	hostJSON     string
}

func (f *fakeRouterAgent) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/host":
			f.hostCalls++
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, f.hostJSON)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/agents":
			f.authHeader = r.Header.Get("Authorization")
			f.subHeader = r.Header.Get("X-Forge-Subscriber")
			_ = json.NewDecoder(r.Body).Decode(&f.createdBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"router-agent-1"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/agents/router-agent-1/messages":
			var msg struct {
				Text string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&msg)
			f.promptText = msg.Text
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/agents/router-agent-1/stream":
			w.Header().Set("Content-Type", "application/x-ndjson")
			line, _ := json.Marshal(map[string]any{
				"event": map[string]any{"kind": "result", "text": f.replyContent},
			})
			_, _ = w.Write(append(line, '\n'))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/agents/router-agent-1":
			f.deleted = true
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/agents/router-agent-1/stop":
			f.stopped = true
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	})
}

func dispatchTo(h http.Handler) web.MachineDispatch {
	return func(_ string, req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Result(), nil
	}
}

func TestHostSpecsProbesCachesAndFailsOpen(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/host" {
			http.NotFound(w, r)
			return
		}
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"specs":{"cpuCores":32,"ramBytes":"68719476736","ramAvailableBytes":"51539607552","gpuAvailable":true,"gpuName":"RTX 4090\n\t"}}`)
	}))
	defer srv.Close()

	target, _ := url.Parse(srv.URL)
	proxy := web.NewAgentProxy(target, forgeauth.StaticToken(upstreamToken), 0, 0)
	first := proxy.HostSpecs(t.Context(), "default")
	second := proxy.HostSpecs(t.Context(), "default")
	if calls != 1 {
		t.Fatalf("HostSpecs calls = %d, want 1 (cached)", calls)
	}
	if first == nil || second == nil || first.GetCpuCores() != 32 || first.GetRamAvailableBytes() != 51539607552 || !first.GetGpuAvailable() || first.GetGpuName() != "RTX 4090" {
		t.Fatalf("unexpected specs: %+v", first)
	}
	// Missing worker dispatch fails open with nil specs.
	if got := proxy.HostSpecs(t.Context(), gpuWorkerID); got != nil {
		t.Fatalf("offline worker specs = %+v, want nil", got)
	}
}

func TestSelectMachineAuthValidationAndSingleCandidateFastPath(t *testing.T) {
	fake := &fakeRouterAgent{hostJSON: `{"specs":{"cpuCores":8,"ramBytes":"17179869184","ramAvailableBytes":"12884901888"}}`}
	upstream := httptest.NewServer(fake.handler())
	defer upstream.Close()
	h, _ := handler(t, upstream.URL, delegated(t))

	singleBody := `{"prompt":"Fix tests","candidates":[{"machineId":"default","name":"Built-in","client":"codex","credentialSource":"environment","model":"gpt-5"}]}`
	checkResponse(t, h, request(http.MethodPost, "/v1/chat-machines/select", singleBody, ""), http.StatusUnauthorized)
	checkResponse(t, h, accessRequest(http.MethodPost, "/v1/chat-machines/select", singleBody, browserToken, "bad-proof"), http.StatusForbidden)
	checkResponse(t, h, request(http.MethodPost, "/v1/chat-machines/select?extra=1", singleBody, browserToken), http.StatusBadRequest)
	checkResponse(t, h, request(http.MethodPost, "/v1/chat-machines/select", `{"prompt":"","candidates":[]}`, browserToken), http.StatusBadRequest)

	body := checkResponse(t, h, request(http.MethodPost, "/v1/chat-machines/select", singleBody, browserToken), http.StatusOK)
	var decision struct {
		MachineID string `json:"machineId"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(body), &decision); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if decision.MachineID != "default" || fake.promptText != "" {
		t.Fatalf("single candidate should fast-path without LLM turn: %+v prompt=%q", decision, fake.promptText)
	}
}

func TestSelectMachinePrefersSubscriptionRouterInjectsSpecsAndCleansUp(t *testing.T) {
	defaultHost := &fakeRouterAgent{
		hostJSON: `{"specs":{"cpuCores":8,"ramBytes":"17179869184","ramAvailableBytes":"10737418240","gpuAvailable":false}}`,
	}
	gpuWorker := &fakeRouterAgent{
		hostJSON:     `{"specs":{"cpuCores":64,"ramBytes":"137438953472","ramAvailableBytes":"103079215104","gpuAvailable":true,"gpuName":"NVIDIA RTX 4090"}}`,
		replyContent: "```json\n{\"machineId\":\"" + gpuWorkerID + "\",\"reason\":\"CUDA training requires the RTX 4090 GPU.\"}\n```",
	}
	upstream := httptest.NewServer(defaultHost.handler())
	defer upstream.Close()

	var archived []string
	h, _ := handler(t, upstream.URL, delegated(t), func(p *web.AgentProxy) {
		p.Dispatch = dispatchTo(gpuWorker.handler())
		p.ArchiveAgent = func(_ context.Context, machineID, agentID string) {
			archived = append(archived, machineID+"/"+agentID)
		}
	})

	payload := map[string]any{
		"prompt":             "Train a CUDA PyTorch model",
		"repository":         "org/ml-trainer",
		"customInstructions": "Always pick GPU hosts for PyTorch.",
		"candidates": []map[string]any{
			{"machineId": "default", "name": "Built-in", "client": "codex", "credentialSource": "environment", "model": "gpt-5"},
			{"machineId": gpuWorkerID, "name": "GPU Box", "client": "codex", "credentialSource": "account", "model": "gpt-5"},
		},
	}
	raw, _ := json.Marshal(payload)

	// Without subscriber proof, routing on an account-backed subscription candidate is forbidden.
	checkResponse(t, h, request(http.MethodPost, "/v1/chat-machines/select", string(raw), browserToken), http.StatusForbidden)

	respBody := checkResponse(t, h, accessRequest(http.MethodPost, "/v1/chat-machines/select", string(raw), browserToken, aliceToken), http.StatusOK)
	var decision struct {
		MachineID string `json:"machineId"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(respBody), &decision); err != nil {
		t.Fatalf("decode decision: %v", err)
	}
	if decision.MachineID != gpuWorkerID || !strings.Contains(decision.Reason, "RTX 4090") {
		t.Fatalf("unexpected decision: %+v", decision)
	}

	// Router must have chosen gpuWorker (subscription/account) over defaultHost (API key).
	if defaultHost.createdBody != nil {
		t.Fatal("default host (API key) should not have been used to run router when subscription host was available")
	}
	if gpuWorker.subHeader != "alice" {
		t.Fatalf("router subscriber header = %q, want alice", gpuWorker.subHeader)
	}
	if ws, _ := gpuWorker.createdBody["workspace"].(map[string]any); ws["kind"] != "scratch" {
		t.Fatalf("router workspace = %v, want scratch", gpuWorker.createdBody["workspace"])
	}
	if pol, _ := gpuWorker.createdBody["policy"].(map[string]any); pol["mode"] != "read_only" {
		t.Fatalf("router policy = %v, want read_only", gpuWorker.createdBody["policy"])
	}
	for _, want := range []string{
		"8 CPU cores", "64 CPU cores", "NVIDIA RTX 4090", "No GPU",
		"billing: subscription", "billing: API key",
		"Always pick GPU hosts for PyTorch.", "org/ml-trainer", "Train a CUDA PyTorch model",
	} {
		if !strings.Contains(gpuWorker.promptText, want) {
			t.Errorf("pre-prompt missing %q:\n%s", want, gpuWorker.promptText)
		}
	}
	if !gpuWorker.stopped || len(archived) != 1 || archived[0] != gpuWorkerID+"/router-agent-1" {
		t.Fatalf("paired worker cleanup failed: stopped=%v archived=%v", gpuWorker.stopped, archived)
	}
}

func TestSelectMachineDeletesDefaultScratchAgentAndFallsBackOnInvalidReply(t *testing.T) {
	defaultHost := &fakeRouterAgent{
		hostJSON:     `{"specs":{"cpuCores":16,"ramBytes":"34359738368","ramAvailableBytes":"25769803776"}}`,
		replyContent: "I am unsure which machine to pick.",
	}
	worker := &fakeRouterAgent{
		hostJSON: `{"specs":{"cpuCores":4,"ramBytes":"8589934592","ramAvailableBytes":"4294967296"}}`,
	}
	upstream := httptest.NewServer(defaultHost.handler())
	defer upstream.Close()
	h, _ := handler(t, upstream.URL, func(p *web.AgentProxy) {
		p.Dispatch = dispatchTo(worker.handler())
	})

	body := bytes.NewBufferString(`{
		"prompt":"Run lint",
		"candidates":[
			{"machineId":"` + gpuWorkerID + `","name":"Small worker","client":"codex","credentialSource":"environment","model":"gpt-5"},
			{"machineId":"default","name":"Built-in","client":"codex","credentialSource":"saved","model":"gpt-5"}
		]
	}`)
	w := call(h, http.MethodPost, "/v1/chat-machines/select", body.String(), browserToken)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d %s", w.Code, w.Body)
	}
	if !defaultHost.deleted {
		t.Fatal("default scratch router agent was not deleted after turn")
	}
	var decision struct {
		MachineID string `json:"machineId"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &decision); err != nil {
		t.Fatal(err)
	}
	if decision.MachineID != "default" || !strings.Contains(decision.Reason, "Built-in") {
		t.Fatalf("unexpected fallback decision: %+v", decision)
	}
}
