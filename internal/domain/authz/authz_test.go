package authz

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/user"
)

// TestPolicyMatrix pins the whole role/action matrix: any change to the
// policy must be deliberate and reflected here.
func TestPolicyMatrix(t *testing.T) {
	const (
		A = user.RoleAdministrator
		D = user.RoleDeveloper
		V = user.RoleViewer
	)
	want := map[Action][]user.Role{
		ApplicationsRead:     {A, D, V},
		DeploymentsRead:      {A, D, V},
		ApplicationsWrite:    {A, D},
		DeploymentsTrigger:   {A, D},
		DomainsWrite:         {A, D},
		GitConnectionsRead:   {A, D},
		GitConnectionsManage: {A},
		SettingsRead:         {A},
		SettingsManage:       {A},
		UsersManage:          {A},
		AuditRead:            {A},
	}
	if len(want) != len(allActions) {
		t.Fatalf("matrix covers %d actions, policy has %d", len(want), len(allActions))
	}
	for action, roles := range want {
		for _, role := range user.Roles {
			if got, exp := Can(role, action), slices.Contains(roles, role); got != exp {
				t.Errorf("Can(%s, %s) = %v, want %v", role, action, got, exp)
			}
		}
	}
}

func TestViewerNeverWrites(t *testing.T) {
	for _, a := range Permissions(user.RoleViewer) {
		if a != ApplicationsRead && a != DeploymentsRead {
			t.Errorf("viewer must be read-only, got %s", a)
		}
	}
}

func TestUnknownActionAndRoleAreDenied(t *testing.T) {
	if Can(user.RoleAdministrator, "unknown:action") {
		t.Fatal("unknown actions must be denied")
	}
	if Can("root", ApplicationsRead) {
		t.Fatal("unknown roles must be denied")
	}
}

func TestRequire(t *testing.T) {
	admin := Principal{UserID: uuid.New(), Role: user.RoleAdministrator}
	if err := Require(admin, UsersManage); err != nil {
		t.Fatalf("admin must manage users: %v", err)
	}

	viewer := PrincipalOf(user.User{ID: uuid.New(), Role: user.RoleViewer})
	err := Require(viewer, ApplicationsWrite)
	if e, ok := apperror.As(err); !ok || e.Kind != apperror.KindForbidden {
		t.Fatalf("viewer write = %v, want forbidden", err)
	}

	anonymous := Principal{Role: user.RoleAdministrator}
	if err := Require(anonymous, ApplicationsRead); err == nil {
		t.Fatal("a principal without user ID must be rejected")
	}
}

func TestPermissionsOrder(t *testing.T) {
	got := Permissions(user.RoleDeveloper)
	want := []Action{ApplicationsRead, ApplicationsWrite, DeploymentsRead, DeploymentsTrigger, DomainsWrite, GitConnectionsRead}
	if !slices.Equal(got, want) {
		t.Fatalf("Permissions(developer) = %v, want %v", got, want)
	}
}
