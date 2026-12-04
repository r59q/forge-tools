package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDelegationConfiguration(t *testing.T) {
	dir := t.TempDir()
	write := func(name, value string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	operator := write("operator", "test-operator")
	key := write("delegate", "test-delegation")
	subscribers := write("subscribers", `{}`)
	env := map[string]string{
		"FORGE_CHAT_OPERATOR_TOKEN_FILE": operator, "FORGE_CHAT_DELEGATION_TOKEN_FILE": key,
		"FORGE_CHAT_SUBSCRIBERS_FILE": subscribers, "FORGE_CHAT_DATA_DIR": dir,
	}
	s, err := parse(nil, func(k string) string { return env[k] }, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.access.load(t.Context(), s.data)
	if err != nil || d.Operator == nil || d.Token == nil || d.Subscribers == nil {
		t.Fatal("configured credentials unavailable")
	}
	t.Cleanup(func() { _ = d.Subscribers.Close() })
	if keyOnly, err := (delegationFiles{}).load(t.Context(), ""); err != nil || keyOnly.Subscribers != nil {
		t.Fatal("key-only configurations should work without extra settings")
	}
	for _, files := range []delegationFiles{
		{operator: operator}, {subscribers: subscribers}, {operator: dir, delegation: key},
		{delegation: key, subscribers: write("invalid", "broken")}, {delegation: filepath.Join(dir, "absent")},
	} {
		if _, err := files.load(t.Context(), dir); err == nil {
			t.Fatal("incomplete delegation configuration accepted")
		}
	}
}
