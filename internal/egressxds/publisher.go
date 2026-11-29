package egressxds

import (
	"context"
	"log/slog"
	"sort"
	"time"

	"github.com/vibed-project/vibeD/internal/egressca"
)

// Publisher keeps the gateway's snapshot in step with the set of inspected
// hosts and with leaf certificate renewals.
type Publisher struct {
	Server *Server
	Base   Config
	// Issuer mints leaves. Nil disables inspection entirely: Hosts is never
	// called and the gateway only does blind tunnels.
	Issuer *egressca.Issuer
	// Hosts returns every host some app declared credentials for.
	Hosts  func(ctx context.Context) ([]string, error)
	Logger *slog.Logger
}

// Publish builds and sets one snapshot. A host whose leaf can't be minted is
// left out (its traffic then gets no credentials, never a broken cert).
func (p *Publisher) Publish(ctx context.Context) error {
	cfg := p.Base
	cfg.Inspect = nil
	if p.Issuer != nil && p.Hosts != nil {
		hosts, err := p.Hosts(ctx)
		if err != nil {
			return err
		}
		sort.Strings(hosts)
		for _, h := range hosts {
			leaf, _, err := p.Issuer.Get(h)
			if err != nil {
				p.logger().Warn("egress inspect: cannot mint leaf; host left uninspected", "host", h, "error", err)
				continue
			}
			cfg.Inspect = append(cfg.Inspect, InspectHost{Host: h, CertPEM: leaf.CertPEM, KeyPEM: leaf.KeyPEM})
		}
	}
	return p.Server.Set(ctx, Build(cfg))
}

// Run publishes once, then again after every trigger (debounced) and every
// resync interval, which also renews leaves well before they expire. It
// returns when ctx is done. A failed publish keeps the previous snapshot and
// is retried on the next trigger or tick.
func (p *Publisher) Run(ctx context.Context, trigger <-chan struct{}, resync time.Duration) error {
	if err := p.Publish(ctx); err != nil {
		p.logger().Error("egress xds publish failed", "error", err)
	}
	tick := time.NewTicker(resync)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		case <-trigger:
			// Coalesce a burst of app changes into one snapshot.
			timer := time.NewTimer(500 * time.Millisecond)
		drain:
			for {
				select {
				case <-trigger:
				case <-timer.C:
					break drain
				case <-ctx.Done():
					timer.Stop()
					return nil
				}
			}
		}
		if err := p.Publish(ctx); err != nil {
			p.logger().Error("egress xds publish failed", "error", err)
		}
	}
}

func (p *Publisher) logger() *slog.Logger {
	if p.Logger != nil {
		return p.Logger
	}
	return slog.Default()
}
