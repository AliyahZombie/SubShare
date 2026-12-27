// Package server runs a bounded HTTP server and drains it on cancellation.
package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/AliyahZombie/SubShare/internal/httpapi"
)

// Serve owns listener. The caller owns the store and closes it after return.
func Serve(ctx context.Context, listener net.Listener, api *httpapi.API) error {
	if closer, ok := api.Web.(interface{ Close() }); ok {
		defer closer.Close()
	}
	maintenance, stopMaintenance := context.WithCancel(ctx)
	defer stopMaintenance()
	if api.Gateway != nil {
		api.Gateway.Lifecycle = ctx
		if e := api.Gateway.Billing.Recover(ctx); e != nil {
			return e
		}
		defer api.Gateway.Factory.Close()
		if api.Sampler != nil {
			go func() { _ = api.Sampler.Run(maintenance) }()
		}
		go func() {
			_, _ = api.Gateway.Pricing.Sync(maintenance)
			ticker := time.NewTicker(6 * time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-maintenance.Done():
					return
				case <-ticker.C:
					_, _ = api.Gateway.Pricing.Sync(maintenance)
				}
			}
		}()
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-maintenance.Done():
					return
				case <-ticker.C:
					_ = api.Gateway.Billing.Recover(maintenance)
				}
			}
		}()
	}
	srv := &http.Server{Handler: api, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 0, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	result := make(chan error, 1)
	go func() { result <- srv.Serve(listener) }()
	select {
	case e := <-result:
		if errors.Is(e, http.ErrServerClosed) {
			return nil
		}
		return e
	case <-ctx.Done():
		api.Drain()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		e := srv.Shutdown(shutdown)
		if e != nil {
			srv.Close()
			<-result
			return e
		}
		<-result
		return nil
	}
}
