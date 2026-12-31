package main

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

func TestMachineCheckoutLifecycle(t *testing.T) {
	grants := make(map[string][]string)
	var mu sync.Mutex
	var failed atomic.Bool
	snapshot := func() map[string][]string {
		mu.Lock()
		defer mu.Unlock()
		return maps.Clone(grants)
	}
	management := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/v1/machine-checkouts/")
		if !machines.ValidID(id) || id == machines.DefaultID || r.URL.RawQuery != "" ||
			r.Header.Get("Authorization") != "Bearer synthetic-operator" {
			t.Error("unexpected checkout management request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if failed.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodDelete {
			delete(grants, id)
			return
		}
		var request struct{ ConnectionIDs []string }
		if r.Method != http.MethodPut || json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("invalid grant request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		grants[id] = request.ConnectionIDs
		_, _ = w.Write([]byte(`{"proxyUrl":"https://proxy.example.test","token":"synthetic-fetch-credential"}`))
	}))
	defer management.Close()
	base, _ := url.Parse(management.URL)
	client, err := openCheckoutManagement(base, forgeauth.StaticToken("synthetic-operator"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	registry, err := machines.OpenWithCheckouts(ctx, t.TempDir(), client)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registry.Close() }()

	first, err := registry.Create(ctx, "One", "selected-a")
	if err != nil {
		t.Fatal(err)
	}
	second, err := registry.Create(ctx, "Two", "selected-b")
	if err != nil {
		t.Fatal(err)
	}
	unscoped, err := registry.Create(ctx, "Three")
	if err != nil {
		t.Fatal(err)
	}
	listed, err := registry.List(ctx)
	if err != nil || len(listed) != 3 ||
		!reflect.DeepEqual(listed[0].GetConnectionIds(), []string{"selected-a"}) ||
		!reflect.DeepEqual(listed[1].GetConnectionIds(), []string{"selected-b"}) ||
		len(listed[2].GetConnectionIds()) != 0 {
		t.Fatalf("listed checkout scopes = %v, %v", listed, err)
	}
	if ids, err := registry.CheckoutConnections(ctx, first.MachineId); err != nil || !reflect.DeepEqual(ids, []string{"selected-a"}) {
		t.Fatalf("first checkout scope = %v, %v", ids, err)
	}
	if ids, err := registry.CheckoutConnections(ctx, unscoped.MachineId); err != nil || len(ids) != 0 {
		t.Fatalf("unscoped checkout scope = %v, %v", ids, err)
	}
	if _, err := registry.ExchangeFor(ctx, first.EnrollmentCode, second.MachineId); !errors.Is(err, machines.ErrCredential) {
		t.Fatal("a code must belong to the requested machine")
	}
	failed.Store(true)
	if _, err := registry.Exchange(ctx, first.EnrollmentCode); !errors.Is(err, machines.ErrCheckout) {
		t.Fatal("provisioning must succeed before consuming the code")
	}
	failed.Store(false)
	access, err := registry.Exchange(ctx, first.EnrollmentCode)
	if err != nil || access.GetCheckoutProxyUrl() != "https://proxy.example.test" ||
		access.GetCheckoutToken() != "synthetic-fetch-credential" {
		t.Fatal("worker did not receive scoped access")
	}
	if _, err := registry.Exchange(ctx, second.EnrollmentCode); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(snapshot(), map[string][]string{first.MachineId: {"selected-a"}, second.MachineId: {"selected-b"}}) {
		t.Fatal("grant scope was widened or shared")
	}
	replacement, err := registry.Retry(ctx, first.MachineId)
	if err != nil || snapshot()[first.MachineId] != nil {
		t.Fatal("retry must withdraw the first grant")
	}
	if _, err := registry.Exchange(ctx, replacement.EnrollmentCode); err != nil ||
		!reflect.DeepEqual(snapshot()[first.MachineId], []string{"selected-a"}) {
		t.Fatal("retry must preserve the approved connection scope")
	}
	failed.Store(true)
	if err := registry.Revoke(ctx, first.MachineId); !errors.Is(err, machines.ErrCheckout) {
		t.Fatal("revocation must report a failed withdrawal")
	}
	failed.Store(false)
	if err := registry.Revoke(ctx, first.MachineId); err != nil ||
		!reflect.DeepEqual(snapshot(), map[string][]string{second.MachineId: {"selected-b"}}) {
		t.Fatal("revocation must withdraw only the intended machine")
	}
}

func TestManagementRepositoriesProjection(t *testing.T) {
	var body string
	var status int
	management := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/repositories" ||
			r.Header.Get("Authorization") != "Bearer synthetic-operator" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer management.Close()
	base, _ := url.Parse(management.URL)
	client, err := openCheckoutManagement(base, forgeauth.StaticToken("synthetic-operator"))
	if err != nil {
		t.Fatal(err)
	}

	status = http.StatusOK
	body = `{"configured":true,"repositories":[{"sourceId":"gh","path":"org/app","description":"secret-ignored"}]}`
	got, err := client.Repositories(t.Context())
	if err != nil || string(got) != `{"configured":true,"repositories":[{"sourceId":"gh","path":"org/app"}]}` {
		t.Fatalf("projected repositories = %s, %v", got, err)
	}

	body = `{"configured":true}`
	got, err = client.Repositories(t.Context())
	if err != nil || string(got) != `{"configured":true,"repositories":[]}` {
		t.Fatalf("empty repositories = %s, %v", got, err)
	}

	status = http.StatusServiceUnavailable
	body = ""
	if _, err := client.Repositories(t.Context()); !errors.Is(err, machines.ErrCheckout) {
		t.Fatalf("unavailable repositories err = %v", err)
	}
}
