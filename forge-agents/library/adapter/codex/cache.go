package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

const authFile = "auth.json"

type chatGPTAuth struct {
	Mode   string `json:"auth_mode"`
	Key    string `json:"OPENAI_API_KEY"`
	Tokens struct {
		ID      string `json:"id_token"`
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Account string `json:"account_id"`
	} `json:"tokens"`
}

func accountSecrets(home string) ([]string, error) {
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, credential.ErrStorage
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(authFile)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, credential.ErrStorage
	}
	f, err := root.Open(authFile)
	if err != nil {
		return nil, credential.ErrStorage
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	var auth chatGPTAuth
	if err != nil || json.Unmarshal(data, &auth) != nil || auth.Mode != "chatgpt" || auth.Key != "" ||
		auth.Tokens.Access == "" || auth.Tokens.Refresh == "" || auth.Tokens.ID == "" {
		return nil, credential.ErrUnavailable
	}
	return []string{auth.Tokens.Access, auth.Tokens.Refresh, auth.Tokens.ID, auth.Tokens.Account}, nil
}

func (p *Provider) checkAccount(ctx context.Context, home string) (credential.State, error) {
	_, err := accountSecrets(home)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return credential.Missing, nil
	case err != nil:
		return credential.Attention, credential.ErrUnavailable
	}
	if p.accountStatus(ctx, home) {
		return credential.Ready, nil
	}
	return credential.Attention, credential.ErrUnavailable
}

func (p *Provider) accountStatus(ctx context.Context, home string) bool {
	args := append(accountArgs(), "login", "status")
	exit, _, err := p.capture(ctx, home, args...)
	return err == nil && exit.Code == 0 && bytes.Contains(exit.Stderr, []byte("Logged in using ChatGPT"))
}
