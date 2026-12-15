package environments

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"
)

// Create provisions a new stable or on-demand rented resource through the selected vendor.
// Both segments follow the same lifecycle; only on-demand resources accept an optional
// future expiration deadline. Failed creations are recorded as failed with any returned
// provider handle preserved for cleanup.
func (b *Broker) Create(ctx context.Context, in CreateInput) (Resource, error) {
	vendor, expiresAt, err := b.validateCreate(in)
	if err != nil {
		return Resource{}, err
	}

	id := newID()
	if err = b.acquireExclusive(id); err != nil {
		return Resource{}, err
	}
	if expiresAt != nil {
		exp := *expiresAt
		defer b.notifyDeadline(exp)
	}
	defer b.releaseExclusive(id)

	now := b.now()
	r := Record{
		Resource: Resource{
			ID:        id,
			Vendor:    vendor.name,
			Segment:   in.Segment,
			State:     StateCreating,
			Spec:      cloneSpec(in.Spec),
			CreatedAt: now,
			UpdatedAt: now,
			ExpiresAt: expiresAt,
		},
	}
	if err = b.saveRecord(ctx, r); err != nil {
		return Resource{}, err
	}

	inst, err := vendor.provider.Create(ctx, ProvisionRequest{
		ResourceID: id,
		Segment:    in.Segment,
		Spec:       cloneSpec(in.Spec),
	})
	if err != nil {
		r.ProviderHandle = inst.Handle
		r.Resource.Address = inst.Address
		b.markFailed(ctx, r, err)
		return Resource{}, fmt.Errorf("environments: create %s: %w", vendor.name, err)
	}

	if err = validateCreatedInstance(vendor.name, inst); err != nil {
		r.ProviderHandle = inst.Handle
		r.Resource.Address = inst.Address
		b.markFailed(ctx, r, err)
		return Resource{}, err
	}

	r.ProviderHandle = inst.Handle
	r.Resource.Address = inst.Address
	r.Resource.State = StateRunning
	r.Resource.UpdatedAt = b.now()
	if err = b.saveRecord(ctx, r); err != nil {
		b.markFailed(ctx, r, err)
		return Resource{}, err
	}

	return cloneResource(r.Resource), nil
}

func (b *Broker) validateCreate(in CreateInput) (resolvedVendor, *time.Time, error) {
	if !validSegment(in.Segment) {
		return resolvedVendor{}, nil, fmt.Errorf("%w: unsupported segment %q", ErrInvalid, in.Segment)
	}
	if err := validateSpec(in.Spec); err != nil {
		return resolvedVendor{}, nil, err
	}

	expiresAt, err := b.validateExpiration(in.Segment, in.ExpiresAt)
	if err != nil {
		return resolvedVendor{}, nil, err
	}

	vendor, err := b.resolveVendor(in.Vendor)
	if err != nil {
		return resolvedVendor{}, nil, err
	}
	if !vendor.caps.SupportsSegment(in.Segment) {
		return resolvedVendor{}, nil, fmt.Errorf("%w: %s does not support %s", ErrUnsupported, vendor.name, in.Segment)
	}

	return vendor, expiresAt, nil
}

func (b *Broker) validateExpiration(segment Segment, expiresAt *time.Time) (*time.Time, error) {
	if expiresAt == nil {
		return nil, nil
	}
	if segment == SegmentStable {
		return nil, fmt.Errorf("%w: stable resources cannot expire", ErrInvalid)
	}
	if expiresAt.IsZero() || !expiresAt.After(b.now()) {
		return nil, fmt.Errorf("%w: expiration must be in the future", ErrInvalid)
	}

	return cloneTimePtr(expiresAt), nil
}

func validateCreatedInstance(vendor string, inst Instance) error {
	if inst.Handle == "" {
		return fmt.Errorf("%w: create %s returned empty handle", ErrProvider, vendor)
	}
	if inst.State != "" && inst.State != StateRunning {
		return fmt.Errorf("%w: create %s returned state %q", ErrProvider, vendor, inst.State)
	}

	return nil
}

// Inspect returns broker metadata combined with live status from the resource's provider.
func (b *Broker) Inspect(ctx context.Context, id string) (Inspection, error) {
	if !validID(id) {
		return Inspection{}, ErrInvalid
	}
	if err := b.acquireShared(id, ""); err != nil {
		return Inspection{}, err
	}
	defer b.releaseShared(id, "")

	r, err := b.loadRecord(ctx, id)
	if err != nil {
		return Inspection{}, err
	}
	if isTransient(r.Resource.State) {
		return Inspection{}, ErrConflict
	}

	vendor, err := b.resolveVendor(r.Resource.Vendor)
	if err != nil {
		return Inspection{}, err
	}
	if !vendor.caps.Inspect {
		return Inspection{}, fmt.Errorf("%w: %s does not support inspect", ErrUnsupported, vendor.name)
	}

	out := Inspection{
		Resource: cloneResource(r.Resource),
		Address:  r.Resource.Address,
		Expired:  r.Resource.ExpiredAt(b.now()),
		Demos:    activeDemos(r),
	}
	if r.ProviderHandle == "" {
		return out, nil
	}

	obs, err := vendor.provider.Inspect(ctx, r.ProviderHandle)
	if err != nil {
		return Inspection{}, fmt.Errorf("environments: inspect %s: %w", vendor.name, err)
	}

	out.ProviderState = obs.State
	if obs.Address != "" {
		out.Address = obs.Address
	}
	out.ObservedAt = obs.ObservedAt
	out.Details = cloneDetails(obs.Details)

	return out, nil
}

