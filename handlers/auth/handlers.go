// Route table and HTTP handlers for sign-up, sign-in, and sign-out.
// Identity and cookie helpers live in auth.go; org helpers in org.go and
// dashboard/invite routes in org_handlers.go.
package auth

import (
	"log/slog"
	"net/http"
	"strings"

	"go-htmx-template/handlers"
	"go-htmx-template/templates"

	"github.com/pocketbase/pocketbase/core"
)

// Register wires the auth + org + invite routes onto the PB router.
func Register(se *core.ServeEvent, d handlers.Deps) {
	se.Router.GET("/signup", showSignup(d))
	se.Router.POST("/signup", handleSignup(d))
	se.Router.GET("/signin", showSignin(d))
	se.Router.POST("/signin", handleSignin(d))
	se.Router.POST("/signout", handleSignout(d))

	se.Router.GET("/d/", handleOrgPicker(d))
	se.Router.POST("/d/orgs", handleOrgCreate(d))
	se.Router.GET("/d/{orgId}/", handleOrgHome(d))
	se.Router.GET("/d/{orgId}/members", handleMembers(d))
	se.Router.POST("/d/{orgId}/members/{memberId}/role", handleMemberRole(d))
	se.Router.POST("/d/{orgId}/members/{memberId}/remove", handleMemberRemove(d))
	se.Router.GET("/d/{orgId}/invites", handleInvites(d))
	se.Router.POST("/d/{orgId}/invites", handleInviteCreate(d))
	se.Router.POST("/d/{orgId}/invites/{inviteId}/cancel", handleInviteCancel(d))

	se.Router.GET("/invites/{token}", handleInvitePage(d))
	se.Router.POST("/invites/{token}/accept", handleInviteAccept(d))
	se.Router.POST("/invites/{token}/reject", handleInviteReject(d))
}

// safeNext allows post-login bounces only to dashboard and invite paths.
func safeNext(v string) string {
	if !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") {
		return ""
	}
	if strings.HasPrefix(v, "/d/") || strings.HasPrefix(v, "/d") && (v == "/d" || v == "/d/") {
		return v
	}
	if strings.HasPrefix(v, "/invites/") {
		return v
	}
	return ""
}

func nextFrom(e *core.RequestEvent) string {
	if v := safeNext(e.Request.URL.Query().Get("next")); v != "" {
		return v
	}
	return safeNext(e.Request.FormValue("next"))
}

func showSignup(d handlers.Deps) func(e *core.RequestEvent) error {
	return WithAuth(func(e *core.RequestEvent) error {
		if e.Auth != nil {
			if n := nextFrom(e); n != "" {
				return handlers.Redirect(e, n)
			}
			return handlers.Redirect(e, "/d/")
		}
		return handlers.Render(e, templates.SignupWithNext("", e.Request.URL.Query().Get("next")))
	})
}

func handleSignup(d handlers.Deps) func(e *core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		next := nextFrom(e)
		email := strings.TrimSpace(e.Request.FormValue("email"))
		password := e.Request.FormValue("password")
		fail := func(msg string, code int) error {
			return handlers.RenderWithCode(e, templates.SignupWithNext(msg, next), code)
		}
		if email == "" {
			return fail("email cannot be empty", http.StatusUnprocessableEntity)
		}
		if len(password) < 8 {
			return fail("password must be at least 8 characters", http.StatusUnprocessableEntity)
		}
		app := e.App
		// 409 on taken email leaks existence (enumeration). Intentional
		// here: signup UX like GitHub does the same; login stays generic.
		// If you need privacy, return 422 "could not create account" for
		// both branches instead.
		if _, err := app.FindAuthRecordByEmail("users", email); err == nil {
			return fail("email is taken", http.StatusConflict)
		}
		collection, err := app.FindCollectionByNameOrId("users")
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		record := core.NewRecord(collection)
		record.Set("email", email)
		record.Set("password", password)
		if err := app.Save(record); err != nil {
			// Usually a validation error (bad email format, duplicate race).
			slog.DebugContext(e.Request.Context(), "signup save failed", "err", err)
			return fail("could not create account", http.StatusUnprocessableEntity)
		}
		if err := login(e, record); err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		if next == "" {
			next = "/d/"
		}
		return handlers.Redirect(e, next)
	}
}

func showSignin(d handlers.Deps) func(e *core.RequestEvent) error {
	return WithAuth(func(e *core.RequestEvent) error {
		if e.Auth != nil {
			if n := nextFrom(e); n != "" {
				return handlers.Redirect(e, n)
			}
			return handlers.Redirect(e, "/d/")
		}
		return handlers.Render(e, templates.SigninWithNext("", e.Request.URL.Query().Get("next")))
	})
}

func handleSignin(d handlers.Deps) func(e *core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		next := nextFrom(e)
		email := strings.TrimSpace(e.Request.FormValue("email"))
		password := e.Request.FormValue("password")
		record, err := e.App.FindAuthRecordByEmail("users", email)
		if err != nil || !record.ValidatePassword(password) {
			return handlers.RenderWithCode(e, templates.SigninWithNext("invalid email or password", next), http.StatusUnauthorized)
		}
		if err := login(e, record); err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		if next == "" {
			next = "/d/"
		}
		return handlers.Redirect(e, next)
	}
}

func handleSignout(d handlers.Deps) func(e *core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		logout(e)
		return handlers.Redirect(e, "/signin")
	}
}
