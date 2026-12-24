-- Restore the single umbrella permission on the technician role and drop the split keys.
INSERT INTO role_permissions (tenant_id, role_id, permission_key)
SELECT r.tenant_id, r.id, 'wo.order.manage'
FROM roles r
WHERE r.code = 'technician'
ON CONFLICT (role_id, permission_key) DO NOTHING;

DELETE FROM role_permissions rp
USING roles r
WHERE rp.role_id = r.id
  AND r.code = 'technician'
  AND rp.permission_key IN ('wo.material.write', 'wo.order.notes');

DELETE FROM permissions
WHERE key IN ('wo.order.schedule', 'wo.material.write', 'wo.order.notes',
              'wo.order.technical', 'wo.order.activate', 'wo.order.asset', 'wo.order.cancel');
