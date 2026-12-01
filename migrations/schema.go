// Package migrations holds the versioned schema. Edit collections in the
// Dashboard during dev (automigrate writes the files for you), commit the
// files, and prod applies them on serve. The initial schema also lives here
// as EnsureCollections so tests can build it without replaying migrations.
package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

// EnsureCollections creates the users auth collection, the org collections,
// and the org-scoped todos collection when missing. Idempotent: existing
// collections are left alone except that missing org fields/indexes are
// added (use the Dashboard + generated migrations for anything else).
func EnsureCollections(app core.App) error {
	if _, err := app.FindCollectionByNameOrId("users"); err != nil {
		users := core.NewAuthCollection("users")
		// Email is the identity field (PasswordAuth.IdentityFields defaults
		// to ["email"]). No extra fields: keep auth minimal.
		if err := app.Save(users); err != nil {
			return err
		}
	}

	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}

	if err := ensureOrganizations(app, users.Id); err != nil {
		return err
	}
	orgs, err := app.FindCollectionByNameOrId("organizations")
	if err != nil {
		return err
	}
	if err := ensureOrgMembers(app, orgs.Id, users.Id); err != nil {
		return err
	}
	if err := ensureOrgInvites(app, orgs.Id, users.Id); err != nil {
		return err
	}
	if err := ensureTodos(app, users.Id, orgs.Id); err != nil {
		return err
	}

	return nil
}

func ensureOrganizations(app core.App, usersID string) error {
	col, err := app.FindCollectionByNameOrId("organizations")
	if err != nil {
		col = core.NewBaseCollection("organizations")
		// Locked API rules (nil): all org writes go through server routes
		// so role checks can't be bypassed from the client.
		col.Fields.Add(
			&core.TextField{
				Name:     "name",
				Required: true,
				Min:      1,
				Max:      100,
			},
			&core.RelationField{
				Name:         "createdBy",
				Required:     true,
				MaxSelect:    1,
				CollectionId: usersID,
			},
			&core.AutodateField{
				Name:     "created",
				OnCreate: true,
			},
			&core.AutodateField{
				Name:     "updated",
				OnCreate: true,
				OnUpdate: true,
			},
		)
		return app.Save(col)
	}
	ensureField(app, col, &core.RelationField{
		Name:         "createdBy",
		Required:     true,
		MaxSelect:    1,
		CollectionId: usersID,
	})
	return app.Save(col)
}

func ensureOrgMembers(app core.App, orgsID, usersID string) error {
	col, err := app.FindCollectionByNameOrId("org_members")
	if err != nil {
		col = core.NewBaseCollection("org_members")
		col.Fields.Add(
			&core.RelationField{
				Name:          "organization",
				Required:      true,
				MaxSelect:     1,
				CascadeDelete: true,
				CollectionId:  orgsID,
			},
			&core.RelationField{
				Name:          "user",
				Required:      true,
				MaxSelect:     1,
				CascadeDelete: true,
				CollectionId:  usersID,
			},
			&core.SelectField{
				Name:      "role",
				Required:  true,
				Values:    []string{"owner", "admin", "member"},
				MaxSelect: 1,
			},
			&core.AutodateField{
				Name:     "created",
				OnCreate: true,
			},
		)
		col.AddIndex("idx_org_members_org_user", true, "organization, user", "")
		return app.Save(col)
	}
	ensureField(app, col, &core.RelationField{
		Name:          "organization",
		Required:      true,
		MaxSelect:     1,
		CascadeDelete: true,
		CollectionId:  orgsID,
	})
	ensureField(app, col, &core.RelationField{
		Name:          "user",
		Required:      true,
		MaxSelect:     1,
		CascadeDelete: true,
		CollectionId:  usersID,
	})
	ensureField(app, col, &core.SelectField{
		Name:      "role",
		Required:  true,
		Values:    []string{"owner", "admin", "member"},
		MaxSelect: 1,
	})
	return app.Save(col)
}

