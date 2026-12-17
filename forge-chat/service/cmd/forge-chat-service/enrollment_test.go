package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/api"
	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/store"
	"github.com/r59q/forge-tools/forge-chat/service/web"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"google.golang.org/protobuf/encoding/protojson"
)

const chat = "fixture-chat"

func fixtureFile(t *testing.T, name, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(contents), 0o400); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEnrollmentWithoutLegacyFile(t *testing.T) {
	files := delegationFiles{delegation: fixtureFile(t, "delegate", "fixture-delegate")}
	dir := t.TempDir()
	d, err := files.load(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Subscribers.Close() }()
	if _, _, err := d.Subscribers.Issue(t.Context(), "first"); err != nil {
		t.Fatal(err)
	}
}

func TestSubscriberProofConsumersShareLiveRegistry(t *testing.T) {
	const legacy = "fixture-existing-proof"
	mapping := fmt.Sprintf(`{"Legacy_1":"%X"}`, sha256.Sum256([]byte(legacy)))
	files := delegationFiles{
		operator:    fixtureFile(t, "operator", "fixture-operator"),
		delegation:  fixtureFile(t, "delegate", "fixture-delegate"),
		subscribers: fixtureFile(t, "legacy.json", mapping),
	}
	dir := t.TempDir()
	data, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = data.Close() }()
	d, err := files.load(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Subscribers.Close() }()

	handler, subjects := proofHandler(t, data, d)

	invite, _, err := d.Subscribers.Issue(t.Context(), "New-2")
	if err != nil {
		t.Fatal(err)
	}
	token, err := d.Subscribers.Redeem(t.Context(), invite)
	if err != nil {
		t.Fatal(err)
	}
	directID, directToken, err := d.Subscribers.Enroll(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	for proof, want := range map[string]string{legacy: "Legacy_1", token: "New-2", directToken: directID} {
		checkForwardedSubject(t, handler, subjects, proof, want)
	}
	contents, err := os.ReadFile(files.subscribers)
	if err != nil || string(contents) != mapping {
		t.Fatal("enrollment changed the legacy file")
	}
	checkMetadataListing(t, handler, chat)
}

func proofHandler(t *testing.T, data *store.Store, d web.Delegation) (http.Handler, <-chan string) {
	t.Helper()
	subjects := make(chan string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-delegate" || r.Header.Get("X-Forge-Subscriber-Token") != "" {
			t.Error("unexpected credentials on Agents hop")
		}
		subjects <- r.Header.Get("X-Forge-Subscriber")
		if r.URL.Path == "/v1/clients/codex/sign-in" {
			_, _ = io.WriteString(w, `{"phase":"completed"}`)
		} else {
			_, _ = io.WriteString(w, `{"id":"chat"}`)
		}
	}))
	t.Cleanup(upstream.Close)
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := web.NewAgentProxy(target, forgeauth.StaticToken("fixture-agents"), time.Second, time.Second)
	proxy.Delegation = d
	bearer := forgeauth.StaticToken(chat)
	metadata, err := api.NewMetadata(data, bearer, time.Second).REST(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return web.Handler(fstest.MapFS{}, metadata, proxy, bearer), subjects
}

func checkForwardedSubject(t *testing.T, handler http.Handler, subjects <-chan string, proof, want string) {
	t.Helper()
	for _, route := range []struct{ method, path, body, bearer string }{
		{"GET", "/v1/clients/codex/sign-in", "", "fixture-operator"},
		{"POST", "/v1/agents", `{"client":"codex","credentialSource":"account"}`, chat},
	} {
		r := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
		r.Header.Set("Authorization", "Bearer "+route.bearer)
		r.Header.Set("X-Forge-Subscriber-Token", proof)
		r.Header.Set("X-Forge-Subscriber", "forged")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s returned %d", route.path, w.Code)
		}
		select {
		case got := <-subjects:
			if got != want {
				t.Fatalf("wrong subscriber on %s", route.path)
			}
		default:
			t.Fatalf("%s did not reach Agents", route.path)
		}
	}
}

func checkMetadataListing(t *testing.T, handler http.Handler, bearer string) {
	t.Helper()
	patch := httptest.NewRequest("PATCH", "/v1/chat-metadata/chat", strings.NewReader(`{"archived":true}`))
	patch.Header.Set("Authorization", "Bearer "+bearer)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, patch)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch metadata returned %d", rec.Code)
	}
	list := httptest.NewRequest("GET", "/v1/chat-metadata", nil)
	list.Header.Set("Authorization", "Bearer "+bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, list)
	var result pb.ListChatMetadataResponse
	if rec.Code != http.StatusOK || protojson.Unmarshal(rec.Body.Bytes(), &result) != nil ||
		len(result.GetChats()) != 1 || result.GetChats()[0].GetId() != "chat" {
		t.Fatal("expected only chat metadata in the listing")
	}
}
