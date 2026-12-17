package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/github"
	"github.com/r59q/forge-tools/forge-users/library/oidc"
	"github.com/r59q/forge-tools/forge-users/library/users"
)

const (
	maxSecretFileBytes = 64 << 10
	maxConfigFileBytes = 1 << 20
)

type oidcProviderFileEntry struct {
	ID               string   `json:"id"`
	DisplayName      string   `json:"displayName"`
	Issuer           string   `json:"issuer"`
	ClientID         string   `json:"clientId"`
	ClientSecretFile string   `json:"clientSecretFile"`
	ClientSecretEnv  string   `json:"clientSecretEnv"`
	Scopes           []string `json:"scopes"`
	ClientAuthMethod string   `json:"clientAuthMethod"`
}

func buildProviders(s settings, getenv func(string) string, now func() time.Time) ([]users.Provider, error) {
	var providers []users.Provider

	if s.oidc.anySet() {
		p, err := buildSingleOIDC(s.oidc, s.allowInsecureLoopbackHTTP, getenv, now)
		if err != nil {
			return nil, err
		}
		providers = append(providers, p)
	}

	if s.oidcProvidersFile != "" {
		extra, err := buildOIDCProvidersFromFile(s.oidcProvidersFile, s.allowInsecureLoopbackHTTP, getenv, now)
		if err != nil {
			return nil, err
		}
		providers = append(providers, extra...)
	}

	if s.github.anySet() {
		p, err := buildGitHubProvider(s.github, s.allowInsecureLoopbackHTTP, getenv)
		if err != nil {
			return nil, err
		}
		providers = append(providers, p)
	}

	return providers, nil
}

func buildSingleOIDC(
	o oidcFlagSettings,
	allowLoopback bool,
	getenv func(string) string,
	now func() time.Time,
) (*oidc.Provider, error) {
	id := o.id
	if id == "" {
		id = defaultOIDCProviderID
	}

	secret, err := resolveOptionalSecret(getenv, "oidc client secret", o.clientSecretFile, o.clientSecretEnv, defaultOIDCClientSecretEnv)
	if err != nil {
		return nil, err
	}

	return oidc.New(oidc.Config{
		ID:                        id,
		DisplayName:               o.displayName,
		Issuer:                    o.issuer,
		ClientID:                  o.clientID,
		ClientSecret:              secret,
		ClientAuthMethod:          oidc.ClientAuthMethod(o.clientAuthMethod),
		Scopes:                    parseScopesList(o.scopes),
		AllowInsecureLoopbackHTTP: allowLoopback,
		Now:                       now,
	})
}

func buildOIDCProvidersFromFile(
	path string,
	allowLoopback bool,
	getenv func(string) string,
	now func() time.Time,
) ([]users.Provider, error) {
	data, err := readBoundedFile(path, maxConfigFileBytes)
	if err != nil {
		return nil, errors.New("cannot read OIDC providers file")
	}

	var entries []oidcProviderFileEntry
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&entries); err != nil {
		return nil, errors.New("invalid OIDC providers JSON")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("invalid OIDC providers JSON")
	}

	out := make([]users.Provider, 0, len(entries))
	for i, e := range entries {
		if e.ClientSecretFile != "" && e.ClientSecretEnv != "" {
			return nil, fmt.Errorf("oidc provider entry %d: choose one client secret source", i)
		}
		secret, err := resolveOptionalSecret(getenv, "oidc client secret", e.ClientSecretFile, e.ClientSecretEnv, "")
		if err != nil {
			return nil, fmt.Errorf("oidc provider entry %d: %w", i, err)
		}
		p, err := oidc.New(oidc.Config{
			ID:                        e.ID,
			DisplayName:               e.DisplayName,
			Issuer:                    e.Issuer,
			ClientID:                  e.ClientID,
			ClientSecret:              secret,
			ClientAuthMethod:          oidc.ClientAuthMethod(e.ClientAuthMethod),
			Scopes:                    e.Scopes,
			AllowInsecureLoopbackHTTP: allowLoopback,
			Now:                       now,
		})
		if err != nil {
			return nil, fmt.Errorf("oidc provider entry %d: invalid configuration", i)
		}
		out = append(out, p)
	}
	return out, nil
}

func buildGitHubProvider(g githubFlagSettings, allowLoopback bool, getenv func(string) string) (*github.Provider, error) {
	secret, err := resolveRequiredSecret(
		getenv,
		"github client secret",
		g.clientSecretFile,
		g.clientSecretEnv,
		defaultGitHubClientSecretEnv,
	)
	if err != nil {
		return nil, err
	}

	return github.New(github.Config{
		ID:                        g.id,
		DisplayName:               g.displayName,
		ClientID:                  g.clientID,
		ClientSecret:              secret,
		AuthorizeURL:              g.authorizeURL,
		TokenURL:                  g.tokenURL,
		APIBaseURL:                g.apiBaseURL,
		AllowInsecureLoopbackHTTP: allowLoopback,
	})
}

func resolveOptionalSecret(getenv func(string) string, name, file, envVar, defaultEnv string) (string, error) {
	switch {
	case file != "":
		val, err := readSecretFile(file)
		if err != nil {
			return "", fmt.Errorf("%s file could not be read or is empty", name)
		}
		return val, nil
	case envVar != "":
		val := strings.TrimSpace(getenv(envVar))
		if val == "" {
			return "", fmt.Errorf("%s environment variable %s is empty", name, envVar)
		}
		return val, nil
	case defaultEnv != "":
		return strings.TrimSpace(getenv(defaultEnv)), nil
	default:
		return "", nil
	}
}

func resolveRequiredSecret(getenv func(string) string, name, file, envVar, defaultEnv string) (string, error) {
	val, err := resolveOptionalSecret(getenv, name, file, envVar, defaultEnv)
	if err != nil {
		return "", err
	}
	if val == "" {
		return "", fmt.Errorf("%s required: configure file or environment source", name)
	}
	return val, nil
}

func readSecretFile(path string) (string, error) {
	data, err := readBoundedFile(path, maxSecretFileBytes)
	if err != nil {
		return "", err
	}
	val := strings.TrimSpace(string(data))
	if val == "" {
		return "", errors.New("empty secret file")
	}
	return val, nil
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // Operator-configured file path.
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("file exceeds size limit")
	}
	return data, nil
}

func parseScopesList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	return fields
}
