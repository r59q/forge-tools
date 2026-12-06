// Command forge-chat-worker pairs a local Forge Agents deployment with SinterGuild.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/internal/workerlink"
	"github.com/r59q/forge-tools/forge-chat/service/web"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
)

type settings struct {
	gateway, agents, data, tokenFile, delegationFile string
	enroll                                           bool
}

func parse(args []string) (settings, error) {
	var s settings
	flags := flag.NewFlagSet("forge-chat-worker", flag.ContinueOnError)
	value := func(field *string, flagName, env, fallback, description string) {
		if v := os.Getenv("FORGE_WORKER_" + env); v != "" {
			fallback = v
		}
		flags.StringVar(field, flagName, fallback, description)
	}
	value(&s.gateway, "gateway-url", "GATEWAY_URL", "", "public SinterGuild HTTPS origin")
	value(&s.agents, "agents-url", "AGENTS_URL", "http://agents:8080", "local Agents REST origin")
	value(&s.data, "data-dir", "DATA_DIR", "/worker-data", "private directory for the machine identity")
	value(&s.tokenFile, "agents-token-file", "AGENTS_TOKEN_FILE", "/run/secrets/agents-token", "local Agents bearer file")
	value(&s.delegationFile, "delegation-token-file", "DELEGATION_TOKEN_FILE", "", "optional local Agents delegation bearer file")
	flags.BoolVar(&s.enroll, "enroll", false, "read a one-time code from standard input, save the identity and exit")
	err := flags.Parse(args)
	if err == nil && flags.NArg() != 0 {
		err = errors.New("unexpected worker arguments")
	}
	return s, err
}

func origin(raw string, public bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") ||
		u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return nil, errors.New("invalid service origin")
	}
	loopback := u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
	plainHTTP := u.Scheme == "http" && (!public || loopback)
	if u.Scheme != "https" && !plainHTTP {
		return nil, errors.New("invalid service scheme or insecure remote gateway")
	}
	u.Path = ""
	return u, nil
}

func run(ctx context.Context, s settings, stdin io.Reader) error {
	gateway, err := origin(s.gateway, true)
	if err != nil {
		return err
	}
	root, err := privateDir(s.data)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	i, err := loadIdentity(root, gateway)
	if s.enroll && errors.Is(err, os.ErrNotExist) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		i, err = exchange(ctx, gateway, stdin)
		if err != nil {
			return err
		}
		if saveIdentity(root, i) != nil {
			return errors.New("cannot persist worker identity after enrollment. Use Retry pairing")
		}
		return nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("worker has no identity; pair with -enroll first")
	}
	if err != nil || s.enroll {
		return err
	}
	return serve(ctx, s, gateway, i)
}

func serve(ctx context.Context, s settings, gateway *url.URL, i identity) error {
	agents, err := origin(s.agents, false)
	if err != nil {
		return err
	}
	shared, err := servicekit.BearerToken(ctx, "local Agents", s.tokenFile, "")
	if err != nil {
		return err
	}
	var delegation forgeauth.Credentials
	if s.delegationFile != "" {
		delegation, err = servicekit.BearerToken(ctx, "local Agents delegation", s.delegationFile, "")
		if err != nil {
			return err
		}
	}
	handler := web.LocalAgents(agents, shared, delegation)
	delay := time.Second
	for ctx.Err() == nil {
		err := workerlink.Connect(ctx, gateway, i.ID, i.Token, handler)
		if ctx.Err() != nil {
			break
		}
		if err == nil {
			delay = time.Second
		}
		fmt.Fprintln(os.Stderr, "Worker gateway disconnected. Retrying in", delay)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		delay = min(delay*2, 30*time.Second)
	}
	return nil
}

func main() {
	servicekit.Main(func(ctx context.Context) error {
		s, err := parse(os.Args[1:])
		if err != nil {
			return err
		}
		return run(ctx, s, os.Stdin)
	})
}
