package environments

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	protoHTTP  = "http"
	protoHTTPS = "https"
	protoTCP   = "tcp"
)

// RunWorkload executes a command on an active, unexpired rented resource.
// Inactive or expired resources are rejected before calling the provider.
func (b *Broker) RunWorkload(ctx context.Context, id string, in WorkloadInput) (WorkloadResult, error) {
	if !validID(id) {
		return WorkloadResult{}, ErrInvalid
	}
	if err := validateWorkloadInput(in); err != nil {
		return WorkloadResult{}, err
	}
	if err := b.acquireShared(id, ""); err != nil {
		return WorkloadResult{}, err
	}
	defer b.releaseShared(id, "")

	r, vendor, err := b.loadActiveResource(ctx, id)
	if err != nil {
		return WorkloadResult{}, err
	}

	runner, ok := vendor.provider.(WorkloadRunner)
	if !vendor.caps.Workload || !ok {
		return WorkloadResult{}, fmt.Errorf("%w: %s does not support workloads", ErrUnsupported, vendor.name)
	}

	workCtx := ctx
	var cancel context.CancelFunc
	if in.Timeout > 0 {
		workCtx, cancel = context.WithTimeout(ctx, in.Timeout)
		defer cancel()
	}

	res, err := runner.RunWorkload(workCtx, r.ProviderHandle, cloneWorkloadInput(in))
	if err != nil {
		return WorkloadResult{}, fmt.Errorf("environments: workload %s: %w", vendor.name, err)
	}

	stdout, stdoutTrunc := boundOutput(res.Stdout, MaxWorkloadOutputBytes)
	stderr, stderrTrunc := boundOutput(res.Stderr, MaxWorkloadOutputBytes)
	res.ResourceID = id
	res.Stdout = stdout
	res.Stderr = stderr
	res.StdoutTruncated = res.StdoutTruncated || stdoutTrunc
	res.StderrTruncated = res.StderrTruncated || stderrTrunc

	return res, nil
}

// RequestDemo exposes a temporary demo endpoint on an active, unexpired rented resource.
// On partial provider failure that still returns a demo handle, the handle is retained
// so CloseDemo or Delete can clean it up.
func (b *Broker) RequestDemo(ctx context.Context, id string, in DemoInput) (DemoEndpoint, error) {
	if !validID(id) {
		return DemoEndpoint{}, ErrInvalid
	}

	protocol, err := validateDemoInput(in, b.now())
	if err != nil {
		return DemoEndpoint{}, err
	}
	if err = b.acquireShared(id, ""); err != nil {
		return DemoEndpoint{}, err
	}
	defer b.releaseShared(id, "")

	r, vendor, err := b.loadActiveResource(ctx, id)
	if err != nil {
		return DemoEndpoint{}, err
	}

	expiresAt, err := resolveDemoExpiration(r.Resource, in.ExpiresAt)
	if err != nil {
		return DemoEndpoint{}, err
	}

	dp, ok := vendor.provider.(DemoProvider)
	if !vendor.caps.Demo || !ok {
		return DemoEndpoint{}, fmt.Errorf("%w: %s does not support demos", ErrUnsupported, vendor.name)
	}

	demoID := newID()
	endpoint := DemoEndpoint{
		ID:         demoID,
		ResourceID: id,
		Port:       in.Port,
		Protocol:   protocol,
		Name:       in.Name,
		CreatedAt:  b.now(),
		ExpiresAt:  cloneTimePtr(expiresAt),
	}

	alloc, err := dp.OpenDemo(ctx, r.ProviderHandle, DemoRequest{
		DemoID:    demoID,
		Port:      in.Port,
		Protocol:  protocol,
		Name:      in.Name,
		ExpiresAt: cloneTimePtr(expiresAt),
	})
	if err != nil {
		b.preserveFailedDemo(ctx, id, endpoint, alloc.Handle)
		return DemoEndpoint{}, fmt.Errorf("environments: open demo %s: %w", vendor.name, err)
	}
	if alloc.Handle == "" || alloc.URL == "" {
		b.preserveFailedDemo(ctx, id, endpoint, alloc.Handle)
		return DemoEndpoint{}, fmt.Errorf("%w: open demo %s returned incomplete allocation", ErrProvider, vendor.name)
	}
	if err = applyDemoAllocation(&endpoint, alloc, vendor.name); err != nil {
		b.preserveFailedDemo(ctx, id, endpoint, alloc.Handle)
		return DemoEndpoint{}, err
	}

	demoRec := DemoRecord{Endpoint: endpoint, ProviderHandle: alloc.Handle}
	if err = b.storeDemoRecord(ctx, id, demoRec); err != nil {
		b.preserveFailedDemo(ctx, id, endpoint, alloc.Handle)
		return DemoEndpoint{}, err
	}

	return cloneDemoEndpoint(endpoint), nil
}

