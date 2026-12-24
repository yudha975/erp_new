-- The technician records materials through the work-order screen (wo.material.write),
-- which posts the stock movement itself, so they do not need the general stock
-- in/out permission. With it they could open Inventaris and post movements by hand;
-- the client asked for inventory and assets to be read-only for them.
DELETE FROM role_permissions rp
USING roles r
WHERE rp.role_id = r.id
  AND r.code = 'technician'
  AND rp.permission_key = 'inv.stock.write';
