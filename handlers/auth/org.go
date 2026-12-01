// Package auth holds sign-up, sign-in, sign-out, the identity middleware,
// and the org system (organizations, memberships, email-bound invites).
// Org storage is three base collections; every membership write and every
// invite state change goes through the helpers here so role checks can't
// be bypassed from the client (API rules on these collections stay locked).
package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

// Org collection names.
const (
	CollectionOrgs    = "organizations"
	CollectionMembers = "org_members"
	CollectionInvites = "org_invites"
)

// Roles, lowest privilege last.
const (
	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// Invite statuses.
const (
	InvitePending  = "pending"
	InviteAccepted = "accepted"
	InviteRejected = "rejected"
	InviteCanceled = "canceled"
	InviteExpired  = "expired"
)

// InviteTTL is how long an invite link stays usable.
const InviteTTL = 48 * time.Hour

// Sentinel errors for invite/member flows. Handlers map these to friendly
// pages; callers can errors.Is against them.
var (
	ErrNotMember      = errors.New("not a member of this organization")
	ErrForbidden      = errors.New("forbidden for your role")
	ErrEmailMismatch  = errors.New("invite is for a different email")
	ErrInviteExpired  = errors.New("invite expired")
	ErrInviteUsed     = errors.New("invite is no longer pending")
	ErrAlreadyMember  = errors.New("already a member of this organization")
	ErrLastOwner      = errors.New("organization must keep at least one owner")
	ErrCannotRemove   = errors.New("cannot remove this member")
	ErrInvalidEmail   = errors.New("invalid email")
	ErrInvalidRole    = errors.New("invalid role")
	ErrInvalidOrgName = errors.New("organization name must be 1-100 characters")
)

// OrgMembership pairs an org record with the caller's role in it.
type OrgMembership struct {
	Org  *core.Record
	Role string
}

type ctxKey string

const (
	ctxOrgKey        ctxKey = "org"
	ctxMembershipKey ctxKey = "orgMembership"
)

// OrgFrom returns the organization loaded by RequireOrgMember, or nil.
func OrgFrom(e *core.RequestEvent) *core.Record {
	if v := e.Request.Context().Value(ctxOrgKey); v != nil {
		if rec, ok := v.(*core.Record); ok {
			return rec
		}
	}
	return nil
}

// MembershipFrom returns the caller's membership loaded by RequireOrgMember.
func MembershipFrom(e *core.RequestEvent) *core.Record {
	if v := e.Request.Context().Value(ctxMembershipKey); v != nil {
		if rec, ok := v.(*core.Record); ok {
			return rec
		}
	}
	return nil
}

// CallerRole is the caller's role in the current org, or "".
func CallerRole(e *core.RequestEvent) string {
	if m := MembershipFrom(e); m != nil {
		return m.GetString("role")
	}
	return ""
}

// NormalizeEmail lowercases and trims for invite binding comparisons.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// NewInviteToken returns a 32-byte (43-char base64url) opaque secret.
// It goes in the link path, so it must be unguessable: never derive it
// from an ID or sequence.
func NewInviteToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// ListUserOrgs returns the orgs userID belongs to, newest first, with roles.
func ListUserOrgs(app core.App, userID string) ([]OrgMembership, error) {
	members, err := app.FindRecordsByFilter(
		CollectionMembers, "user = {:user}", "-created", 100, 0,
		dbx.Params{"user": userID},
	)
	if err != nil {
		return nil, err
	}
	out := make([]OrgMembership, 0, len(members))
	for _, m := range members {
		org, err := app.FindRecordById(CollectionOrgs, m.GetString("organization"))
		if err != nil {
			continue // org deleted, cascade will clean up
		}
		out = append(out, OrgMembership{Org: org, Role: m.GetString("role")})
	}
	return out, nil
}

// FindMembership returns the membership record or nil when not a member.
// Missing org also reads as nil (never an error) so IDs can't be probed.
func FindMembership(app core.App, orgID, userID string) (*core.Record, error) {
	members, err := app.FindRecordsByFilter(
		CollectionMembers, "organization = {:org} && user = {:user}", "", 1, 0,
		dbx.Params{"org": orgID, "user": userID},
	)
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return nil, nil
	}
	return members[0], nil
}

