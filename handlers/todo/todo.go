// Package todo holds the org-scoped todo routes. Every handler sits behind
// auth.RequireOrgMember: the org comes from the URL, membership (and role)
// from the auth package. Todos carry organization + owner (creator).
package todo

import (
	"errors"
	"net/http"
	"strings"

	"go-htmx-template/handlers"
	"go-htmx-template/handlers/auth"
	"go-htmx-template/templates"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Register wires the landing page plus the org-scoped todo routes.
func Register(se *core.ServeEvent, d handlers.Deps) {
	se.Router.GET("/", auth.WithAuth(handleLanding(d)))
	se.Router.GET("/d/{orgId}/todos", auth.RequireOrgMember()(handlePage(d)))
	se.Router.GET("/d/{orgId}/todos-fragment", auth.RequireOrgMember()(handleFragment(d)))
	se.Router.POST("/d/{orgId}/todos", auth.RequireOrgMember()(handleAdd(d)))
	se.Router.POST("/d/{orgId}/todos/{id}/toggle", auth.RequireOrgMember()(handleToggle(d)))
	se.Router.DELETE("/d/{orgId}/todos/{id}", auth.RequireOrgMember()(handleDelete(d)))
}

// listTodos returns the org's todos, oldest first. Server-side Go calls
// bypass PB API rules, so the organization filter here is the access
// control (the gate already proved membership).
func listTodos(app core.App, orgID string) ([]templates.Todo, map[string]string, error) {
	records, err := app.FindRecordsByFilter(
		"todos",
		"organization = {:org}",
		"-created",
		200, 0,
		dbx.Params{"org": orgID},
	)
	if err != nil {
		return nil, nil, err
	}
	out := make([]templates.Todo, 0, len(records))
	authors := make(map[string]string, len(records))
	for _, r := range records {
		out = append(out, templates.Todo{
			ID:    r.Id,
			Title: r.GetString("title"),
			Done:  r.GetBool("done"),
		})
		if u, err := app.FindRecordById("users", r.GetString("owner")); err == nil {
			authors[r.Id] = u.GetString("email")
		}
	}
	return out, authors, nil
}

// orgTodo loads the todo and proves it belongs to the org. Missing or
// foreign records both read as 404 so IDs can't be probed.
func orgTodo(app core.App, id, orgID string) (*core.Record, error) {
	if id == "" {
		return nil, errors.New("todo not found")
	}
	t, err := app.FindRecordById("todos", id)
	if err != nil || t.GetString("organization") != orgID {
		return nil, errors.New("todo not found")
	}
	return t, nil
}

func dashboardProps(e *core.RequestEvent) (templates.OrgOption, []templates.OrgOption, string) {
	org := auth.OrgFrom(e)
	role := auth.CallerRole(e)
	email := e.Auth.GetString("email")
	memberships, _ := auth.ListUserOrgs(e.App, e.Auth.Id)
	opts := make([]templates.OrgOption, 0, len(memberships))
	for _, m := range memberships {
		opts = append(opts, templates.OrgOption{ID: m.Org.Id, Name: m.Org.GetString("name"), Role: m.Role, Email: email})
	}
	return templates.OrgOption{ID: org.Id, Name: org.GetString("name"), Role: role, Email: email}, opts, email
}

// handleLanding keeps / as the front door: anonymous visitors get the
// sign-in pitch, members bounce straight into their dashboard.
func handleLanding(d handlers.Deps) func(e *core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		if e.Auth == nil {
			return handlers.Render(e, templates.Page(nil, ""))
		}
		return handlers.Redirect(e, "/d/")
	}
}

func handlePage(d handlers.Deps) func(e *core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		org := auth.OrgFrom(e)
		todos, authors, err := listTodos(e.App, org.Id)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		current, opts, email := dashboardProps(e)
		return handlers.Render(e, templates.OrgTodosPage(current, opts, email, todos, authors))
	}
}

// handleFragment re-renders just the list. The realtime.js bridge refetches
// it on PB realtime events (triggered as pb-todos-changed).
func handleFragment(d handlers.Deps) func(e *core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		org := auth.OrgFrom(e)
		todos, authors, err := listTodos(e.App, org.Id)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		return handlers.Render(e, templates.OrgTodoList(org.Id, todos, authors))
	}
}

func handleAdd(d handlers.Deps) func(e *core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		org := auth.OrgFrom(e)
		title := strings.TrimSpace(e.Request.FormValue("title"))
		if title == "" {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: errors.New("title cannot be empty"), Code: http.StatusUnprocessableEntity})
		}
		collection, err := e.App.FindCollectionByNameOrId("todos")
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		record := core.NewRecord(collection)
		record.Set("title", title)
		record.Set("done", false)
		record.Set("organization", org.Id)
		record.Set("owner", e.Auth.Id)
		if err := e.App.Save(record); err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		todos, authors, err := listTodos(e.App, org.Id)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		return handlers.Render(e, templates.OrgTodoList(org.Id, todos, authors))
	}
}

func handleToggle(d handlers.Deps) func(e *core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		org := auth.OrgFrom(e)
		id := e.Request.PathValue("id")
		trace.SpanFromContext(e.Request.Context()).SetAttributes(attribute.String("id", id))
		t, err := orgTodo(e.App, id, org.Id)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: errors.New("todo not found"), Code: http.StatusNotFound})
		}
		t.Set("done", !t.GetBool("done"))
		if err := e.App.Save(t); err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		todos, authors, err := listTodos(e.App, org.Id)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		return handlers.Render(e, templates.OrgTodoList(org.Id, todos, authors))
	}
}

func handleDelete(d handlers.Deps) func(e *core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		org := auth.OrgFrom(e)
		id := e.Request.PathValue("id")
		trace.SpanFromContext(e.Request.Context()).SetAttributes(attribute.String("id", id))
		_, deleteSpan := d.Tel.Tracer.Start(e.Request.Context(), "db.delete")
		defer deleteSpan.End()
		t, err := orgTodo(e.App, id, org.Id)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: errors.New("todo not found"), Code: http.StatusNotFound})
		}
		if err := e.App.Delete(t); err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError, Spans: []trace.Span{deleteSpan}})
		}
		todos, authors, err := listTodos(e.App, org.Id)
		if err != nil {
			return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
		}
		return handlers.Render(e, templates.OrgTodoList(org.Id, todos, authors))
	}
}
