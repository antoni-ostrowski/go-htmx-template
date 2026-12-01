package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

// Org system: organizations + org_members + org_invites, todos gain the
// required organization link. EnsureCollections is idempotent, so this
// heals both fresh installs and pre-org dev databases.
func init() {
	m.Register(func(app core.App) error {
		return EnsureCollections(app)
	}, func(app core.App) error {
		// Down: drop org collections. Todos keep their rows; the
		// organization field is left in place (data-preserving).
		for _, name := range []string{"org_invites", "org_members", "organizations"} {
			if col, err := app.FindCollectionByNameOrId(name); err == nil {
				if err := app.Delete(col); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
