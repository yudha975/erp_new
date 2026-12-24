-- 0025: only Admin/CS approves a fee disbursement.
--
-- Client rule (3 Oct 2026): a disbursement request is approved by Admin/CS and then paid
-- out by the Owner. Migration 0021 granted hr.fee.approve to the HR role as well, which
-- let HR approve its own queue — the permission matrix test caught it. HR keeps the right
-- to record commissions and raise a payout (hr.fee.manage) and to see every balance
-- (hr.fee.view); approving belongs to Admin/CS.
DELETE FROM role_permissions rp
USING roles r
WHERE rp.role_id = r.id
  AND rp.permission_key = 'hr.fee.approve'
  AND r.code <> 'admin_cs'
  AND r.code <> 'owner';
