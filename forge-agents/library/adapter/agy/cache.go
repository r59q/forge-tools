package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

const maxOAuthFileSize = 1 << 20

// jscpd:ignore-start - each adapter owns its own account credential verification rules.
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

// jscpd:ignore-end

func (p *Provider) accountStatus(ctx context.Context, home string) bool {
	exit, out, err := p.capture(ctx, home, "login", "--status")
	if err != nil || exit.Code != 0 {
		return false
	}
	return !bytes.Contains(out, []byte("Gemini API key")) && !bytes.Contains(exit.Stderr, []byte("Gemini API key"))
}

func prepareAccountHome(home string) ([]string, error) {
	root, err := openPrivateHome(home)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	if err := ensurePrivateSubdir(root, geminiDir); err != nil {
		return nil, err
	}
	if err := ensurePrivateSubdir(root, cliDataDir); err != nil {
		return nil, err
	}
	// Remove API-key provider settings so account turns never fall back to GEMINI_API_KEY.
	if err := root.Remove(cliSettingsPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, credential.ErrStorage
	}
	return accountSecretsFromRoot(root, true)
}

func removeHomeOAuth(home string) error {
	root, err := openPrivateHome(home)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return clearCachedOAuth(root)
}

func installStagedOAuth(stage, home string) error {
	srcRoot, err := openPrivateHome(stage)
	if err != nil {
		return err
	}
	defer func() { _ = srcRoot.Close() }()
	dstRoot, err := openPrivateHome(home)
	if err != nil {
		return err
	}
	defer func() { _ = dstRoot.Close() }()
	if err := ensurePrivateSubdir(dstRoot, geminiDir); err != nil {
		return err
	}
	if err := ensurePrivateSubdir(dstRoot, cliDataDir); err != nil {
		return err
	}
	if err := dstRoot.Remove(cliSettingsPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return credential.ErrStorage
	}
	copiedPrimary := false
	for _, name := range oauthTokenFileNames() {
		rel := cliDataDir + "/" + name
		data, err := readRootFile(srcRoot, rel, false)
		if errors.Is(err, os.ErrNotExist) {
			if rmErr := dstRoot.Remove(rel); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return credential.ErrStorage
			}
			continue
		}
		if err != nil {
			return err
		}
		if err := writePrivateFile(dstRoot, rel, data); err != nil {
			return err
		}
		if name != "antigravity-oauth-token-unified-session" {
			copiedPrimary = true
		}
	}
	if !copiedPrimary {
		return credential.ErrUnavailable
	}
	return nil
}

func accountSecrets(home string) ([]string, error) {
	root, err := openPrivateHome(home)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return accountSecretsFromRoot(root, true)
}

func stagedAccountSecrets(stage string) ([]string, error) {
	root, err := openPrivateHome(stage)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return accountSecretsFromRoot(root, false)
}

func accountSecretsFromRoot(root *os.Root, strictPerms bool) ([]string, error) {
	var secrets []string
	found := false
	for _, name := range []string{"antigravity-oauth-token", "antigravity-oauth-token-unified"} {
		data, err := readRootFile(root, cliDataDir+"/"+name, strictPerms)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		found = true
		extracted, err := extractOAuthSecrets(data)
		if err != nil {
			return nil, err
		}
		secrets = append(secrets, extracted...)
	}
	if !found {
		return nil, os.ErrNotExist
	}
	if len(secrets) == 0 {
		return nil, credential.ErrUnavailable
	}
	return secrets, nil
}

func readRootFile(root *os.Root, rel string, strictPerms bool) ([]byte, error) {
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxOAuthFileSize {
		return nil, credential.ErrStorage
	}
	if strictPerms && info.Mode().Perm()&privateMask != 0 {
		return nil, credential.ErrStorage
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, credential.ErrStorage
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxOAuthFileSize+1))
	if err != nil || len(data) > maxOAuthFileSize {
		return nil, credential.ErrStorage
	}
	return data, nil
}

func extractOAuthSecrets(data []byte) ([]string, error) {
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, credential.ErrUnavailable
	}
	var secrets []string
	collectTokenStrings(raw, &secrets)
	return secrets, nil
}

func collectTokenStrings(v any, out *[]string) {
	obj, ok := v.(map[string]any)
	if !ok {
		return
	}
	for k, val := range obj {
		switch typed := val.(type) {
		case string:
			if isSecretField(k) && typed != "" {
				*out = append(*out, typed)
			}
		case map[string]any:
			collectTokenStrings(typed, out)
		}
	}
}

func isSecretField(name string) bool {
	switch strings.ToLower(name) {
	case "access_token", "refresh_token", "id_token":
		return true
	default:
		return false
	}
}
