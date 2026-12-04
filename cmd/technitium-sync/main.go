// Command technitium-sync is the nginx-ui plugin process. It keeps Technitium
// DNS records in step with the server_name values of the enabled nginx-ui
// sites. See README.md.
package main

import (
	"context"
	"encoding/json"
	"net/http"

	sdk "github.com/nginxui/plugin-sdk-go"
	"github.com/nginxui/plugin-sdk-go/protocol"

	"github.com/ferensz/technitium-sync/internal/config"
	"github.com/ferensz/technitium-sync/internal/httpapi"
	"github.com/ferensz/technitium-sync/internal/reconcile"
)

// CronMethod is the method the manifest cron entry calls.
const CronMethod = "technitiumsync.reconcile"

func main() {
	syncer := reconcile.NewSyncer(host{}, reconcile.NewTechnitiumClient, reconcile.WithLogger(sdk.Logger))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go syncer.Loop(ctx)

	onEvent := func(_ context.Context, ev protocol.EventNotification) {
		site := ""
		if data, ok := ev.Data.(map[string]any); ok {
			site, _ = data["name"].(string)
		}
		if site != "" {
			sdk.Debugf("event %s for site %s", ev.Type, site)
		}
		syncer.Trigger(ev.Type)
	}

	api := httpapi.New(syncer, func(r *http.Request) string { return sdk.UserFromRequest(r).Name }, sdk.Logger)

	sdk.Serve(sdk.Plugin{
		HTTP: api.Handler(),
		Configure: func(_ context.Context, settings map[string]any) error {
			if _, err := config.Parse(settings); err != nil {
				sdk.Warnf("settings are incomplete, syncing is paused: %v", err)
			}
			syncer.Trigger("settings changed")
			return nil
		},
		Shutdown: func(context.Context) error {
			cancel()
			return nil
		},
		Methods: map[string]sdk.Handler{
			CronMethod: func(ctx context.Context, _ json.RawMessage) (any, error) {
				res, _ := syncer.Run(ctx, reconcile.RunOptions{Trigger: "schedule"})
				return map[string]any{"counts": res.Counts, "issues": len(res.Issues)}, nil
			},
		},
		Events: map[string]sdk.EventHandler{
			protocol.EventSiteSaved:     onEvent,
			protocol.EventSiteEnabled:   onEvent,
			protocol.EventSiteDisabled:  onEvent,
			protocol.EventNginxReloaded: onEvent,
		},
	})
}

// host adapts the process wide SDK host client to reconcile.Host.
type host struct{}

func (host) Ready() bool { return sdk.CurrentHost().Ready() }

func (host) Settings() map[string]any {
	h := sdk.CurrentHost()
	if h == nil {
		return map[string]any{}
	}
	return h.Settings()
}

func (host) SitesList(ctx context.Context) ([]protocol.HostSite, error) {
	return current().SitesList(ctx)
}

func (host) NginxConfigGet(ctx context.Context, path string) (string, error) {
	return current().NginxConfigGet(ctx, path)
}

func (host) KVGet(ctx context.Context, key string, out any) (bool, error) {
	return current().KVGet(ctx, key, out)
}

func (host) KVSet(ctx context.Context, key string, value any) error {
	return current().KVSet(ctx, key, value)
}

func (host) Notify(ctx context.Context, level, title, content string, details any) error {
	return current().Notify(ctx, level, title, content, details)
}

// current returns the host client; its methods answer ErrHostNotReady on a
// nil receiver, so callers need no nil check.
func current() *sdk.Host { return sdk.CurrentHost() }
