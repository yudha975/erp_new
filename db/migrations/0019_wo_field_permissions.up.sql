-- Work-order permissions, split by the action they allow.
--
-- `wo.order.manage` was one permission covering every work-order action, so a
-- technician could not record materials without also being able to assign teams,
-- fill NOC data and activate a customer. The specific keys are additive: a role that
-- holds `wo.order.manage` still passes every check, so admin and owner are unaffected
-- and existing grants keep working.
INSERT INTO permissions (key, module, label, sort_order) VALUES
    ('wo.order.schedule',   'Pelanggan & Layanan', 'Atur jadwal & teknisi work order', 66),
    ('wo.material.write',   'Pelanggan & Layanan', 'Catat pemakaian material work order', 67),
    ('wo.order.notes',      'Pelanggan & Layanan', 'Isi catatan & foto lapangan', 68),
    ('wo.order.technical',  'Pelanggan & Layanan', 'Isi data NOC (IP/PPPoE/router)', 69),
    ('wo.order.activate',   'Pelanggan & Layanan', 'Aktivasi pelanggan dari work order', 70),
    ('wo.order.asset',      'Pelanggan & Layanan', 'Tautkan aset terpasang ke work order', 71),
    ('wo.order.cancel',     'Pelanggan & Layanan', 'Batalkan work order', 72)
ON CONFLICT (key) DO UPDATE
SET module = EXCLUDED.module, label = EXCLUDED.label, sort_order = EXCLUDED.sort_order;

-- The technician records the field work: materials used, notes and photos. Scheduling,
-- NOC data, activation, asset linking and cancellation move to the office roles.
DELETE FROM role_permissions rp
USING roles r
WHERE rp.role_id = r.id
  AND r.code = 'technician'
  AND rp.permission_key = 'wo.order.manage';

INSERT INTO role_permissions (tenant_id, role_id, permission_key)
SELECT r.tenant_id, r.id, p.key
FROM roles r
CROSS JOIN (VALUES ('wo.material.write'), ('wo.order.notes')) AS p(key)
WHERE r.code = 'technician'
ON CONFLICT (role_id, permission_key) DO NOTHING;