// CloseDemo closes a temporary demo endpoint and removes it from broker tracking.
// On provider failure, the demo handle is retained so cleanup can be retried.
func (b *Broker) CloseDemo(ctx context.Context, resourceID, demoID string) error {
	if !validID(resourceID) || !validID(demoID) {
		return ErrInvalid
	}
	if err := b.acquireShared(resourceID, demoID); err != nil {
		return err
	}
	defer b.releaseShared(resourceID, demoID)

	r, err := b.loadRecord(ctx, resourceID)
	if err != nil {
		return err
	}
	if isTransient(r.Resource.State) {
		return ErrConflict
	}

	demo, ok := r.Demos[demoID]
	if !ok {
		return ErrNotFound
	}

	if demo.ProviderHandle != "" {
		vendor, err := b.resolveVendor(r.Resource.Vendor)
		if err != nil {
			return err
		}

		dp, ok := vendor.provider.(DemoProvider)
		if !vendor.caps.Demo || !ok {
			return fmt.Errorf("%w: %s does not support demos", ErrUnsupported, vendor.name)
		}

		if err = dp.CloseDemo(ctx, r.ProviderHandle, demo.ProviderHandle); err != nil && !errors.Is(err, ErrNotFound) {
			demo.Failed = true
			b.saveFailedDemo(ctx, resourceID, demo)
			return fmt.Errorf("environments: close demo %s: %w", vendor.name, err)
		}
	}

	return b.store.Update(ctx, func(s *Snapshot) error {
		rec, exists := s.Resources[resourceID]
		if !exists {
			return ErrNotFound
		}

		delete(rec.Demos, demoID)
		rec.Resource.UpdatedAt = b.now()
		s.Resources[resourceID] = rec
		return nil
	})
}

func (b *Broker) loadActiveResource(ctx context.Context, id string) (Record, resolvedVendor, error) {
	r, err := b.loadRecord(ctx, id)
	if err != nil {
		return Record{}, resolvedVendor{}, err
	}
	if isTransient(r.Resource.State) {
		return Record{}, resolvedVendor{}, ErrConflict
	}
	if r.Resource.State != StateRunning {
		return Record{}, resolvedVendor{}, fmt.Errorf("%w: resource is %s", ErrInactive, r.Resource.State)
	}
	if r.Resource.ExpiredAt(b.now()) {
		return Record{}, resolvedVendor{}, ErrExpired
	}

	vendor, err := b.resolveVendor(r.Resource.Vendor)
	if err != nil {
		return Record{}, resolvedVendor{}, err
	}

	return r, vendor, nil
}

func (b *Broker) storeDemoRecord(ctx context.Context, resourceID string, demo DemoRecord) error {
	return b.store.Update(ctx, func(s *Snapshot) error {
		rec, ok := s.Resources[resourceID]
		if !ok {
			return ErrNotFound
		}
		if rec.Demos == nil {
			rec.Demos = map[string]DemoRecord{}
		}

		rec.Demos[demo.Endpoint.ID] = cloneDemoRecord(demo)
		rec.Resource.UpdatedAt = b.now()
		s.Resources[resourceID] = rec
		return nil
	})
}

func (b *Broker) preserveFailedDemo(ctx context.Context, resourceID string, endpoint DemoEndpoint, handle string) {
	if handle == "" {
		return
	}

	b.saveFailedDemo(ctx, resourceID, DemoRecord{
		Endpoint:       endpoint,
		ProviderHandle: handle,
		Failed:         true,
	})
}

func (b *Broker) saveFailedDemo(ctx context.Context, resourceID string, demo DemoRecord) {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), failSaveTimeout)
	defer cancel()

	_ = b.storeDemoRecord(saveCtx, resourceID, demo)
}

