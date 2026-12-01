// Integration suite: critical paths only, driven through PocketBase's
// ApiScenario harness (real router + hooks, isolated temp SQLite per
// scenario). PB's own features (realtime, admin, API) are not tested here.
package integration_test

import (
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"go-htmx-template/handlers"
	"go-htmx-template/handlers/auth"
	"go-htmx-template/migrations"
	"go-htmx-template/server"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"go.opentelemetry.io/otel"
)

func TestMain(m *testing.M) {
	// Handlers log via slog.Default; silence it so test output stays clean.
	// main.go sets the real fan-out handler in prod the same way.
	slog.SetDefault(slog.New(slog.DiscardHandler))
	os.Exit(m.Run())
}

func testDeps() handlers.Deps {
	return handlers.Deps{
		Tel: &handlers.Telemetry{Tracer: otel.Tracer("test"), Meter: otel.Meter("test")},
	}
}

func setupTestApp(t testing.TB) *tests.TestApp {
	testApp, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	if err := migrations.EnsureCollections(testApp); err != nil {
		t.Fatal(err)
	}
	server.BindAppHooks(testApp, testDeps())
	return testApp
}

func seedUser(t testing.TB, app *tests.TestApp, email string) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("email", email)
	rec.Set("password", "password123")
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func seedOrg(t testing.TB, app *tests.TestApp, ownerID, name string) *core.Record {
	t.Helper()
	org, err := auth.CreateOrg(app, ownerID, name)
	if err != nil {
		t.Fatal(err)
	}
	return org
}

func seedTodo(t testing.TB, app *tests.TestApp, orgID, ownerID, id, title string) {
	t.Helper()
	col, err := app.FindCollectionByNameOrId("todos")
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("id", id)
	rec.Set("title", title)
	rec.Set("done", false)
	rec.Set("organization", orgID)
	rec.Set("owner", ownerID)
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
}

func seedInvite(t testing.TB, app *tests.TestApp, orgID, inviterID, email, role string) *core.Record {
	t.Helper()
	inv, err := auth.InviteMember(app, orgID, inviterID, email, role)
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func tokenFor(t testing.TB, rec *core.Record) string {
	t.Helper()
	token, err := rec.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func formBody(t testing.TB, values url.Values) *strings.Reader {
	t.Helper()
	return strings.NewReader(values.Encode())
}

const formHeaders = "application/x-www-form-urlencoded"

// Anonymous GET / renders sign-in entry points, no dashboard.
func TestBasic_Anonymous(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:   "anonymous page",
		Method: http.MethodGet,
		URL:    "/",
		Headers: map[string]string{
			"Content-Type": formHeaders,
		},
		ExpectedStatus:     http.StatusOK,
		ExpectedContent:    []string{"/signin"},
		NotExpectedContent: []string{`hx-post="/todos"`},
		TestAppFactory:     setupTestApp,
	}
	scenario.Test(t)
}

// Signup creates the user, sets the cookie, and bounces to /d/.
func TestBasic_Signup(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:   "signup",
		Method: http.MethodPost,
		URL:    "/signup",
		Body: formBody(t, url.Values{
			"email":    {"alice@example.com"},
			"password": {"password123"},
		}),
		Headers: map[string]string{
			"Content-Type": formHeaders,
		},
		ExpectedStatus: http.StatusSeeOther,
		AfterTestFunc: func(t testing.TB, app *tests.TestApp, res *http.Response) {
			if loc := res.Header.Get("Location"); loc != "/d/" {
				t.Fatalf("Location = %q, want /d/", loc)
			}
			if cookie := res.Header.Get("Set-Cookie"); !strings.Contains(cookie, "pb_auth=") {
				t.Fatalf("missing pb_auth cookie: %q", cookie)
			}
			if _, err := app.FindAuthRecordByEmail("users", "alice@example.com"); err != nil {
				t.Fatalf("user not created: %v", err)
			}
		},
		TestAppFactory: setupTestApp,
	}
	scenario.Test(t)
}

// Duplicate signup is a 409 re-render, not a 500.
func TestBasic_SignupDuplicate(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:   "duplicate signup",
		Method: http.MethodPost,
		URL:    "/signup",
		Body: formBody(t, url.Values{
			"email":    {"bob@example.com"},
			"password": {"password123"},
		}),
		Headers: map[string]string{
			"Content-Type": formHeaders,
		},
		ExpectedStatus:  http.StatusConflict,
		ExpectedContent: []string{"taken"},
		BeforeTestFunc: func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) {
			seedUser(t, app, "bob@example.com")
		},
		TestAppFactory: setupTestApp,
	}
	scenario.Test(t)
}

