package router

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/vibed-project/vibeD/internal/controller"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// DefaultResyncInterval is how often vibed-router re-asserts the full route
// table when no interval is configured.
const DefaultResyncInterval = 30 * time.Second

// appLabelLen is the length of controller.AppLabel: 12 lowercase base32hex
// characters.
const appLabelLen = 12

// OwnedRouteID reports whether id has the exact shape of a route vibed-router
// writes: RoutePrefix followed by a 12-char controller.AppLabel (0-9, a-v).
// The resync loop only ever prunes routes that pass this check, so routes
// added to Caddy by hand (or by anything else) are left alone even if their
// @id happens to start with the prefix.
func OwnedRouteID(id string) bool {
	label, ok := strings.CutPrefix(id, RoutePrefix)
	if !ok || len(label) != appLabelLen {
		return false
	}
	for _, c := range label {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'v') {
			return false
		}
	}
	return true
}

// Resyncer periodically re-asserts Caddy's route table from the full set of
// VibedApps. The event-driven Reconciler only reacts to VibedApp changes, so
// on its own it never notices Caddy losing state: Caddy boots from a config
// with an empty route list, so after a Caddy restart every app would 404
// until its routing fields changed or the router restarted. Each pass:
//
//  1. reads Caddy's current routes (one GET),
//  2. lists VibedApps from the cache and, per app, creates/replaces the route
//     if it is missing or differs, or deletes it if the app must not be routed,
//  3. prunes vibeD-owned routes (OwnedRouteID) whose VibedApp no longer exists.
//
// A pass where Caddy already matches costs one GET and a cache List. It runs
// in every router replica (no leader election needed — all writes are
// idempotent and addressed by @id).
type Resyncer struct {
	Reconciler *Reconciler
	// APIReader reads straight from the API server, bypassing the cache. Used
	// to confirm an app is really gone before pruning its route, so a replica
	// whose cache lags behind another replica's never deletes a fresh route.
	// Nil falls back to Reconciler.Client.
	APIReader client.Reader
	// Interval between passes. Zero uses DefaultResyncInterval.
	Interval time.Duration
}

// Start implements manager.Runnable. It runs a pass immediately (which
// covers a router restart after Caddy lost its routes) and then every
// Interval until ctx is cancelled. Pass errors are logged, never fatal.
func (s *Resyncer) Start(ctx context.Context) error {
	interval := s.Interval
	if interval <= 0 {
		interval = DefaultResyncInterval
	}
	logger := log.FromContext(ctx).WithName("route-resync")
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := s.Resync(ctx); err != nil && ctx.Err() == nil {
			logger.Error(err, "route resync pass failed; retrying next interval")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// NeedLeaderElection implements manager.LeaderElectionRunnable: every
// replica resyncs (the router runs without leader election).
func (s *Resyncer) NeedLeaderElection() bool { return false }

// Resync runs one pass. It keeps going past per-route errors and returns them
// joined, so one broken route doesn't block the rest of the table.
func (s *Resyncer) Resync(ctx context.Context) error {
	r := s.Reconciler
	logger := log.FromContext(ctx).WithName("route-resync")

	// Read Caddy BEFORE listing apps: any route that appears after this GET
	// isn't a prune candidate in this pass, so a route a concurrent reconcile
	// just added for a brand-new app can't be pruned as "unclaimed".
	current, err := r.Caddy.ListRoutes(ctx)
	if err != nil {
		return fmt.Errorf("list caddy routes: %w", err)
	}
	actual := make(map[string]Route, len(current))
	for _, rt := range current {
		actual[rt.ID] = rt
	}

	var apps vibedv1.VibedAppList
	if err := r.List(ctx, &apps); err != nil {
		return fmt.Errorf("list VibedApps: %w", err)
	}

	var errs []error
	claimed := make(map[string]bool, len(apps.Items))
	for i := range apps.Items {
		app := &apps.Items[i]
		want, ok := r.desiredRoute(app)
		claimed[want.ID] = true
		have, present := actual[want.ID]
		switch {
		case ok && (!present || have != want):
			if err := r.Caddy.EnsureRoute(ctx, want); err != nil {
				errs = append(errs, fmt.Errorf("ensure route %s: %w", want.ID, err))
				continue
			}
			logger.Info("re-asserted route", "id", want.ID, "host", want.Host, "upstream", want.Upstream, "wasPresent", present)
		case !ok && present:
			if err := r.Caddy.DeleteRoute(ctx, want.ID); err != nil {
				errs = append(errs, fmt.Errorf("delete stale route %s: %w", want.ID, err))
				continue
			}
			logger.Info("dropped stale route", "id", want.ID)
		}
	}

	// Prune vibeD-owned routes no VibedApp claims (e.g. the app was deleted
	// while the router was down, so its Delete event was never seen).
	var orphans []string
	for id := range actual {
		if !claimed[id] && OwnedRouteID(id) {
			orphans = append(orphans, id)
		}
	}
	if len(orphans) == 0 {
		return errors.Join(errs...)
	}
	// The route @id is a one-way hash of namespace/name, so it can't be mapped
	// back to an app. Confirm against the API server (not the cache, which may
	// be behind another replica that just added the route) that no app claims
	// it before deleting.
	live, err := s.liveRouteIDs(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, id := range orphans {
		if live[id] {
			continue
		}
		if err := r.Caddy.DeleteRoute(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("prune route %s: %w", id, err))
			continue
		}
		logger.Info("pruned route with no VibedApp", "id", id)
	}
	return errors.Join(errs...)
}

// liveRouteIDs returns the route @ids of every VibedApp the API server
// currently has, read uncached. Only called when there are prune candidates.
func (s *Resyncer) liveRouteIDs(ctx context.Context) (map[string]bool, error) {
	reader := s.APIReader
	if reader == nil {
		reader = s.Reconciler.Client
	}
	var apps vibedv1.VibedAppList
	if err := reader.List(ctx, &apps); err != nil {
		return nil, fmt.Errorf("confirm prune: list VibedApps: %w", err)
	}
	ids := make(map[string]bool, len(apps.Items))
	for i := range apps.Items {
		ids[RoutePrefix+controller.AppLabel(&apps.Items[i])] = true
	}
	return ids, nil
}