// Stop stops a running resource through its vendor provider, closing any tracked temporary
// demo endpoints first. Provider failures mark the resource failed and preserve its handle.
func (b *Broker) Stop(ctx context.Context, id string) (Resource, error) {
	if !validID(id) {
		return Resource{}, ErrInvalid
	}
	if err := b.acquireExclusive(id); err != nil {
		return Resource{}, err
	}
	defer b.releaseExclusive(id)

	r, vendor, err := b.beginTransition(ctx, id, StateStopping, func(rec Record, v resolvedVendor) error {
		if rec.Resource.State != StateRunning {
			return fmt.Errorf("%w: cannot stop resource in state %s", ErrInvalidTransition, rec.Resource.State)
		}
		if !v.caps.Stop {
			return fmt.Errorf("%w: %s does not support stop", ErrUnsupported, v.name)
		}

		return nil
	})
	if err != nil {
		return Resource{}, err
	}

	if err = b.closeTrackedDemos(ctx, &r, vendor); err != nil {
		b.markFailed(ctx, r, err)
		return Resource{}, err
	}

	if err = vendor.provider.Stop(ctx, r.ProviderHandle); err != nil {
		b.markFailed(ctx, r, err)
		return Resource{}, fmt.Errorf("environments: stop %s: %w", vendor.name, err)
	}

	r.Resource.State = StateStopped
	r.Resource.LastError = ""
	r.Resource.UpdatedAt = b.now()
	if err = b.saveRecord(ctx, r); err != nil {
		b.markFailed(ctx, r, err)
		return Resource{}, err
	}

	return cloneResource(r.Resource), nil
}

// Restart restarts a running or stopped resource through its vendor provider,
// closing any tracked temporary demo endpoints first.
// Expired on-demand resources cannot be restarted.
func (b *Broker) Restart(ctx context.Context, id string) (Resource, error) {
	if !validID(id) {
		return Resource{}, ErrInvalid
	}
	if err := b.acquireExclusive(id); err != nil {
		return Resource{}, err
	}
	defer b.releaseExclusive(id)

	r, vendor, err := b.beginTransition(ctx, id, StateRestarting, func(rec Record, v resolvedVendor) error {
		if rec.Resource.State != StateRunning && rec.Resource.State != StateStopped {
			return fmt.Errorf("%w: cannot restart resource in state %s", ErrInvalidTransition, rec.Resource.State)
		}
		if rec.Resource.ExpiredAt(b.now()) {
			return ErrExpired
		}
		if !v.caps.Restart {
			return fmt.Errorf("%w: %s does not support restart", ErrUnsupported, v.name)
		}

		return nil
	})
	if err != nil {
		return Resource{}, err
	}

	if err = b.closeTrackedDemos(ctx, &r, vendor); err != nil {
		b.markFailed(ctx, r, err)
		return Resource{}, err
	}

	inst, err := vendor.provider.Restart(ctx, r.ProviderHandle)
	if err != nil {
		b.markFailed(ctx, r, err)
		return Resource{}, fmt.Errorf("environments: restart %s: %w", vendor.name, err)
	}

	if err = validateRestartedInstance(vendor.name, r.ProviderHandle, inst); err != nil {
		b.markFailed(ctx, r, err)
		return Resource{}, err
	}

	if inst.Address != "" {
		r.Resource.Address = inst.Address
	}
	r.Resource.State = StateRunning
	r.Resource.LastError = ""
	r.Resource.UpdatedAt = b.now()
	if err = b.saveRecord(ctx, r); err != nil {
		b.markFailed(ctx, r, err)
		return Resource{}, err
	}

	return cloneResource(r.Resource), nil
}

func validateRestartedInstance(vendor, expectedHandle string, inst Instance) error {
	if inst.Handle != "" && inst.Handle != expectedHandle {
		return fmt.Errorf("%w: restart %s returned mismatched handle %q", ErrProvider, vendor, inst.Handle)
	}
	if inst.State != "" && inst.State != StateRunning {
		return fmt.Errorf("%w: restart %s returned state %q", ErrProvider, vendor, inst.State)
	}

	return nil
}

