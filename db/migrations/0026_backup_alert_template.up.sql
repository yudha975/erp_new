-- 0026: a delivery template for backup results.
--
-- Client decision (3 Oct 2026): backups go to object storage (Cloudflare R2) and the
-- result is announced through the WhatsApp pipeline to the superadmin. target_mode
-- 'personal' means the Admin/NOC number configured in Pengaturan — set that to the
-- superadmin's phone.
INSERT INTO wa_templates (tenant_id, key, name, body, target_mode, active)
SELECT t.id, 'backup_result', 'Hasil backup harian',
       E'*AXERP — hasil backup*\n\nStatus: {{status}}\nBerkas: {{file}}\nUkuran: {{size}}\nJumlah baris: {{rows}}\nWaktu: {{date}} {{time}}\n\n{{message}}',
       'personal', true
FROM tenants t
ON CONFLICT (tenant_id, key) DO NOTHING;
