package api_test

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/api"
	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestMachineListAttachesSpecsOnlyForReachableHosts(t *testing.T) {
	dir := t.TempDir()
	registry, err := machines.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.Close() })

	if _, err := registry.EnableDefault(t.Context(), "Built-in"); err != nil {
		t.Fatal(err)
	}
	waiting, err := registry.Create(t.Context(), "Waiting worker")
	if err != nil {
		t.Fatal(err)
	}
	online, err := registry.Create(t.Context(), "GPU worker")
	if err != nil {
		t.Fatal(err)
	}
	exchanged, err := registry.Exchange(t.Context(), online.GetEnrollmentCode())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := registry.Connect(t.Context(), online.GetMachineId(), exchanged.GetMachineToken())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)

	var mu sync.Mutex
	probed := map[string]int{}
	specsByID := map[string]*pb.MachineSpecs{
		machines.DefaultID: {
			CpuCores:          16,
			RamBytes:          32 << 30,
			RamAvailableBytes: 24 << 30,
			GpuAvailable:      false,
		},
		online.GetMachineId(): {
			CpuCores:          64,
			RamBytes:          128 << 30,
			RamAvailableBytes: 96 << 30,
			GpuAvailable:      true,
			GpuName:           "NVIDIA RTX 4090",
		},
	}

	chatCred := forgeauth.StaticToken(testChatToken)
	opCred := forgeauth.StaticToken(testOperatorToken)
	svc := api.NewMachines(
		registry, chatCred, opCred, 5*time.Second,
		api.WithMachineSpecs(func(_ context.Context, id string) *pb.MachineSpecs {
			mu.Lock()
			probed[id]++
			mu.Unlock()
			return specsByID[id]
		}),
	)
	rest, err := api.REST(t.Context(), api.NewMetadata(nil, chatCred, 5*time.Second), svc)
	if err != nil {
		t.Fatal(err)
	}

	w := doREST(rest, http.MethodGet, "/v1/machines", "", testOperatorToken, "", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /v1/machines = %d %s", w.Code, w.Body)
	}
	var opList pb.ListMachinesResponse
	if err := protojson.Unmarshal(w.Body.Bytes(), &opList); err != nil {
		t.Fatalf("unmarshal operator list: %v", err)
	}
	byID := map[string]*pb.Machine{}
	for _, m := range opList.GetMachines() {
		byID[m.GetMachineId()] = m
	}
	if byID[machines.DefaultID].GetSpecs().GetCpuCores() != 16 {
		t.Fatalf("default specs missing: %+v", byID[machines.DefaultID])
	}
	gpu := byID[online.GetMachineId()].GetSpecs()
	if !gpu.GetGpuAvailable() || gpu.GetGpuName() != "NVIDIA RTX 4090" || gpu.GetRamAvailableBytes() != 96<<30 {
		t.Fatalf("online worker specs mismatch: %+v", gpu)
	}
	if byID[waiting.GetMachineId()].GetSpecs() != nil {
		t.Fatalf("waiting worker should not have specs: %+v", byID[waiting.GetMachineId()])
	}
	if probed[waiting.GetMachineId()] != 0 {
		t.Fatalf("waiting worker was unexpectedly probed %d times", probed[waiting.GetMachineId()])
	}

	w = doREST(rest, http.MethodGet, "/v1/chat-machines", "", testChatToken, "", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /v1/chat-machines = %d %s", w.Code, w.Body)
	}
	var chatList pb.ListChatMachinesResponse
	if err := protojson.Unmarshal(w.Body.Bytes(), &chatList); err != nil {
		t.Fatalf("unmarshal chat list: %v", err)
	}
	if len(chatList.GetMachines()) != 2 {
		t.Fatalf("chat machines count = %d, want 2", len(chatList.GetMachines()))
	}
	for _, m := range chatList.GetMachines() {
		if m.GetSpecs().GetCpuCores() == 0 {
			t.Fatalf("chat machine %s missing specs", m.GetMachineId())
		}
	}
}
