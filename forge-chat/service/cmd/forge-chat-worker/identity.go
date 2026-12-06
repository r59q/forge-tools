package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

const identityFile = "identity.json"

type identity struct {
	Origin string `json:"origin"`
	ID     string `json:"machineId"`
	Token  string `json:"machineToken"`
}

func (i identity) valid(origin *url.URL) bool {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+i.Token)
	token, ok := forgeauth.AuthorizationToken(h, "Bearer")
	return ok && token == i.Token && machines.ValidID(i.ID) && i.ID != machines.DefaultID && i.Origin == origin.String()
}

func privateDir(path string) (*os.Root, error) {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return nil, errors.New("cannot create worker data directory")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return nil, errors.New("worker data directory must have mode 0700")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, errors.New("cannot open worker data directory")
	}
	return root, nil
}

func loadIdentity(root *os.Root, origin *url.URL) (identity, error) {
	info, err := root.Lstat(identityFile)
	if errors.Is(err, os.ErrNotExist) {
		return identity{}, os.ErrNotExist
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() > 8192 {
		return identity{}, errors.New("expected a private worker identity file with mode 0600")
	}
	b, err := root.ReadFile(identityFile)
	var i identity
	if err != nil || json.Unmarshal(b, &i) != nil || !i.valid(origin) {
		return identity{}, errors.New("invalid worker identity for this gateway")
	}
	return i, nil
}

// Publish a fully synced file and preserve an existing file unless replacing it.
func writePrivate(root *os.Root, target string, write func(io.Writer) error, replace bool) error {
	name := ".pending-" + rand.Text()
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(name) }()
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if replace {
		err = root.Rename(name, target)
	} else {
		err = root.Link(name, target)
	}
	if err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

type enrollment struct {
	identity
	ProxyURL      string `json:"checkoutProxyUrl"`
	CheckoutToken string `json:"checkoutToken"`
}

func exchange(ctx context.Context, origin *url.URL, input io.Reader, machine string) (enrollment, error) {
	data, err := io.ReadAll(io.LimitReader(input, 1025))
	code := strings.TrimSpace(string(data))
	if err != nil || len(data) > 1024 || code == "" {
		return enrollment{}, errors.New("invalid enrollment input")
	}
	body, err := json.Marshal(struct {
		Code      string `json:"enrollmentCode"`
		MachineID string `json:"machineId,omitempty"`
	}{Code: code, MachineID: machine})
	if err != nil {
		return enrollment{}, errors.New("invalid enrollment input")
	}
	endpoint := origin.JoinPath("/api/worker/v1/machine-enrollments/exchange")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return enrollment{}, errors.New("invalid enrollment endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return enrollment{}, errors.New("cannot reach enrollment endpoint")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return enrollment{}, errors.New("worker enrollment rejected")
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, 8193))
	var i enrollment
	if err != nil || len(data) > 8192 || json.Unmarshal(data, &i) != nil {
		return enrollment{}, errors.New("invalid enrollment response")
	}
	i.Origin = origin.String()
	if !i.valid(origin) {
		return enrollment{}, errors.New("invalid machine credential in enrollment response")
	}
	return i, nil
}
