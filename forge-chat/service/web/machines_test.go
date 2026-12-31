package web_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/api"
	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-chat/service/web"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const machinesPath = "/v1/machines"
const exchangePath = "/v1/machine-enrollments/exchange"

func machineHandler(t *testing.T, operator string) (http.Handler, *api.Machines, *machines.Registry) {
	t.Helper()
	r, err := machines.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	chat := forgeauth.StaticToken(browserToken)
	s := api.NewMachines(r, chat, forgeauth.StaticToken(operator), time.Second)
	rest, err := api.REST(t.Context(), api.NewMetadata(nil, chat, time.Second), s)
	if err != nil {
		t.Fatal(err)
	}
	return web.Handler(fstest.MapFS{}, rest, &web.AgentProxy{}, chat), s, r
}

func machineResponse(t *testing.T, h http.Handler, method, path, body, bearer string, result proto.Message) {
	t.Helper()
	w := call(h, method, path, body, bearer)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Location") != "" {
		t.Fatalf("%s returned %d or unsafe headers", method, w.Code)
	}
	if err := protojson.Unmarshal(w.Body.Bytes(), result); err != nil {
		t.Fatal("unexpected response fields")
	}
}

func machineError(t *testing.T, h http.Handler, r *http.Request, code int, secrets ...string) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != code || w.Header().Get("Location") != "" {
		t.Fatalf("%s returned %d or a redirect", r.Method, w.Code)
	}
	for _, secret := range secrets {
		if strings.Contains(w.Body.String(), secret) || strings.Contains(fmt.Sprint(w.Header()), secret) {
			t.Fatal("error disclosed a credential")
		}
	}
}

func TestMachineManagementAuthorization(t *testing.T) {
	h, svc, _ := machineHandler(t, operatorToken)
	create := `{"name":"Build worker"}`
	var first pb.MachineEnrollment
	machineResponse(t, h, "POST", machinesPath, create, operatorToken, &first)
	path := machinesPath + "/" + first.MachineId
	for _, route := range []struct{ method, path, body string }{
		{"POST", machinesPath, create}, {"GET", machinesPath, ""}, {"PUT", machinesPath + "/default", `{"name":"Local"}`},
		{"POST", path + "/retry", ""}, {"DELETE", path, ""},
	} {
		for _, bearer := range []string{"", browserToken, aliceToken, delegateToken, first.EnrollmentCode} {
			r := accessRequest(route.method, route.path, route.body, bearer, aliceToken)
			r.Header.Set("Grpc-Metadata-Authorization", "Bearer "+operatorToken)
			machineError(t, h, r, 401, first.EnrollmentCode, operatorToken)
		}
	}
	r := request("DELETE", path, "", operatorToken)
	r.Header.Set("Origin", "https://foreign.example")
	machineError(t, h, r, 403)

	for _, bearer := range []string{"", browserToken, aliceToken} {
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("authorization", "Bearer "+bearer, "x-forge-operator", "true"))
		_, createErr := svc.CreateMachine(ctx, &pb.CreateMachineRequest{Name: "other"})
		_, retryErr := svc.RetryMachineEnrollment(ctx, &pb.RetryMachineEnrollmentRequest{MachineId: first.MachineId})
		_, revokeErr := svc.RevokeMachine(ctx, &pb.RevokeMachineRequest{MachineId: first.MachineId})
		_, listErr := svc.ListMachines(ctx, &pb.ListMachinesRequest{})
		for _, err := range []error{createErr, retryErr, revokeErr, listErr} {
			if status.Code(err) != codes.Unauthenticated {
				t.Fatal("RPC accepted non-operator authority")
			}
		}
	}
	shared, _, _ := machineHandler(t, browserToken)
	machineError(t, shared, request("POST", machinesPath, create, browserToken), 401)
}