// IsOwner / IsAdminOrOwner report role seniority.
func IsOwner(role string) bool          { return role == RoleOwner }
func IsAdminOrOwner(role string) bool   { return role == RoleOwner || role == RoleAdmin }
func validRole(role string) bool        { return role == RoleOwner || role == RoleAdmin || role == RoleMember }
func validInviteRole(role string) bool  { return validRole(role) }

// CanInvite reports whether role may invite newRole.
func CanInvite(callerRole, newRole string) bool {
	switch callerRole {
	case RoleOwner:
		return validInviteRole(newRole)
	case RoleAdmin:
		return newRole == RoleAdmin || newRole == RoleMember
	default:
		return false
	}
}

// CreateOrg creates the org and its first owner membership.
func CreateOrg(app core.App, userID, name string) (*core.Record, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return nil, ErrInvalidOrgName
	}
	orgs, err := app.FindCollectionByNameOrId(CollectionOrgs)
	if err != nil {
		return nil, err
	}
	org := core.NewRecord(orgs)
	org.Set("name", name)
	org.Set("createdBy", userID)
	if err := app.Save(org); err != nil {
		return nil, err
	}
	members, err := app.FindCollectionByNameOrId(CollectionMembers)
	if err != nil {
		return nil, err
	}
	m := core.NewRecord(members)
	m.Set("organization", org.Id)
	m.Set("user", userID)
	m.Set("role", RoleOwner)
	if err := app.Save(m); err != nil {
		_ = app.Delete(org)
		return nil, err
	}
	return org, nil
}

// InviteMember creates (or re-issues) a pending invite. Prior pending
// invites for the same org+email are canceled so only the newest link
// works. Returns ErrAlreadyMember when the email is already in the org.
func InviteMember(app core.App, orgID, inviterID, email, role string) (*core.Record, error) {
	email = NormalizeEmail(email)
	if email == "" || !strings.Contains(email, "@") {
		return nil, ErrInvalidEmail
	}
	if !validInviteRole(role) {
		return nil, ErrInvalidRole
	}
	inviterMembership, err := FindMembership(app, orgID, inviterID)
	if err != nil {
		return nil, err
	}
	if inviterMembership == nil {
		return nil, ErrNotMember
	}
	if !CanInvite(inviterMembership.GetString("role"), role) {
		return nil, ErrForbidden
	}
	if _, err := app.FindRecordById(CollectionOrgs, orgID); err != nil {
		return nil, ErrNotMember
	}
	// Already a member? Resolve via users collection then membership.
	if user, err := app.FindAuthRecordByEmail("users", email); err == nil {
		if m, _ := FindMembership(app, orgID, user.Id); m != nil {
			return nil, ErrAlreadyMember
		}
	}
	// Cancel prior pending invites for the same slot (resend semantics).
	prior, err := app.FindRecordsByFilter(
		CollectionInvites, "organization = {:org} && email = {:email} && status = 'pending'", "", 50, 0,
		dbx.Params{"org": orgID, "email": email},
	)
	if err != nil {
		return nil, err
	}
	for _, p := range prior {
		p.Set("status", InviteCanceled)
		if err := app.Save(p); err != nil {
			return nil, err
		}
	}
	token, err := NewInviteToken()
	if err != nil {
		return nil, err
	}
	col, err := app.FindCollectionByNameOrId(CollectionInvites)
	if err != nil {
		return nil, err
	}
	inv := core.NewRecord(col)
	inv.Set("organization", orgID)
	inv.Set("email", email)
	inv.Set("role", role)
	inv.Set("token", token)
	inv.Set("status", InvitePending)
	inv.Set("expiresAt", types.NowDateTime().Add(InviteTTL))
	inv.Set("inviter", inviterID)
	if err := app.Save(inv); err != nil {
		return nil, err
	}
	return inv, nil
}

