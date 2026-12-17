package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-issues/library/issues"
	issuespb "github.com/r59q/forge-tools/forge-issues/service/issuespb"
	"github.com/r59q/forge-tools/forge-repositories/library/repositories"
	pb "github.com/r59q/forge-tools/forge-repositories/service/repositoriespb"
	"github.com/r59q/forge-tools/forge-tools-management/library/management"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

type remoteRepositories struct {
	client   pb.RepositoriesServiceClient
	token    forgeauth.Credentials
	excluded []forgeauth.Credentials
}

// backends connects to the configured backend services and leaves the others
// unset in the config. The returned func closes every connection.
func (s settings) backends(ctx context.Context, excluded ...forgeauth.Credentials) (management.Config, func(), error) {
	var closers []func()
	closeAll := func() {
		for _, c := range closers {
			c()
		}
	}

	repositoryReader, closeRepositories, err := s.repositoryReader(ctx, excluded...)
	if err != nil {
		return management.Config{}, nil, err
	}

	closers = append(closers, closeRepositories)
	issueReader, closeIssues, err := s.issueReader(ctx, excluded...)
	if err != nil {
		closeAll()
		return management.Config{}, nil, err
	}

	closers = append(closers, closeIssues)
	pipelineReader, closePipelines, err := s.pipelineReader(ctx, excluded...)
	if err != nil {
		closeAll()
		return management.Config{}, nil, err
	}

	closers = append(closers, closePipelines)
	reactorClient, closeReactor, err := s.reactorClient(ctx, excluded...)
	if err != nil {
		closeAll()
		return management.Config{}, nil, err
	}

	closers = append(closers, closeReactor)

	// Leave unset backends nil, not typed nil pointers.
	var config management.Config
	if repositoryReader != nil {
		config.Repositories = repositoryReader
	}
	if issueReader != nil {
		config.Issues = issueReader
	}
	if pipelineReader != nil {
		config.Pipelines = pipelineReader
	}
	if reactorClient != nil {
		config.Webhooks = reactorClient
		config.Events = reactorClient
	}

	return config, closeAll, nil
}

// repositoryReader connects to forge-repositories, or returns nil if unset.
func (s settings) repositoryReader(ctx context.Context, excluded ...forgeauth.Credentials) (*remoteRepositories, func(), error) {
	if s.repositoriesAddress == "" {
		return nil, func() {}, nil
	}

	var token forgeauth.Credentials = forgeauth.EnvToken(s.repositoriesTokenEnv)
	if s.repositoriesTokenFile != "" {
		token = forgeauth.FileToken(s.repositoriesTokenFile)
	}
	if _, err := secondToken(ctx, "repository service", token, excluded...); err != nil {
		return nil, nil, err
	}

	conn, err := dial(s.repositoriesAddress, s.repositoriesInsecure)
	if err != nil {
		return nil, nil, errors.New("cannot initialize repository connection")
	}

	reader := &remoteRepositories{client: pb.NewRepositoriesServiceClient(conn), token: token, excluded: excluded}

	return reader, func() { _ = conn.Close() }, nil
}

type remoteIssues struct {
	client   issuespb.IssuesServiceClient
	token    forgeauth.Credentials
	excluded []forgeauth.Credentials
}

// issueReader connects to forge-issues, or returns nil if unset.
func (s settings) issueReader(ctx context.Context, excluded ...forgeauth.Credentials) (*remoteIssues, func(), error) {
	if s.issuesAddress == "" {
		return nil, func() {}, nil
	}

	var token forgeauth.Credentials = forgeauth.EnvToken(s.issuesTokenEnv)
	if s.issuesTokenFile != "" {
		token = forgeauth.FileToken(s.issuesTokenFile)
	}
	if _, err := secondToken(ctx, "issue service", token, excluded...); err != nil {
		return nil, nil, err
	}

	conn, err := dial(s.issuesAddress, s.issuesInsecure)
	if err != nil {
		return nil, nil, errors.New("cannot initialize issue connection")
	}

	reader := &remoteIssues{client: issuespb.NewIssuesServiceClient(conn), token: token, excluded: excluded}

	return reader, func() { _ = conn.Close() }, nil
}

