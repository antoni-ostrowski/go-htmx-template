// Dashboard (/d/) and invite-link handlers. All org reads go through the
// RequireOrgMember gate; all writes through the org.go helpers.
package auth

import (
	"net/http"
	"strings"

	"go-htmx-template/handlers"
	"go-htmx-template/templates"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func orgOptions(app core.App, userID, email string) ([]templates.OrgOption, error) {
	memberships, err := ListUserOrgs(app, userID)
	if err != nil {
		return nil, err
	}
	out := make([]templates.OrgOption, 0, len(memberships))
	for _, m := range memberships {
		out = append(out, templates.OrgOption{
			ID:    m.Org.Id,
			Name:  m.Org.GetString("name"),
			Role:  m.Role,
			Email: email,
		})
	}
	return out, nil
}

func currentOption(org *core.Record, role, email string) templates.OrgOption {
	return templates.OrgOption{ID: org.Id, Name: org.GetString("name"), Role: role, Email: email}
}

func handleOrgPicker(d handlers.Deps) func(e *core.RequestEvent) error {
	return RequireAuth(func(e *core.RequestEvent) error {
		opts, err := orgOptions(e.App, e.Auth.Id, e.Auth.GetString("email"))
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		return handlers.Render(e, templates.OrgPicker(opts, e.Auth.GetString("email"), ""))
	})
}

func handleOrgCreate(d handlers.Deps) func(e *core.RequestEvent) error {
	return RequireAuth(func(e *core.RequestEvent) error {
		name := strings.TrimSpace(e.Request.FormValue("name"))
		org, err := CreateOrg(e.App, e.Auth.Id, name)
		if err != nil {
			opts, _ := orgOptions(e.App, e.Auth.Id, e.Auth.GetString("email"))
			msg := "could not create organization"
			if err == ErrInvalidOrgName {
				msg = "name must be 1-100 characters"
			}
			return handlers.RenderWithCode(e, templates.OrgPicker(opts, e.Auth.GetString("email"), msg), http.StatusUnprocessableEntity)
		}
		return handlers.Redirect(e, "/d/"+org.Id+"/")
	})
}

func handleOrgHome(d handlers.Deps) func(e *core.RequestEvent) error {
	return RequireOrgMember()(func(e *core.RequestEvent) error {
		org := OrgFrom(e)
		role := CallerRole(e)
		email := e.Auth.GetString("email")
		opts, err := orgOptions(e.App, e.Auth.Id, email)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		memberCount, _ := e.App.CountRecords(CollectionMembers, dbx.HashExp{"organization": org.Id})
		pending, _ := e.App.CountRecords(CollectionInvites, dbx.HashExp{"organization": org.Id, "status": InvitePending})
		todoCount, _ := e.App.CountRecords("todos", dbx.HashExp{"organization": org.Id})
		return handlers.Render(e, templates.OrgHome(currentOption(org, role, email), opts, int(memberCount), int(pending), int(todoCount)))
	})
}

func memberRows(e *core.RequestEvent, org *core.Record) ([]templates.MemberRow, string) {
	callerID := e.Auth.Id
	callerRole := CallerRole(e)
	members, err := e.App.FindRecordsByFilter(
		CollectionMembers, "organization = {:org}", "created", 200, 0,
		dbx.Params{"org": org.Id},
	)
	if err != nil {
		return nil, "could not load members"
	}
	rows := make([]templates.MemberRow, 0, len(members))
	for _, m := range members {
		userID := m.GetString("user")
		user, _ := e.App.FindRecordById("users", userID)
		email := ""
		if user != nil {
			email = user.GetString("email")
		}
		targetRole := m.GetString("role")
		row := templates.MemberRow{ID: m.Id, Email: email, Role: targetRole, IsSelf: userID == callerID}
		switch callerRole {
		case RoleOwner:
			row.CanChangeRole = true
			row.CanGrantOwner = true
			row.CanRemove = true
		case RoleAdmin:
			if targetRole != RoleOwner {
				row.CanChangeRole = true
				row.CanRemove = true
			}
		default:
			row.CanRemove = row.IsSelf
		}
		rows = append(rows, row)
	}
	return rows, ""
}

func handleMembers(d handlers.Deps) func(e *core.RequestEvent) error {
	return RequireOrgMember()(func(e *core.RequestEvent) error {
		org := OrgFrom(e)
		role := CallerRole(e)
		email := e.Auth.GetString("email")
		opts, err := orgOptions(e.App, e.Auth.Id, email)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		rows, _ := memberRows(e, org)
		return handlers.Render(e, templates.MembersPage(currentOption(org, role, email), opts, email, rows, ""))
	})
}

func renderMembersWithErr(e *core.RequestEvent, msg string, code int) error {
	org := OrgFrom(e)
	role := CallerRole(e)
	email := e.Auth.GetString("email")
	opts, _ := orgOptions(e.App, e.Auth.Id, email)
	rows, _ := memberRows(e, org)
	return handlers.RenderWithCode(e, templates.MembersPage(currentOption(org, role, email), opts, email, rows, msg), code)
}

func memberErrMsg(err error) string {
	switch err {
	case ErrLastOwner:
		return "organization must keep at least one owner"
	case ErrForbidden:
		return "forbidden for your role"
	case ErrCannotRemove:
		return "member not found"
	default:
		return "could not update member"
	}
}

func handleMemberRole(d handlers.Deps) func(e *core.RequestEvent) error {
	return RequireOrgMember()(func(e *core.RequestEvent) error {
		org := OrgFrom(e)
		newRole := strings.TrimSpace(e.Request.FormValue("role"))
		if err := ChangeRole(e.App, org.Id, e.Auth.Id, e.Request.PathValue("memberId"), newRole); err != nil {
			return renderMembersWithErr(e, memberErrMsg(err), http.StatusUnprocessableEntity)
		}
		return handlers.Redirect(e, "/d/"+org.Id+"/members")
	})
}

func handleMemberRemove(d handlers.Deps) func(e *core.RequestEvent) error {
	return RequireOrgMember()(func(e *core.RequestEvent) error {
		org := OrgFrom(e)
		memberID := e.Request.PathValue("memberId")
		// Was it self? Check before delete for the redirect target.
		target, _ := e.App.FindRecordById(CollectionMembers, memberID)
		selfLeave := target != nil && target.GetString("user") == e.Auth.Id
		if err := RemoveMember(e.App, org.Id, e.Auth.Id, memberID); err != nil {
			return renderMembersWithErr(e, memberErrMsg(err), http.StatusUnprocessableEntity)
		}
		if selfLeave {
			return handlers.Redirect(e, "/d/")
		}
		return handlers.Redirect(e, "/d/"+org.Id+"/members")
	})
}

func inviteRows(invites []*core.Record) []templates.InviteRow {
	rows := make([]templates.InviteRow, 0, len(invites))
	for _, inv := range invites {
		rows = append(rows, templates.InviteRow{
			ID:     inv.Id,
			Email:  inv.GetString("email"),
			Role:   inv.GetString("role"),
			Status: inv.GetString("status"),
			Link:   "/invites/" + inv.GetString("token"),
		})
	}
	return rows
}

func handleInvites(d handlers.Deps) func(e *core.RequestEvent) error {
	return RequireOrgMember()(func(e *core.RequestEvent) error {
		org := OrgFrom(e)
		role := CallerRole(e)
		email := e.Auth.GetString("email")
		opts, err := orgOptions(e.App, e.Auth.Id, email)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		invites, err := e.App.FindRecordsByFilter(
			CollectionInvites, "organization = {:org}", "-created", 100, 0,
			dbx.Params{"org": org.Id},
		)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		return handlers.Render(e, templates.InvitesPage(
			currentOption(org, role, email), opts, email,
			inviteRows(invites), CanInvite(role, RoleMember), "",
		))
	})
}

func renderInvitesWithErr(e *core.RequestEvent, msg string, code int) error {
	org := OrgFrom(e)
	role := CallerRole(e)
	email := e.Auth.GetString("email")
	opts, _ := orgOptions(e.App, e.Auth.Id, email)
	invites, _ := e.App.FindRecordsByFilter(
		CollectionInvites, "organization = {:org}", "-created", 100, 0,
		dbx.Params{"org": org.Id},
	)
	return handlers.RenderWithCode(e, templates.InvitesPage(
		currentOption(org, role, email), opts, email,
		inviteRows(invites), CanInvite(role, RoleMember), msg,
	), code)
}

func handleInviteCreate(d handlers.Deps) func(e *core.RequestEvent) error {
	return RequireOrgMember()(func(e *core.RequestEvent) error {
		org := OrgFrom(e)
		email := NormalizeEmail(e.Request.FormValue("email"))
		role := strings.TrimSpace(e.Request.FormValue("role"))
		if role == "" {
			role = RoleMember
		}
		if _, err := InviteMember(e.App, org.Id, e.Auth.Id, email, role); err != nil {
			msg := "could not create invite"
			code := http.StatusUnprocessableEntity
			switch err {
			case ErrAlreadyMember:
				msg = email + " is already a member"
			case ErrForbidden:
				msg = "forbidden for your role"
				code = http.StatusForbidden
			case ErrInvalidEmail:
				msg = "enter a valid email"
			case ErrInvalidRole:
				msg = "invalid role"
			}
			return renderInvitesWithErr(e, msg, code)
		}
		return handlers.Redirect(e, "/d/"+org.Id+"/invites")
	})
}

func handleInviteCancel(d handlers.Deps) func(e *core.RequestEvent) error {
	return RequireOrgMember()(func(e *core.RequestEvent) error {
		org := OrgFrom(e)
		if err := CancelInvite(e.App, org.Id, e.Auth.Id, e.Request.PathValue("inviteId")); err != nil {
			return renderInvitesWithErr(e, "could not cancel invite", http.StatusUnprocessableEntity)
		}
		return handlers.Redirect(e, "/d/"+org.Id+"/invites")
	})
}

func deadReason(inv *core.Record) string {
	switch inv.GetString("status") {
	case InviteAccepted:
		return "this invite was already accepted."
	case InviteRejected:
		return "this invite was declined."
	case InviteCanceled:
		return "this invite was canceled by the organization."
	case InviteExpired:
		return "this invite expired. Ask for a new one."
	default:
		return "this invite expired or was replaced. Ask for a new one."
	}
}

func handleInvitePage(d handlers.Deps) func(e *core.RequestEvent) error {
	return WithAuth(func(e *core.RequestEvent) error {
		token := e.Request.PathValue("token")
		inv, err := FindInviteByToken(e.App, token)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		if inv == nil {
			return handlers.Render(e, templates.InviteDead("unknown invite link. Ask for a new one."))
		}
		org, err := e.App.FindRecordById(CollectionOrgs, inv.GetString("organization"))
		if err != nil {
			return handlers.Render(e, templates.InviteDead("this organization no longer exists."))
		}
		if e.Auth == nil {
			return handlers.Render(e, templates.InviteAnon(org.GetString("name"), inv.GetString("email"), token))
		}
		if m, _ := FindMembership(e.App, org.Id, e.Auth.Id); m != nil {
			return handlers.Render(e, templates.InviteAlreadyMember(org.GetString("name"), org.Id))
		}
		if inv.GetString("status") != InvitePending || !InviteLive(e.App, inv) {
			return handlers.Render(e, templates.InviteDead(deadReason(inv)))
		}
		sessionEmail := NormalizeEmail(e.Auth.GetString("email"))
		wrong := sessionEmail != NormalizeEmail(inv.GetString("email"))
		return handlers.Render(e, templates.InviteReady(
			org.GetString("name"), inv.GetString("email"), e.Auth.GetString("email"),
			inv.GetString("role"), token, "", wrong,
		))
	})
}

func handleInviteAccept(d handlers.Deps) func(e *core.RequestEvent) error {
	return RequireAuth(func(e *core.RequestEvent) error {
		token := e.Request.PathValue("token")
		inv, err := FindInviteByToken(e.App, token)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		if inv == nil {
			return handlers.Render(e, templates.InviteDead("unknown invite link. Ask for a new one."))
		}
		orgID := inv.GetString("organization")
		org, orgErr := e.App.FindRecordById(CollectionOrgs, orgID)
		if err := AcceptInvite(e.App, inv, e.Auth.Id); err != nil {
			switch err {
			case ErrAlreadyMember:
				if orgErr == nil {
					return handlers.Render(e, templates.InviteAlreadyMember(org.GetString("name"), org.Id))
				}
				return handlers.Redirect(e, "/d/")
			case ErrEmailMismatch:
				if orgErr != nil {
					return handlers.Render(e, templates.InviteDead("this organization no longer exists."))
				}
				return handlers.RenderWithCode(e, templates.InviteReady(
					org.GetString("name"), inv.GetString("email"), e.Auth.GetString("email"),
					inv.GetString("role"), token, "", true,
				), http.StatusForbidden)
			default:
				return handlers.Render(e, templates.InviteDead(deadReason(inv)))
			}
		}
		return handlers.Redirect(e, "/d/"+orgID+"/")
	})
}

func handleInviteReject(d handlers.Deps) func(e *core.RequestEvent) error {
	return RequireAuth(func(e *core.RequestEvent) error {
		token := e.Request.PathValue("token")
		inv, err := FindInviteByToken(e.App, token)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		if inv == nil {
			return handlers.Render(e, templates.InviteDead("unknown invite link. Ask for a new one."))
		}
		if err := RejectInvite(e.App, inv, e.Auth.Id); err != nil {
			return handlers.Render(e, templates.InviteDead(deadReason(inv)))
		}
		return handlers.Redirect(e, "/d/")
	})
}
