package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"

	"github.com/r59q/forge-tools/forge-chat/service/subscribers"
	"github.com/r59q/forge-tools/forge-chat/service/web"
	"github.com/r59q/forge-tools/forge-core/servicekit"
)

type delegationFiles struct {
	operator, delegation, subscribers string
}

func (f *delegationFiles) flags(flags *flag.FlagSet, env servicekit.Env) {
	flags.StringVar(&f.operator, "operator-token-file", env("OPERATOR_TOKEN_FILE", ""), "management operator bearer file for client setup")
	flags.StringVar(&f.delegation, "delegation-token-file", env("DELEGATION_TOKEN_FILE", ""), "dedicated trusted Agents bearer file")
	flags.StringVar(&f.subscribers, "subscribers-file", env("SUBSCRIBERS_FILE", ""), "subscriber IDs and token digests JSON file")
}

func (f delegationFiles) load(ctx context.Context, dataDir string) (web.Delegation, error) {
	var d web.Delegation
	if f == (delegationFiles{}) {
		return d, nil
	}
	if f.delegation == "" {
		return d, errors.New("delegation token required for client setup or subscriber access")
	}
	t, err := servicekit.BearerToken(ctx, "Agents delegation", f.delegation, "")
	if err != nil {
		return d, err
	}
	d.Token = t
	if f.operator != "" {
		d.Operator, err = servicekit.BearerToken(ctx, "management operator", f.operator, "")
		if err != nil {
			return d, err
		}
	}
	var legacy io.Reader
	if f.subscribers != "" {
		file, err := os.Open(f.subscribers)
		if err != nil {
			return d, errors.New("cannot open subscriber registry")
		}
		defer func() { _ = file.Close() }()
		legacy = file
	}
	d.Subscribers, err = subscribers.Open(ctx, dataDir, legacy)
	return d, err
}
