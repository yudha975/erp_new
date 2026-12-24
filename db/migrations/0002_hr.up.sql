-- 0002_hr: departments, positions, shifts, employees, shift assignments.
-- HR master data referenced by attendance (M3) and payroll (M5).

CREATE TABLE departments (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name       text NOT NULL,
    code       text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);

CREATE TABLE positions (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name          text NOT NULL,
    department_id bigint REFERENCES departments (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);

CREATE TABLE shifts (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name          text NOT NULL,
    start_time    time NOT NULL,
    end_time      time NOT NULL,
    grace_minutes int NOT NULL DEFAULT 10,
    work_days     text NOT NULL DEFAULT '1,2,3,4,5', -- ISO weekdays, 1=Mon
    active        boolean NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);

CREATE TABLE employees (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    user_id       bigint REFERENCES users (id) ON DELETE SET NULL,
    employee_no   text NOT NULL,
    name          text NOT NULL,
    nickname      text,
    email         text,
    phone         text,
    position_id   bigint REFERENCES positions (id) ON DELETE SET NULL,
    department_id bigint REFERENCES departments (id) ON DELETE SET NULL,
    type          text NOT NULL DEFAULT 'permanent'
                  CHECK (type IN ('permanent', 'contract', 'freelance', 'intern')),
    join_date     date NOT NULL,
    end_date      date,
    base_salary   numeric(14, 2) NOT NULL DEFAULT 0,
    bank_account  text,
    npwp          text,
    status        text NOT NULL DEFAULT 'active'
                  CHECK (status IN ('active', 'inactive', 'resigned')),
    notes         text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    deleted_at    timestamptz,
    UNIQUE (tenant_id, employee_no)
);

-- One employee record per login, and only for active records.
CREATE UNIQUE INDEX employees_user_uidx ON employees (tenant_id, user_id)
    WHERE user_id IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX employees_tenant_name_idx ON employees (tenant_id, name);
CREATE INDEX employees_tenant_status_idx ON employees (tenant_id, status);

-- Effective-dated shift assignment: attendance (M3) resolves the shift that was
-- valid on a given date instead of guessing from the latest row.
CREATE TABLE employee_shifts (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id      bigint NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    employee_id    bigint NOT NULL REFERENCES employees (id) ON DELETE CASCADE,
    shift_id       bigint NOT NULL REFERENCES shifts (id) ON DELETE CASCADE,
    effective_from date NOT NULL DEFAULT CURRENT_DATE,
    effective_to   date,
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX employee_shifts_lookup_idx ON employee_shifts (tenant_id, employee_id, effective_from DESC);

-- ------------------------------------------------------------------ RLS
CREATE POLICY departments_tenant ON departments
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY positions_tenant ON positions
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY shifts_tenant ON shifts
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY employees_tenant ON employees
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());
CREATE POLICY employee_shifts_tenant ON employee_shifts
    USING (tenant_id = current_tenant()) WITH CHECK (tenant_id = current_tenant());

ALTER TABLE departments     ENABLE ROW LEVEL SECURITY;
ALTER TABLE positions       ENABLE ROW LEVEL SECURITY;
ALTER TABLE shifts          ENABLE ROW LEVEL SECURITY;
ALTER TABLE employees       ENABLE ROW LEVEL SECURITY;
ALTER TABLE employee_shifts ENABLE ROW LEVEL SECURITY;

-- ------------------------------------------------------------------ grants
GRANT SELECT, INSERT, UPDATE, DELETE ON departments, positions, shifts, employees, employee_shifts TO erp_app;