// FindInviteByToken loads an invite by its secret token. Unknown tokens
// return (nil, nil) so handlers render the generic expired/invalid page.
func FindInviteByToken(app core.App, token string) (*core.Record, error) {
	if token == "" {
		return nil, nil
	}
	invites, err := app.FindRecordsByFilter(
		CollectionInvites, "token = {:token}", "", 1, 0,
		dbx.Params{"token": token},
	)
	if err != nil {
		return nil, err
	}
	if len(invites) == 0 {
		return nil, nil
	}
	return invites[0], nil
}

// InviteLive marks past-due pending invites expired and reports whether
// inv is currently acceptable. It persists the expiry flip as a side
// effect so stale rows don't linger as pending.
func InviteLive(app core.App, inv *core.Record) bool {
	if inv.GetString("status") != InvitePending {
		return false
	}
	exp := inv.Get("expiresAt")
	var expTime types.DateTime
	switch v := exp.(type) {
	case types.DateTime:
		expTime = v
	default:
		parsed, err := types.ParseDateTime(exp)
		if err != nil {
			return false
		}
		expTime = parsed
	}
	if !expTime.IsZero() && !types.NowDateTime().Before(expTime) {
		inv.Set("status", InviteExpired)
		_ = app.Save(inv)
		return false
	}
	return true
}

// AcceptInvite adds userID to the invite's org. It enforces pending,
// expiry, and email binding (users.email must equal invite.email).
// Already-members get ErrAlreadyMember so handlers can link home.
func AcceptInvite(app core.App, inv *core.Record, userID string) error {
	if inv.GetString("status") != InvitePending {
		return ErrInviteUsed
	}
	if !InviteLive(app, inv) {
		return ErrInviteExpired
	}
	user, err := app.FindRecordById("users", userID)
	if err != nil {
		return err
	}
	if NormalizeEmail(user.GetString("email")) != NormalizeEmail(inv.GetString("email")) {
		return ErrEmailMismatch
	}
	orgID := inv.GetString("organization")
	if m, _ := FindMembership(app, orgID, userID); m != nil {
		return ErrAlreadyMember
	}
	col, err := app.FindCollectionByNameOrId(CollectionMembers)
	if err != nil {
		return err
	}
	m := core.NewRecord(col)
	m.Set("organization", orgID)
	m.Set("user", userID)
	m.Set("role", inv.GetString("role"))
	if err := app.Save(m); err != nil {
		// Unique-index race: someone accepted concurrently.
		if existing, _ := FindMembership(app, orgID, userID); existing != nil {
			return ErrAlreadyMember
		}
		return err
	}
	inv.Set("status", InviteAccepted)
	inv.Set("acceptedBy", userID)
	return app.Save(inv)
}

// RejectInvite marks a pending invite rejected. Email binding still
// applies: only the invited address may reject it.
func RejectInvite(app core.App, inv *core.Record, userID string) error {
	if inv.GetString("status") != InvitePending || !InviteLive(app, inv) {
		return ErrInviteUsed
	}
	user, err := app.FindRecordById("users", userID)
	if err != nil {
		return err
	}
	if NormalizeEmail(user.GetString("email")) != NormalizeEmail(inv.GetString("email")) {
		return ErrEmailMismatch
	}
	inv.Set("status", InviteRejected)
	return app.Save(inv)
}

// CancelInvite lets an owner/admin void a pending invite.
func CancelInvite(app core.App, orgID, callerID, inviteID string) error {
	m, err := FindMembership(app, orgID, callerID)
	if err != nil {
		return err
	}
	if m == nil {
		return ErrNotMember
	}
	if !IsAdminOrOwner(m.GetString("role")) {
		return ErrForbidden
	}
	inv, err := app.FindRecordById(CollectionInvites, inviteID)
	if err != nil || inv.GetString("organization") != orgID {
		return ErrInviteUsed
	}
	if inv.GetString("status") != InvitePending {
		return ErrInviteUsed
	}
	inv.Set("status", InviteCanceled)
	return app.Save(inv)
}