func TestMachineAPIExchangeAndRevocation(t *testing.T) {
	h, _, _ := machineHandler(t, operatorToken)
	var first, fresh pb.MachineEnrollment
	machineResponse(t, h, "POST", machinesPath, `{"name":"Build worker"}`, operatorToken, &first)
	path := machinesPath + "/" + first.MachineId
	machineResponse(t, h, "POST", path+"/retry", "", operatorToken, &fresh)
	if fresh.MachineId != first.MachineId || fresh.EnrollmentCode == first.EnrollmentCode || fresh.ExpiresAt == nil {
		t.Fatal("retry changed identity or failed to replace the enrollment")
	}
	body := func(code string) string {
		b, _ := json.Marshal(map[string]string{"enrollmentCode": code})
		return string(b)
	}
	exchange := func(code string) *http.Request { return request("POST", exchangePath, body(code), "") }
	machineError(t, h, exchange(first.EnrollmentCode), 401, first.EnrollmentCode)
	for _, bad := range []string{
		exchangePath + "?enrollmentCode=", "/v1/machine-enrollments/./exchange?code=", "/v1//machine-enrollments/exchange?code=",
	} {
		r := request("POST", bad+fresh.EnrollmentCode, "", "")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code < 400 || w.Header().Get("Location") != "" || strings.Contains(w.Body.String(), fresh.EnrollmentCode) {
			t.Fatal("exchange must reject secret URLs without redirecting or echoing them")
		}
	}
	var identity pb.ExchangeMachineEnrollmentResponse
	machineResponse(t, h, "POST", exchangePath, body(fresh.EnrollmentCode), "", &identity)
	if identity.MachineId != first.MachineId || identity.MachineToken == "" || identity.MachineToken == fresh.EnrollmentCode {
		t.Fatal("exchange failed to bind a distinct token")
	}
	machineError(t, h, exchange(fresh.EnrollmentCode), 401, fresh.EnrollmentCode, identity.MachineToken)
	machineError(t, h, request("DELETE", path, "", identity.MachineToken), 401, identity.MachineToken)
	checkList := func(state string) {
		t.Helper()
		var list pb.ListMachinesResponse
		machineResponse(t, h, "GET", machinesPath, "", operatorToken, &list)
		if len(list.Machines) != 1 || list.Machines[0].MachineId != first.MachineId ||
			list.Machines[0].Name != "Build worker" || list.Machines[0].State != state {
			t.Fatal("unexpected public machine listing")
		}
	}
	checkList("offline")
	machineResponse(t, h, "DELETE", path, "", operatorToken, &pb.RevokeMachineResponse{})
	checkList("revoked")
	machineError(t, h, request("POST", path+"/retry", "", operatorToken), 400)
}

func TestChatMachineDirectory(t *testing.T) {
	h, svc, registry := machineHandler(t, operatorToken)
	var empty pb.ListChatMachinesResponse
	machineResponse(t, h, "GET", "/v1/chat-machines", "", browserToken, &empty)
	if len(empty.Machines) != 0 {
		t.Fatalf("fresh directory included machines before setup: %v", empty.Machines)
	}
	var builtIn pb.Machine
	machineResponse(t, h, "PUT", machinesPath+"/default", `{"name":"Built-in server"}`, operatorToken, &builtIn)
	if builtIn.MachineId != "default" || builtIn.Name != "Built-in server" || builtIn.State != "configured" {
		t.Fatalf("unexpected built-in machine: %v", &builtIn)
	}
	var enrollment pb.MachineEnrollment
	machineResponse(t, h, "POST", machinesPath, `{"name":"Builder"}`, operatorToken, &enrollment)
	var identity pb.ExchangeMachineEnrollmentResponse
	machineResponse(t, h, "POST", exchangePath, fmt.Sprintf(`{"enrollmentCode":%q}`, enrollment.EnrollmentCode), "", &identity)
	for _, token := range []string{browserToken, operatorToken} {
		var list pb.ListChatMachinesResponse
		machineResponse(t, h, "GET", "/v1/chat-machines", "", token, &list)
		if len(list.Machines) != 2 || list.Machines[0].MachineId != "default" || list.Machines[0].Name != "Built-in server" ||
			list.Machines[0].State != "configured" ||
			list.Machines[1].MachineId != identity.MachineId || list.Machines[1].Name != "Builder" || list.Machines[1].State != "offline" {
			t.Fatalf("unexpected directory %v", list.Machines)
		}
	}
	conn, err := registry.Connect(t.Context(), identity.MachineId, identity.MachineToken)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var list pb.ListChatMachinesResponse
	machineResponse(t, h, "GET", "/v1/chat-machines", "", browserToken, &list)
	if len(list.Machines) != 2 || list.Machines[1].State != "connected" {
		t.Fatalf("missing live worker in directory: %v", list.Machines)
	}
	machineResponse(t, h, "DELETE", machinesPath+"/"+identity.MachineId, "", operatorToken, &pb.RevokeMachineResponse{})
	machineResponse(t, h, "GET", "/v1/chat-machines", "", browserToken, &list)
	if len(list.Machines) != 1 || list.Machines[0].MachineId != "default" {
		t.Fatalf("revoked worker still in directory: %v", list.Machines)
	}
	machineResponse(t, h, "DELETE", machinesPath+"/default", "", operatorToken, &pb.RevokeMachineResponse{})
	machineResponse(t, h, "GET", "/v1/chat-machines", "", browserToken, &list)
	if len(list.Machines) != 0 {
		t.Fatalf("disabled built-in machine still in directory: %v", list.Machines)
	}
	for _, token := range []string{"", aliceToken, identity.MachineToken} {
		r := accessRequest("GET", "/v1/chat-machines", "", token, aliceToken)
		r.Header.Set("Grpc-Metadata-Authorization", "Bearer "+operatorToken)
		machineError(t, h, r, 401, identity.MachineToken)
	}
	if _, err := svc.ListChatMachines(t.Context(), &pb.ListChatMachinesRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatal("unauthorized directory RPC")
	}
}