// Signup with ?next= bounces to the invite link after auth.
func TestBasic_SignupNext(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:   "signup next",
		Method: http.MethodPost,
		URL:    "/signup?next=/invites/abc123",
		Body: formBody(t, url.Values{
			"email":    {"next@example.com"},
			"password": {"password123"},
		}),
		Headers: map[string]string{
			"Content-Type": formHeaders,
		},
		ExpectedStatus: http.StatusSeeOther,
		AfterTestFunc: func(t testing.TB, app *tests.TestApp, res *http.Response) {
			if loc := res.Header.Get("Location"); loc != "/invites/abc123" {
				t.Fatalf("Location = %q, want invite link", loc)
			}
		},
		TestAppFactory: setupTestApp,
	}
	scenario.Test(t)
}

// Authenticated add renders the new row in the org list.
func TestBasic_AddTodo(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:   "add todo",
		Method: http.MethodPost,
		URL:    "/",
		Body: formBody(t, url.Values{
			"title": {"buy milk"},
		}),
		Headers: map[string]string{
			"Content-Type": formHeaders,
			"Authorization": "",
		},
		ExpectedStatus:  http.StatusOK,
		ExpectedContent: []string{"buy milk"},
		AfterTestFunc: func(t testing.TB, app *tests.TestApp, res *http.Response) {
			records, err := app.FindRecordsByFilter("todos", "title = 'buy milk'", "", 10, 0, nil)
			if err != nil || len(records) != 1 {
				t.Fatalf("todo not stored: %v %#v", err, records)
			}
		},
		TestAppFactory: setupTestApp,
	}
	scenario.BeforeTestFunc = func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) {
		user := seedUser(t, app, "carol@example.com")
		org := seedOrg(t, app, user.Id, "Carol Org")
		scenario.URL = "/d/" + org.Id + "/todos"
		scenario.Headers["Authorization"] = tokenFor(t, user)
	}
	scenario.Test(t)
}

// Toggle flips done on the org's todo.
func TestBasic_ToggleTodo(t *testing.T) {
	const todoID = "testtodo0000001"
	scenario := tests.ApiScenario{
		Name:   "toggle todo",
		Method: http.MethodPost,
		URL:    "/",
		Headers: map[string]string{
			"Content-Type":  formHeaders,
			"Authorization": "",
		},
		ExpectedStatus: http.StatusOK,
		ExpectedContent: []string{"toggle me"},
		AfterTestFunc: func(t testing.TB, app *tests.TestApp, res *http.Response) {
			rec, err := app.FindRecordById("todos", todoID)
			if err != nil || !rec.GetBool("done") {
				t.Fatalf("todo not toggled: %v %#v", err, rec)
			}
		},
		TestAppFactory: setupTestApp,
	}
	scenario.BeforeTestFunc = func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) {
		user := seedUser(t, app, "dave@example.com")
		org := seedOrg(t, app, user.Id, "Dave Org")
		seedTodo(t, app, org.Id, user.Id, todoID, "toggle me")
		scenario.URL = "/d/" + org.Id + "/todos/" + todoID + "/toggle"
		scenario.Headers["Authorization"] = tokenFor(t, user)
	}
	scenario.Test(t)
}

// Delete removes the row and the re-rendered list drops the title.
func TestBasic_DeleteTodo(t *testing.T) {
	const todoID = "testtodo0000002"
	scenario := tests.ApiScenario{
		Name:   "delete todo",
		Method: http.MethodDelete,
		URL:    "/",
		Headers: map[string]string{
			"Content-Type":  formHeaders,
			"Authorization": "",
		},
		ExpectedStatus:     http.StatusOK,
		NotExpectedContent: []string{"delete me"},
		AfterTestFunc: func(t testing.TB, app *tests.TestApp, res *http.Response) {
			if _, err := app.FindRecordById("todos", todoID); err == nil {
				t.Fatal("todo still in db")
			}
		},
		TestAppFactory: setupTestApp,
	}
	scenario.BeforeTestFunc = func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) {
		user := seedUser(t, app, "erin@example.com")
		org := seedOrg(t, app, user.Id, "Erin Org")
		seedTodo(t, app, org.Id, user.Id, todoID, "delete me")
		scenario.URL = "/d/" + org.Id + "/todos/" + todoID
		scenario.Headers["Authorization"] = tokenFor(t, user)
	}
	scenario.Test(t)
}

// Cookie auth (what browsers send) works for mutations, not just the
// Authorization header.
func TestBasic_CookieAuth(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:   "cookie auth add",
		Method: http.MethodPost,
		URL:    "/",
		Body: formBody(t, url.Values{
			"title": {"via cookie"},
		}),
		Headers: map[string]string{
			"Content-Type": formHeaders,
			"Cookie":       "",
		},
		ExpectedStatus:  http.StatusOK,
		ExpectedContent: []string{"via cookie"},
		TestAppFactory:  setupTestApp,
	}
	scenario.BeforeTestFunc = func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) {
		user := seedUser(t, app, "frank@example.com")
		org := seedOrg(t, app, user.Id, "Frank Org")
		scenario.URL = "/d/" + org.Id + "/todos"
		scenario.Headers["Cookie"] = "pb_auth=" + tokenFor(t, user)
	}
	scenario.Test(t)
}

