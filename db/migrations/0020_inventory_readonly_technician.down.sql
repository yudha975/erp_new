INSERT INTO role_permissions (tenant_id, role_id, permission_key)
SELECT r.tenant_id, r.id, 'inv.stock.write'
FROM roles r
WHERE r.code = 'technician'
ON CONFLICT (role_id, permission_key) DO NOTHING;
