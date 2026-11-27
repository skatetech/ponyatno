-- name: UpsertPermission :exec
INSERT INTO permissions (name, description) VALUES ($1, $2)
ON CONFLICT (name) DO UPDATE SET description = EXCLUDED.description;

-- name: DeleteStalePermissions :exec
DELETE FROM permissions WHERE NOT (name = ANY(sqlc.arg('names')::text[]));

-- name: ListPermissions :many
SELECT * FROM permissions ORDER BY name;

-- name: CreateRole :one
INSERT INTO roles (name, description, is_system) VALUES ($1, $2, $3) RETURNING *;

-- name: UpsertSystemRole :one
INSERT INTO roles (name, description, is_system) VALUES ($1, $2, true)
ON CONFLICT (name) DO UPDATE SET is_system = true RETURNING *, (xmax = 0) AS inserted;

-- name: GetRole :one
SELECT * FROM roles WHERE id = $1;

-- name: GetRoleByName :one
SELECT * FROM roles WHERE name = $1;

-- name: ListRoles :many
SELECT * FROM roles ORDER BY is_system DESC, name;

-- name: UpdateRole :one
UPDATE roles SET name = $2, description = $3 WHERE id = $1 RETURNING *;

-- name: DeleteRole :execrows
DELETE FROM roles WHERE id = $1 AND is_system = false;

-- name: ListAllRolePermissions :many
SELECT role_id, permission FROM role_permissions ORDER BY permission;

-- name: ListRolePermissions :many
SELECT permission FROM role_permissions WHERE role_id = $1 ORDER BY permission;

-- name: DeleteRolePermissions :exec
DELETE FROM role_permissions WHERE role_id = $1;

-- name: AddRolePermission :exec
INSERT INTO role_permissions (role_id, permission) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: ListUserRoles :many
SELECT r.* FROM roles r JOIN user_roles ur ON ur.role_id = r.id WHERE ur.user_id = $1 ORDER BY r.name;

-- name: ListRolesForUsers :many
SELECT ur.user_id, r.id, r.name FROM user_roles ur JOIN roles r ON r.id = ur.role_id
WHERE ur.user_id = ANY(sqlc.arg('user_ids')::uuid[]) ORDER BY r.name;

-- name: DeleteUserRoles :exec
DELETE FROM user_roles WHERE user_id = $1;

-- name: AddUserRole :exec
INSERT INTO user_roles (user_id, role_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: ListUserIDsByRole :many
SELECT user_id FROM user_roles WHERE role_id = $1;

-- name: CountUsersWithRole :one
SELECT count(*) FROM user_roles ur JOIN users u ON u.id = ur.user_id
WHERE ur.role_id = $1 AND u.is_active;

-- name: EffectivePermissions :many
SELECT DISTINCT rp.permission FROM user_roles ur
JOIN role_permissions rp ON rp.role_id = ur.role_id
WHERE ur.user_id = $1;