// Delete removes any tracked temporary demos, deletes the resource through its vendor
// provider when a provider handle exists, and then forgets the broker record.
// On provider failure, the record stays failed with its handles preserved for retry.
// A provider ErrNotFound during deletion is treated as already removed on the vendor.
func (b *Broker) Delete(ctx context.Context, id string) error {
	if !validID(id) {
		return ErrInvalid
	}

	return b.deleteResource(ctx, id, false)
}

func (b *Broker) deleteResource(ctx context.Context, id string, requireExpired bool) error {
	if err := b.acquireExclusive(id); err != nil {
		return err
	}
	defer b.releaseExclusive(id)

	r, vendor, err := b.beginDelete(ctx, id, requireExpired)
	if err != nil {
		return err
	}

	if err = b.closeTrackedDemos(ctx, &r, vendor); err != nil {
		b.markFailed(ctx, r, err)
		return err
	}

	if r.ProviderHandle != "" {
		if err = vendor.provider.Delete(ctx, r.ProviderHandle); err != nil && !errors.Is(err, ErrNotFound) {
			b.markFailed(ctx, r, err)
			return fmt.Errorf("environments: delete %s: %w", vendor.name, err)
		}
	}

	return b.forgetRecord(ctx, r)
}

func (b *Broker) forgetRecord(ctx context.Context, r Record) error {
	forgetCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), failSaveTimeout)
	defer cancel()

	err := b.store.Update(forgetCtx, func(s *Snapshot) error {
		delete(s.Resources, r.Resource.ID)
		return nil
	})
	if err != nil {
		b.markFailed(ctx, r, err)
		return err
	}

	return nil
}

func (b *Broker) beginTransition(
	ctx context.Context,
	id string,
	target State,
	check func(Record, resolvedVendor) error,
) (Record, resolvedVendor, error) {
	var rec Record
	var vendor resolvedVendor

	err := b.store.Update(ctx, func(s *Snapshot) error {
		r, ok := s.Resources[id]
		if !ok {
			return ErrNotFound
		}
		if !validRecord(r) || isTransient(r.Resource.State) {
			return ErrConflict
		}

		v, err := b.resolveVendor(r.Resource.Vendor)
		if err != nil {
			return err
		}
		if err = check(r, v); err != nil {
			return err
		}

		r.Resource.State = target
		r.Resource.UpdatedAt = b.now()
		s.Resources[id] = r
		rec = cloneRecord(r)
		vendor = v

		return nil
	})

	return rec, vendor, err
}

func (b *Broker) beginDelete(ctx context.Context, id string, requireExpired bool) (Record, resolvedVendor, error) {
	var rec Record
	var vendor resolvedVendor

	err := b.store.Update(ctx, func(s *Snapshot) error {
		r, ok := s.Resources[id]
		if !ok {
			return ErrNotFound
		}
		if !validRecord(r) || isTransient(r.Resource.State) {
			return ErrConflict
		}
		if requireExpired && !r.Resource.ExpiredAt(b.now()) {
			return errNotExpired
		}

		needsProvider := r.ProviderHandle != "" || hasDemoHandle(r)
		if needsProvider {
			v, err := b.resolveVendor(r.Resource.Vendor)
			if err != nil {
				return err
			}
			if r.ProviderHandle != "" && !v.caps.Delete {
				return fmt.Errorf("%w: %s does not support delete", ErrUnsupported, v.name)
			}
			vendor = v
		}

		r.Resource.State = StateDeleting
		r.Resource.UpdatedAt = b.now()
		s.Resources[id] = r
		rec = cloneRecord(r)

		return nil
	})

	return rec, vendor, err
}

func (b *Broker) closeTrackedDemos(ctx context.Context, r *Record, vendor resolvedVendor) error {
	if len(r.Demos) == 0 {
		return nil
	}

	ids := make([]string, 0, len(r.Demos))
	for demoID := range r.Demos {
		ids = append(ids, demoID)
	}
	sort.Strings(ids)

	for _, demoID := range ids {
		demo := r.Demos[demoID]
		if demo.ProviderHandle != "" {
			dp, ok := vendor.provider.(DemoProvider)
			if !vendor.caps.Demo || !ok {
				return fmt.Errorf("%w: %s does not support demo cleanup", ErrUnsupported, vendor.name)
			}

			err := dp.CloseDemo(ctx, r.ProviderHandle, demo.ProviderHandle)
			if err != nil && !errors.Is(err, ErrNotFound) {
				demo.Failed = true
				r.Demos[demoID] = demo
				return fmt.Errorf("environments: close demo %s: %w", vendor.name, err)
			}
		}

		delete(r.Demos, demoID)
		if err := b.saveRecord(ctx, *r); err != nil {
			return err
		}
	}

	return nil
}

func hasDemoHandle(r Record) bool {
	for _, d := range r.Demos {
		if d.ProviderHandle != "" {
			return true
		}
	}

	return false
}
