package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

func enroll(ctx context.Context, s settings, root *os.Root, gateway *url.URL, stdin io.Reader, replace bool) error {
	if s.machine != "" && (!machines.ValidID(s.machine) || s.machine == machines.DefaultID) {
		return errors.New("invalid expected machine ID")
	}
	if s.localAuth != "" && prepareLocalAuth(s.localAuth) != nil {
		return errors.New("cannot prepare local service credentials")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	enrolled, err := exchange(ctx, gateway, stdin, s.machine)
	if err != nil {
		return err
	}
	if s.machine != "" && enrolled.ID != s.machine {
		return errors.New("enrollment code is for a different machine. Use Retry pairing for that machine")
	}
	if err := enrolled.saveGrant(s.connectorAuth); err != nil {
		return err
	}
	if err := persistIdentity(root, enrolled.identity, replace); err != nil {
		return errors.New("cannot persist worker identity after enrollment. Use Retry pairing")
	}
	return nil
}

func persistIdentity(root *os.Root, i identity, replace bool) error {
	return writePrivate(root, identityFile, func(w io.Writer) error { return json.NewEncoder(w).Encode(i) }, replace)
}

func prepareLocalAuth(path string) error {
	root, err := privateDir(path)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, file := range []string{"agents-token", "agents-delegation", "checkouts-token"} {
		err := writePrivate(root, file, writeText(rand.Text()), false)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}

func (e enrollment) saveGrant(path string) error {
	if path == "" && e.ProxyURL == "" && e.CheckoutToken == "" {
		return nil
	}
	if path == "" || !e.validGrant() {
		return errors.New("invalid or unconfigured checkout grant. Use Retry pairing")
	}
	root, err := privateDir(path)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if writePrivate(root, "connector-token", writeText(e.CheckoutToken), true) != nil ||
		writePrivate(root, "connector-url", writeText(e.ProxyURL), true) != nil {
		return errors.New("cannot persist checkout access after enrollment. Use Retry pairing")
	}
	return nil
}

func (e enrollment) validGrant() bool {
	if e.ProxyURL == "" && e.CheckoutToken == "" {
		return true
	}
	_, err := origin(e.ProxyURL, true)
	h := http.Header{}
	h.Set("Authorization", "Bearer "+e.CheckoutToken)
	token, ok := forgeauth.AuthorizationToken(h, "Bearer")
	return err == nil && ok && token == e.CheckoutToken
}

func writeText(value string) func(io.Writer) error {
	return func(w io.Writer) error {
		_, err := io.WriteString(w, value+"\n")
		return err
	}
}
