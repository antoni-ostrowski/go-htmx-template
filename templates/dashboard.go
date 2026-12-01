package templates

// Dashboard view models. Handlers map *core.Record to these; templates
// never touch records directly (same rule as Todo).
type OrgOption struct {
	ID    string
	Name  string
	Role  string
	Email string // current user's email, for the top bar
}

type MemberRow struct {
	ID           string
	Email        string
	Role         string
	IsSelf       bool
	CanChangeRole bool
	CanRemove    bool
	CanGrantOwner bool
}

type InviteRow struct {
	ID          string
	Email       string
	Role        string
	Status      string
	Link        string
	ExpiresNote string
}
