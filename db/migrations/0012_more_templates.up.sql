-- 0012: notification templates for requests and payroll.
--
-- Every message is sent from the single WhatsApp instance configured in
-- Settings (the NOC/Admin number); a template only decides who receives it.
-- Payslips are notifications only — the slip itself is viewed in the app, so no
-- PDF is attached.

-- 'employee' = each employee's own number (used for payslip notifications).
ALTER TABLE wa_templates DROP CONSTRAINT IF EXISTS wa_templates_target_mode_check;
ALTER TABLE wa_templates ADD CONSTRAINT wa_templates_target_mode_check
    CHECK (target_mode IN ('group', 'personal', 'both', 'employee'));

INSERT INTO wa_templates (tenant_id, key, name, body, target_mode)
SELECT t.id, v.key, v.name, v.body, v.target_mode
FROM tenants t
CROSS JOIN (VALUES
    ('request_submitted', 'Pengajuan baru (cuti/klaim/kasbon)',
     E'📝 *PENGAJUAN BARU*\n{{type}}: {{title}}\nPemohon: {{employee}}\n{{detail}}\n\nMenunggu persetujuan tahap {{level}}.\nBuka aplikasi Ax ERP untuk menyetujui.',
     'personal'),
    ('request_approved', 'Pengajuan disetujui',
     E'✅ *PENGAJUAN DISETUJUI*\n{{title}}\nPemohon: {{employee}}\nDisetujui oleh: {{approver}}\n{{note}}',
     'personal'),
    ('request_rejected', 'Pengajuan ditolak',
     E'❌ *PENGAJUAN DITOLAK*\n{{title}}\nPemohon: {{employee}}\nDitolak oleh: {{approver}}\nAlasan: {{note}}',
     'personal'),
    ('payroll_paid', 'Gaji sudah ditransfer (ke karyawan)',
     E'💰 *GAJI SUDAH DITRANSFER*\n\nHalo {{employee}},\nGaji periode {{period}} sebesar *{{amount}}* sudah ditransfer ke rekening {{bank}} pada {{paid_on}}.\nReferensi: {{reference}}\n\nSlip gaji lengkap dapat dilihat di aplikasi Ax ERP.',
     'employee')
) AS v(key, name, body, target_mode)
ON CONFLICT (tenant_id, key) DO NOTHING;
