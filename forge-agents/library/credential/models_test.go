package credential_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

type modelCapableProvider struct {
	provider
	calls  *atomic.Int32
	models func(context.Context, credential.Material) ([]credential.Model, error)
}

func (p modelCapableProvider) Models(ctx context.Context, m credential.Material) ([]credential.Model, error) {
	p.calls.Add(1)
	return p.models(ctx, m)
}

func TestListDiscoversCachesAndInvalidatesModels(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	mp := modelCapableProvider{
		calls: &calls,
		models: func(_ context.Context, m credential.Material) ([]credential.Model, error) {
			if fail.Load() {
				return nil, errors.New("temporary provider failure")
			}
			return []credential.Model{
				{ID: " -bad-flag", DisplayName: "Ignored"},
				{ID: "bad space", DisplayName: "Ignored"},
				{
					ID:            "gpt-6-astra",
					DisplayName:   "  GPT-6-Astra\t ",
					Description:   "Frontier\nmodel",
					Efforts:       []string{"low", "high", "low", "-bad"},
					DefaultEffort: "high",
				},
				{ID: "gpt-6-astra", DisplayName: "Duplicate"},
				{ID: "gpt-6.1-terra", DefaultEffort: "missing"},
			}, nil
		},
	}

	env := map[string]string{"A": good + "-env"}
	r, err := credential.Open(filepath.Join(t.TempDir(), "private"), map[string]credential.Client{
		"a": {KeyEnv: "A", Provider: mp, Account: true},
		"b": {KeyEnv: "B", Provider: provider{}},
	}, func(name string) string { return env[name] })
	if err != nil {
		t.Fatal(err)
	}
	ctx := credential.WithCaller(t.Context(), credential.Caller{Operator: true, Subscriber: "alice"})

	// Failed discovery keeps Ready state and does not cache empty results.
	fail.Store(true)
	list := r.List(ctx, nil)
	if list[0].State != credential.Ready || len(list[0].Models) != 0 || calls.Load() != 1 {
		t.Fatalf("fail-open status = %+v calls=%d", list[0], calls.Load())
	}

	// Next call retries, sanitizes models, and caches them.
	fail.Store(false)
	list = r.List(ctx, nil)
	want := []credential.Model{
		{
			ID:            "gpt-6-astra",
			DisplayName:   "GPT-6-Astra",
			Description:   "Frontier model",
			Efforts:       []string{"low", "high"},
			DefaultEffort: "high",
		},
		{
			ID:          "gpt-6.1-terra",
			DisplayName: "gpt-6.1-terra",
		},
	}
	if !slices.EqualFunc(list[0].Models, want, modelsEqual) || len(list[1].Models) != 0 || calls.Load() != 2 {
		t.Fatalf("discovered models = %+v calls=%d", list[0].Models, calls.Load())
	}

	// Cached hit avoids re-running provider.Models.
	list = r.List(ctx, nil)
	if !slices.EqualFunc(list[0].Models, want, modelsEqual) || calls.Load() != 2 {
		t.Fatalf("expected cached hit, calls=%d", calls.Load())
	}

	// Saving a new key invalidates the cache and probes again.
	if err := r.SaveKey(ctx, "a", good+"-saved"); err != nil {
		t.Fatal(err)
	}
	list = r.List(ctx, nil)
	if len(list[0].Models) != 2 || calls.Load() != 3 {
		t.Fatalf("expected re-probe after SaveKey, calls=%d", calls.Load())
	}

	// Account models are cached separately per subscriber and cleared on sign-out.
	if _, err := r.SignIn(ctx, "a", credential.Poll); err != nil {
		t.Fatal(err)
	}
	acct, err := r.ListScope(ctx, credential.Account)
	if err != nil || acct[0].State != credential.Ready || len(acct[0].Models) != 2 || calls.Load() != 4 {
		t.Fatalf("account models = %+v err=%v calls=%d", acct, err, calls.Load())
	}
	if _, err := r.SignIn(ctx, "a", credential.SignOut); err != nil {
		t.Fatal(err)
	}
	acct, err = r.ListScope(ctx, credential.Account)
	if err != nil || acct[0].State != credential.Missing || len(acct[0].Models) != 0 {
		t.Fatalf("signed-out account = %+v err=%v", acct, err)
	}
}

func TestAccountModelHomeIsolation(t *testing.T) {
	var seenHomes []string
	var calls atomic.Int32
	mp := modelCapableProvider{
		calls: &calls,
		models: func(_ context.Context, m credential.Material) ([]credential.Model, error) {
			seenHomes = append(seenHomes, m.Home)
			return []credential.Model{{ID: "m-" + filepath.Base(m.Home), DisplayName: "Model"}}, nil
		},
	}
	r, err := credential.Open(filepath.Join(t.TempDir(), "private"), map[string]credential.Client{
		"a": {KeyEnv: "A", Provider: mp, Account: true},
	}, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	alice := credential.WithCaller(t.Context(), credential.Caller{Operator: true, Subscriber: "alice"})
	bob := credential.WithCaller(t.Context(), credential.Caller{Operator: true, Subscriber: "bob"})
	for _, c := range []context.Context{alice, bob} {
		if _, err := r.SignIn(c, "a", credential.Poll); err != nil {
			t.Fatal(err)
		}
	}
	aList, err := r.ListScope(alice, credential.Account)
	if err != nil {
		t.Fatal(err)
	}
	bList, err := r.ListScope(bob, credential.Account)
	if err != nil {
		t.Fatal(err)
	}
	if len(aList[0].Models) != 1 || len(bList[0].Models) != 1 || aList[0].Models[0].ID == bList[0].Models[0].ID {
		t.Fatalf("account models leaked across subscribers: alice=%+v bob=%+v", aList[0].Models, bList[0].Models)
	}
	for _, home := range seenHomes {
		if _, err := os.Stat(home); err != nil {
			t.Fatalf("expected private home %q to exist: %v", home, err)
		}
	}
}

func modelsEqual(a, b credential.Model) bool {
	return a.ID == b.ID && a.DisplayName == b.DisplayName && a.Description == b.Description &&
		a.DefaultEffort == b.DefaultEffort && slices.Equal(a.Efforts, b.Efforts)
}