// CountOwners counts owner memberships, for the last-owner guard.
func CountOwners(app core.App, orgID string) (int, error) {
	n, err := app.CountRecords(CollectionMembers,
		dbx.HashExp{"organization": orgID, "role": RoleOwner})
	return int(n), err
}

// ChangeRole updates a member's role. Only owners may grant/revoke owner;
// admins may move member<->admin. Demoting the last owner fails.
func ChangeRole(app core.App, orgID, callerID, memberID, newRole string) error {
	if !validRole(newRole) {
		return ErrInvalidRole
	}
	caller, err := FindMembership(app, orgID, callerID)
	if err != nil {
		return err
	}
	if caller == nil {
		return ErrNotMember
	}
	callerRole := caller.GetString("role")
	target, err := app.FindRecordById(CollectionMembers, memberID)
	if err != nil || target.GetString("organization") != orgID {
		return ErrCannotRemove
	}
	targetRole := target.GetString("role")
	// Owners manage everything; admins only member<->admin.
	if IsOwner(callerRole) {
		// allowed, fall through to last-owner guard below
	} else if callerRole == RoleAdmin {
		if targetRole == RoleOwner || newRole == RoleOwner {
			return ErrForbidden
		}
	} else {
		return ErrForbidden
	}
	if IsOwner(targetRole) && !IsOwner(newRole) {
		n, err := CountOwners(app, orgID)
		if err != nil {
			return err
		}
		if n <= 1 {
			return ErrLastOwner
		}
	}
	target.Set("role", newRole)
	return app.Save(target)
}

// RemoveMember removes memberID from the org. Admins can't touch owners;
// removing the last owner fails. Self-removal goes through the same path
// (leave = remove self).
func RemoveMember(app core.App, orgID, callerID, memberID string) error {
	caller, err := FindMembership(app, orgID, callerID)
	if err != nil {
		return err
	}
	if caller == nil {
		return ErrNotMember
	}
	callerRole := caller.GetString("role")
	target, err := app.FindRecordById(CollectionMembers, memberID)
	if err != nil || target.GetString("organization") != orgID {
		return ErrCannotRemove
	}
	if target.GetString("role") == RoleOwner {
		if !IsOwner(callerRole) {
			return ErrForbidden
		}
		n, err := CountOwners(app, orgID)
		if err != nil {
			return err
		}
		if n <= 1 {
			return ErrLastOwner
		}
	} else if !IsAdminOrOwner(callerRole) {
		// Plain members may only remove themselves (leave).
		if target.GetString("user") != callerID {
			return ErrForbidden
		}
	}
	return app.Delete(target)
}

// RequireOrgMember loads the org from the {orgId} path value and requires
// the caller to hold one of roles (empty = any member). The org and the
// membership are stashed in the request context for OrgFrom/MembershipFrom.
// Non-members get a 404 (same as unknown org: no probing).
func RequireOrgMember(roles ...string) func(next func(e *core.RequestEvent) error) func(e *core.RequestEvent) error {
	allowed := map[string]bool{}
	for _, r := range roles {
		allowed[r] = true
	}
	return func(next func(e *core.RequestEvent) error) func(e *core.RequestEvent) error {
		return RequireAuth(func(e *core.RequestEvent) error {
			orgID := e.Request.PathValue("orgId")
			org, err := e.App.FindRecordById(CollectionOrgs, orgID)
			if err != nil {
				return e.String(404, "organization not found")
			}
			m, err := FindMembership(e.App, org.Id, e.Auth.Id)
			if err != nil {
				return e.String(500, "could not load membership")
			}
			if m == nil {
				return e.String(404, "organization not found")
			}
			if len(allowed) > 0 && !allowed[m.GetString("role")] {
				return e.String(403, "forbidden for your role")
			}
			ctx := context.WithValue(e.Request.Context(), ctxOrgKey, org)
			ctx = context.WithValue(ctx, ctxMembershipKey, m)
			e.Request = e.Request.WithContext(ctx)
			return next(e)
		})
	}
}