// Anonymous mutation bounces to signin instead of leaking anything.
func TestBasic_RequireAuth(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:   "anonymous add",
		Method: http.MethodPost,
		URL:    "/d/someorgid/todos",
		Body: formBody(t, url.Values{
			"title": {"nope"},
		}),
		Headers: map[string]string{
			"Content-Type": formHeaders,
		},
		ExpectedStatus: http.StatusSeeOther,
		AfterTestFunc: func(t testing.TB, app *tests.TestApp, res *http.Response) {
			if loc := res.Header.Get("Location"); loc != "/signin" {
				t.Fatalf("Location = %q, want /signin", loc)
			}
		},
		TestAppFactory: setupTestApp,
	}
	scenario.Test(t)
}

// Non-members get a 404 on org pages (same as unknown org: no probing).
func TestOrg_NonMember404(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:   "nonmember org page",
		Method: http.MethodGet,
		URL:    "/",
		Headers: map[string]string{
			"Content-Type":  formHeaders,
			"Authorization": "",
		},
		ExpectedStatus: http.StatusNotFound,
		ExpectedContent: []string{"organization not found"},
		TestAppFactory: setupTestApp,
	}
	scenario.BeforeTestFunc = func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) {
		owner := seedUser(t, app, "owner@example.com")
		org := seedOrg(t, app, owner.Id, "Owner Org")
		outsider := seedUser(t, app, "outsider@example.com")
		scenario.URL = "/d/" + org.Id + "/"
		scenario.Headers["Authorization"] = tokenFor(t, outsider)
	}
	scenario.Test(t)
}

// Cross-org todos are invisible: toggling another org's todo is a 404.
func TestOrg_TodoIsolation(t *testing.T) {
	const todoID = "testtodo0000003"
	scenario := tests.ApiScenario{
		Name:   "cross org toggle",
		Method: http.MethodPost,
		URL:    "/",
		Headers: map[string]string{
			"Content-Type":  formHeaders,
			"Authorization": "",
		},
		ExpectedStatus: http.StatusNotFound,
		ExpectedContent: []string{"todo not found"},
		TestAppFactory: setupTestApp,
	}
	scenario.BeforeTestFunc = func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) {
		a := seedUser(t, app, "a@example.com")
		orgA := seedOrg(t, app, a.Id, "Org A")
		seedTodo(t, app, orgA.Id, a.Id, todoID, "secret")
		b := seedUser(t, app, "b@example.com")
		orgB := seedOrg(t, app, b.Id, "Org B")
		scenario.URL = "/d/" + orgB.Id + "/todos/" + todoID + "/toggle"
		scenario.Headers["Authorization"] = tokenFor(t, b)
	}
	scenario.Test(t)
}

// Full invite flow: owner invites, invitee signs up, accepts, lands in org.
func TestInvite_FullFlow(t *testing.T) {
	var inviteToken string
	var orgID string

	// 1. Invitee opens the link while logged out: sees the accept screen.
	anon := tests.ApiScenario{
		Name:   "invite anon page",
		Method: http.MethodGet,
		URL:    "/",
		Headers: map[string]string{
			"Content-Type": formHeaders,
		},
		ExpectedStatus:  http.StatusOK,
		ExpectedContent: []string{"you are invited", "Acme"},
		TestAppFactory:  setupTestApp,
	}
	anon.BeforeTestFunc = func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) {
		owner := seedUser(t, app, "boss@example.com")
		org := seedOrg(t, app, owner.Id, "Acme")
		inv := seedInvite(t, app, org.Id, owner.Id, "newhire@example.com", "member")
		inviteToken = inv.GetString("token")
		orgID = org.Id
		anon.URL = "/invites/" + inviteToken
	}
	anon.Test(t)

	// 2. Same email signs up, accepts, becomes a member.
	accept := tests.ApiScenario{
		Name:   "invite accept",
		Method: http.MethodPost,
		URL:    "/",
		Headers: map[string]string{
			"Content-Type":  formHeaders,
			"Authorization": "",
		},
		ExpectedStatus: http.StatusSeeOther,
		AfterTestFunc: func(t testing.TB, app *tests.TestApp, res *http.Response) {
			if loc := res.Header.Get("Location"); loc != "/d/"+orgID+"/" {
				t.Fatalf("Location = %q, want org home", loc)
			}
			user, err := app.FindAuthRecordByEmail("users", "newhire@example.com")
			if err != nil {
				t.Fatalf("invitee not created: %v", err)
			}
			m, err := app.FindRecordsByFilter("org_members",
				"organization = {:org} && user = {:user}", "", 1, 0,
				dbx.Params{"org": orgID, "user": user.Id})
			if err != nil || len(m) != 1 || m[0].GetString("role") != "member" {
				t.Fatalf("membership missing: %v %#v", err, m)
			}
			invites, _ := app.FindRecordsByFilter("org_invites",
				"organization = {:org} && email = 'newhire@example.com'", "", 1, 0,
				dbx.Params{"org": orgID})
			if len(invites) != 1 || invites[0].GetString("status") != "accepted" {
				t.Fatalf("invite not marked accepted: %#v", invites)
			}
		},
		TestAppFactory: setupTestApp,
	}
	accept.BeforeTestFunc = func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) {
		owner := seedUser(t, app, "boss@example.com")
		org := seedOrg(t, app, owner.Id, "Acme")
		inv := seedInvite(t, app, org.Id, owner.Id, "newhire@example.com", "member")
		orgID = org.Id
		invitee := seedUser(t, app, "newhire@example.com")
		accept.URL = "/invites/" + inv.GetString("token") + "/accept"
		accept.Headers["Authorization"] = tokenFor(t, invitee)
	}
	accept.Test(t)
}

