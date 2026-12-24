-- 0024: the permission that releases a fee payout.
--
-- Client rule (3 Oct 2026): Admin/CS approves a disbursement request, and the Owner is
-- the one who pays it out of operational cash. Keeping that as its own permission means
-- the final step can be granted to someone else later from Peran & Hak Akses without a
-- deploy.
INSERT INTO permissions (key, module, label, sort_order)
VALUES ('hr.fee.pay', 'HRIS', 'Cairkan fee dari kas operasional (Owner)', 78)
ON CONFLICT (key) DO UPDATE
SET module = EXCLUDED.module, label = EXCLUDED.label, sort_order = EXCLUDED.sort_order;

-- The owner role in a fresh install gets this from the catalog; this repairs a
-- database whose owner role was created before the key existed.
INSERT INTO role_permissions (tenant_id, role_id, permission_key)
SELECT r.tenant_id, r.id, 'hr.fee.pay'
FROM roles r
WHERE r.code = 'owner'
ON CONFLICT (role_id, permission_key) DO NOTHING;

-- Keep the module naming consistent with the catalog.
UPDATE permissions SET module = 'HRIS'
WHERE key IN ('hr.bonus.view', 'hr.bonus.manage', 'hr.fee.view', 'hr.fee.manage', 'hr.fee.approve');
