-- Restore the grant migration 0021 made for HR.
INSERT INTO role_permissions (tenant_id, role_id, permission_key)
SELECT r.tenant_id, r.id, 'hr.fee.approve'
FROM roles r
WHERE r.code = 'hr_admin'
ON CONFLICT (role_id, permission_key) DO NOTHING;
