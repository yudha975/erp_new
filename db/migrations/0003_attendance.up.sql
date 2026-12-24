-- 0003_attendance: uploaded files, daily attendance, correction requests.
-- Attendance is the first module that stores binaries (selfies) and the first
-- that runs on the phone in the field (offline sync, so captured_at is stored
-- separately from received_at).

CREATE TABLE files (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    storage_key   text NOT NULL,
    original_name text,
    mime          text NOT NULL DEFAULT 'application/octet-stream',
    size_bytes    bigint NOT NULL DEFAULT 0,
    kind          text NOT NULL DEFAULT 'attachment',
    uploaded_by   bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX files_tenant_created_idx ON files (tenant_id, created_at DESC);

CREATE TABLE attendance (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    employee_id   bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    work_date     date NOT NULL,
    shift_id      bigint REFERENCES shifts (id) ON DELETE SET NULL,
    status        text NOT NULL DEFAULT 'present'
                  CHECK (status IN ('present', 'late', 'leave', 'sick', 'absent', 'holiday', 'day_off')),

    clock_in_at          timestamptz,
    clock_in_captured_at timestamptz,
    clock_in_received_at timestamptz,
    clock_in_lat         double precision,
    clock_in_lng         double precision,
    clock_in_accuracy_m  double precision,
    clock_in_distance_m  double precision,
    clock_in_selfie_id   bigint REFERENCES files (id) ON DELETE SET NULL,
    clock_in_source      text NOT NULL DEFAULT 'web'
                         CHECK (clock_in_source IN ('web', 'offline_sync', 'manual')),

    clock_out_at          timestamptz,
    clock_out_captured_at timestamptz,
    clock_out_received_at timestamptz,
    clock_out_lat         double precision,
    clock_out_lng         double precision,
    clock_out_accuracy_m  double precision,
    clock_out_distance_m  double precision,
    clock_out_selfie_id   bigint REFERENCES files (id) ON DELETE SET NULL,
    clock_out_source      text CHECK (clock_out_source IN ('web', 'offline_sync', 'manual')),

    late_minutes         int NOT NULL DEFAULT 0,
    early_leave_minutes  int NOT NULL DEFAULT 0,
    worked_minutes       int,
    geofence_state       text CHECK (geofence_state IN ('inside', 'outside', 'disabled')),
    anomaly_flags        text[] NOT NULL DEFAULT '{}',
    review_state         text NOT NULL DEFAULT 'none'
                         CHECK (review_state IN ('none', 'pending', 'approved', 'rejected')),
    review_note          text,
    reviewed_by          bigint REFERENCES users (id) ON DELETE SET NULL,
    reviewed_at          timestamptz,
    note                 text,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, employee_id, work_date)
);
CREATE INDEX attendance_day_idx ON attendance (tenant_id, work_date);
CREATE INDEX attendance_employee_idx ON attendance (tenant_id, employee_id, work_date DESC);
CREATE INDEX attendance_review_idx ON attendance (tenant_id, review_state) WHERE review_state = 'pending';

-- Every change to a record is explainable: either an HR edit (applied at once)
-- or a staff request that HR approves.
CREATE TABLE attendance_corrections (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    attendance_id bigint REFERENCES attendance (id) ON DELETE CASCADE,
    employee_id   bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    work_date     date NOT NULL,
    kind          text NOT NULL DEFAULT 'request' CHECK (kind IN ('request', 'hr_edit')),
    reason        text,
    before        jsonb,
    after         jsonb,
    status        text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'applied')),
    requested_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    decided_by    bigint REFERENCES users (id) ON DELETE SET NULL,
    decided_at    timestamptz,
    decided_note  text,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX attendance_corrections_status_idx ON attendance_corrections (tenant_id, status, created_at DESC);

-- ------------------------------------------------------------------ RLS
CREATE POLICY files_tenant ON files
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY attendance_tenant ON attendance
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY attendance_corrections_tenant ON attendance_corrections
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());

ALTER TABLE files                   ENABLE ROW LEVEL SECURITY;
ALTER TABLE attendance              ENABLE ROW LEVEL SECURITY;
ALTER TABLE attendance_corrections  ENABLE ROW LEVEL SECURITY;

-- ------------------------------------------------------------------ grants
GRANT SELECT, INSERT, UPDATE, DELETE ON files, attendance, attendance_corrections TO erp_app;