func ensureOrgInvites(app core.App, orgsID, usersID string) error {
	col, err := app.FindCollectionByNameOrId("org_invites")
	if err != nil {
		col = core.NewBaseCollection("org_invites")
		col.Fields.Add(
			&core.RelationField{
				Name:          "organization",
				Required:      true,
				MaxSelect:     1,
				CascadeDelete: true,
				CollectionId:  orgsID,
			},
			&core.EmailField{
				Name:     "email",
				Required: true,
			},
			&core.SelectField{
				Name:      "role",
				Required:  true,
				Values:    []string{"owner", "admin", "member"},
				MaxSelect: 1,
			},
			&core.TextField{
				Name:     "token",
				Required: true,
				Min:      32,
				Max:      128,
			},
			&core.SelectField{
				Name:      "status",
				Required:  true,
				Values:    []string{"pending", "accepted", "rejected", "canceled", "expired"},
				MaxSelect: 1,
			},
			&core.DateField{
				Name:     "expiresAt",
				Required: true,
			},
			&core.RelationField{
				Name:         "inviter",
				Required:     true,
				MaxSelect:    1,
				CollectionId: usersID,
			},
			&core.RelationField{
				Name:         "acceptedBy",
				MaxSelect:    1,
				CollectionId: usersID,
			},
			&core.AutodateField{
				Name:     "created",
				OnCreate: true,
			},
			&core.AutodateField{
				Name:     "updated",
				OnCreate: true,
				OnUpdate: true,
			},
		)
		col.AddIndex("idx_org_invites_token", true, "token", "")
		col.AddIndex("idx_org_invites_org_email", false, "organization, email", "")
		return app.Save(col)
	}
	ensureField(app, col, &core.RelationField{
		Name:          "organization",
		Required:      true,
		MaxSelect:     1,
		CascadeDelete: true,
		CollectionId:  orgsID,
	})
	ensureField(app, col, &core.EmailField{Name: "email", Required: true})
	ensureField(app, col, &core.SelectField{
		Name:      "role",
		Required:  true,
		Values:    []string{"owner", "admin", "member"},
		MaxSelect: 1,
	})
	ensureField(app, col, &core.TextField{Name: "token", Required: true, Min: 32, Max: 128})
	ensureField(app, col, &core.SelectField{
		Name:      "status",
		Required:  true,
		Values:    []string{"pending", "accepted", "rejected", "canceled", "expired"},
		MaxSelect: 1,
	})
	ensureField(app, col, &core.DateField{Name: "expiresAt", Required: true})
	ensureField(app, col, &core.RelationField{
		Name:         "inviter",
		Required:     true,
		MaxSelect:    1,
		CollectionId: usersID,
	})
	ensureField(app, col, &core.RelationField{
		Name:         "acceptedBy",
		MaxSelect:    1,
		CollectionId: usersID,
	})
	return app.Save(col)
}

func ensureTodos(app core.App, usersID, orgsID string) error {
	col, err := app.FindCollectionByNameOrId("todos")
	if err != nil {
		col = core.NewBaseCollection("todos")

		rule := types.Pointer("@request.auth.id != '' && organization.org_members_via_organization.user.id ?= @request.auth.id")
		col.ListRule = rule
		col.ViewRule = rule
		col.CreateRule = rule
		col.UpdateRule = rule
		col.DeleteRule = rule

		col.Fields.Add(
			&core.TextField{
				Name:     "title",
				Required: true,
				Max:      255,
			},
			&core.BoolField{
				Name: "done",
			},
			&core.RelationField{
				Name:          "organization",
				Required:      true,
				MaxSelect:     1,
				CascadeDelete: true,
				CollectionId:  orgsID,
			},
			&core.RelationField{
				Name:          "owner",
				Required:      true,
				MaxSelect:     1,
				CascadeDelete: true,
				CollectionId:  usersID,
			},
			&core.AutodateField{
				Name:     "created",
				OnCreate: true,
			},
			&core.AutodateField{
				Name:     "updated",
				OnCreate: true,
				OnUpdate: true,
			},
		)
		col.AddIndex("idx_todos_org", false, "organization", "")

		return app.Save(col)
	}

	// Existing installs (pre-org template): add the organization link and
	// tighten the API rules. Old personal rows without an org stay in the
	// DB but are invisible to the org-scoped handlers.
	ensureField(app, col, &core.RelationField{
		Name:          "organization",
		Required:      true,
		MaxSelect:     1,
		CascadeDelete: true,
		CollectionId:  orgsID,
	})
	rule := types.Pointer("@request.auth.id != '' && organization.org_members_via_organization.user.id ?= @request.auth.id")
	col.ListRule = rule
	col.ViewRule = rule
	col.CreateRule = rule
	col.UpdateRule = rule
	col.DeleteRule = rule
	return app.Save(col)
}

// ensureField adds field when a collection predates it. Field IDs derive
// from names, so a second boot is a no-op.
func ensureField(app core.App, col *core.Collection, field core.Field) {
	_ = app
	if col.Fields.GetByName(field.GetName()) != nil {
		return
	}
	col.Fields.Add(field)
}
