// Package permissions implements RBAC: the permission catalog, roles, the
// role↔permission matrix and cached effective permissions.
package permissions

import (
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/shared/perm"
)

const (
	RoleAdmin = perm.RoleAdmin
	RoleUser  = perm.RoleUser

	PermRolesManage = "roles:manage"
)

// Def is re-exported for convenience.
type Def = perm.Def

var Permissions = []Def{
	{Name: PermRolesManage, Description: "Manage roles, the permission matrix and role assignments"},
}

type Permission struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type Role struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	IsSystem    bool      `json:"is_system"`
	Permissions []string  `json:"permissions"`
	CreatedAt   time.Time `json:"created_at"`
}

var roleNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)

type RoleRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (r *RoleRequest) Validate() map[string]string {
	errs := map[string]string{}
	r.Name = strings.TrimSpace(r.Name)
	r.Description = strings.TrimSpace(r.Description)
	if !roleNameRe.MatchString(r.Name) {
		errs["name"] = "2-32 chars: lowercase letters, digits, '-' or '_', starting with a letter"
	}
	if len(r.Description) > 200 {
		errs["description"] = "must be at most 200 characters"
	}
	return errs
}

type SetPermissionsRequest struct {
	Permissions []string `json:"permissions"`
}

func (r *SetPermissionsRequest) Validate() map[string]string {
	if r.Permissions == nil {
		return map[string]string{"permissions": "is required"}
	}
	return nil
}

type SetUserRolesRequest struct {
	RoleIDs []uuid.UUID `json:"role_ids"`
}

func (r *SetUserRolesRequest) Validate() map[string]string {
	if r.RoleIDs == nil {
		return map[string]string{"role_ids": "is required"}
	}
	return nil
}

type MyPermissionsResponse struct {
	Roles       []string `json:"roles"`
	Permissions []string `json:"permissions"`
}
