// Package perm holds the permission definition type shared by all modules.
package perm

const (
	RoleAdmin = "admin"
	RoleUser  = "user"
)

// Def declares a permission in code. DefaultRoles lists the system roles that
// receive it when the permission first appears (admin always gets everything).
type Def struct {
	Name         string
	Description  string
	DefaultRoles []string
}

// ForUser is shorthand for "granted to the user role by default".
var ForUser = []string{RoleUser}
