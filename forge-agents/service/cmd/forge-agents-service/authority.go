package main

import (
	"context"
	"errors"

	"github.com/r59q/forge-tools/forge-agents/service/api"
	"github.com/r59q/forge-tools/forge-core/servicekit"
)

func (s settings) apiConfig(ctx context.Context) (api.Config, error) {
	token, err := servicekit.BearerToken(ctx, "service", s.TokenFile, s.TokenEnv)
	if err != nil {
		return api.Config{}, err
	}
	cfg := api.Config{Token: token, Timeout: s.Timeout, StreamTimeout: s.streamTimeout}
	if s.delegationFile == "" {
		return cfg, nil
	}
	delegation, err := servicekit.BearerToken(ctx, "delegation", s.delegationFile, "")
	if err != nil {
		return api.Config{}, err
	}
	serviceValue, err := token.Token(ctx)
	if err != nil {
		return api.Config{}, errors.New("cannot read service token")
	}
	delegateValue, err := delegation.Token(ctx)
	if err != nil || delegateValue == serviceValue {
		return api.Config{}, errors.New("delegation requires a separate bearer")
	}
	cfg.Delegation = delegation
	return cfg, nil
}
