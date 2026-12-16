package adoption

import (
	"context"
	"errors"

	"github.com/kid0317/any-workspace-bot/internal/channelconfig"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/storage"
)

// ValidateBindings protects the first startup against offline binding changes.
// Once activated, ordinary user configuration changes use the normal lifecycle.
func ValidateBindings(ctx context.Context, store *storage.Store, cfg config.Config) error {
	if cfg.Database.AdoptionManifest == "" {
		return nil
	}
	m, err := Read(cfg.Database.AdoptionManifest)
	if err != nil {
		return err
	}
	var phase string
	if err = store.DB.QueryRowContext(ctx, `SELECT phase FROM awb_adoptions WHERE migration_id=?`, m.MigrationID).Scan(&phase); err != nil {
		return err
	}
	if phase == "activated" {
		return nil
	}
	resolver := channelconfig.New(cfg, "", "", store, nil)
	apps, err := store.AppViews(ctx)
	if err != nil {
		return err
	}
	for _, app := range apps {
		if app.Pending != nil {
			return errors.New("adoption_pending_app_change_requires_resolution")
		}
	}
	for _, c := range m.Channels {
		app, err := store.AppView(ctx, c.AppID)
		workspace, workspaceErr := enginegateway.CanonicalWorkspace(app.App.WorkspaceDir)
		if err != nil || workspaceErr != nil || workspace != c.Workspace {
			return errors.New("adoption_workspace_changed")
		}
		alias, err := store.AppProfileAlias(ctx, c.AppID)
		if err != nil || alias != c.Alias {
			return errors.New("adoption_alias_changed")
		}
		if !c.Valid {
			continue
		}
		effective, err := resolver.ResolveApp(ctx, app.App, domain.Input{ChannelID: c.ID, ChatType: c.ChatType})
		if err != nil || effective.Profile != c.Profile {
			return errors.New("adoption_effective_profile_changed")
		}
		session, err := store.ActiveSession(ctx, c.ID)
		if err != nil || session == nil || session.ID != c.SessionID || session.NativeID != c.NativeID || session.StateStoreRef != c.StateDirectory || session.WorkspaceDir != c.Workspace || session.Profile != c.Profile || session.State != "active" {
			return errors.New("adoption_native_binding_changed")
		}
	}
	return nil
}