// dial connects to a backend over TLS, or plaintext on a trusted network.
func dial(address string, plaintext bool) (*grpc.ClientConn, error) {
	transport := credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	if plaintext {
		transport = insecure.NewCredentials()
	}

	return grpc.NewClient(address, grpc.WithTransportCredentials(transport))
}

// secondToken rereads a credential, including after rotation, and checks that
// none of excluded (such as the operator or gateway bearer) matches it. Nil
// entries in excluded are skipped.
func secondToken(ctx context.Context, name string, source forgeauth.Credentials, excluded ...forgeauth.Credentials) (string, error) {
	token, err := source.Token(ctx)
	if err != nil {
		return "", fmt.Errorf("%s token required", name)
	}

	h := http.Header{}
	h.Set("Authorization", "Bearer "+token)
	if parsed, ok := forgeauth.AuthorizationToken(h, "Bearer"); !ok || parsed != token {
		return "", fmt.Errorf("%s token must be a nonempty bearer token", name)
	}

	for _, other := range excluded {
		if other == nil {
			continue
		}
		if value, err := other.Token(ctx); err != nil || value == token {
			return "", fmt.Errorf("service and %s tokens must be distinct", name)
		}
	}

	return token, nil
}

// List calls only the existing repository listing RPC. Browser metadata is
// never forwarded. The backend controls source selection and forge access.
func (r *remoteRepositories) List(ctx context.Context, _ repositories.ListOptions) ([]repositories.Repository, error) {
	token, err := secondToken(ctx, "repository service", r.token, r.excluded...)
	if err != nil {
		return nil, err
	}

	ctx = metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer "+token))
	response, err := r.client.ListRepositories(ctx, &pb.ListRepositoriesRequest{})
	if err != nil {
		return nil, err
	}

	out := make([]repositories.Repository, 0, len(response.GetRepositories()))
	for _, v := range response.GetRepositories() {
		source := v.GetSource()
		out = append(out, repositories.Repository{
			Source:      repositories.SourceInfo{ID: source.GetId(), Kind: forgeauth.Kind(source.GetKind()), Host: source.GetHost()},
			Path:        v.GetPath(),
			Description: v.GetDescription(),
			Visibility:  repositories.Visibility(v.GetVisibility()),
		})
	}

	return out, nil
}

// List calls only the issue listing RPC. Browser metadata is never
// forwarded. The backend controls source selection and forge access.
func (r *remoteIssues) List(ctx context.Context, o issues.ListOptions) ([]issues.Issue, error) {
	token, err := secondToken(ctx, "issue service", r.token, r.excluded...)
	if err != nil {
		return nil, err
	}

	ctx = metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer "+token))
	response, err := r.client.ListIssues(ctx, &issuespb.ListIssuesRequest{
		Source:     o.Source,
		Repository: o.Repository,
		State:      string(o.State),
		Labels:     o.Labels,
		Scope:      string(o.Scope),
	})
	if err != nil {
		return nil, err
	}

	out := make([]issues.Issue, 0, len(response.GetIssues()))
	for _, v := range response.GetIssues() {
		source := v.GetSource()
		i := issues.Issue{
			Source:     issues.SourceInfo{ID: source.GetId(), Kind: forgeauth.Kind(source.GetKind()), Host: source.GetHost()},
			Repository: v.GetRepository(),
			Number:     v.GetNumber(),
			Title:      v.GetTitle(),
			State:      issues.State(v.GetState()),
			Author:     issues.User{Login: v.GetAuthor().GetLogin()},
			Labels:     v.GetLabels(),
			Comments:   int(v.GetComments()),
		}
		for _, a := range v.GetAssignees() {
			i.Assignees = append(i.Assignees, issues.User{Login: a.GetLogin()})
		}

		if v.GetUpdatedAt() != nil {
			i.UpdatedAt = v.GetUpdatedAt().AsTime()
		}

		out = append(out, i)
	}

	return out, nil
}