// Wrong-email sessions are blocked from accepting.
func TestInvite_WrongEmail(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:   "invite wrong email",
		Method: http.MethodPost,
		URL:    "/",
		Headers: map[string]string{
			"Content-Type":  formHeaders,
			"Authorization": "",
		},
		ExpectedStatus:  http.StatusForbidden,
		ExpectedContent: []string{"signed in as"},
		TestAppFactory:  setupTestApp,
	}
	scenario.BeforeTestFunc = func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) {
		owner := seedUser(t, app, "boss2@example.com")
		org := seedOrg(t, app, owner.Id, "Acme 2")
		inv := seedInvite(t, app, org.Id, owner.Id, "hire2@example.com", "member")
		other := seedUser(t, app, "stranger@example.com")
		scenario.URL = "/invites/" + inv.GetString("token") + "/accept"
		scenario.Headers["Authorization"] = tokenFor(t, other)
	}
	scenario.Test(t)
}

// Resend replaces the old link: only the newest token is live.
func TestInvite_ResendInvalidates(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:   "invite resend",
		Method: http.MethodGet,
		URL:    "/",
		Headers: map[string]string{
			"Content-Type":  formHeaders,
			"Authorization": "",
		},
		ExpectedStatus:  http.StatusOK,
		ExpectedContent: []string{"invite unavailable"},
		TestAppFactory:  setupTestApp,
	}
	scenario.BeforeTestFunc = func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) {
		owner := seedUser(t, app, "boss3@example.com")
		org := seedOrg(t, app, owner.Id, "Acme 3")
		invitee := seedUser(t, app, "hire3@example.com")
		old := seedInvite(t, app, org.Id, owner.Id, "hire3@example.com", "member")
		if _, err := auth.InviteMember(app, org.Id, owner.Id, "hire3@example.com", "member"); err != nil {
			t.Fatalf("resend failed: %v", err)
		}
		scenario.URL = "/invites/" + old.GetString("token")
		scenario.Headers["Authorization"] = tokenFor(t, invitee)
	}
	scenario.Test(t)
}

// The last owner cannot leave: the org must keep >= 1 owner.
func TestOrg_LastOwnerGuard(t *testing.T) {
	scenario := tests.ApiScenario{
		Name:   "last owner leave",
		Method: http.MethodPost,
		URL:    "/",
		Body: formBody(t, url.Values{
			"role": {"admin"},
		}),
		Headers: map[string]string{
			"Content-Type":  formHeaders,
			"Authorization": "",
		},
		ExpectedStatus:  http.StatusUnprocessableEntity,
		ExpectedContent: []string{"at least one owner"},
		TestAppFactory:  setupTestApp,
	}
	scenario.BeforeTestFunc = func(t testing.TB, app *tests.TestApp, e *core.ServeEvent) {
		owner := seedUser(t, app, "solo@example.com")
		org := seedOrg(t, app, owner.Id, "Solo Org")
		// Demote self owner->admin must fail with the last-owner guard.
		m, err := app.FindRecordsByFilter("org_members",
			"organization = {:org} && user = {:user}", "", 1, 0,
			dbx.Params{"org": org.Id, "user": owner.Id})
		if err != nil || len(m) != 1 {
			t.Fatalf("membership missing: %v", err)
		}
		scenario.URL = "/d/" + org.Id + "/members/" + m[0].Id + "/role"
		scenario.Headers["Authorization"] = tokenFor(t, owner)
	}
	scenario.Test(t)
}
