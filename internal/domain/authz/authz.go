// Package authz is the authorization policy of DeployOps (specification
// §9.2). Use cases call Require with the authenticated principal before any
// read or change; the HTTP layer only authenticates.
package authz

import (
	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/user"
)

// Action is an operation subject to authorization.
type Action string

const (
	ApplicationsRead     Action = "applications:read"
	ApplicationsWrite    Action = "applications:write"
	DeploymentsRead      Action = "deployments:read"
	DeploymentsTrigger   Action = "deployments:trigger"
	DomainsWrite         Action = "domains:write"
	GitConnectionsRead   Action = "git_connections:read"
	GitConnectionsManage Action = "git_connections:manage"
	SettingsRead         Action = "settings:read"
	SettingsManage       Action = "settings:manage"
	UsersManage          Action = "users:manage"
	AuditRead            Action = "audit:read"
)

// policy lists, for each action, the roles allowed to perform it. An action
// missing from the table is denied to everyone.
var policy = map[Action][]user.Role{
	ApplicationsRead:   {user.RoleAdministrator, user.RoleDeveloper, user.RoleViewer},
	DeploymentsRead:    {user.RoleAdministrator, user.RoleDeveloper, user.RoleViewer},
	ApplicationsWrite:  {user.RoleAdministrator, user.RoleDeveloper},
	DeploymentsTrigger: {user.RoleAdministrator, user.RoleDeveloper},
	DomainsWrite:       {user.RoleAdministrator, user.RoleDeveloper},
	// Developers pick repositories and branches when configuring an
	// application; only administrators add or change credentials.
	GitConnectionsRead:   {user.RoleAdministrator, user.RoleDeveloper},
	GitConnectionsManage: {user.RoleAdministrator},
	SettingsRead:         {user.RoleAdministrator},
	SettingsManage:       {user.RoleAdministrator},
	UsersManage:          {user.RoleAdministrator},
	AuditRead:            {user.RoleAdministrator},
}

// Principal is the authenticated actor of a request.
type Principal struct {
	UserID uuid.UUID
	Role   user.Role
}

// PrincipalOf returns the principal acting as u.
func PrincipalOf(u user.User) Principal {
	return Principal{UserID: u.ID, Role: u.Role}
}

// Can reports whether role may perform action.
func Can(role user.Role, action Action) bool {
	for _, allowed := range policy[action] {
		if allowed == role {
			return true
		}
	}
	return false
}

// Require returns a forbidden error unless p may perform action. The zero
// Principal (unauthenticated) is always rejected.
func Require(p Principal, action Action) error {
	if p.UserID == uuid.Nil || !Can(p.Role, action) {
		return apperror.New(apperror.KindForbidden, "Vous n'avez pas les droits nécessaires pour cette action.")
	}
	return nil
}

// Permissions lists the actions role may perform, in a stable order. It lets
// the interface adapt itself; the backend still checks every request.
func Permissions(role user.Role) []Action {
	var out []Action
	for _, a := range allActions {
		if Can(role, a) {
			out = append(out, a)
		}
	}
	return out
}

var allActions = []Action{
	ApplicationsRead, ApplicationsWrite,
	DeploymentsRead, DeploymentsTrigger,
	DomainsWrite,
	GitConnectionsRead, GitConnectionsManage,
	SettingsRead, SettingsManage,
	UsersManage, AuditRead,
}