func validateWorkloadInput(in WorkloadInput) error {
	if len(in.Command) == 0 || in.Command[0] == "" || in.Timeout < 0 {
		return ErrInvalid
	}
	for _, arg := range in.Command {
		if strings.ContainsRune(arg, '\x00') {
			return ErrInvalid
		}
	}
	if strings.ContainsAny(in.WorkDir, "\x00\r\n") {
		return ErrInvalid
	}
	for k, v := range in.Env {
		if k == "" || strings.ContainsAny(k, "=\x00\r\n") || strings.ContainsRune(v, '\x00') {
			return ErrInvalid
		}
	}

	return validateWorkloadFiles(in.Files)
}

func validateWorkloadFiles(files map[string][]byte) error {
	if len(files) > MaxWorkloadFiles {
		return fmt.Errorf("%w: too many workload files", ErrInvalid)
	}

	total := 0
	for name, content := range files {
		if !validWorkloadFilePath(name) {
			return fmt.Errorf("%w: invalid workload file path %q", ErrInvalid, name)
		}
		if len(content) > MaxWorkloadFileBytes-total {
			return fmt.Errorf("%w: workload files exceed size limit", ErrInvalid)
		}
		total += len(content)
	}

	return nil
}

func validWorkloadFilePath(p string) bool {
	if p == "" || strings.ContainsAny(p, "\x00\r\n\\") || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return false
	}
	if path.Clean(p) != p {
		return false
	}

	return p != "." && p != ".." && !strings.HasPrefix(p, "../")
}

func cloneWorkloadInput(in WorkloadInput) WorkloadInput {
	cmd := make([]string, len(in.Command))
	copy(cmd, in.Command)

	var files map[string][]byte
	if in.Files != nil {
		files = make(map[string][]byte, len(in.Files))
		for k, v := range in.Files {
			files[k] = bytes.Clone(v)
		}
	}

	return WorkloadInput{
		Command:    cmd,
		WorkDir:    in.WorkDir,
		Env:        maps.Clone(in.Env),
		Stdin:      bytes.Clone(in.Stdin),
		Files:      files,
		Timeout:    in.Timeout,
		Background: in.Background,
	}
}

func boundOutput(b []byte, limit int) ([]byte, bool) {
	if len(b) <= limit {
		return bytes.Clone(b), false
	}

	cut := limit
	for cut > 0 && limit-cut < utf8.UTFMax && !utf8.RuneStart(b[cut]) {
		cut--
	}
	if cut < limit {
		r, size := utf8.DecodeRune(b[cut:])
		if r == utf8.RuneError || cut+size <= limit {
			cut = limit
		}
	}

	return bytes.Clone(b[:cut]), true
}

func validateDemoInput(in DemoInput, now time.Time) (string, error) {
	if in.Port < 1 || in.Port > 65535 || strings.ContainsAny(in.Name, "\x00\r\n") {
		return "", ErrInvalid
	}

	protocol := strings.ToLower(strings.TrimSpace(in.Protocol))
	if protocol == "" {
		protocol = protoHTTP
	}
	if protocol != protoHTTP && protocol != protoHTTPS && protocol != protoTCP {
		return "", fmt.Errorf("%w: unsupported demo protocol %q", ErrInvalid, in.Protocol)
	}
	if in.ExpiresAt != nil && (in.ExpiresAt.IsZero() || !in.ExpiresAt.After(now)) {
		return "", fmt.Errorf("%w: demo expiration must be in the future", ErrInvalid)
	}

	return protocol, nil
}

func resolveDemoExpiration(res Resource, requested *time.Time) (*time.Time, error) {
	if res.Segment != SegmentOnDemand || res.ExpiresAt == nil {
		return cloneTimePtr(requested), nil
	}
	if requested == nil {
		return cloneTimePtr(res.ExpiresAt), nil
	}
	if requested.After(*res.ExpiresAt) {
		return nil, fmt.Errorf("%w: demo expiration exceeds resource expiration", ErrInvalid)
	}

	return cloneTimePtr(requested), nil
}

func applyDemoAllocation(endpoint *DemoEndpoint, alloc DemoAllocation, vendor string) error {
	if alloc.ExpiresAt != nil {
		if alloc.ExpiresAt.IsZero() {
			return fmt.Errorf("%w: open demo %s returned invalid expiration", ErrProvider, vendor)
		}
		if endpoint.ExpiresAt == nil || alloc.ExpiresAt.Before(*endpoint.ExpiresAt) {
			endpoint.ExpiresAt = cloneTimePtr(alloc.ExpiresAt)
		}
	}

	endpoint.URL = alloc.URL
	endpoint.Access = alloc.Access
	endpoint.Details = cloneDetails(alloc.Details)
	return nil
}
